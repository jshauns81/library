package app

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// refile moves a wanted ebook to the author the source lists it under, then
// searches for it again. It applies only when LazyLibrarian has never accepted
// a result for the ebook.
func (p *keeperPass) refile(ctx context.Context, book adapters.WantedBook, journey store.Journey) {
	id, title := book.Book.ID, strings.TrimSpace(book.Book.Title)
	d := store.KeeperDecision{BookID: id, Format: book.Format, Action: keeperRefile, Title: book.Book.Title}
	if p.settled(d.Key(), false) || title == "" || p.lazyFailed {
		return
	}
	// A source that failed is asked again only after a growing wait.
	if previous := p.decisions[d.Key()]; previous.Outcome == keeperWaiting &&
		p.now.Before(previous.UpdatedAt.Add(refileBackoff(previous.Attempts))) {
		return
	}
	if !match.DistinctiveTitle(title) {
		d.Outcome, d.Reason = keeperNoRoute, match.RefileGenericTitle
		_ = p.record(d)
		return
	}
	// A refile sends up to four writes and must not stop between them, so it
	// starts only in a pass with room for all of them.
	if p.searches >= keeperSearches || (p.mode == KeeperAct && !p.room(4)) {
		return
	}
	found, err := p.foundBefore(ctx, id, book.Format)
	if err != nil {
		p.readFailed(d, "history", err)
		return
	}
	if found {
		d.Outcome, d.Reason = keeperNoRoute, "found_before"
		_ = p.record(d)
		return
	}
	p.searches++
	results, err := p.h.lazy.SearchSource(ctx, title)
	if err != nil {
		p.sourceFailed(d, "search", err)
		return
	}
	listings := make([]match.Listing, 0, len(results))
	for _, result := range results {
		listings = append(listings, match.Listing{Name: result.Title, Size: result.Size})
	}
	var current string
	if len(book.Book.Authors) != 0 {
		current = book.Book.Authors[0]
	}
	series, err := p.seriesNames(ctx, book, journey)
	if err != nil {
		poll.LogFailure("keeper series", err)
		return
	}
	choice := match.RefileTarget(title, current, series, listings)
	d.Detail = fmt.Sprintf("results=%d matched=%d", len(results), choice.Matched)
	if choice.Target == "" {
		d.Outcome, d.Reason = keeperNoRoute, choice.Reason
		_ = p.record(d)
		return
	}
	target := choice.Target
	d.Reason = "listed_author"
	if target == match.VariousAuthor {
		d.Reason = "various"
	}

	authors, err := p.h.lazy.Authors(ctx)
	if err != nil {
		p.readFailed(d, "authors", err)
		return
	}
	if p.wantedAuthors == nil {
		if p.wantedAuthors, err = p.h.lazy.WantedAuthors(ctx); err != nil {
			p.readFailed(d, "wanted", err)
			return
		}
	}
	from := p.wantedAuthors[id]
	if from == "" {
		author, _ := authorNamed(authors, current)
		from = author.ID
	}
	to, ambiguous := authorNamed(authors, target)
	switch {
	case from == "":
		d.Outcome, d.Reason = keeperNoRoute, "unknown_author"
	case ambiguous:
		d.Outcome, d.Reason = keeperNoRoute, "ambiguous_author"
	case from == to.ID:
		d.Outcome, d.Reason = keeperNoRoute, "same_author"
	}
	if d.Outcome != "" {
		_ = p.record(d)
		return
	}
	// A name read from file names may be a Series or an uploader. An author
	// LazyLibrarian already has is real. Any other must be one its
	// information source knows under exactly this name.
	if to.ID == "" && target != match.VariousAuthor {
		known, err := p.h.lazy.FindAuthor(ctx, target)
		if err != nil {
			p.sourceFailed(d, "find_author", err)
			return
		}
		if slug := known.Slug(); slug == "" || slug != match.AuthorSlug(target) {
			d.Outcome, d.Reason = keeperNoRoute, "author_unconfirmed"
			_ = p.record(d)
			return
		}
	}
	// The original author ID is what a person needs to move the Book back.
	d.Detail += " from=" + from
	if p.mode != KeeperAct {
		d.Outcome = keeperObserved
		if to.ID == "" {
			d.Detail += " add_author=true"
		} else {
			d.Detail += " to=" + to.ID
		}
		_ = p.record(d)
		return
	}
	d.Outcome = keeperStarted
	if ctx.Err() == nil && p.record(d) == nil {
		// A shutdown must not stop the writes between adding an author and pausing it.
		p.moveToAuthor(context.WithoutCancel(ctx), d, target, to.ID)
	}
}

// refileBackoff is the wait after a number of failed source requests: 30
// minutes, doubling up to 12 hours.
func refileBackoff(attempts int) time.Duration {
	wait := keeperBackoff
	for i := 1; i < attempts && wait < keeperBackoffCap; i++ {
		wait *= 2
	}
	return min(wait, keeperBackoffCap)
}

