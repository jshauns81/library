package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	_ "image/gif" // registered so a GIF cover can be recognised and resized
	"image/jpeg"
	_ "image/png" // registered so a PNG cover can be recognised and resized
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

type caseReading struct{ Title, Listen, Read string }

func (h *Server) renderCase(w http.ResponseWriter, r *http.Request, cfg config, who reader, services []service) {
	view, ok := h.serveCase(w, r, cfg, who, services)
	if !ok {
		return
	}
	data, err := json.Marshal(view)
	if err != nil {
		http.Error(w, "could not render page", http.StatusInternalServerError)
		return
	}
	var reading []caseReading
	for _, book := range view.Books {
		if book.Reading > 0 {
			reading = append(reading, caseReading{book.Title, book.Listen, book.Read})
		}
	}
	slices.SortFunc(reading, func(a, b caseReading) int { return strings.Compare(a.Title, b.Title) })
	renderTemplate(w, http.StatusOK, "case", struct {
		Version, CSRF, JSON string
		Admin               bool
		Reading             []caseReading
	}{h.version, h.csrfToken(who), string(data), view.Admin, reading})
}

// ───────── covers ─────────

// findBookHits is how many Books Find asks Hardcover for. A title shared by
// comic issues and split editions can push the novel itself below the top
// eight, so both modes ask for the same deeper list.
const findBookHits = 16

const (
	coverMaxHeight  = 900
	coverHeight     = 800
	coverMaxPixels  = 12_000_000
	coverMaxBytes   = 8 << 20
	coverMissingFor = 6 * time.Hour
	coverCache      = "private, max-age=604800"
	// coverFolder holds the covers kept beside the database. The folder named
	// "covers" belongs to releases that also kept square audiobook covers; it
	// is left alone and never read.
	coverFolder = "covers-2"
	// coverSlots is how many covers are fetched at once. A cover asked for
	// while all are busy waits its turn.
	coverSlots = 6
)

// coverShelf fetches each cover once from the first source that has a
// portrait one and keeps it beside the database. Audiobookshelf is not a
// source: its covers are audiobook covers.
type coverShelf struct {
	dir      string
	grimmory *adapters.Grimmory
	bl       *adapters.BLCatalog
	web      *http.Client
	slots    chan struct{}
	mutex    sync.Mutex
	missing  map[string]time.Time
	// tally counts cover lookups by outcome since the hub started.
	tally map[string]int
	// health is the result of the last pass over the household's covers.
	health coverHealth
	// catchingUp is set while covers kept before jackets were read are read.
	catchingUp atomic.Bool
}

func newCoverShelf(dbPath string, clients upstreamClients) *coverShelf {
	shelf := &coverShelf{grimmory: clients.grimmory, bl: clients.bl, slots: make(chan struct{}, coverSlots),
		missing: make(map[string]time.Time)}
	shelf.web = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(req *http.Request, _ []*http.Request) error {
		if !hardcoverImageHost(req.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	if dbPath != "" && dbPath != ":memory:" {
		shelf.dir = filepath.Join(filepath.Dir(dbPath), coverFolder)
	}
	return shelf
}

func (c *coverShelf) path(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:16]))
}

func (c *coverShelf) load(id string) []byte {
	if c.dir == "" {
		return nil
	}
	data, err := os.ReadFile(c.path(id))
	if err != nil || !strings.HasPrefix(http.DetectContentType(data), "image/") {
		return nil
	}
	// Whatever is in the folder, only a portrait image is ever served.
	if width, height, ok := coverSize(data); !ok || !portraitCover(width, height) {
		return nil
	}
	return data
}

func (c *coverShelf) save(id string, data []byte) {
	if c.dir == "" {
		return
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return
	}
	temp, err := os.CreateTemp(c.dir, "cover-*")
	if err != nil {
		return
	}
	_, writeErr := temp.Write(data)
	closeErr := temp.Close()
	if writeErr != nil || closeErr != nil || os.Rename(temp.Name(), c.path(id)) != nil {
		os.Remove(temp.Name())
	}
}

func (c *coverShelf) knownMissing(id string, now time.Time) bool {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	at, found := c.missing[id]
	if found && now.Sub(at) > coverMissingFor {
		delete(c.missing, id)
		return false
	}
	return found
}

func (c *coverShelf) markMissing(id string, now time.Time) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if len(c.missing) > 20000 {
		clear(c.missing)
	}
	c.missing[id] = now
}

// shrinkCover re-encodes a large JPEG, PNG or GIF cover at a height the page
// can use. It returns nil for anything that is not an image, is not portrait,
// cannot be measured or is too large to decode safely.
func shrinkCover(data []byte) []byte {
	if !strings.HasPrefix(http.DetectContentType(data), "image/") {
		return nil
	}
	width, height, ok := coverSize(data)
	if !ok || !portraitCover(width, height) || width*height > coverMaxPixels {
		return nil
	}
	if height <= coverMaxHeight {
		return data
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		// A format the hub can measure but not resize (WebP) is kept only when small.
		if len(data) > 2<<20 {
			return nil
		}
		return data
	}
	bounds := source.Bounds()
	height = coverHeight
	width = max(1, bounds.Dx()*height/bounds.Dy())
	target := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		y0, y1 := bounds.Min.Y+y*bounds.Dy()/height, bounds.Min.Y+(y+1)*bounds.Dy()/height
		for x := range width {
			x0, x1 := bounds.Min.X+x*bounds.Dx()/width, bounds.Min.X+(x+1)*bounds.Dx()/width
			var r, g, b, n uint32
			for sy := y0; sy < max(y1, y0+1); sy++ {
				for sx := x0; sx < max(x1, x0+1); sx++ {
					pr, pg, pb, _ := source.At(sx, sy).RGBA()
					r, g, b, n = r+pr>>8, g+pg>>8, b+pb>>8, n+1
				}
			}
			target.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(b / n), 255})
		}
	}
	var out bytes.Buffer
	if jpeg.Encode(&out, target, &jpeg.Options{Quality: 86}) != nil {
		return data
	}
	return out.Bytes()
}

