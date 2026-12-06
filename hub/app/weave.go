package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

const (
	weaveMainLines   = 4
	weaveBranchLines = 3
	weaveMainStops   = 7
	weaveBranchStops = 3
)

type weaveSeries struct {
	id      int
	name    string
	branch  bool
	members []adapters.SeriesBook
}

type weaveMap struct {
	Width, Height int
	Lines         []weaveLine
	Stops         []*weaveStop
	Transfers     []string
	Pending       bool
	RefreshURL    string
}

type weaveLine struct {
	Name, URL, Path string
	Color           int
	Branch          bool
	Stops           []weaveVisit
}

type weaveVisit struct {
	*weaveStop
	Position string
}

type weaveStop struct {
	X, Y, Radius, TextY     int
	Title, URL, Name, Range string
	Labels, Status          []string
	Current, Interchange    bool
}

type weaveBuilder struct {
	hub     *seriesHub
	ctx     context.Context
	pending bool
	// keep holds a Book the Reader has, wants or is reading on every line,
	// as the Series list does, even where the reading list would drop it.
	keep func(adapters.SeriesBook) bool
}

func (b *weaveBuilder) load(id int) store.CachedSeries {
	entry, err := b.hub.db.GetSeries(b.ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil {
		b.refresh(id, entry.FetchedAt)
	}
	return entry
}

func (b *weaveBuilder) refresh(id int, fetched time.Time) {
	if b.hub.source != nil && poll.NowUTC(b.hub.clock).Sub(fetched) >= seriesRefresh {
		// Followed series already have their own daily refresh.
		if followed, err := b.hub.db.Follows(b.ctx, id); err == nil && !followed {
			err := b.hub.queueSeries(id)
			var failure adapters.Failure
			b.pending = b.pending || errors.Is(err, errSeriesLoading) ||
				(errors.As(err, &failure) && failure.Code == "series_queue_full")
		}
	}
}

func weaveMemberships(book adapters.Book) []adapters.BookSeries {
	members := slices.DeleteFunc(slices.Clone(book.Series), func(member adapters.BookSeries) bool {
		return member.Series.ID <= 0 || member.Series.Canonical != 0
	})
	slices.SortStableFunc(members, func(a, b adapters.BookSeries) int {
		if a.Series.Books > 0 && b.Series.Books <= 0 {
			return -1
		}
		if b.Series.Books > 0 && a.Series.Books <= 0 {
			return 1
		}
		return cmp.Or(cmp.Compare(a.Series.Books, b.Series.Books), cmp.Compare(a.Series.ID, b.Series.ID))
	})
	return members
}

func weaveWindow(books []adapters.SeriesBook, centerID, count int) []adapters.SeriesBook {
	if len(books) == 0 {
		return nil
	}
	index := 0
	if centerID != 0 {
		index = slices.IndexFunc(books, func(member adapters.SeriesBook) bool { return member.Book.ID == centerID })
		if index < 0 {
			return nil
		}
	}
	start := max(0, min(index-count/2, len(books)-count))
	return books[start:min(start+count, len(books))]
}

func (b *weaveBuilder) books(books []adapters.SeriesBook, novelsOnly bool) []adapters.SeriesBook {
	books = adapters.ReadingList(books, b.keep)
	if !novelsOnly {
		return books
	}
	return slices.DeleteFunc(books, func(member adapters.SeriesBook) bool {
		return !member.Compilation && (member.Book.Category == 2 || member.Book.Category == 3)
	})
}

func (b *weaveBuilder) memberWindow(entry store.CachedSeries, book adapters.Book, membership adapters.BookSeries, count int, novelsOnly bool) []adapters.SeriesBook {
	if entry.ID == 0 {
		return nil
	}
	books := b.books(entry.Books, novelsOnly)
	if window := weaveWindow(books, book.ID, count); len(window) > 0 {
		return window
	}
	// The Series preview picks one entry per Position or Omnibus range.
	// Hardcover's direct membership can still place this Book there.
	books = append(slices.Clone(books), adapters.SeriesBook{
		Book: book, Position: membership.Position, Details: membership.Details, Compilation: membership.Compilation,
	})
	adapters.SortReadingOrder(books)
	return weaveWindow(books, book.ID, count)
}

func (h *Server) buildWeave(r *http.Request, who reader, state seriesReader, root store.CachedSeries, book adapters.Book) *weaveMap {
	b := weaveBuilder{hub: h.series, ctx: r.Context(), keep: state.keeps}
	if root.ID > 0 && !root.FetchedAt.IsZero() {
		b.refresh(root.ID, root.FetchedAt)
	}
	lines := b.lines(root, book, r.URL.Query().Get("novels") == "1")
	if !b.pending && len(lines) <= 1 {
		return nil
	}
	view := layoutWeave(lines, book.ID, who.Admin, state)
	view.Pending = b.pending
	query := r.URL.Query()
	query.Del("weave-fragment")
	view.RefreshURL = r.URL.EscapedPath()
	if len(query) > 0 {
		view.RefreshURL += "?" + query.Encode()
	}
	for _, stop := range view.Stops {
		if stop.Current {
			stop.URL = view.RefreshURL
		}
	}
	view.RefreshURL += "#weave"
	return view
}

func (b *weaveBuilder) lines(root store.CachedSeries, book adapters.Book, novelsOnly bool) []weaveSeries {
	var lines []weaveSeries
	seen := make(map[int]bool)
	novelsOnly = novelsOnly && book.ID == 0
	if root.ID != 0 {
		seen[root.ID] = true
		books := b.books(root.Books, novelsOnly)
		center := book.ID
		if center == 0 {
			for _, stop := range books {
				if slices.ContainsFunc(stop.Book.Series, func(member adapters.BookSeries) bool {
					return member.Series.ID > 0 && member.Series.ID != root.ID && member.Series.Canonical == 0
				}) {
					center = stop.Book.ID
					break
				}
			}
		}
		if window := weaveWindow(books, center, weaveMainStops); len(window) > 0 {
			lines = append(lines, weaveSeries{id: root.ID, name: root.Name, members: window})
		}
	}
	// A Book can appear in both a specific Series and its wider universe.
	direct := weaveMemberships(book)
	mainLookups := len(seen)
	for _, member := range direct {
		id := member.Series.ID
		if !seen[id] {
			seen[id] = true
			if mainLookups == weaveMainLines {
				continue
			}
			mainLookups++
			entry := b.load(id)
			if window := b.memberWindow(entry, book, member, weaveMainStops, novelsOnly); len(window) > 0 {
				lines = append(lines, weaveSeries{id: entry.ID, name: entry.Name, members: window})
			}
		}
	}

	// Only consult memberships of visible stops on a main line. Branch stops
	// never seed another lookup. Each branch gets one window at an interchange.
	main := len(lines)
	var lookups int
	for _, line := range lines[:main] {
		nearby := slices.Clone(line.members)
		if book.ID != 0 {
			center := slices.IndexFunc(line.members, func(member adapters.SeriesBook) bool { return member.Book.ID == book.ID })
			slices.SortStableFunc(nearby, func(a, b adapters.SeriesBook) int {
				distance := func(id int) int {
					index := slices.IndexFunc(line.members, func(member adapters.SeriesBook) bool { return member.Book.ID == id })
					return max(index-center, center-index)
				}
				return cmp.Compare(distance(a.Book.ID), distance(b.Book.ID))
			})
		}
		for _, stop := range nearby {
			for _, member := range weaveMemberships(stop.Book) {
				id := member.Series.ID
				if seen[id] {
					continue
				}
				if lookups == weaveBranchLines {
					return lines
				}
				seen[id] = true
				lookups++
				entry := b.load(id)
				if window := b.memberWindow(entry, stop.Book, member, weaveBranchStops, novelsOnly); len(window) != 0 {
					lines = append(lines, weaveSeries{id: id, name: entry.Name, branch: true, members: window})
				}
			}
		}
	}
	return lines
}

func weaveURL(path string, preview bool) string {
	if !preview {
		return path
	}
	if strings.Contains(path, "?") {
		return path + "&weave=1"
	}
	return path + "?weave=1"
}

func (h *Server) renderWeavePage(w http.ResponseWriter, r *http.Request, name string, view seriesPage) {
	if r.URL.Query().Get("weave-fragment") == "1" {
		name = "weave-fragment"
	}
	renderTemplate(w, http.StatusOK, name, view)
}

func weaveStopView(state seriesReader, seriesID, currentID int, member adapters.SeriesBook, admin bool) *weaveStop {
	book := state.book(adapters.SeriesInfo{ID: seriesID}, member, true, admin, false, nil)
	stop := &weaveStop{
		Title: book.Title, URL: weaveURL(book.URL, true),
		Labels: weaveLabel(book.Title), Radius: 9, Current: book.ID == currentID,
	}
	if book.Short {
		stop.Radius = 6
	}
	if book.Omnibus {
		stop.Radius = 11
		stop.Range = "Omnibus"
		if book.Position != "" {
			stop.Range += " " + book.Position
		}
	}
	status := []string{book.State}
	for _, badge := range []formatBadge{book.Ebook, book.Audio} {
		if badge.Label != "" {
			status = append(status, badge.Label+" "+strings.ToLower(badge.Format))
		}
	}
	stop.Status = status
	stop.TextY = -24 - 17*len(stop.Labels) - 15*len(status)
	if stop.Range != "" {
		stop.TextY -= 15
	}
	stop.Name = strings.Join(append([]string{book.Title}, status...), ", ")
	if stop.Range != "" {
		stop.Name += ", " + stop.Range
	} else if book.Short {
		stop.Name += ", " + book.Kind
	}
	return stop
}

func weaveLabel(title string) []string {
	const lineLength = 21
	var lines []string
	remaining := []rune(strings.Join(strings.Fields(title), " "))
	for len(remaining) > lineLength {
		if len(lines) == 1 {
			return append(lines, string(remaining[:lineLength-1])+"…")
		}
		end := lineLength
		for i := lineLength; i > lineLength/2; i-- {
			if remaining[i] == ' ' {
				end = i
				break
			}
		}
		lines = append(lines, string(remaining[:end]))
		remaining = []rune(strings.TrimLeft(string(remaining[end:]), " "))
	}
	return append(lines, string(remaining))
}

func weavePosition(member adapters.SeriesBook) string {
	switch {
	case member.Compilation && member.Details != "":
		return "Range " + member.Details
	case member.Position != nil:
		return fmt.Sprintf("Position %g", *member.Position)
	}
	return ""
}
