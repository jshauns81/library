package app

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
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

//go:embed sharing.html
var sharingHTML string

var sharingPages = template.Must(template.New("sharing").Funcs(template.FuncMap{"asset": assetURL}).Parse(sharingHTML))

// shareHub holds what Sharing needs. The Server's is nil while Sharing is off.
type shareHub struct {
	abs      *adapters.Audiobookshelf
	grimmory *adapters.GrimmoryAdmin
	tagKey   [32]byte
	// protect names the Grimmory accounts the hub itself signs in with.
	// Their libraries are never changed.
	protect map[string]bool
	// roots names, for each Service, the folder that holds the Personal
	// libraries. A library under it is never the household's.
	roots map[string]string
	now   func() time.Time
	clock poll.Clock

	// wake asks for a pass soon; passing lets one pass run at a time.
	wake    chan struct{}
	passing sync.Mutex

	mutex sync.Mutex
	// known holds each Service's libraries as it named them at the last pass.
	known map[string]map[libraryKey]knownLibrary
	// tries counts the passes run in a row to wait for a scan in Grimmory.
	tries int
	// emptySince says since when a library that held copies has listed none.
	emptySince map[libraryKey]time.Time
	// wide names the Readers whose Audiobookshelf user is not an ordinary
	// one, with its type, as the last pass that read the users found them.
	wide map[string]string
	// reasked says when each Reader last asked again for a Book they had asked for.
	reasked map[string]time.Time
	// toldAsks names the asks this run of the hub has told the Admins of.
	toldAsks map[int64]bool
}

// tellOnce reports whether an ask has not been told of since the hub
// started, and notes that it now has.
func (s *shareHub) tellOnce(ask int64) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.toldAsks[ask] {
		return false
	}
	if s.toldAsks == nil {
		s.toldAsks = make(map[int64]bool)
	}
	s.toldAsks[ask] = true
	return true
}

// doubtEmpty reports whether a library that held copies and lists none now
// is still to be doubted: it is, until it has listed none again at least
// shareEmptyAfter after it first did.
func (s *shareHub) doubtEmpty(key libraryKey, now time.Time) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.emptySince == nil {
		s.emptySince = make(map[libraryKey]time.Time)
	}
	since, seen := s.emptySince[key]
	if !seen {
		s.emptySince[key] = now
		return true
	}
	if now.Sub(since) < shareEmptyAfter {
		return true
	}
	delete(s.emptySince, key)
	return false
}

// listsCopies forgets that a library ever listed none.
func (s *shareHub) listsCopies(key libraryKey) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.emptySince, key)
}

func (s *shareHub) setWide(wide map[string]string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.wide = wide
}

func (s *shareHub) wideUsers() map[string]string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return maps.Clone(s.wide)
}

// mayReask reports whether a Reader may ask again now for a Book they have
// asked for already, and notes that they did.
func (s *shareHub) mayReask(reader string, now time.Time) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if last, asked := s.reasked[reader]; asked && now.Sub(last) < askAgainAfter && !now.Before(last) {
		return false
	}
	if s.reasked == nil {
		s.reasked = make(map[string]time.Time)
	}
	s.reasked[reader] = now
	return true
}