type coverSource interface {
	CoverURL(context.Context, int) (string, error)
}

// coverCandidates lists, best first, the fetches that may hold a Book's cover.
func (h *Server) coverCandidates(ctx context.Context, id string) []func(context.Context) ([]byte, error) {
	var fetches []func(context.Context) ([]byte, error)
	var copies []store.BookMatch
	var isbns []string
	var hardcover int
	var title string
	var authors []string
	switch {
	case strings.HasPrefix(id, "c"):
		// Only a copy some Reader's case has shown is looked up.
		shown, found := h.shelf.wasShown(id)
		if !found {
			return nil
		}
		source, item, _ := strings.Cut(id[1:], ":")
		copies = []store.BookMatch{{Source: source, ItemID: item, Ebook: "owned", Audiobook: "owned"}}
		// An audiobook borrows the cover of the ebook with its title and author.
		if title = shown.title; title != "" && h.series != nil {
			if shown.author != "" {
				authors = strings.Split(shown.author, ", ")
			}
			copies = append(copies, h.series.owned.find(title, authors)...)
		}
	case h.series == nil:
		return nil
	case strings.HasPrefix(id, "h"):
		hardcover, _ = strconv.Atoi(id[1:])
		if hardcover <= 0 {
			return nil
		}
		if matches, err := h.series.db.Matches(ctx); err == nil {
			copies = matches[hardcover]
		}
		if book, found := h.caseCatalogBook(ctx, hardcover); found {
			isbns, title, authors = book.ISBNs, book.Title, book.Authors
		}
		if len(copies) == 0 && title == "" {
			// The hub has never heard of this Book: nothing is asked upstream.
			return nil
		}
		if len(copies) == 0 {
			copies = h.series.owned.find(title, authors)
		}
	case strings.HasPrefix(id, "l"):
		key := store.JourneyBookKey(h.series.journeySource, id[1:])
		copies, _ = h.series.db.JourneyLinks(ctx, h.series.journeySource, key)
		if journeys, err := h.series.db.Journeys(ctx, h.series.journeySource, key); err == nil && len(journeys) > 0 {
			book := journeys[0].Book
			isbns, hardcover, title, authors = book.ISBNs, book.HardcoverID, book.Title, book.Authors
		}
	}
	// Ebook covers are Book covers. Audiobook covers are square and are never
	// used, so a copy in Audiobookshelf adds no fetch.
	if c := h.covers.grimmory; c != nil {
		for _, item := range copies {
			if item.Source == grimmoryID {
				fetches = append(fetches, func(ctx context.Context) ([]byte, error) { return c.Cover(ctx, item.ItemID) })
			}
		}
	}
	if c := h.covers.bl; c != nil {
		fetches = append(fetches, func(ctx context.Context) ([]byte, error) {
			for i, isbn := range isbns {
				if i >= 4 {
					break
				}
				if isbn == "" {
					continue
				}
				if work, err := c.WorkByISBN(ctx, isbn); err == nil && work.HasCover {
					return c.Cover(ctx, work.ID)
				}
			}
			if title == "" {
				return nil, store.ErrNotFound
			}
			author := ""
			if len(authors) > 0 {
				author = authors[0]
			}
			hits, err := c.FindTitle(ctx, title, author)
			if err != nil || len(hits) == 0 || hits[0].Score < 0.95 {
				return nil, store.ErrNotFound
			}
			return c.Cover(ctx, hits[0].ID)
		})
	}
	if source, ok := h.series.sourceCovers(); ok && hardcover > 0 {
		fetches = append(fetches, func(ctx context.Context) ([]byte, error) {
			address, err := source.CoverURL(ctx, hardcover)
			if err != nil || address == "" {
				return nil, store.ErrNotFound
			}
			return h.covers.fetch(ctx, address)
		})
	}
	return fetches
}

func (h *seriesHub) sourceCovers() (coverSource, bool) {
	if h == nil || h.source == nil {
		return nil, false
	}
	source, ok := h.source.(coverSource)
	return source, ok
}

