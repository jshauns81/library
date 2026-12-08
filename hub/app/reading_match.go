package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/store"
)

type copyKey struct{ source, id string }

func bridgeCopy(id string) copyKey {
	if item, found := strings.CutPrefix(id, "booklore:"); found {
		return copyKey{grimmoryID, item}
	}
	return copyKey{absID, id}
}

type copyRules struct {
	confirmed int
	rejected  map[int]bool
}

func rulesByCopy(answers []store.MatchAnswer) map[copyKey]copyRules {
	rules := make(map[copyKey]copyRules)
	for _, answer := range answers {
		key := copyKey{answer.Source, answer.ItemID}
		rule := rules[key]
		if answer.Confirmed {
			rule.confirmed = answer.BookID
		} else {
			if rule.rejected == nil {
				rule.rejected = make(map[int]bool)
			}
			rule.rejected[answer.BookID] = true
		}
		rules[key] = rule
	}
	return rules
}

func (rule copyRules) resolve(index matchIndex, identity match.Identity) match.Decision[int] {
	if rule.confirmed != 0 {
		return match.Decision[int]{ID: rule.confirmed, Provenance: match.Confirmed}
	}
	decision := index.Resolve(identity)
	// A No eliminates the candidate the Reader answered about. Any remaining
	// candidates at the disputed tier still need the Reader's agreement.
	if decision.Issue != "" {
		for id := range rule.rejected {
			delete(decision.Candidates, id)
		}
		if len(decision.Candidates) == 0 {
			return match.Decision[int]{}
		}
		return decision
	}
	if rule.rejected[decision.ID] {
		return match.Decision[int]{}
	}
	return decision
}

type readingDirectory interface {
	ReadingBooks(context.Context, match.Identity) ([]adapters.Book, error)
}

func indexReadingBook(index matchIndex, book adapters.Book) {
	identity := book.Identity()
	index.Add(book.ID, identity)
	for _, series := range book.Series {
		identity.Series = series.Series.Name
		index.Add(book.ID, identity)
	}
}

func (h *seriesHub) activeCopies() map[copyKey]time.Time {
	active := make(map[copyKey]time.Time)
	add := func(key copyKey, at time.Time) {
		if previous, found := active[key]; !found || at.After(previous) {
			active[key] = at
		}
	}
	if h.readingSnapshots != nil {
		for source, snapshot := range h.readingSnapshots() {
			for _, reader := range snapshot.Readers {
				for _, item := range reader.Items {
					add(copyKey{source, item.ID}, item.Time)
				}
			}
		}
	}
	h.bridgeMutex.RLock()
	defer h.bridgeMutex.RUnlock()
	for _, positions := range h.bridgeCopies {
		for id, position := range positions {
			if !position.Finished {
				add(bridgeCopy(id), position.At)
			}
		}
	}
	return active
}

