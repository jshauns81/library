package app

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/store"
)

// readersIn lists the Books some Reader is part-way through.
func (h *seriesHub) readersIn(matches map[int][]store.BookMatch) map[int]bool {
	in := make(map[int]bool)
	mark := func(id int, position adapters.ReadPosition) {
		if !position.Finished && position.Fraction > keeperProgress {
			in[id] = true
		}
	}
	if h.readingSnapshots != nil {
		items := make(map[string]int)
		for id, copies := range matches {
			for _, copy := range copies {
				if copy.Source == absID {
					items[copy.ItemID] = id
				}
			}
		}
		for _, reader := range h.readingSnapshots()[absID].Readers {
			for item, position := range reader.SeriesProgress {
				if id := items[item]; id != 0 {
					mark(id, position)
				}
			}
		}
	}
	h.bridgeMutex.RLock()
	defer h.bridgeMutex.RUnlock()
	for _, positions := range h.positions {
		for id, position := range positions {
			mark(id, position)
		}
	}
	return in
}

// isSeriesNovel reports whether a member is a full Book of its Series: not an
// Omnibus, a Novella or a short story.
func isSeriesNovel(member adapters.SeriesBook) bool {
	return !member.Compilation && member.Book.Category != 2 && member.Book.Category != 3 && member.Book.English()
}

// nextNumbered returns the novel at the lowest whole Position after the
// current Book's. Editions sharing that Position yield the one a Service
// already knows, else the first in Reading order. It finds nothing when the
// current Book has no Position or the next novel is not released yet.
func (p *keeperPass) nextNumbered(books []adapters.SeriesBook, current adapters.SeriesBook) (adapters.SeriesBook, bool) {
	if current.Position == nil {
		return adapters.SeriesBook{}, false
	}
	numbered := func(member adapters.SeriesBook) bool {
		return isSeriesNovel(member) && member.Position != nil && *member.Position == math.Trunc(*member.Position)
	}
	at := math.Inf(1)
	for _, member := range books {
		if numbered(member) && *member.Position > *current.Position && *member.Position < at {
			at = *member.Position
		}
	}
	var next adapters.SeriesBook
	found := false
	for _, member := range books {
		if !numbered(member) || *member.Position != at || caseSoon(member.Book.ReleaseDate, p.now) != "" {
			continue
		}
		if len(p.matches[member.Book.ID]) > 0 {
			return member, true
		}
		if !found {
			next, found = member, true
		}
	}
	return next, found
}

// fetchNext makes sure the next numbered Book after one a Reader is in is on
// its way in both Formats. It covers Followed series only, which includes each Series
// the hub followed when a Reader started a Book.
func (p *keeperPass) fetchNext(ctx context.Context) error {
	in := p.h.readersIn(p.matches)
	if len(in) == 0 {
		return nil
	}
	followed, err := p.followedSeries(ctx)
	if err != nil {
		return err
	}
	var journeys map[int][]store.Journey
	seen := make(map[int]bool)
	for _, series := range followed {
		for _, member := range series.Books {
			if member.Compilation || !in[member.Book.ID] {
				continue
			}
			next, found := p.nextNumbered(series.Books, member)
			if !found || seen[next.Book.ID] {
				continue
			}
			book := seriesCatalogBook(next, series.SeriesInfo)
			seen[book.HardcoverID] = true
			for _, format := range []string{"ebook", "audiobook"} {
				if p.spent() {
					return nil
				}
				d := store.KeeperDecision{BookID: "hardcover:" + strconv.Itoa(book.HardcoverID), Format: format,
					Action: keeperFetchNext, Title: book.Title, Reason: "reader_in_series",
					Detail: fmt.Sprintf("series=%d after=%d", series.ID, member.Book.ID)}
				if p.settled(d.Key(), true) {
					continue
				}
				if journeys == nil {
					reader := seriesReader{matches: p.matches}
					if err := reader.loadJourneys(ctx, p.h, followed); err != nil {
						return err
					}
					journeys = reader.journeys
					if journeys == nil {
						journeys = make(map[int][]store.Journey)
					}
				}
				if journeyAvailability(p.matches[book.HardcoverID], journeys[book.HardcoverID], format) != "missing" {
					continue
				}
				p.queueNext(ctx, d, series.ID, book)
			}
		}
	}
	return nil
}

func (p *keeperPass) queueNext(ctx context.Context, d store.KeeperDecision, seriesID int, book adapters.CatalogBook) {
	item := store.WantedItem(p.matches[book.HardcoverID])
	if item == "" {
		d.Outcome, d.Reason = keeperWaiting, "no_lazylibrarian_match"
		_ = p.record(d)
		return
	}
	// The Keeper must not want what it unqueued, or would unqueue at once,
	// because the library holds it.
	held := p.decisions[store.KeeperKey{BookID: item, Format: d.Format, Action: keeperHeld}]
	ref := strings.TrimPrefix(held.Detail, "copy=")
	if held.Mode != KeeperAct || held.Outcome != keeperDone {
		var known bool
		if ref, _, known = p.held(book.Identity(), d.Format, book.HardcoverID, true); !known {
			return
		}
	}
	if ref != "" {
		d.Outcome, d.Reason = keeperNoRoute, keeperHeld
		d.Detail += " copy=" + ref
		_ = p.record(d)
		return
	}
	if p.mode != KeeperAct {
		d.Outcome = keeperObserved
		_ = p.record(d)
		return
	}
	if !p.room(1) {
		return
	}
	if previous := p.decisions[d.Key()]; previous.Mode == KeeperAct {
		d.Attempts = previous.Attempts
	}
	d.Outcome, d.Attempts = keeperStarted, d.Attempts+1
	if p.record(d) != nil {
		return
	}
	p.writes++
	if _, err := p.h.wantHeld(ctx, seriesID, book, d.Format, store.WantedByKeeper); err != nil {
		d.Outcome = keeperError
		d.Detail += " queue=failed"
		_ = p.record(d)
		return
	}
	d.Outcome = keeperDone
	_ = p.record(d)
}