// fetch downloads a cover from Hardcover's image host. The address comes
// from Hardcover's API, so only its own HTTPS hosts are followed.
func (c *coverShelf) fetch(ctx context.Context, address string) ([]byte, error) {
	u, err := url.Parse(address)
	if err != nil || !hardcoverImageHost(u) {
		return nil, store.ErrNotFound
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.web.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, store.ErrNotFound
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, coverMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > coverMaxBytes {
		return nil, store.ErrNotFound
	}
	return data, nil
}

func hardcoverImageHost(u *url.URL) bool {
	return u.Scheme == "https" && (u.Hostname() == "hardcover.app" || strings.HasSuffix(u.Hostname(), ".hardcover.app"))
}

// caseCatalogBook finds what the hub knows about a Hardcover Book.
func (h *Server) caseCatalogBook(ctx context.Context, id int) (adapters.CatalogBook, bool) {
	if book, found := h.shelf.visitor(id); found {
		return book, true
	}
	followed, err := h.series.db.Followed(ctx)
	if err != nil {
		return adapters.CatalogBook{}, false
	}
	for _, series := range followed {
		for _, member := range series.Books {
			if member.Book.ID == id {
				return seriesCatalogBook(member, series.SeriesInfo), true
			}
		}
	}
	if book, err := h.series.db.ReadingBook(ctx, id); err == nil && book.ID == id {
		identity := book.Identity()
		return adapters.CatalogBook{HardcoverID: id, Title: book.Title, Authors: identity.Authors, ISBNs: identity.ISBNs, ASINs: identity.ASINs}, true
	}
	return adapters.CatalogBook{}, false
}

func validCaseID(id string) bool {
	if len(id) < 2 || len(id) > 96 || !strings.ContainsRune("hlc", rune(id[0])) {
		return false
	}
	return !strings.ContainsFunc(id[1:], func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == ':')
	})
}

func (h *Server) serveCover(w http.ResponseWriter, r *http.Request, who reader) {
	id, err := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/covers/"))
	if err != nil || h.covers == nil || !validCaseID(id) || strings.TrimSpace(who.Username) == "" {
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}
	if !h.coverHere(r.Context(), who, id) {
		// Not this Reader's copy: answered as a cover that is not there, and never kept.
		w.Header().Set("Cache-Control", "no-store")
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}
	allowTime(w, 30*time.Second)
	data, outcome := h.obtainCover(r.Context(), id)
	switch outcome {
	case coverKept:
		w.Header().Set("Cache-Control", coverCache)
		send(w, http.StatusOK, http.DetectContentType(data), data)
	case coverNone:
		w.Header().Set("Cache-Control", "private, max-age=600")
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
	default:
		// The cover could not be looked up this time. Nothing keeps the
		// answer, so the next request looks again.
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Retry-After", "5")
		send(w, http.StatusServiceUnavailable, "text/plain", []byte("not yet"))
	}
}

// coverHere reports whether a cover asked for by the id of a library copy is
// one this Reader may see. A Reader the hub keeps a record of sees the cover
// of a copy only while that copy is on their bookcase, so the id of another
// Reader's Personal Book answers nothing. An Admin, and a Reader the hub has
// never set up, see what they always have; so does a cover asked for by its
// Book, which names nobody's copy.
func (h *Server) coverHere(ctx context.Context, who reader, id string) bool {
	source, item, isCopy := strings.Cut(strings.TrimPrefix(id, "c"), ":")
	if !strings.HasPrefix(id, "c") || !isCopy || !libraryCopy(source) {
		return true
	}
	access := h.accessFor(ctx, config{}, who)
	return !access.limited || access.copies[[2]string{source, item}]
}

// The two settled outcomes of looking for a cover. Any other outcome names
// why the lookup could not be made this time.
const (
	coverKept = "kept"
	coverNone = "none"
)