// startSharing switches Sharing on when its settings are given: the secret
// the tags are made with, Audiobookshelf's key and Grimmory's admin login.
func (h *Server) startSharing(opts Options, clients upstreamClients, clock poll.Clock) {
	if h.vault == nil || clients.abs == nil || opts.Upstreams.ABSToken == "" || clients.grimmoryAdmin == nil {
		return
	}
	h.sharing = &shareHub{abs: clients.abs, grimmory: clients.grimmoryAdmin, tagKey: shareTagKey(h.vault), clock: clock,
		now: h.pageNow, wake: make(chan struct{}, 1), known: make(map[string]map[libraryKey]knownLibrary),
		protect: map[string]bool{strings.ToLower(opts.Upstreams.GrimmoryUsername): true, strings.ToLower(opts.Upstreams.GrimmoryAdminUsername): true},
		roots:   map[string]string{absID: opts.PersonalAudioRoot, grimmoryID: opts.PersonalEbookRoot}}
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
	// A form on the Sharing page asks to be taken back to the page, which
	// then says in words what the hub answered.
	if r.Method == http.MethodPost && r.PostForm.Get("back") == "1" {
		answer := &shareAnswer{header: make(http.Header)}
		h.shareChange(ctx, answer, r, who)
		to := "/share/"
		if answer.status >= 400 {
			var refused struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(answer.body.Bytes(), &refused)
			to += "?said=" + cmp.Or(sharingCode(refused.Error), "failed")
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	switch path := r.URL.EscapedPath(); {
	case path == "/api/share" && r.Method == http.MethodGet:
		if crossSite(r) {
			apiError(w, http.StatusForbidden, "cross_site")
			return
		}
		h.shareView(ctx, w, r, who)
	case path == "/share/" && r.Method == http.MethodGet:
		h.sharingPage(ctx, w, r, who)
	case r.Method == http.MethodPost:
		h.shareChange(ctx, w, r, who)
	default:
		h.notFound(w, r, who)
	}
}

// shareChange answers the POSTs of Sharing.
func (h *Server) shareChange(ctx context.Context, w http.ResponseWriter, r *http.Request, who reader) {
	switch r.URL.EscapedPath() {
	case "/share/give":
		h.shareGive(ctx, w, r, who)
	case "/share/take":
		h.shareTake(ctx, w, r)
	case "/share/household":
		h.shareHousehold(ctx, w, r, who)
	default:
		apiError(w, http.StatusNotFound, "not_found")
	}
}

// shareAnswer keeps what a route answered, for a form that is sent back to its page.
type shareAnswer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (a *shareAnswer) Header() http.Header { return a.header }

func (a *shareAnswer) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
}

func (a *shareAnswer) Write(body []byte) (int, error) {
	a.WriteHeader(http.StatusOK)
	return a.body.Write(body)
}

// sharingSaid holds what the Sharing page says when the hub refused a change.
var sharingSaid = map[string]string{
	shareWhyFolder:   "Not Shared: another Book lies in the same folder, so it can be Shared only with its Series.",
	"has_library":    "Not Shared: this Reader has the whole library already.",
	"no_copy":        "Not Shared: there is no copy of it in a household library.",
	"not_ready":      "Not Shared: this Reader is not set up yet.",
	shareNotPersonal: "Not marked: that is a Reader's Personal library.",
	shareNotShare:    "Not marked: the hub made that library to share one Book or one Series.",
	shareNotRoot:     "Not marked: that library lies in the folder that holds Personal libraries.",
	shareNotKnown:    "Not marked: its Service has not listed that library yet. Try again in a few minutes.",
	"failed":         "That did not go through. Nothing was changed.",
}

// sharingCode returns a code the Sharing page has words for, or "".
func sharingCode(code string) string {
	if _, known := sharingSaid[code]; known {
		return code
	}
	return ""
}

// shareHousehold marks a library as the household's, or takes the mark
// away. Only a library its Service named at the last pass is marked, and
// never a Reader's Personal library, a Share library or one that lies in
// the folder of the Personal libraries.
func (h *Server) shareHousehold(ctx context.Context, w http.ResponseWriter, r *http.Request, who reader) {
	form := r.PostForm
	source, library, mark := form.Get("source"), form.Get("library"), form.Get("household")
	if source != absID && source != grimmoryID || library == "" || len(library) > 80 || mark != "0" && mark != "1" {
		apiError(w, http.StatusBadRequest, "invalid")
		return
	}
	if mark == "1" {
		world, err := h.shareWorld(ctx)
		if err != nil {
			shareFailed(w, "read what is Shared", err)
			return
		}
		if _, named := world.libraries[libraryKey{source, library}]; !named {
			apiError(w, http.StatusConflict, shareNotKnown)
			return
		}
		if why := world.markable(source, library); why != "" {
			apiError(w, http.StatusConflict, why)
			return
		}
	}
	if err := h.db.MarkHousehold(ctx, source, library, mark == "1", readerName(who), h.sharing.now().UTC()); err != nil {
		shareFailed(w, "keep a household library", err)
		return
	}
	h.sharing.settled()
	h.sharePass()
	w.WriteHeader(http.StatusNoContent)
}

// waitingAsk is one Format of a Book a Reader asked for that the household
// held already. It is Shared when an Admin shares it, and not before.
type waitingAsk struct {
	// ID is the ask's own number in the hub's records.
	ID     int64  `json:"-"`
	Reader string `json:"reader"`
	Name   string `json:"name"`
	Book   string `json:"book"`
	Title  string `json:"title"`
	Format string `json:"format"`
}

// What is the capitalised Format, as the page prints it.
func (a waitingAsk) What() string {
	if a.Format == formatAudiobook {
		return "Audiobook"
	}
	return "Ebook"
}

// waitingAsks lists the asks that wait for an Admin: a Format the household
// held before the Reader asked, which nothing has opened to them since.
func (h *Server) waitingAsks(ctx context.Context, world *shareWorld) ([]waitingAsk, error) {
	asks, err := h.db.OpenBookAsks(ctx)
	if err != nil {
		return nil, err
	}
	// The copies a share that stands already opens, or is opening, to each Reader.
	opened := make(map[string]map[copyRef]bool)
	for _, share := range world.shares {
		if !share.EndedAt.IsZero() {
			continue
		}
		if opened[share.Reader] == nil {
			opened[share.Reader] = make(map[copyRef]bool)
		}
		for _, item := range world.items[share.ID] {
			if item.State == store.ShareItemApplied || item.State == store.ShareItemPending {
				opened[share.Reader][copyRef{item.Source, item.ItemID}] = true
			}
		}
	}
	var waiting []waitingAsk
	for _, ask := range asks {
		record, ready := world.ready(ask.Reader)
		if !ready || record.Young {
			continue
		}
		held := world.whole(ask.Reader)
		for _, format := range []string{formatEbook, formatAudiobook} {
			if format == formatEbook && !ask.EbookAt.IsZero() || format == formatAudiobook && !ask.AudioAt.IsZero() {
				continue
			}
			copies := world.bookCopies(ask.BookID, format)
			if len(copies) == 0 || !world.heldBefore(ask.BookID, format, ask.AskedAt) {
				continue
			}
			if !slices.ContainsFunc(copies, func(copy store.LibraryCopy) bool {
				return !held[libraryKey{copy.Source, copy.Library}] && !opened[ask.Reader][copyRef{copy.Source, copy.ItemID}]
			}) {
				continue
			}
			waiting = append(waiting, waitingAsk{ID: ask.ID, Reader: ask.Reader, Name: cmp.Or(strings.TrimSpace(record.Name), ask.Reader),
				Book: "h" + strconv.Itoa(ask.BookID), Title: askTitle(h.bookTitle(ctx, ask.BookID), copies), Format: format})
		}
	}
	return waiting, nil
}

// askTitle names a Book a Reader asked for: as the catalogue names it, or,
// when the catalogue no longer holds it, as the household's own copy does.
func askTitle(known string, copies []store.LibraryCopy) string {
	if known = strings.TrimSpace(known); known != "" {
		return known
	}
	for _, copy := range copies {
		if title := strings.TrimSpace(copy.Title); title != "" {
			return title
		}
	}
	return "A Book"
}

// wideProblems says, for each Reader whose Audiobookshelf user the hub does
// not narrow, that it does not. only names one Reader, or "" for all.
func (h *Server) wideProblems(world *shareWorld, only string) []string {
	wide := h.sharing.wideUsers()
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(wide)) {
		record, ready := world.ready(name)
		if !ready || only != "" && only != name {
			continue
		}
		kind := "is not an ordinary user there"
		if wide[name] == "root" || wide[name] == "admin" {
			kind = "is an administrator there"
		}
		problems = append(problems, cmp.Or(strings.TrimSpace(record.Name), name)+": their Audiobookshelf user "+kind+
			", so the hub does not narrow it. It opens every audiobook it could open before, whatever is Shared here.")
	}
	return problems
}

