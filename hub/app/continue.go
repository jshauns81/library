package app

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/store"
)

type readingCopy struct {
	dashboardItem
	Key copyKey
}

type continueCard struct {
	BookID                                            int
	Title, Author, BookURL, URL, Service, TimelineURL string
	Main, Other                                       *readingCopy
	Question                                          *continueQuestion
	Next                                              *seriesBookView
	Want                                              bookActionLinks
	At                                                time.Time
}

type readingNotice struct {
	Title, URL, Format string
	At                 time.Time
}

type continueQuestion struct {
	Copy, Format string
	Candidates   []questionCandidate
}

type questionCandidate struct {
	Title, Author, Yes, No string
}

type readingTitle struct {
	Title, Author, URL string
}

func (h *Server) personalCopies(cfg config, who reader, services []service) []readingCopy {
	var copies []readingCopy
	for _, section := range h.continueSections(cfg, who, services) {
		if section.Mode == "continue" {
			for _, item := range section.Items {
				copies = append(copies, readingCopy{dashboardItem: item, Key: copyKey{section.ID, item.ID}})
			}
		}
	}
	if h.series == nil {
		return copies
	}
	h.series.bridgeMutex.RLock()
	defer h.series.bridgeMutex.RUnlock()
	for id, position := range h.series.bridgeCopies[strings.ToLower(who.Username)] {
		if position.Finished {
			continue
		}
		key := bridgeCopy(id)
		catalog := h.series.readingCopies[key]
		item := dashboardItem{Item: adapters.Item{
			ID: key.id, Title: catalog.Title, Author: strings.Join(catalog.Authors, ", "),
			Kind: "Ebook", Time: position.At, Progress: &position.Fraction,
		}, Percent: min(99, max(1, int(position.Fraction*100+0.5)))}
		for _, service := range services {
			if service.ID == key.source {
				item.URL, item.Service = itemLink(service, key.id), service.Name
				item.BookURL = readingBookPath(key.source, key.id)
				break
			}
		}
		copies = append(copies, readingCopy{dashboardItem: item, Key: key})
	}
	return copies
}

func catalogBookPath(id int) string { return "/books/catalog/" + strconv.Itoa(id) }

func titlesByBook(followed []store.CachedSeries, books map[int]adapters.Book) map[int]readingTitle {
	titles := make(map[int]readingTitle)
	for id, book := range books {
		titles[id] = readingTitle{book.Title, strings.Join(book.Identity().Authors, ", "), catalogBookPath(id)}
	}
	followed = slices.Clone(followed)
	slices.SortStableFunc(followed, func(a, b store.CachedSeries) int { return cmp.Compare(len(a.Books), len(b.Books)) })
	for _, series := range followed {
		for _, member := range series.Books {
			id := member.Book.ID
			if strings.HasPrefix(titles[id].URL, "/series/") {
				continue
			}
			titles[id] = readingTitle{member.Book.Title, strings.Join(memberAuthors(member, series.SeriesInfo), ", "), seriesBookPath(series.ID, id)}
		}
	}
	return titles
}

func matchesByCopy(matches map[int][]store.BookMatch) map[copyKey]store.BookMatch {
	result := make(map[copyKey]store.BookMatch)
	for _, copies := range matches {
		for _, copy := range copies {
			key := copyKey{copy.Source, copy.ItemID}
			other := result[key]
			a, b := match.ProvenanceRank(copy.Provenance), match.ProvenanceRank(other.Provenance)
			if other.BookID == 0 || a > b || (a == b && copy.BookID < other.BookID) {
				result[key] = copy
			}
		}
	}
	return result
}

func primaryReadingLink(copies []store.BookMatch, services []service) (string, string) {
	for _, target := range []struct{ source, format string }{{absID, "audiobook"}, {grimmoryID, "ebook"}, {grimmoryID, "audiobook"}, {absID, "ebook"}} {
		for _, service := range services {
			if service.ID != target.source {
				continue
			}
			for _, copy := range copies {
				if copy.Source == target.source && store.Availability([]store.BookMatch{copy}, target.format) == "owned" {
					if link := itemLink(service, copy.ItemID); link != "" {
						return link, service.Name
					}
				}
			}
		}
	}
	return "", ""
}