func (h *seriesHub) discoverReading(ctx context.Context, followed []store.CachedSeries, nearby map[copyKey][]adapters.Book, now time.Time) (map[string]seriesCatalog, map[int]adapters.Book, error) {
	active := h.activeCopies()
	directory, canLookup := h.source.(readingDirectory)
	prepared := make(map[string]seriesCatalog)
	if len(active) == 0 {
		return prepared, nil, nil
	}
	copies := make(map[copyKey]adapters.CatalogBook)
	needed := make(map[string]bool)
	for key := range active {
		needed[key.source] = true
	}
	for _, catalog := range h.catalogs {
		if !needed[catalog.id] {
			continue
		}
		var entries []adapters.CatalogBook
		fetchErr := catalog.fetch(ctx, nil, func(book adapters.CatalogBook) { entries = append(entries, book) })
		if fetchErr == nil {
			for _, entry := range entries {
				key := copyKey{catalog.id, entry.ID}
				if _, found := active[key]; found {
					copies[key] = entry
				}
			}
		}
		prepared[catalog.id] = seriesCatalog{id: catalog.id, scan: true, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
			for _, entry := range entries {
				emit(entry)
			}
			return fetchErr
		}}
	}
	h.bridgeMutex.Lock()
	for key, previous := range h.readingCopies {
		if _, stillReading := active[key]; stillReading && copies[key].ID == "" {
			copies[key] = previous
		}
	}
	h.readingCopies = copies
	h.bridgeMutex.Unlock()
	if !canLookup || len(copies) == 0 {
		return prepared, nil, nil
	}

	keys := make([]copyKey, 0, len(copies))
	for key := range copies {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b copyKey) int {
		if order := active[b].Compare(active[a]); order != 0 {
			return order
		}
		if order := strings.Compare(a.source, b.source); order != 0 {
			return order
		}
		return strings.Compare(a.id, b.id)
	})
	answers, err := h.db.MatchAnswers(ctx, "", 0)
	if err != nil {
		return prepared, nil, err
	}
	rules := rulesByCopy(answers)
	discovered := make(map[int]adapters.Book)
	var accepted map[copyKey]store.BookMatch
	if h.model != nil {
		matches, err := h.db.Matches(ctx)
		if err != nil {
			return prepared, nil, err
		}
		accepted = matchesByCopy(matches)
	}
	knownSeries := make(map[int]bool)
	for _, entry := range followed {
		knownSeries[entry.ID] = true
	}
	var failures []error
	index := indexSeries(followed)
	type readingLookup struct {
		key      copyKey
		rule     copyRules
		identity match.Identity
		books    []adapters.Book
	}
	var lookups []readingLookup
	remote, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, key := range keys {
		rule := rules[key]
		identity := copies[key].Identity()
		if rule.confirmed != 0 {
			identity = match.Identity{HardcoverID: rule.confirmed}
		}
		signature, err := json.Marshal(identity)
		if err != nil {
			return prepared, discovered, err
		}
		cacheKey := hashSource(string(signature))
		books, err := h.db.ReadingLookup(ctx, cacheKey, now.Add(-seriesRefresh))
		if errors.Is(err, store.ErrNotFound) {
			if remote.Err() == nil {
				books, err = directory.ReadingBooks(remote, identity)
				if err == nil {
					err = h.db.SaveReadingLookup(ctx, cacheKey, books, now)
				}
			}
			if err != nil {
				if !errors.Is(err, store.ErrNotFound) {
					failures = append(failures, err)
				}
				books, err = h.db.ReadingLookup(ctx, cacheKey, time.Unix(0, 0))
			}
		}
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				failures = append(failures, err)
			}
			continue
		}
		lookups = append(lookups, readingLookup{key, rule, identity, books})
		if nearby != nil {
			nearby[key] = books
		}
		for _, book := range books {
			if book.ID > 0 {
				indexReadingBook(index, book)
			}
		}
	}
	for _, lookup := range lookups {
		decision := lookup.rule.resolve(index, lookup.identity)
		if previous := accepted[lookup.key]; decision.ID == 0 && decision.Issue != match.Conflict && previous.Provenance == match.ModelAccepted && !lookup.rule.rejected[previous.BookID] {
			decision.ID = previous.BookID
		}
		for _, book := range lookup.books {
			if book.ID == 0 || (book.ID != decision.ID && !decision.Candidates[book.ID]) {
				continue
			}
			discovered[book.ID] = book
			seriesID := book.MostSpecificSeries()
			if book.ID != decision.ID || seriesID == 0 {
				continue
			}
			if !knownSeries[seriesID] {
				_, err = h.db.GetSeries(ctx, seriesID)
				if errors.Is(err, store.ErrNotFound) {
					if remote.Err() != nil {
						continue
					}
					var series adapters.Series
					series, err = h.source.Series(remote, seriesID)
					if err == nil && series.ID == seriesID {
						err = h.db.SaveSeries(ctx, series, now)
					} else if err == nil {
						err = adapters.Failure{Code: "invalid_response"}
					}
				}
				if err != nil {
					failures = append(failures, err)
					continue
				}
			}
			if _, err = h.db.AutoFollowBook(ctx, book.ID, seriesID); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return prepared, discovered, errors.Join(failures...)
}

// authorOnly turns a library copy the rules could not place into a question
// when its author wrote a Book in a Followed series. Each of that author's
// Books the copy has not been rejected for becomes a candidate; none is ever
// accepted without a Reader's answer.
func authorOnly(index matchIndex, authors []string, rule copyRules) match.Decision[int] {
	candidates := index.ByAuthor(authors...)
	for id := range rule.rejected {
		delete(candidates, id)
	}
	if len(candidates) == 0 {
		return match.Decision[int]{}
	}
	return match.Decision[int]{Candidates: candidates, Evidence: match.AuthorOnly}
}