type sharingLibrary struct {
	Source, ID, Name, Holds string
	Household               bool
	// Why says why the library can never be marked.
	Why string
}

// sharingPage answers /share/, the page an Admin marks the household's
// libraries on and sees what waits for them.
func (h *Server) sharingPage(ctx context.Context, w http.ResponseWriter, r *http.Request, who reader) {
	world, err := h.shareWorld(ctx)
	if err != nil {
		poll.LogFailure("read what is Shared", err)
		http.Error(w, "could not read what is Shared", http.StatusServiceUnavailable)
		return
	}
	view := struct {
		CSRF, Said string
		Libraries  []sharingLibrary
		Asks       []waitingAsk
		Problems   []string
	}{CSRF: h.csrfToken(who), Said: sharingSaid[r.URL.Query().Get("said")], Problems: h.wideProblems(world, "")}
	keys := make(map[libraryKey]bool)
	for key := range world.libraries {
		keys[key] = true
	}
	for key := range world.marked {
		keys[key] = true
	}
	for key := range keys {
		if _, share := world.shareLibs[key[1]]; key[0] == grimmoryID && share {
			continue // one for each Book or Series ever Shared: never the household's, and not listed
		}
		entry := sharingLibrary{Source: key[0], ID: key[1], Name: cmp.Or(world.libraries[key].name, "A library its Service no longer lists"),
			Holds: "Ebooks, in Grimmory", Household: world.marked[key]}
		if key[0] == absID {
			entry.Holds = "Audiobooks, in Audiobookshelf"
		}
		switch world.markable(key[0], key[1]) {
		case shareNotPersonal:
			owner := world.records[world.personal[key]]
			entry.Why = "The Personal library of " + cmp.Or(strings.TrimSpace(owner.Name), owner.Reader) + ": never the household's"
		case shareNotRoot:
			entry.Why = "It lies in the folder that holds Personal libraries: never the household's"
		case shareNotKnown:
			entry.Why = "Its Service has not listed it since the hub started"
		}
		if entry.Why != "" && entry.Household {
			entry.Why += ", whatever it is marked"
		}
		view.Libraries = append(view.Libraries, entry)
	}
	slices.SortFunc(view.Libraries, func(a, b sharingLibrary) int {
		return cmp.Or(strings.Compare(a.Source, b.Source), strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.ID, b.ID))
	})
	if view.Asks, err = h.waitingAsks(ctx, world); err != nil {
		poll.LogFailure("read the Books Readers asked for", err)
		http.Error(w, "could not read what is Shared", http.StatusServiceUnavailable)
		return
	}
	var body bytes.Buffer
	if err := sharingPages.ExecuteTemplate(&body, "sharing", view); err != nil {
		poll.LogFailure("render the Sharing page", err)
		http.Error(w, "could not render page", http.StatusInternalServerError)
		return
	}
	send(w, http.StatusOK, "text/html; charset=utf-8", body.Bytes())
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
	base := store.Share{Reader: name, Kind: form.Get("kind"), GivenBy: readerName(who), Reason: store.ShareByAdmin, CreatedAt: h.sharing.now().UTC()}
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
		if share.Kind == store.ShareBook && share.BookID > 0 {
			// A Book the Reader asked for is no longer waiting for an Admin.
			asks, err := h.db.BookAsksBy(ctx, share.Reader)
			if err != nil {
				shareFailed(w, "read the Books a Reader asked for", err)
				return
			}
			for _, ask := range asks {
				if ask.BookID != share.BookID {
					continue
				}
				if err := h.db.StampBookAsk(ctx, ask.ID, share.Format, base.CreatedAt); err != nil {
					shareFailed(w, "keep a Book a Reader asked for", err)
					return
				}
			}
		}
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
	if _, err := h.db.EndShare(ctx, id, h.sharing.now().UTC()); err != nil {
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
	// Household, for one Reader, is how many libraries are marked as the
	// household's. With none there is nothing to share a library from.
	Household *int `json:"household,omitempty"`
	// Asks lists what a Reader asked for that waits for an Admin: of the
	// Book asked about, or of the Reader asked about.
	Asks []waitingAsk `json:"asks,omitempty"`
	// Problems, for one Reader, says in words what the hub cannot narrow.
	Problems []string `json:"problems,omitempty"`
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
	waiting, err := h.waitingAsks(ctx, world)
	if err != nil {
		shareFailed(w, "read the Books Readers asked for", err)
		return
	}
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
		for _, ask := range waiting {
			if !copied && ask.Book == "h"+strconv.Itoa(book) {
				view.Asks = append(view.Asks, ask)
			}
		}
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
			view.Can.Why = "This Book is not in a library marked as the household's."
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
		view.Problems = h.wideProblems(world, name)
		for _, ask := range waiting {
			if ask.Reader == name {
				view.Asks = append(view.Asks, ask)
			}
		}
		held := world.whole(name)
		household := world.householdLibraries()
		marked := len(household)
		view.Household = &marked
		for _, key := range household {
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
	if share.Kind == store.ShareWholeLibrary && !world.household(share.Source, share.Library) {
		entry.State, entry.Say = store.ShareItemFailed, "Not Shared: this library is not marked as the household's"
		return entry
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
		case shareWhyWide:
			entry.Say = "Not Shared: this Reader's Audiobookshelf user is not an ordinary user, so the hub does not narrow it"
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
	case share.Kind == store.ShareBook && len(world.shareOf(share)) == 0:
		entry.State, entry.Say = store.ShareItemFailed, "Not Shared: no copy of it is in a library marked as the household's"
	case share.Kind == store.ShareBook:
		entry.State, entry.Say = store.ShareItemPending, "Being Shared"
	case share.Kind == store.ShareAll && len(world.householdLibraries()) == 0:
		entry.State, entry.Say = store.ShareItemApplied, "Shared. No library is marked as the household's yet"
	default:
		// A standing share with nothing in it yet: a Series none of whose
		// Books is here, or an empty library.
		entry.State, entry.Say = store.ShareItemApplied, "Shared. Nothing of it is here yet"
	}
	return entry
}