// obtainCover returns a Book's cover from beside the database, or fetches and
// keeps it. The outcome is coverKept with the image, coverNone when every
// source answered that it has none, or the reason the lookup failed.
func (h *Server) obtainCover(ctx context.Context, id string) ([]byte, string) {
	if data := h.covers.load(id); data != nil {
		return data, coverKept
	}
	now := h.pageNow()
	if h.covers.knownMissing(id, now) {
		return nil, coverNone
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	later := func(reason string) ([]byte, string) {
		log.Printf("cover id=%q outcome=later reason=%s", id, reason)
		h.covers.count(reason)
		return nil, reason
	}
	select {
	case h.covers.slots <- struct{}{}:
		defer func() { <-h.covers.slots }()
	case <-ctx.Done():
		// Waiting for a turn says nothing about the cover.
		return later("busy")
	}
	if data := h.covers.load(id); data != nil {
		return data, coverKept
	}
	failed := ""
	for _, fetch := range h.coverCandidates(ctx, id) {
		data, err := fetch(ctx)
		if err != nil {
			if failed == "" && !errors.Is(err, store.ErrNotFound) && !adapters.NotFound(err) {
				failed = coverFailure(err)
			}
			continue
		}
		if data = shrinkCover(data); data == nil {
			continue
		}
		h.covers.save(id, data)
		h.keepJacket(ctx, id, data)
		h.covers.count(coverKept)
		return data, coverKept
	}
	// A Service that did not answer may have the cover next time.
	if ctx.Err() != nil {
		failed = "timeout"
	}
	if failed != "" {
		return later(failed)
	}
	log.Printf("cover id=%q outcome=none", id)
	h.covers.count(coverNone)
	h.covers.markMissing(id, now)
	return nil, coverNone
}

// coverFailure names why a source did not answer, for the log. It never
// carries an address or a title.
func coverFailure(err error) string {
	var failure adapters.Failure
	switch {
	case errors.As(err, &failure) && failure.Status > 0:
		return failure.Code + "_" + strconv.Itoa(failure.Status)
	case errors.As(err, &failure):
		return failure.Code
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	return "unreachable"
}

// ───────── what the Reader can ask of the case ─────────

// caseTarget is a case Book resolved to the LazyLibrarian record that fetches it.
type caseTarget struct {
	lazyID    string
	known     bool
	hardcover int
	book      adapters.CatalogBook
	missing   map[string]bool
	// wanted lists Formats LazyLibrarian is still looking for; moving lists
	// those already downloading or on their way to the library.
	wanted map[string]bool
	moving map[string]bool
	// journeys holds the Wanted Journey of each Format that has one.
	journeys map[string]store.Journey
}

func (h *Server) caseTarget(ctx context.Context, id string) (caseTarget, error) {
	target := caseTarget{missing: make(map[string]bool), wanted: make(map[string]bool), moving: make(map[string]bool),
		journeys: make(map[string]store.Journey)}
	var copies []store.BookMatch
	switch {
	case strings.HasPrefix(id, "h"):
		hardcover, err := strconv.Atoi(id[1:])
		if err != nil || hardcover <= 0 {
			return target, store.ErrNotFound
		}
		matches, err := h.series.db.Matches(ctx)
		if err != nil {
			return target, err
		}
		copies = matches[hardcover]
		target.hardcover = hardcover
		target.lazyID = store.WantedItem(copies)
		target.known = target.lazyID != ""
		if !target.known {
			// Two LazyLibrarian records tie, or LazyLibrarian does not share
			// Hardcover's Book IDs: there is no record this request can name.
			if slices.ContainsFunc(copies, func(item store.BookMatch) bool { return item.Source == lazyLibrarianID }) || !h.series.lazyHardcoverIDs {
				return target, errNoLazyRecord
			}
			target.lazyID = strconv.Itoa(hardcover)
		}
		target.book, _ = h.caseCatalogBook(ctx, hardcover)
		if len(copies) == 0 && target.book.Title != "" {
			copies = h.series.owned.find(target.book.Title, target.book.Authors)
		}
	case strings.HasPrefix(id, "l"):
		target.lazyID, target.known = id[1:], true
	default:
		return target, store.ErrNotFound
	}
	var journeys []store.Journey
	if h.series.journeySource != "" {
		key := store.JourneyBookKey(h.series.journeySource, target.lazyID)
		var err error
		if journeys, err = h.series.db.Journeys(ctx, h.series.journeySource, key); err != nil {
			return target, err
		}
		if len(journeys) > 0 {
			target.known = true
			if target.book.Title == "" {
				target.book = journeys[0].Book
			}
			links, err := h.series.db.JourneyLinks(ctx, h.series.journeySource, key)
			if err != nil {
				return target, err
			}
			copies = append(slices.Clone(copies), links...)
		}
	}
	if _, err := strconv.Atoi(target.lazyID); err != nil && id[0] == 'l' && len(journeys) == 0 {
		// A LazyLibrarian ID that is not a number is trusted only when the
		// hub has seen LazyLibrarian report it.
		return target, store.ErrNotFound
	}
	for _, format := range []string{"ebook", "audiobook"} {
		switch journeyAvailability(copies, journeys, format) {
		case "missing":
			target.missing[format] = true
		case "wanted":
			target.wanted[format] = true
		case "transit":
			target.moving[format] = true
		}
	}
	for _, j := range journeys {
		if j.Stage == store.StageLibrary {
			delete(target.missing, j.Format)
			delete(target.wanted, j.Format)
			delete(target.moving, j.Format)
		}
		if j.Stage == store.StageWanted && !j.Hidden {
			target.journeys[j.Format] = j
		}
	}
	target.book.ID, target.book.HardcoverID = target.lazyID, max(target.book.HardcoverID, target.hardcover)
	return target, nil
}

var errNoLazyRecord = errors.New("no single LazyLibrarian record for this Book")

// errNotEnglish refuses a Book whose ISBNs are all in another language: the
// library holds English ebooks and audiobooks only.
var errNotEnglish = errors.New("only English Books are wanted")

// caseGet asks LazyLibrarian for every missing Format of one Book.
func (h *Server) caseGet(ctx context.Context, id string) error {
	if err := h.series.acquireLazyAdmin(ctx); err != nil {
		return err
	}
	defer h.series.releaseLazy()
	return h.caseGetHeld(ctx, id)
}

// caseGetHeld runs while the caller holds the LazyLibrarian slot. The Journey
// it records carries the Admin's origin, as Want this does, so the Keeper
// leaves the request alone even when the library holds a copy.
func (h *Server) caseGetHeld(ctx context.Context, id string) error {
	target, err := h.caseTarget(ctx, id)
	if err != nil {
		return err
	}
	if !adapters.EnglishISBNs(target.book.ISBNs...) {
		return errNotEnglish
	}
	if len(target.missing) == 0 {
		return nil
	}
	lazy := h.series.lazy
	if !target.known {
		if err := lazy.AddBook(ctx, target.lazyID); err != nil {
			return err
		}
	}
	now := poll.NowUTC(h.series.clock)
	for _, format := range []string{"ebook", "audiobook"} {
		if !target.missing[format] {
			continue
		}
		if err := lazy.Queue(ctx, target.lazyID, format); err != nil {
			return err
		}
		if target.book.Title != "" && h.series.journeySource != "" {
			want := adapters.WantedBook{Book: target.book, Format: format, State: store.StageWanted}
			if err := h.series.db.RecordWanted(ctx, h.series.journeySource, want, store.WantedByAdmin, now); err != nil {
				poll.LogFailure("save a request made from the bookcase", err)
			}
		}
		if err := lazy.SearchBook(ctx, target.lazyID, format); err != nil {
			poll.LogFailure("start a LazyLibrarian search", err)
		}
	}
	h.shelf.mark(&h.shelf.asked, id, h.pageNow())
	return nil
}

// caseRetry is Try again: it searches the Formats still being looked for and
// clears the Keeper's gave-up mark on them.
func (h *Server) caseRetry(ctx context.Context, id string) error {
	if err := h.series.acquireLazyAdmin(ctx); err != nil {
		return err
	}
	defer h.series.releaseLazy()
	target, err := h.caseTarget(ctx, id)
	if err != nil {
		return err
	}
	// A Format already downloaded is left alone: asking again would fetch it twice.
	tried := false
	for _, format := range []string{"ebook", "audiobook"} {
		if !target.wanted[format] {
			continue
		}
		if err := h.series.retryHeld(ctx, target.lazyID, format, target.journeys[format]); err != nil {
			return err
		}
		tried = true
	}
	if tried || len(target.moving) > 0 {
		h.shelf.mark(&h.shelf.retried, id, h.pageNow())
	}
	return nil
}

// caseDrop is I'll find it myself: LazyLibrarian stops looking for the Formats
// still Wanted, and the Keeper never wants them again by itself.
func (h *Server) caseDrop(ctx context.Context, id string) error {
	if err := h.series.acquireLazyAdmin(ctx); err != nil {
		return err
	}
	defer h.series.releaseLazy()
	target, err := h.caseTarget(ctx, id)
	if err != nil {
		return err
	}
	for _, format := range []string{"ebook", "audiobook"} {
		if !target.wanted[format] {
			continue
		}
		if err := h.series.dropHeld(ctx, target.lazyID, target.book.HardcoverID, target.book.Title, format, target.journeys[format]); err != nil {
			return err
		}
	}
	// A request made minutes ago must not keep the Book shown as looked for.
	h.shelf.forget(&h.shelf.asked, id)
	return nil
}

// caseGetSeries follows a Series and asks for every missing novel in it. The
// requests run after the next library refresh, so Books already owned are not
// asked for again.
func (h *Server) caseGetSeries(ctx context.Context, seriesID int) error {
	series, err := h.series.lookup(ctx, seriesID, false)
	if err != nil {
		return err
	}
	seen := h.series.refreshes.Load()
	if err := h.series.setFollowed(ctx, seriesID, true); err != nil {
		return err
	}
	now := h.pageNow()
	var ids []string
	for _, member := range series.Books {
		if !isSeriesNovel(member) || caseSoon(member.Book.ReleaseDate, now) != "" {
			continue
		}
		ids = append(ids, caseHardcoverID(member.Book.ID))
		h.shelf.remember(seriesCatalogBook(member, series.SeriesInfo))
	}
	for _, id := range ids {
		h.shelf.mark(&h.shelf.asked, id, now)
	}
	h.background(func() {
		ctx, cancel := context.WithTimeout(h.runContext(), 20*time.Minute)
		defer cancel()
		wait := time.NewTicker(2 * time.Second)
		defer wait.Stop()
		deadline := time.After(4 * time.Minute)
		for h.series.refreshes.Load() == seen {
			select {
			case <-wait.C:
			case <-deadline:
				poll.LogFailure("ask for a Series from the bookcase", errors.New("the library refresh did not finish"))
				return
			case <-ctx.Done():
				return
			}
		}
		for _, id := range ids {
			// The slot is taken for one Book at a time, so a poll, the Keeper
			// and an Admin's own request get their turn between Books.
			if err := h.series.acquireLazy(ctx); err != nil {
				return
			}
			err := h.caseGetHeld(ctx, id)
			h.series.releaseLazy()
			if err != nil {
				poll.LogFailure("ask for a Book from the bookcase", err)
			}
		}
		h.wakeLazy()
	})
	return nil
}

// allowTime extends the response deadline for a handler that waits on a
// Service longer than the server's default.
func allowTime(w http.ResponseWriter, limit time.Duration) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(limit))
}