// sourceFailed records a read a refile needs that failed: the search of the
// download source, the author lookup or one of LazyLibrarian's lists. The
// refile waits and tries again, a few times.
func (p *keeperPass) sourceFailed(d store.KeeperDecision, step string, err error) {
	failure := poll.LogFailure("keeper "+step, err)
	d.Attempts = 1
	if previous := p.decisions[d.Key()]; previous.Outcome == keeperWaiting {
		d.Attempts = previous.Attempts + 1
	}
	d.Outcome, d.Reason, d.Detail = keeperWaiting, "source_unavailable", step+"="+failure.Code
	if d.Attempts >= keeperRefileTries {
		d.Outcome = keeperNoRoute
	}
	_ = p.record(d)
}

// seriesNames lists every Series the hub knows the Book belongs to. A source
// may put a Series name where an author's name belongs.
func (p *keeperPass) seriesNames(ctx context.Context, book adapters.WantedBook, journey store.Journey) ([]string, error) {
	var names []string
	for _, position := range slices.Concat(book.Book.Series, journey.Book.Series) {
		names = append(names, position.Series)
	}
	bookID, _ := p.hardcoverID(book, journey)
	if bookID == 0 {
		return names, nil
	}
	followed, err := p.followedSeries(ctx)
	if err != nil {
		return nil, err
	}
	for _, series := range followed {
		for _, member := range series.Books {
			if member.Book.ID == bookID {
				names = append(names, series.Name)
				break
			}
		}
	}
	return names, nil
}

// foundBefore reports whether LazyLibrarian's history shows that it accepted
// a search result for the Format. The history is read once in each pass.
func (p *keeperPass) foundBefore(ctx context.Context, id, format string) (bool, error) {
	if p.found == nil {
		attempts, err := p.h.lazy.Attempts(ctx)
		if err != nil {
			return false, err
		}
		p.found = make(map[[2]string]bool)
		for _, attempt := range attempts {
			if attempt.Found() {
				p.found[[2]string{attempt.BookID, attempt.Format}] = true
			}
		}
	}
	return p.found[[2]string{id, format}], nil
}

// readFailed ends the refile work of this pass after LazyLibrarian failed to
// list its history, authors or Wanted Books. The refile that asked waits like
// one whose source failed, so a list that stays broken is not read, and the
// source not searched, on every poll.
func (p *keeperPass) readFailed(d store.KeeperDecision, step string, err error) {
	p.lazyFailed = true
	p.sourceFailed(d, step, err)
}

// moveToAuthor carries out a refile. An empty author ID adds the target
// author first.
//
// The detail of the decision tracks an added author: adding=<name> is saved
// before the request, added=<id> once LazyLibrarian names the new record and
// paused=<id> once the index shows it Paused. A decision with the first or
// second and without the third has an author that may be active, and
// recoverAuthors pauses it.
func (p *keeperPass) moveToAuthor(ctx context.Context, d store.KeeperDecision, target, to string) {
	lazy := p.h.lazy
	if to == "" {
		d.Detail += " adding=" + url.QueryEscape(target)
		if p.record(d) != nil {
			return
		}
		p.writes++
		added, created, err := lazy.AddAuthor(ctx, target)
		if err != nil {
			// LazyLibrarian may have added the author and the reply was lost.
			p.fail(d, "add_author", err)
			if authors, err := lazy.Authors(ctx); err != nil {
				poll.LogFailure("keeper authors", err)
			} else {
				p.settleAuthor(ctx, d.Key(), authors)
			}
			return
		}
		if !created {
			// The name resolved to an author LazyLibrarian already had and
			// the index did not list under it. That author is not the
			// Keeper's to pause, and may not be the one the source means.
			d.Detail = strings.Replace(d.Detail, " adding="+url.QueryEscape(target), " existing="+added, 1)
			d.Outcome, d.Reason = keeperNoRoute, "author_exists"
			_ = p.record(d)
			return
		}
		// LazyLibrarian wants the new Books of an active author, so the Book
		// moves only after the index shows the new author as paused.
		d.Detail += " added=" + added
		_ = p.record(d)
		if !p.pause(ctx, added) {
			d.Outcome, d.Reason = keeperError, "author_not_paused"
			_ = p.record(d)
			return
		}
		d.Detail += " paused=" + added
		to = added
	}
	d.Detail += " to=" + to
	p.writes++
	if err := lazy.MoveBook(ctx, d.BookID, to); err != nil {
		p.fail(d, "move", err)
		return
	}
	p.writes++
	if err := lazy.SearchBook(ctx, d.BookID, d.Format); err != nil {
		p.fail(d, "search", err)
		return
	}
	d.Outcome = keeperDone
	_ = p.record(d)
}

