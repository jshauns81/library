package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// A chapter is shown in a frame of the bookcase page, under a policy of its
// own that replaces the page's: nothing runs, nothing is sent, and nothing
// loads but the hub's own stylesheets, images and fonts. The chapter is
// sandboxed without scripts by this policy, and by the frame as well except
// where the page must leave that off for a Saved Book (read.js says when).
// It keeps the hub's origin, which is what lets the service worker answer
// for a Saved Book, the sign-on admit the chapter's images, and the page
// measure where the Reader is; with no script in it, the origin gives a
// chapter nothing to do.
const chapterPolicy = "default-src 'none'; style-src 'self'; img-src 'self'; font-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; sandbox allow-same-origin"

// filePolicy goes with every other file of a Book. Opened by itself, such a
// file is a page with no origin and nothing it may do.
const filePolicy = "default-src 'none'; frame-ancestors 'none'; sandbox"

// readFileCache lets the browser keep a file whose address carries the
// version of the Book it belongs to, and makes it ask the hub before every
// use. The hub answers only after it has looked at whose Book it is, so a
// kept chapter is never shown once the Book is taken away, nor to the next
// Reader who signs in on the same browser. A Saved Book does not go by this:
// its files are in the service worker's cache (sw-read.js).
const readFileCache = "private, no-cache"

// readHub and its routes are on only when the hub can keep a Reader's login
// and has a Grimmory to open Books in.
func (h *Server) startRead(opts Options, clients upstreamClients, clock poll.Clock) {
	if h.vault == nil || clients.grimmory == nil {
		return
	}
	h.read = &readHub{grimmory: clients.grimmory, now: func() time.Time { return poll.NowUTC(clock) }}
}

// readFailure turns what went wrong into the route's answer. The page drops
// a Saved copy on the word "gone" alone, never on a 404 that does not carry
// it, so who may say it matters.
//
// For a Reader the hub keeps a record of, only the hub's own tables say it
// (errReadGone). When they put the Book on the Reader's bookcase and Grimmory
// then refuses it or does not find it, the two are out of step, as they are
// for a moment during a sharing pass, and the answer is the one for a Service
// that cannot be used just now. For an Admin, and a Reader the hub has never
// set up, Grimmory alone decides: a Book it refuses looks the same as one
// that is not there, and both are answered "gone".
func (h *Server) readFailure(w http.ResponseWriter, r *http.Request, who reader, err error) {
	var failure adapters.Failure
	var unsupported errUnsupported
	refused := errors.As(err, &failure) && (failure.Status == http.StatusForbidden || failure.Status == http.StatusNotFound)
	switch {
	case errors.Is(err, errNoLogin), errors.As(err, &failure) && failure.Code == adapters.BadCredentials:
		apiError(w, http.StatusConflict, "no_account")
	case errors.Is(err, errReadChanged):
		apiError(w, http.StatusConflict, "changed")
	case errors.As(err, &unsupported):
		send(w, http.StatusUnsupportedMediaType, "application/json", unsupported.answer())
	case errors.Is(err, errReadGone), refused && !h.accessFor(r.Context(), config{}, who).limited:
		apiError(w, http.StatusNotFound, "gone")
	default:
		if r.Context().Err() == nil {
			poll.LogFailure("read", err)
		}
		apiError(w, http.StatusBadGateway, "service")
	}
}

// serveRead answers /api/read and the routes under it.
func (h *Server) serveRead(w http.ResponseWriter, r *http.Request, who reader) {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/api/read")
	get := r.Method == http.MethodGet
	if crossSite(r) {
		apiError(w, http.StatusForbidden, "cross_site")
		return
	}
	name := readerName(who)
	if rest == "" && get {
		// The page asks this on load, and again for a fresh token after a 403.
		// account says whether Read opens in the app for this Reader, or
		// stays the link to Grimmory it always was.
		sendJSON(w, struct {
			Enabled bool   `json:"enabled"`
			Reader  string `json:"reader"`
			CSRF    string `json:"csrf"`
			Account bool   `json:"account"`
		}{h.read != nil, name, h.csrfToken(who), h.hasReadLogin(r.Context(), name)})
		return
	}
	id, action, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
	if !strings.HasPrefix(rest, "/") || !adapters.GrimmoryRecord(id) || name == "" {
		apiError(w, http.StatusNotFound, "not_found")
		return
	}
	if h.read == nil {
		apiError(w, http.StatusServiceUnavailable, "off")
		return
	}
	switch {
	case action == "" && get && !strings.HasSuffix(rest, "/"):
		h.serveReadManifest(w, r, who, id)
	case strings.HasPrefix(action, "file/") && get:
		h.serveReadFile(w, r, who, id, strings.TrimPrefix(action, "file/"))
	case action == "progress" && !get:
		h.serveReadProgress(w, r, who, id)
	default:
		apiError(w, http.StatusNotFound, "not_found")
	}
}

