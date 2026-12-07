package app

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// The routes of Sharing. Every one is for an Admin, who alone decides what
// a Reader may open: a Reader who is not an Admin is answered as if the
// route were not there. A change is a POST, which the hub has already
// checked for its own origin and the Admin's token before it arrives here.

// shareHub holds what Sharing needs. The Server's is nil while Sharing is off.
type shareHub struct {
	abs      *adapters.Audiobookshelf
	grimmory *adapters.GrimmoryAdmin
	tagKey   [32]byte
	// protect names the Grimmory accounts the hub itself signs in with.
	// Their libraries are never changed.
	protect map[string]bool
	now     func() time.Time
	clock   poll.Clock

	// wake asks for a pass soon; passing lets one pass run at a time.
	wake    chan struct{}
	passing sync.Mutex

	mutex sync.Mutex
	// known holds each Service's libraries as it named them at the last pass.
	known map[string]map[libraryKey]knownLibrary
	// tries counts the passes run in a row to wait for a scan in Grimmory.
	tries int
}

// startSharing switches Sharing on when its settings are given: the secret
// the tags are made with, Audiobookshelf's key and Grimmory's admin login.
func (h *Server) startSharing(opts Options, clients upstreamClients, clock poll.Clock) {
	if h.vault == nil || clients.abs == nil || opts.Upstreams.ABSToken == "" || clients.grimmoryAdmin == nil {
		return
	}
	h.sharing = &shareHub{abs: clients.abs, grimmory: clients.grimmoryAdmin, tagKey: shareTagKey(h.vault), clock: clock,
		now: h.pageNow, wake: make(chan struct{}, 1), known: make(map[string]map[libraryKey]knownLibrary),
		protect: map[string]bool{strings.ToLower(opts.Upstreams.GrimmoryUsername): true, strings.ToLower(opts.Upstreams.GrimmoryAdminUsername): true}}
	interval := opts.Upstreams.LibraryInterval
	if interval <= 0 {
		interval = DefaultLibraryInterval
	}
	h.workers.Go(func() {
		poll.Schedule(h.run, clock, interval, h.sharing.wake, h.runSharePass)
	})
}

// sharePass asks for a sharing pass soon. It never waits for one.
func (h *Server) sharePass() {
	if h == nil || h.sharing == nil {
		return
	}
	select {
	case h.sharing.wake <- struct{}{}:
	default:
	}
}

// again asks for another pass in a little while, to see whether Grimmory
// has scanned a Share library. It gives up after a while; the pass on the
// library interval looks again.
func (s *shareHub) again(h *Server) {
	s.mutex.Lock()
	s.tries++
	tries := s.tries
	s.mutex.Unlock()
	if tries > shareSoonTries || s.clock == nil {
		return
	}
	h.background(func() {
		select {
		case <-s.clock.After(shareSoon):
			h.sharePass()
		case <-h.runContext().Done():
		}
	})
}

func (s *shareHub) settled() {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.tries = 0
}

func (s *shareHub) know(source string, libraries map[libraryKey]knownLibrary) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.known == nil {
		s.known = make(map[string]map[libraryKey]knownLibrary)
	}
	s.known[source] = libraries
}