// background runs work that outlives a request, unless the hub is stopping.
func (h *Server) background(work func()) {
	h.closing.Lock()
	defer h.closing.Unlock()
	if h.closed || h.runContext().Err() != nil {
		return
	}
	h.workers.Go(work)
}

func (h *Server) runContext() context.Context {
	if h.run != nil {
		return h.run
	}
	return context.Background()
}

func (h *Server) wakeLazy() {
	select {
	case h.series.lazyWake <- struct{}{}:
	default:
	}
}

func (h *Server) serveCaseAction(w http.ResponseWriter, r *http.Request, who reader) {
	if r.Method != http.MethodPost || h.series == nil {
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}
	if !who.Admin || h.series.lazy == nil {
		send(w, http.StatusForbidden, "text/plain", []byte("not allowed"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	allowTime(w, 55*time.Second)
	id := r.PostForm.Get("book")
	var err error
	switch action := strings.TrimPrefix(r.URL.EscapedPath(), "/case/"); action {
	case "get", "retry", "drop":
		if !validCaseID(id) || id[0] == 'c' {
			send(w, http.StatusBadRequest, "text/plain", []byte("unknown book"))
			return
		}
		switch action {
		case "get":
			// Asking for a Book of a Series brings its shelf onto the case.
			if seriesID, convErr := strconv.Atoi(r.PostForm.Get("series")); convErr == nil && seriesID > 0 && id[0] == 'h' {
				if series, lookupErr := h.series.lookup(ctx, seriesID, false); lookupErr == nil {
					for _, member := range series.Books {
						if caseHardcoverID(member.Book.ID) == id {
							h.shelf.remember(seriesCatalogBook(member, series.SeriesInfo))
							if followErr := h.series.setFollowed(ctx, seriesID, true); followErr != nil {
								poll.LogFailure("follow a Series from the bookcase", followErr)
							}
							break
						}
					}
				}
			}
			err = h.caseGet(ctx, id)
		case "retry":
			err = h.caseRetry(ctx, id)
		default:
			err = h.caseDrop(ctx, id)
		}
		h.wakeLazy()
	case "get-series":
		seriesID, convErr := strconv.Atoi(r.PostForm.Get("series"))
		if convErr != nil || seriesID <= 0 {
			send(w, http.StatusBadRequest, "text/plain", []byte("unknown series"))
			return
		}
		err = h.caseGetSeries(ctx, seriesID)
	default:
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrNotFound):
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
	case errors.Is(err, errNotEnglish):
		send(w, http.StatusUnprocessableEntity, "text/plain", []byte("only English books"))
	default:
		poll.LogFailure("bookcase action", err)
		send(w, http.StatusBadGateway, "text/plain", []byte("the request did not go through"))
	}
}

// ───────── the empty shelf ─────────

// show remembers a copy standing on a case with the title and author it was
// shown under, which is what its cover is looked up by.
func (m *caseMemory) show(id, title, author string) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.shown == nil || len(m.shown) > 4000 {
		m.shown = make(map[string]shownCopy)
	}
	m.shown[id] = shownCopy{title, author}
}

func (m *caseMemory) wasShown(id string) (shownCopy, bool) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	copy, found := m.shown[id]
	return copy, found
}