// readOpen finds the Book a route is about, as this Reader may open it.
func (h *Server) readOpen(r *http.Request, who reader, id string) (*adapters.GrimmoryReader, string, *readBook, error) {
	ctx, name := r.Context(), readerName(who)
	client, err := h.readClient(ctx, name)
	if err != nil {
		return nil, "", nil, err
	}
	record, err := h.readRecord(ctx, who, id)
	if err != nil {
		return nil, "", nil, err
	}
	book, err := h.read.book(ctx, client, name, record)
	return client, record, book, err
}

func (h *Server) serveReadManifest(w http.ResponseWriter, r *http.Request, who reader, id string) {
	// the page opens a Book with this, so it is the moment to look at the Book afresh
	if record, err := h.readRecord(r.Context(), who, id); err == nil {
		h.read.forget(readerName(who), record)
	}
	client, record, book, err := h.readOpen(r, who, id)
	if err != nil {
		h.readFailure(w, r, who, err)
		return
	}
	held, err := client.Progress(r.Context(), record)
	if err != nil {
		h.readFailure(w, r, who, err)
		return
	}
	manifest := book.manifest(id)
	manifest.Place = book.place(held)
	manifest.Now, manifest.CSRF = h.read.now().UnixMilli(), h.csrfToken(who)
	sendJSON(w, manifest)
}