func (s *shareHub) knownLibraries() map[libraryKey]knownLibrary {
	all := make(map[libraryKey]knownLibrary)
	if s == nil {
		return all
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for _, libraries := range s.known {
		maps.Copy(all, libraries)
	}
	return all
}

// serveShare answers /api/share and the routes under /share/.
func (h *Server) serveShare(w http.ResponseWriter, r *http.Request, who reader) {
	if h.sharing == nil || h.db == nil || !who.Admin || readerName(who) == "" {
		h.notFound(w, r, who)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	switch path := r.URL.EscapedPath(); {
	case path == "/api/share" && r.Method == http.MethodGet:
		if crossSite(r) {
			apiError(w, http.StatusForbidden, "cross_site")
			return
		}
		h.shareView(ctx, w, r, who)
	case path == "/share/give" && r.Method == http.MethodPost:
		h.shareGive(ctx, w, r, who)
	case path == "/share/take" && r.Method == http.MethodPost:
		h.shareTake(ctx, w, r)
	default:
		h.notFound(w, r, who)
	}
}

func shareFailed(w http.ResponseWriter, what string, err error) {
	poll.LogFailure(what, err)
	apiError(w, http.StatusServiceUnavailable, "busy")
}

// caseBookID reads the Hardcover Book a case id names.
func caseBookID(id string) (int, bool) {
	if !validCaseID(id) || id[0] != 'h' {
		return 0, false
	}
	book, err := strconv.Atoi(id[1:])
	return book, err == nil && book > 0
}

func shareFormats(format string) ([]string, bool) {
	switch format {
	case formatEbook, formatAudiobook:
		return []string{format}, true
	case "both":
		return []string{formatEbook, formatAudiobook}, true
	}
	return nil, false
}

// shareGive shares a Book, a Series, a library or everything with one Reader.
func (h *Server) shareGive(ctx context.Context, w http.ResponseWriter, r *http.Request, who reader) {
	form := r.PostForm
	name := strings.ToLower(strings.TrimSpace(form.Get("reader")))
	world, err := h.shareWorld(ctx)
	if err != nil {
		shareFailed(w, "read what is Shared", err)
		return
	}
	if _, ready := world.ready(name); !ready || name == "" {
		apiError(w, http.StatusConflict, "not_ready")
		return
	}
	held := world.whole(name)
	base := store.Share{Reader: name, Kind: form.Get("kind"), GivenBy: readerName(who), Reason: store.ShareByAdmin, CreatedAt: h.pageNow().UTC()}
	var shares []store.Share
	switch base.Kind {
	case store.ShareBook:
		book, ok := caseBookID(form.Get("book"))
		source, item, copied := caseCopyRef(form.Get("book"))
		formats, known := shareFormats(form.Get("format"))
		if !ok && !copied || !known {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		for _, format := range formats {
			copies := world.bookCopies(book, format)
			if copied {
				copies = world.copyCopies(source, item, format)
			}
			if len(copies) == 0 {
				continue
			}
			if !slices.ContainsFunc(copies, func(copy store.LibraryCopy) bool { return !held[libraryKey{copy.Source, copy.Library}] }) {
				apiError(w, http.StatusConflict, "has_library")
				return
			}
			if format == formatEbook && !world.shareable(copies, held) {
				apiError(w, http.StatusConflict, shareWhyFolder)
				return
			}
			share := base
			share.Format, share.BookID = format, book
			if copied {
				// The copy of this Format, which the other Format's copy named.
				share.Source, share.ItemID = copies[0].Source, copies[0].ItemID
			}
			shares = append(shares, share)
		}
		if len(shares) == 0 {
			apiError(w, http.StatusConflict, "no_copy")
			return
		}
	case store.ShareSeries:
		seriesID, err := strconv.Atoi(form.Get("series"))
		formats, known := shareFormats(form.Get("format"))
		if err != nil || seriesID <= 0 || !known {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		if _, _, err := h.seriesBooks(ctx, seriesID); err != nil {
			apiError(w, http.StatusNotFound, "not_found")
			return
		}
		for _, format := range formats {
			share := base
			share.Format, share.SeriesID = format, seriesID
			shares = append(shares, share)
		}
	case store.ShareWholeLibrary:
		source, library := form.Get("source"), form.Get("library")
		if source != absID && source != grimmoryID || library == "" || len(library) > 80 {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		key := libraryKey{source, library}
		if held[key] {
			apiError(w, http.StatusConflict, "has_library")
			return
		}
		// Only a library its Service named at the last pass, and only the household's.
		if !slices.Contains(world.householdLibraries(), key) {
			apiError(w, http.StatusNotFound, "not_found")
			return
		}
		share := base
		share.Source, share.Library = source, library
		shares = append(shares, share)
	case store.ShareAll:
		shares = append(shares, base)
	default:
		apiError(w, http.StatusBadRequest, "invalid")
		return
	}
	ids := make([]int64, 0, len(shares))
	for _, share := range shares {
		id, _, err := h.db.AddShare(ctx, share)
		if err != nil {
			shareFailed(w, "keep a share", err)
			return
		}
		ids = append(ids, id)
	}
	h.sharing.settled()
	h.sharePass()
	w.WriteHeader(http.StatusAccepted)
	sendJSON(w, struct {
		IDs []int64 `json:"ids"`
	}{ids})
}

// shareable reports whether at least one of a Book's ebooks the Reader does
// not hold already can be Shared by itself.
func (w *shareWorld) shareable(copies []store.LibraryCopy, held map[libraryKey]bool) bool {
	same := itemIDs(copies)
	return slices.ContainsFunc(copies, func(copy store.LibraryCopy) bool {
		return !held[libraryKey{copy.Source, copy.Library}] && w.alone(copy, same)
	})
}

// shareTake stops a share. The Book leaves the Reader's bookcase at once;
// the pass then takes the tag or the library away in the Service. Nothing
// is deleted there, so the Reader's place is kept.
func (h *Server) shareTake(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PostForm.Get("share"), 10, 64)
	if err != nil || id <= 0 {
		apiError(w, http.StatusBadRequest, "invalid")
		return
	}
	if _, err := h.db.GetShare(ctx, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			apiError(w, http.StatusNotFound, "not_found")
			return
		}
		shareFailed(w, "read a share", err)
		return
	}
	if _, err := h.db.EndShare(ctx, id, h.pageNow().UTC()); err != nil {
		shareFailed(w, "end a share", err)
		return
	}
	h.sharing.settled()
	h.sharePass()
	w.WriteHeader(http.StatusNoContent)
}

type shareReaderView struct {
	Reader string `json:"reader"`
	Name   string `json:"name"`
}

type shareEntryView struct {
	ID     int64  `json:"id"`
	Reader string `json:"reader"`
	Kind   string `json:"kind"`
	Format string `json:"format"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Say    string `json:"say"`
}

type shareCanView struct {
	Ebook     string `json:"ebook"`
	Audiobook string `json:"audiobook"`
	Why       string `json:"why"`
}

// shareLibraryView is a household library an Admin may share whole, named
// as /share/give takes it.
type shareLibraryView struct {
	Source string `json:"source"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

type sharePageView struct {
	CSRF    string            `json:"csrf"`
	Title   string            `json:"title,omitempty"`
	Readers []shareReaderView `json:"readers"`
	Shares  []shareEntryView  `json:"shares"`
	Can     *shareCanView     `json:"can,omitempty"`
	// Libraries, for one Reader, lists the household libraries they do not
	// hold whole yet.
	Libraries []shareLibraryView `json:"libraries,omitempty"`
}

// shareView answers what is Shared: of one Book, of one Series, or with one Reader.
func (h *Server) shareView(ctx context.Context, w http.ResponseWriter, r *http.Request, who reader) {
	world, err := h.shareWorld(ctx)
	if err != nil {
		shareFailed(w, "read what is Shared", err)
		return
	}
	view := sharePageView{CSRF: h.csrfToken(who), Readers: []shareReaderView{}, Shares: []shareEntryView{}}
	for _, record := range world.records {
		if record.State == store.ReaderReady {
			view.Readers = append(view.Readers, shareReaderView{record.Reader, cmp.Or(strings.TrimSpace(record.Name), record.Reader)})
		}
	}
	slices.SortFunc(view.Readers, func(a, b shareReaderView) int { return strings.Compare(a.Reader, b.Reader) })
	query := r.URL.Query()
	var covers func(store.Share) bool
	switch {
	case query.Get("book") != "":
		book, ok := caseBookID(query.Get("book"))
		source, item, copied := caseCopyRef(query.Get("book"))
		if !ok && !copied {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		view.Title = h.bookTitle(ctx, book)
		ebooks, audio := world.bookCopies(book, formatEbook), world.bookCopies(book, formatAudiobook)
		if copied {
			view.Title = caseTitle(world.copies[copyRef{source, item}].Title)
			ebooks, audio = world.copyCopies(source, item, formatEbook), world.copyCopies(source, item, formatAudiobook)
		}
		same := itemIDs(append(slices.Clone(ebooks), audio...))
		view.Can = &shareCanView{Ebook: "none", Audiobook: "none"}
		switch {
		case len(ebooks) > 0 && world.shareable(ebooks, nil):
			view.Can.Ebook = "book"
		case len(ebooks) > 0:
			view.Can.Ebook = "series_only"
			view.Can.Why = "The ebook shares its folder with another Book, so it can be Shared only with its Series."
		}
		if len(audio) > 0 {
			view.Can.Audiobook = "book"
		}
		if len(ebooks) == 0 && len(audio) == 0 {
			view.Can.Why = "This Book is not in the household library yet."
		}
		in := make(map[libraryKey]bool)
		for _, copy := range append(slices.Clone(ebooks), audio...) {
			in[libraryKey{copy.Source, copy.Library}] = true
		}
		covers = func(share store.Share) bool {
			switch share.Kind {
			case store.ShareBook:
				if share.ItemID != "" {
					return copied && same[share.ItemID]
				}
				return !copied && share.BookID == book
			case store.ShareSeries:
				if copied {
					return false
				}
				_, books, err := h.seriesBooks(ctx, share.SeriesID)
				return err == nil && slices.Contains(books, book)
			case store.ShareWholeLibrary:
				return in[libraryKey{share.Source, share.Library}]
			}
			return share.Kind == store.ShareAll
		}
	case query.Get("series") != "":
		seriesID, err := strconv.Atoi(query.Get("series"))
		if err != nil || seriesID <= 0 {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		name, _, err := h.seriesBooks(ctx, seriesID)
		if err != nil {
			apiError(w, http.StatusNotFound, "not_found")
			return
		}
		view.Title = name
		view.Can = &shareCanView{Ebook: "series", Audiobook: "series"}
		covers = func(share store.Share) bool {
			return share.Kind == store.ShareSeries && share.SeriesID == seriesID || share.Kind == store.ShareAll
		}
	case query.Get("reader") != "":
		name := strings.ToLower(strings.TrimSpace(query.Get("reader")))
		if _, found := world.records[name]; !found {
			apiError(w, http.StatusNotFound, "not_found")
			return
		}
		covers = func(share store.Share) bool { return share.Reader == name }
		held := world.whole(name)
		for _, key := range world.householdLibraries() {
			if known, named := world.libraries[key]; named && !held[key] {
				view.Libraries = append(view.Libraries, shareLibraryView{key[0], key[1], known.name})
			}
		}
	default:
		apiError(w, http.StatusBadRequest, "invalid")
		return
	}
	for _, share := range world.shares {
		if share.EndedAt.IsZero() && covers(share) {
			view.Shares = append(view.Shares, h.shareEntry(ctx, world, share))
		}
	}
	sendJSON(w, view)
}

// shareTitle names the Book of a share.
func (h *Server) shareTitle(ctx context.Context, world *shareWorld, share store.Share) string {
	if share.ItemID != "" {
		return cmp.Or(caseTitle(world.copies[copyRef{share.Source, share.ItemID}].Title), "A Book")
	}
	return cmp.Or(h.bookTitle(ctx, share.BookID), "A Book")
}

// shareEntry is one share as the page lists it: what it is, how far the
// Services have come with it, and that in words when it is not simply
// done. A share of everything has no Format.
func (h *Server) shareEntry(ctx context.Context, world *shareWorld, share store.Share) shareEntryView {
	entry := shareEntryView{ID: share.ID, Reader: share.Reader, Kind: share.Kind, Format: share.Format}
	switch share.Kind {
	case store.ShareBook:
		entry.Title = h.shareTitle(ctx, world, share)
	case store.ShareSeries:
		name, _, _ := h.seriesBooks(ctx, share.SeriesID)
		entry.Title = cmp.Or(name, "A Series")
	case store.ShareWholeLibrary:
		entry.Title = cmp.Or(world.libraries[libraryKey{share.Source, share.Library}].name, "A library")
		entry.Format = formatEbook
		if share.Source == absID {
			entry.Format = formatAudiobook
		}
	default:
		entry.Title, entry.Format = "Everything", ""
	}
	var failed, pending, applied, hidden int
	why := ""
	for _, item := range world.items[share.ID] {
		switch item.State {
		case store.ShareItemFailed:
			if item.Detail == shareWhyExplicit {
				hidden++
				continue
			}
			failed++
			why = cmp.Or(why, item.Detail)
		case store.ShareItemPending:
			pending++
		case store.ShareItemApplied:
			applied++
		}
	}
	service := "Grimmory"
	if formatSource(entry.Format) == absID {
		service = "Audiobookshelf"
	}
	switch {
	case failed > 0:
		entry.State = store.ShareItemFailed
		switch why {
		case shareWhyFolder:
			entry.Say = "Not Shared: its folder holds another Book"
		case shareWhyAccount:
			entry.Say = "Not Shared: this Reader has no " + service + " user"
			if entry.Format == "" {
				entry.Say = "Not Shared: this Reader has no user in a Service"
			}
		default:
			entry.Say = "Not Shared: " + service + " did not answer. The hub will try again"
			if entry.Format == "" {
				entry.Say = "Not Shared: a Service did not answer. The hub will try again"
			}
		}
	case pending > 0:
		entry.State, entry.Say = store.ShareItemPending, "Being Shared"
	case applied > 0:
		entry.State = store.ShareItemApplied // done: there is nothing to say
	case hidden > 0:
		entry.State, entry.Say = store.ShareItemFailed, "Not Shared: Audiobookshelf hides explicit Books from a young Reader"
	case share.Kind == store.ShareBook:
		entry.State, entry.Say = store.ShareItemPending, "Being Shared"
	default:
		// A standing share with nothing in it yet: a Series none of whose
		// Books is here, or an empty library.
		entry.State, entry.Say = store.ShareItemApplied, "Shared. Nothing of it is here yet"
	}
	return entry
}