// visitors remembers the Books a search showed, so a request made from a
// visiting shelf knows the Book's title, authors and ISBNs.
func (m *caseMemory) remember(book adapters.CatalogBook) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if m.visitors == nil {
		m.visitors = make(map[int]adapters.CatalogBook)
	}
	if len(m.visitors) > 4000 {
		clear(m.visitors)
	}
	m.visitors[book.HardcoverID] = book
}

func (m *caseMemory) visitor(id int) (adapters.CatalogBook, bool) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	book, found := m.visitors[id]
	return book, found
}

// ownedIndex is a title index of every copy the library Services hold. It
// lets a visiting shelf show what is already here for a Series the hub does
// not follow. It is display evidence only and never becomes a Match.
type ownedIndex struct {
	mutex sync.RWMutex
	by    map[string]map[string][]ownedCopy
	items map[copyKey]ownedCopy
}

type ownedCopy struct {
	item         string
	authors      []string
	ebook, audio bool
}

func (o *ownedIndex) note(source string, entries []adapters.CatalogBook) {
	if source != absID && source != grimmoryID {
		return
	}
	index := make(map[string][]ownedCopy, len(entries))
	for _, entry := range entries {
		copy := ownedCopy{entry.ID, entry.Authors, entry.Ebook == "owned", entry.Audiobook == "owned"}
		if key := match.NormalizedTitle(entry.Title, ""); key != "" && (copy.ebook || copy.audio) {
			index[key] = append(index[key], copy)
		}
	}
	o.mutex.Lock()
	defer o.mutex.Unlock()
	if o.by == nil {
		o.by = make(map[string]map[string][]ownedCopy)
		o.items = make(map[copyKey]ownedCopy)
	}
	o.by[source] = index
	maps.DeleteFunc(o.items, func(key copyKey, _ ownedCopy) bool { return key.source == source })
	for _, entry := range entries {
		if copy := (ownedCopy{entry.ID, entry.Authors, entry.Ebook == "owned", entry.Audiobook == "owned"}); copy.ebook || copy.audio {
			o.items[copyKey{source, entry.ID}] = copy
		}
	}
}

// holds reports whether a library still lists a copy with the Format.
func (o *ownedIndex) holds(source, item, format string) bool {
	o.mutex.RLock()
	defer o.mutex.RUnlock()
	copy := o.items[copyKey{source, item}]
	return format == "ebook" && copy.ebook || format == "audiobook" && copy.audio
}

func surnames(authors []string) []string {
	var names []string
	for _, author := range authors {
		for _, part := range strings.Split(author, ",") {
			if words := strings.Fields(strings.ToLower(part)); len(words) > 0 {
				names = append(names, strings.Trim(words[len(words)-1], "."))
			}
		}
	}
	return names
}

func (o *ownedIndex) find(title string, authors []string) []store.BookMatch {
	key := match.NormalizedTitle(title, "")
	if key == "" {
		return nil
	}
	wanted := surnames(authors)
	o.mutex.RLock()
	defer o.mutex.RUnlock()
	var result []store.BookMatch
	for source, index := range o.by {
		for _, copy := range index[key] {
			held := surnames(copy.authors)
			if len(wanted) > 0 && len(held) > 0 && !slices.ContainsFunc(held, func(name string) bool { return slices.Contains(wanted, name) }) {
				continue
			}
			item := store.BookMatch{Source: source, ItemID: copy.item, Provenance: match.TitleAuthor}
			if copy.ebook {
				item.Ebook = "owned"
			}
			if copy.audio {
				item.Audiobook = "owned"
			}
			result = append(result, item)
		}
	}
	return result
}

type findResult struct {
	Loading bool                 `json:"loading,omitempty"`
	Shelf   *caseShelf           `json:"shelf,omitempty"`
	Books   map[string]*caseBook `json:"books,omitempty"`
	Hits    []string             `json:"hits,omitempty"`
}