// pause pauses an author the Keeper added and confirms it from the index.
func (p *keeperPass) pause(ctx context.Context, id string) bool {
	p.writes++
	if err := p.h.lazy.PauseAuthor(ctx, id); err != nil {
		poll.LogFailure("keeper pause author", err)
	}
	authors, err := p.h.lazy.Authors(ctx)
	if err != nil {
		poll.LogFailure("keeper authors", err)
		return false
	}
	author, _ := authorWithID(authors, id)
	return author.Paused()
}

// authorNamed finds the author with a person's name, whatever its spelling.
// It reports true, and no author, when several records carry the name.
func authorNamed(authors []adapters.LazyAuthor, name string) (found adapters.LazyAuthor, ambiguous bool) {
	key := match.PersonKey(name)
	if key == "" {
		return adapters.LazyAuthor{}, false
	}
	for _, author := range authors {
		if author.ID == "" || match.PersonKey(author.Name) != key {
			continue
		}
		if found.ID != "" && found.ID != author.ID {
			return adapters.LazyAuthor{}, true
		}
		found = author
	}
	return found, false
}

func authorWithID(authors []adapters.LazyAuthor, id string) (adapters.LazyAuthor, bool) {
	for _, author := range authors {
		if author.ID == id {
			return author, true
		}
	}
	return adapters.LazyAuthor{}, false
}

// detailValue returns the value of one name=value field of a decision's detail.
func detailValue(detail, name string) string {
	for field := range strings.FieldsSeq(detail) {
		if value, found := strings.CutPrefix(field, name+"="); found {
			return value
		}
	}
	return ""
}

// authorPending reports whether a refile may have left an active author.
func authorPending(d store.KeeperDecision) bool {
	return d.Action == keeperRefile && detailValue(d.Detail, "paused") == "" &&
		(detailValue(d.Detail, "adding") != "" || detailValue(d.Detail, "added") != "")
}

// recoverAuthors pauses every author a refile added and did not confirm as
// Paused: the reply to the request was lost, the pause did not take, or the
// hub stopped part-way. It tries again in every pass until the index shows
// the author Paused, and in every mode, because pausing an author the Keeper
// added only stops LazyLibrarian wanting that author's other Books. The Book
// is not moved.
func (p *keeperPass) recoverAuthors(ctx context.Context) {
	var pending []store.KeeperKey
	for key, d := range p.decisions {
		if authorPending(d) {
			pending = append(pending, key)
		}
	}
	if len(pending) == 0 {
		return
	}
	slices.SortFunc(pending, func(a, b store.KeeperKey) int { return strings.Compare(a.BookID, b.BookID) })
	// The pauses must not stop half-way through a shutdown.
	ctx = context.WithoutCancel(ctx)
	authors, err := p.h.lazy.Authors(ctx)
	if err != nil {
		poll.LogFailure("keeper authors", err)
		return
	}
	for _, key := range pending {
		p.settleAuthor(ctx, key, authors)
	}
}

// settleAuthor pauses the author one refile added, given a fresh index. It
// finds an author whose ID never arrived by the name the refile asked for,
// which the index did not list before the request.
func (p *keeperPass) settleAuthor(ctx context.Context, key store.KeeperKey, authors []adapters.LazyAuthor) {
	d := p.decisions[key]
	id, recovered := detailValue(d.Detail, "added"), false
	if id == "" {
		name, _ := url.QueryUnescape(detailValue(d.Detail, "adding"))
		author, _ := authorNamed(authors, name)
		switch {
		case author.ID != "":
			id = author.ID
			d.Detail += " added=" + id
		case p.now.Sub(d.UpdatedAt) > keeperLostAuthorAge:
			// LazyLibrarian never added the author.
			d.Detail += " paused=absent"
		}
	}
	if id != "" {
		author, listed := authorWithID(authors, id)
		switch {
		case !listed:
			// Someone removed the author. Nothing is left to pause.
			d.Detail += " paused=gone"
		case author.Paused():
			d.Detail += " paused=" + id
		case p.room(1) && p.pause(ctx, id):
			d.Detail += " paused=" + id
			recovered = true
		}
	}
	// The refile itself is over: its Book stays where it was.
	if d.Outcome == keeperStarted {
		d.Outcome, d.Reason = keeperError, "interrupted"
	}
	if d.Outcome == keeperError {
		switch {
		case id != "" && authorPending(d):
			d.Reason = "author_not_paused"
		case d.Reason == "author_not_paused":
			d.Reason = "interrupted"
		}
	}
	// The refile keeps the mode it ran in, whatever the mode is now.
	_ = p.save(d, false)
	if recovered {
		_ = p.record(store.KeeperDecision{BookID: d.BookID, Format: d.Format, Action: keeperPause, Title: d.Title,
			Outcome: keeperDone, Reason: "recovered", Detail: "author=" + id})
	}
}