func (h *Server) continueCards(r *http.Request, cfg config, who reader, services []service) ([]continueCard, []readingNotice, []readingNotice, error) {
	ctx := r.Context()
	copies := h.personalCopies(cfg, who, services)
	if h.series == nil {
		return buildContinue(copies, seriesReader{}, nil, nil, services), nil, nil, nil
	}
	reader, err := h.newSeriesReader(ctx, cfg, who)
	if err != nil {
		return nil, nil, nil, err
	}
	followed, err := h.series.db.Followed(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	directory, err := h.series.db.ReadingBooks(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	proposals, err := h.series.db.MatchProposals(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	titles := titlesByBook(followed, directory)
	cards := buildContinue(copies, reader, titles, proposals, services)
	eligible := make(map[int]time.Time)
	for _, card := range cards {
		if card.BookID != 0 {
			position := reader.position(card.BookID)
			since := position.Since
			if since.IsZero() {
				since = card.At
			}
			eligible[card.BookID] = since
		}
	}
	canQueue := who.Admin && h.series.lazy != nil
	if canQueue {
		if err := reader.loadJourneys(ctx, h.series, followed); err != nil {
			return cards, nil, nil, err
		}
	}
	cards = append(cards, upNext(reader, followed, eligible, canQueue, services)...)
	slices.SortStableFunc(cards, func(a, b continueCard) int { return b.At.Compare(a.At) })
	var arrived []readingNotice
	if r.URL.Query().Get("refresh") != "1" {
		events, err := h.series.db.ReadingArrivals(ctx, who.Username, eligible)
		if err != nil {
			return cards, nil, nil, err
		}
		for _, event := range events {
			title := titles[event.BookID]
			format := "Ebook"
			if event.Format == "audiobook" {
				format = "Audiobook"
			}
			arrived = append(arrived, readingNotice{title.Title, title.URL, format, event.At})
		}
		slices.SortFunc(arrived, func(a, b readingNotice) int {
			if order := b.At.Compare(a.At); order != 0 {
				return order
			}
			if order := cmp.Compare(a.Title, b.Title); order != 0 {
				return order
			}
			return cmp.Compare(a.Format, b.Format)
		})
	}
	return cards, arrived, comingBooks(followed, reader, titles, h.pageNow()), nil
}

func buildContinue(copies []readingCopy, reader seriesReader, titles map[int]readingTitle, proposals []store.MatchProposal, services []service) []continueCard {
	matched := matchesByCopy(reader.matches)
	questions := make(map[copyKey][]store.MatchProposal)
	for _, proposal := range proposals {
		key := copyKey{proposal.Source, proposal.ItemID}
		questions[key] = append(questions[key], proposal)
	}
	slices.SortStableFunc(copies, func(a, b readingCopy) int {
		if order := b.Time.Compare(a.Time); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Key.source, b.Key.source); order != 0 {
			return order
		}
		return cmp.Compare(a.Key.id, b.Key.id)
	})
	var cards []continueCard
	books, unlinked := make(map[int]int), make(map[copyKey]int)
	for i := range copies {
		copy := &copies[i]
		id := matched[copy.Key].BookID
		if id != 0 && reader.position(id).Finished {
			continue
		}
		index, exists := books[id]
		if id == 0 {
			index, exists = unlinked[copy.Key]
		}
		if exists {
			card := &cards[index]
			if card.Other == nil && card.Main.Kind != copy.Kind {
				card.Other = copy
			}
			continue
		}

		title := titles[id]
		if title.Title == "" {
			title = readingTitle{copy.Title, copy.Author, copy.BookURL}
		}
		if title.Title == "" {
			continue
		}
		newCard := continueCard{BookID: id, Title: title.Title, Author: title.Author, BookURL: title.URL,
			Main: copy, At: copy.Time, URL: copy.URL, Service: copy.Service}
		if path, bookID, found := strings.Cut(title.URL, "/books/"); found && strings.HasPrefix(path, "/series/") {
			newCard.TimelineURL = path + "#book-" + bookID
		}
		if url, service := primaryReadingLink(reader.matches[id], services); url != "" {
			newCard.URL, newCard.Service = url, service
		}
		if id == 0 {
			newCard.Question = questionForCopy(*copy, questions[copy.Key], titles)
			unlinked[copy.Key] = len(cards)
		} else {
			books[id] = len(cards)
		}
		cards = append(cards, newCard)
	}
	for i := range cards {
		card := &cards[i]
		if card.Other != nil {
			continue
		}
		format := "ebook"
		if card.Main.Kind == "Ebook" {
			format = "audiobook"
		}
		if store.Availability(reader.matches[card.BookID], format) == "owned" {
			card.Other = &readingCopy{dashboardItem: dashboardItem{Item: adapters.Item{Kind: formatName(format)}}}
		}
	}
	return cards
}

func questionForCopy(copy readingCopy, proposals []store.MatchProposal, titles map[int]readingTitle) *continueQuestion {
	question := continueQuestion{Copy: copy.Title, Format: strings.ToLower(copy.Kind)}
	for _, proposal := range proposals {
		title := titles[proposal.BookID]
		if title.Title == "" {
			continue
		}
		path := matchActionPath(copy.Key, proposal.BookID)
		question.Candidates = append(question.Candidates, questionCandidate{title.Title, title.Author, path + "?confirm=match-yes", path + "?confirm=match-no"})
	}
	if len(question.Candidates) == 0 {
		return nil
	}
	return &question
}

func upNext(reader seriesReader, followed []store.CachedSeries, eligible map[int]time.Time, canQueue bool, services []service) []continueCard {
	var cards []continueCard
	followed = slices.Clone(followed)
	slices.SortStableFunc(followed, func(a, b store.CachedSeries) int { return cmp.Compare(len(a.Books), len(b.Books)) })
	anchors := make(map[int]bool)
	for _, series := range followed {
		anchor := -1
		var latest adapters.ReadPosition
		for i, member := range series.Books {
			if member.Compilation {
				continue
			}
			position := reader.position(member.Book.ID)
			if !position.Finished {
				continue
			}
			if anchor == -1 || !position.At.Before(latest.At) {
				anchor, latest = i, position
			}
		}
		if anchor == -1 || anchors[series.Books[anchor].Book.ID] {
			continue
		}
		anchors[series.Books[anchor].Book.ID] = true
		for _, member := range series.Books[anchor+1:] {
			id := member.Book.ID
			if member.Compilation || !member.Book.English() || reader.position(id).Finished {
				continue
			}
			if _, onShelf := eligible[id]; !onShelf {
				book := reader.book(series.SeriesInfo, member, true, false, canQueue, services)
				url, service := primaryReadingLink(reader.matches[id], services)
				want := actionLinks(book, false, false)
				cards = append(cards, continueCard{BookID: id, Title: book.Title, Author: book.Author, BookURL: book.URL,
					URL: url, Service: service, Next: &book, Want: want, At: latest.At})
				eligible[id] = latest.At
			}
			break
		}
	}
	return cards
}

func comingBooks(followed []store.CachedSeries, reader seriesReader, titles map[int]readingTitle, now time.Time) []readingNotice {
	today, _ := time.Parse(time.DateOnly, now.In(time.Local).Format(time.DateOnly))
	start, end := today.AddDate(0, 0, -14), today.AddDate(0, 0, 60)
	seen := make(map[int]bool)
	var coming []readingNotice
	for _, series := range followed {
		for _, member := range series.Books {
			id := member.Book.ID
			if member.Compilation || !member.Book.English() || seen[id] || reader.position(id).Finished {
				continue
			}
			at, err := time.Parse(time.DateOnly, member.Book.ReleaseDate)
			if err != nil || at.Before(start) || at.After(end) {
				continue
			}
			seen[id] = true
			title := titles[id]
			coming = append(coming, readingNotice{Title: title.Title, URL: title.URL, At: at})
		}
	}
	slices.SortFunc(coming, func(a, b readingNotice) int {
		if order := a.At.Compare(b.At); order != 0 {
			return order
		}
		return cmp.Compare(a.Title, b.Title)
	})
	return coming
}

func (h *Server) homeRecents(cfg config, sections []continueSection, who reader, services []service, links map[string]string) continueShelf {
	for i := range sections {
		section := &sections[i]
		if section.Mode != "continue" {
			continue
		}
		snapshot, _ := h.snapshot(section.ID, who)
		section.Mode, section.Items = "recent", nil
		for _, service := range services {
			if service.ID == section.ID {
				account := matchReader(snapshot.Data.Readers, who, cfg.IdentityMappings[section.ID])
				for _, item := range recentFor(section.ID, snapshot.Data.Recent, account, who) {
					item.Library = ""
					section.Items = append(section.Items, dashboardItem{Item: item, URL: itemLink(service, item.ID), Service: service.Name, BookURL: readingBookPath(section.ID, item.ID)})
				}
				break
			}
		}
	}
	return homeContinue(continueWithSeriesLinks(sections, links))
}

func (h *Server) bookTitles(ctx context.Context) (map[int]readingTitle, error) {
	followed, err := h.series.db.Followed(ctx)
	if err != nil {
		return nil, err
	}
	books, err := h.series.db.ReadingBooks(ctx)
	return titlesByBook(followed, books), err
}