type bookFinder interface {
	FindBooks(context.Context, string, int) ([]adapters.Book, error)
}

func findKey(text string) string { return match.NormalizedTitle(text, "") }

// bareKey is a title's key without a leading "The", which a search often
// leaves off: "eye of the world" names The Eye of the World.
func bareKey(text string) string { return strings.TrimPrefix(findKey(text), "the ") }

// catalogueBooks asks Hardcover for the Books a query names. Its search ranks
// a title differently with a leading "The": "the eye of the world" can leave
// out the novel that "eye of the world" puts first. So a query that starts
// with "The" is asked both ways, and the second answer adds only the Books the
// first lacked. Both modes then choose by readers, so the order does not matter.
func catalogueBooks(ctx context.Context, finder bookFinder, query string) ([]adapters.Book, error) {
	books, err := finder.FindBooks(ctx, query, findBookHits)
	words := strings.Fields(query)
	if len(words) < 2 || !strings.EqualFold(words[0], "the") {
		return books, err
	}
	more, moreErr := finder.FindBooks(ctx, strings.Join(words[1:], " "), findBookHits)
	for _, book := range more {
		if !slices.ContainsFunc(books, func(seen adapters.Book) bool { return seen.ID == book.ID }) {
			books = append(books, book)
		}
	}
	// A Book from either answer is still worth showing when the other failed.
	return books, errors.Join(err, moreErr)
}

// bestSeries picks the Series a query most plainly names.
func bestSeries(query string, candidates []adapters.SeriesInfo) (adapters.SeriesInfo, bool) {
	want := findKey(query)
	if want == "" {
		return adapters.SeriesInfo{}, false
	}
	best, rank := adapters.SeriesInfo{}, 0
	for _, candidate := range candidates {
		name, score := findKey(candidate.Name), 0
		short := findKey(caseSeriesName(candidate.Name))
		switch {
		case name == want || short == want || strings.TrimPrefix(name, "the ") == strings.TrimPrefix(want, "the "):
			score = 4
		case strings.HasPrefix(name, want) || strings.HasPrefix(strings.TrimPrefix(name, "the "), want):
			score = 3
		case strings.Contains(" "+name+" ", " "+want+" "):
			score = 2
		case strings.Contains(name, want) && len(want) >= 4:
			score = 1
		}
		// Series that share a name are told apart by how widely they are read.
		if score > rank || score > 0 && score == rank && candidate.Readers() > best.Readers() {
			best, rank = candidate, score
		}
	}
	return best, rank > 0
}

// titleSeries is the Series to open when a query is a Book's title and that
// Book is read more widely than the Series whose name matched, so a novel's
// title opens the novel's Series rather than a comic adaptation named after
// it. A Series already followed wins over the Book's most specific one.
func titleSeries(query string, books []adapters.Book, choice adapters.SeriesInfo, followed []store.CachedSeries) (int, bool) {
	want := bareKey(query)
	var named *adapters.Book
	for i, book := range books {
		if want != "" && bareKey(book.Title) == want && (named == nil || book.Readers > named.Readers) {
			named = &books[i]
		}
	}
	if named == nil || choice.ID != 0 && named.Readers <= choice.Readers() {
		return 0, false
	}
	for _, series := range followed {
		if slices.ContainsFunc(named.Series, func(member adapters.BookSeries) bool { return member.Series.ID == series.ID }) {
			return series.ID, true
		}
	}
	id := named.MostSpecificSeries()
	return id, id != 0 && id != choice.ID
}

// singleBooks is what a search for one Book shows: the most read first, and a
// title by the same author once, as the most read record of it.
func singleBooks(books []adapters.Book, limit int) []adapters.Book {
	books = slices.Clone(books)
	slices.SortStableFunc(books, func(a, b adapters.Book) int { return b.Readers - a.Readers })
	seen := make(map[string]bool)
	kept := books[:0]
	for _, book := range books {
		// Whole names, so two authors who share a surname stay two Books.
		var authors []string
		for _, author := range book.Identity().Authors {
			if person := match.PersonKey(author); person != "" {
				authors = append(authors, person)
			}
		}
		slices.Sort(authors)
		key := findKey(book.Title) + "\x00" + strings.Join(authors, ",")
		if book.Title == "" || seen[key] || !book.English() {
			continue
		}
		seen[key] = true
		kept = append(kept, book)
	}
	return kept[:min(len(kept), limit)]
}

// repeatedTitles lists the titles that stand more than once among a Series'
// Books. A copy matched by title alone cannot say which of them it is, so it
// claims none of them.
func repeatedTitles(books []adapters.SeriesBook) map[string]bool {
	count := make(map[string]int)
	for _, member := range books {
		if !member.Compilation && member.Book.English() {
			count[findKey(member.Book.Title)]++
		}
	}
	repeated := make(map[string]bool)
	for title, n := range count {
		repeated[title] = n > 1
	}
	return repeated
}