// serveReadFile sends one file of a Book: a chapter rewritten by the
// sanitiser, a stylesheet with everything that fetches taken out, or an
// image as it is. Only a file the Book itself lists is ever asked of
// Grimmory, under the name the Book gives it.
func (h *Server) serveReadFile(w http.ResponseWriter, r *http.Request, who reader, id, escaped string) {
	client, record, book, err := h.readOpen(r, who, id)
	if err != nil {
		h.readFailure(w, r, who, err)
		return
	}
	href, err := url.PathUnescape(escaped)
	file, listed := book.files[href]
	kind := readTypes[file.Type]
	if err != nil || !listed || kind.kind == readNothing {
		apiError(w, http.StatusNotFound, "not_found")
		return
	}
	asked := r.URL.Query().Get("v")
	if asked != "" && asked != book.version {
		h.readFailure(w, r, who, errReadChanged)
		return
	}
	body, err := client.File(r.Context(), record, href)
	if err != nil {
		var failure adapters.Failure
		if errors.As(err, &failure) && (failure.Status == http.StatusForbidden || failure.Status == http.StatusNotFound) {
			// taken away, or changed under the hub's last look
			h.read.forget(readerName(who), record)
		}
		h.readFailure(w, r, who, err)
		return
	}
	policy := filePolicy
	switch kind.kind {
	case readChapter:
		if len(body) > readChapterLimit {
			h.readFailure(w, r, who, errChapterShape)
			return
		}
		style, err := assetURL("read-page.css")
		if err != nil {
			h.readFailure(w, r, who, err)
			return
		}
		if body, err = sanitiseChapter(body, book.addresses(id, href), style); err != nil {
			h.readFailure(w, r, who, err)
			return
		}
		policy = chapterPolicy
	case readStyle:
		body = sanitiseStylesheet(body, book.addresses(id, href))
	}
	w.Header().Set("Content-Security-Policy", policy)
	if asked == book.version {
		// The browser asks again before each use; the same file is then not sent twice.
		sum := sha256.Sum256(body)
		tag := `"` + hex.EncodeToString(sum[:12]) + `"`
		w.Header().Set("Cache-Control", readFileCache)
		w.Header().Set("ETag", tag)
		if strings.Contains(r.Header.Get("If-None-Match"), tag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	send(w, http.StatusOK, kind.send, body)
}

// serveReadProgress saves where the Reader is. The newer record wins: a
// place Grimmory took later, from this or any other reader, is kept and sent
// back instead.
//
// The device says when it recorded the place as an age: how many
// milliseconds before sending. That needs no clock the hub can trust, only
// one that counts, and the hub's own clock then orders the places.
func (h *Server) serveReadProgress(w http.ResponseWriter, r *http.Request, who reader, id string) {
	l, ctx := h.read, r.Context()
	number := func(name string, most float64) (float64, bool) {
		value, err := strconv.ParseFloat(r.PostForm.Get(name), 64)
		return value, err == nil && !math.IsNaN(value) && value >= 0 && value <= most
	}
	fraction, okFraction := number("fraction", 1)
	_, okPercent := number("percent", 100)
	age, err := strconv.ParseInt(r.PostForm.Get("age"), 10, 64)
	href, cfi, finished := r.PostForm.Get("href"), r.PostForm.Get("cfi"), r.PostForm.Get("finished")
	if !okFraction || !okPercent || err != nil || age < 0 || (cfi != "" && !readCFI.MatchString(cfi)) ||
		(finished != "" && finished != "0" && finished != "1") {
		apiError(w, http.StatusBadRequest, "invalid")
		return
	}
	client, record, book, err := h.readOpen(r, who, id)
	if err != nil {
		h.readFailure(w, r, who, err)
		return
	}
	chapter := slices.Index(book.spine, href)
	if chapter < 0 {
		// a place in a chapter the Book no longer has
		apiError(w, http.StatusBadRequest, "invalid")
		return
	}
	// Grimmory takes a place for a Book the Reader cannot open. Asking for
	// the Book first lets it refuse one outside the Reader's libraries.
	if _, err := client.Book(ctx, record); err != nil {
		l.forget(readerName(who), record)
		h.readFailure(w, r, who, err)
		return
	}
	held, err := client.Progress(ctx, record)
	if err != nil {
		h.readFailure(w, r, who, err)
		return
	}
	now := l.now()
	recorded := now.UnixMilli() - age
	// The hub works out how far through the Book the place is, so every
	// place of a Book is counted the same way.
	place := adapters.GrimmoryPlace{CFI: cfi, Href: href, Percent: book.percent(chapter, fraction), Finished: finished == "1"}
	if place.Finished {
		place.Percent = 100
	}
	type answer struct {
		Applied bool      `json:"applied"`
		Place   readPlace `json:"place"`
		Updated int64     `json:"updated"`
	}
	// Opening a Book that has been Read shows its first page. That is not
	// reading, and must not start the Book again.
	reopened := held.Finished && !place.Finished && place.Percent <= readSame
	newer := held.Updated > recorded+progressTolerance.Milliseconds() && math.Abs(held.Percent-place.Percent) > readSame
	if reopened || newer {
		sendJSON(w, answer{false, book.place(held), held.Updated})
		return
	}
	if err := client.SaveProgress(ctx, record, place, now); err != nil {
		h.readFailure(w, r, who, err)
		return
	}
	sendJSON(w, answer{true, readPlace{Href: href, Fraction: fraction, CFI: cfi, Percent: place.Percent, Finished: place.Finished, Updated: now.UnixMilli()}, now.UnixMilli()})
}

// openItem names the Grimmory record the app's reader opens for a Book: an
// Owned ebook among its copies, as the household's library lists it. The
// bookcase does not know which Reader it is built for, nor whether a copy is
// an EPUB, so the Read routes settle both: they open the Reader's own record
// of a Shared Book in its place, and send a Book the reader cannot show back
// to its link. It is empty while Read is off.
func (b *caseBuilder) openItem(matches []store.BookMatch) string {
	if b.h == nil || b.h.read == nil {
		return ""
	}
	for _, item := range matches {
		if item.Source == grimmoryID && item.Ebook == "owned" && adapters.GrimmoryRecord(item.ItemID) {
			return item.ItemID
		}
	}
	return ""
}