func (h *Server) serveFind(w http.ResponseWriter, r *http.Request, cfg config, who reader, services []service) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if !(who.Admin || h.canAsk(who)) || h.series == nil || h.series.source == nil || len(query) < 3 || len(query) > 150 {
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	allowTime(w, 25*time.Second)
	result := findResult{Books: make(map[string]*caseBook)}
	followed, err := h.series.db.Followed(ctx)
	if err != nil {
		send(w, http.StatusServiceUnavailable, "text/plain", []byte("busy"))
		return
	}
	var known []adapters.SeriesInfo
	for _, series := range followed {
		known = append(known, series.SeriesInfo)
	}
	// A Series already followed answers only when the query names it in full;
	// anything looser asks the catalogue, so a wider Series is not shadowed.
	choice, found := adapters.SeriesInfo{}, false
	var books []adapters.Book
	booksAsked := false
	// Book mode looks for single Books only: some Books belong to no Series.
	single := r.URL.Query().Get("book") == "1"
	for _, series := range known {
		if single {
			break
		}
		if want := bareKey(query); bareKey(series.Name) == want || bareKey(caseSeriesName(series.Name)) == want {
			choice, found = series, true
			break
		}
	}
	if !found && !single {
		candidates, err := h.series.source.Search(ctx, query)
		if r.Context().Err() == nil {
			h.series.observerHealth.Record(poll.HardcoverObserver, err)
		}
		if err != nil {
			send(w, http.StatusBadGateway, "text/plain", []byte("the catalogue did not answer"))
			return
		}
		choice, found = bestSeries(query, append(candidates, known...))
		if finder, ok := h.series.source.(bookFinder); ok {
			books, err = catalogueBooks(ctx, finder, query)
			booksAsked = true
			if err != nil && r.Context().Err() == nil {
				poll.LogFailure("search the catalogue for a Book", err)
			}
			if id, named := titleSeries(query, books, choice, followed); named {
				choice, found = adapters.SeriesInfo{ID: id}, true
			}
		}
	}
	// A Reader who may ask for Books finds as an Admin does, and is shown
	// only what is here for them and nothing of the search for a Book.
	b := caseBuilder{h: h, ctx: ctx, now: h.pageNow(), services: services, admin: who.Admin, reading: make(map[int]continueCard),
		access: h.accessFor(ctx, cfg, who), view: caseView{Books: result.Books}}
	if b.reader, err = h.newSeriesReader(ctx, cfg, who); err != nil {
		send(w, http.StatusServiceUnavailable, "text/plain", []byte("busy"))
		return
	}
	if b.admin && h.series.journeySource != "" {
		journeys, canonical, err := h.series.bookJourneys(ctx, followed)
		if err == nil {
			b.reader.journeys = make(map[int][]store.Journey)
			for _, j := range journeys {
				id := canonical[j.ID]
				if id == 0 {
					id = j.Book.HardcoverID
				}
				if id == 0 {
					id, _ = strconv.Atoi(j.Book.ID)
				}
				if id != 0 {
					b.reader.journeys[id] = append(b.reader.journeys[id], j)
				}
			}
		}
	}
	if found {
		series, err := h.series.lookup(ctx, choice.ID, true)
		switch {
		case errors.Is(err, errSeriesLoading):
			result.Loading = true
			sendJSON(w, result)
			return
		case err != nil:
			found = false
		default:
			isFollowed := slices.ContainsFunc(followed, func(entry store.CachedSeries) bool { return entry.ID == series.ID })
			shelf := caseShelf{ID: strconv.Itoa(series.ID), Name: caseSeriesName(series.Name), Style: caseStyle(series.ID), Visit: true}
			of := caseSeriesLength(series)
			b.repeated = repeatedTitles(series.Books)
			for _, member := range series.Books {
				if member.Compilation || !member.Book.English() {
					continue
				}
				b.visiting = !isFollowed
				book := b.member(series, member, of)
				h.shelf.remember(seriesCatalogBook(member, series.SeriesInfo))
				result.Books[book.ID] = book
				shelf.Books = append(shelf.Books, book.ID)
			}
			if len(shelf.Books) > 0 {
				var sample []*caseBook
				for _, id := range shelf.Books {
					sample = append(sample, result.Books[id])
				}
				if name := h.blName(ctx, sample); name != "" {
					shelf.Name = name
				}
				result.Shelf = &shelf
			}
		}
	}
	if result.Shelf == nil {
		if finder, ok := h.series.source.(bookFinder); ok {
			if !booksAsked {
				books, err = catalogueBooks(ctx, finder, query)
				if err != nil && r.Context().Err() == nil {
					poll.LogFailure("search the catalogue for a Book", err)
				}
			}
			books = singleBooks(books, 8)
			b.visiting = true
			titles := make(map[string]int)
			for _, entry := range books {
				titles[findKey(entry.Title)]++
			}
			b.repeated = make(map[string]bool)
			for title, n := range titles {
				b.repeated[title] = n > 1
			}
			for _, entry := range books {
				if entry.Title == "" {
					continue
				}
				identity := entry.Identity()
				key := caseHardcoverID(entry.ID)
				book := &caseBook{ID: key, Title: caseTitle(entry.Title), Author: strings.Join(identity.Authors, ", "),
					Pages: entry.Pages, Variety: caseVariety(entry.Title)}
				if book.Title == "" {
					book.Title = entry.Title
				}
				book.Spine = book.Title
				h.shelf.remember(adapters.CatalogBook{HardcoverID: entry.ID, Title: entry.Title, Authors: identity.Authors, ISBNs: identity.ISBNs, ASINs: identity.ASINs})
				b.fill(book, entry.ID)
				if book.Ebook != caseHave && book.Audio != caseHave {
					book.Soon = caseSoon(entry.ReleaseDate, b.now)
				}
				result.Books[key] = book
				result.Hits = append(result.Hits, key)
			}
		}
	}
	sendJSON(w, result)
}
