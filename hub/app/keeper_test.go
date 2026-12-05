package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/store"
)

type fixedClock struct{ now time.Time }

func (c *fixedClock) Now() time.Time                       { return c.now }
func (c *fixedClock) After(time.Duration) <-chan time.Time { return nil }

// fakeLazy is a LazyLibrarian that records every write it is sent.
type fakeLazy struct {
	*httptest.Server
	mu       sync.Mutex
	writes   []string
	reads    map[string]int
	authors  []adapters.LazyAuthor
	wanted   []map[string]string // getAllBooks rows with a Wanted ebook
	filed    map[string]string   // BookID to AuthorID
	history  []map[string]string // getHistory rows
	results  map[string][]string // search text to result names, each with an optional "##size"
	known    map[string]string   // author name to the findAuthorID reply
	alias    map[string]string   // author name to the existing author addAuthor resolves it to
	noPause  bool                // pauseAuthor replies OK and changes nothing
	rejected map[string]bool     // commands that reply with an error text
	lost     map[string]bool     // commands that take effect and then reply with a server error
	garbled  map[string]bool     // commands that reply with text that is not JSON
	delay    time.Duration       // time each write takes
}

func newFakeLazy(t *testing.T) *fakeLazy {
	t.Helper()
	f := &fakeLazy{reads: make(map[string]int), filed: make(map[string]string),
		results: make(map[string][]string), rejected: make(map[string]bool), known: make(map[string]string),
		alias: make(map[string]string), lost: make(map[string]bool), garbled: make(map[string]bool)}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		q := r.URL.Query()
		command, id := q.Get("cmd"), q.Get("id")
		if r.Method != http.MethodGet || r.URL.Path != "/api" || q.Get("apikey") != "test-key" {
			t.Errorf("unexpected LazyLibrarian request: %s %s", r.Method, r.URL.Path)
		}
		if f.rejected[command] {
			f.writes = append(f.writes, command+" rejected")
			fmt.Fprint(w, "Invalid request")
			return
		}
		if f.garbled[command] {
			f.reads[command]++
			fmt.Fprint(w, "<html><body>Search failed</body></html>")
			return
		}
		switch command {
		case "addAuthor", "pauseAuthor", "moveBook", "searchBook", "unqueueBook", "queueBook":
			time.Sleep(f.delay)
		}
		if f.lost[command] {
			// The command still takes effect below. Only the reply is lost.
			w.WriteHeader(http.StatusBadGateway)
		}
		switch command {
		case "getAllBooks":
			f.reads[command]++
			books := []map[string]string{}
			if q.Get("status") == "Wanted" {
				books = f.wanted
			}
			json.NewEncoder(w).Encode(books)
		case "getBook":
			fmt.Fprint(w, "{}")
		case "getIndex":
			f.reads[command]++
			json.NewEncoder(w).Encode(f.authors)
		case "getWanted":
			f.reads[command]++
			books := []map[string]string{}
			for book, author := range f.filed {
				books = append(books, map[string]string{"BookID": book, "AuthorID": author})
			}
			json.NewEncoder(w).Encode(books)
		case "getHistory":
			f.reads[command]++
			json.NewEncoder(w).Encode(append([]map[string]string{}, f.history...))
		case "searchItem":
			f.reads[command]++
			results := []map[string]string{}
			for _, entry := range f.results[q.Get("item")] {
				name, size, _ := strings.Cut(entry, "##")
				results = append(results, map[string]string{"title": name, "provider": "fixture", "mode": "direct", "size": size})
			}
			json.NewEncoder(w).Encode(results)
		case "findAuthorID":
			f.reads[command]++
			reply, found := f.known[q.Get("name")]
			if !found {
				reply = "{}"
			}
			fmt.Fprint(w, reply)
		case "addAuthor":
			if existing, found := f.alias[q.Get("name")]; found {
				f.writes = append(f.writes, command+" "+q.Get("name"))
				json.NewEncoder(w).Encode([]any{"Existing Author", existing, false})
				return
			}
			added := fmt.Sprintf("added-%d", len(f.authors))
			f.authors = append(f.authors, adapters.LazyAuthor{ID: added, Name: q.Get("name"), Status: "Active"})
			f.writes = append(f.writes, command+" "+q.Get("name"))
			json.NewEncoder(w).Encode([]any{q.Get("name"), added, true})
		case "pauseAuthor":
			for i := range f.authors {
				if f.authors[i].ID == id && !f.noPause {
					f.authors[i].Status = "Paused"
				}
			}
			f.writes = append(f.writes, command+" "+id)
			fmt.Fprint(w, "OK")
		case "moveBook":
			f.filed[id] = q.Get("toid")
			f.writes = append(f.writes, command+" "+id+" "+q.Get("toid"))
			fmt.Fprint(w, "Moved book "+id)
		case "searchBook", "unqueueBook", "queueBook":
			f.writes = append(f.writes, command+" "+id+" "+q.Get("type"))
			fmt.Fprint(w, "OK")
		case "addBook":
			f.writes = append(f.writes, command+" "+id)
			fmt.Fprint(w, "OK")
		default:
			t.Errorf("unexpected LazyLibrarian command %q", command)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeLazy) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.writes)
}

func (f *fakeLazy) read(command string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[command]
}

func setupKeeper(t *testing.T, mode string) (*Server, *store.Store, *fakeLazy, *fixedClock) {
	t.Helper()
	h, db := setupSeries(t)
	clock := &fixedClock{now: journeyTestTime}
	lazy := newFakeLazy(t)
	var err error
	h.series.lazy, err = adapters.NewLazyLibrarian(lazy.URL, "test-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.series.clock = clock
	h.series.journeySource = sourceFingerprint(lazy.URL)
	h.series.keeper = KeeperOptions{Mode: mode}.withDefaults()
	return h, db, lazy, clock
}

// captureLog collects the log lines of one test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(original) })
	return &output
}

func wantedBook(id, format, title, author string) adapters.WantedBook {
	return adapters.WantedBook{Format: format, State: "wanted",
		Book: adapters.CatalogBook{ID: id, Title: title, Authors: []string{author}}}
}

func keeperDecisions(t *testing.T, h *Server) map[store.KeeperKey]store.KeeperDecision {
	t.Helper()
	decisions, err := h.series.db.KeeperDecisions(t.Context(), h.series.journeySource)
	if err != nil {
		t.Fatal(err)
	}
	return decisions
}

func assertDecision(t *testing.T, h *Server, book, format, action, mode, outcome, reason string) store.KeeperDecision {
	t.Helper()
	d, found := keeperDecisions(t, h)[store.KeeperKey{BookID: book, Format: format, Action: action}]
	if !found || d.Mode != mode || d.Outcome != outcome || d.Reason != reason {
		t.Errorf("%s decision for %s %s = %+v, want %s %s %s", action, book, format, d, mode, outcome, reason)
	}
	return d
}

func assertWrites(t *testing.T, lazy *fakeLazy, want ...string) {
	t.Helper()
	if got := lazy.sent(); !slices.Equal(got, want) {
		t.Errorf("LazyLibrarian writes = %q, want %q", got, want)
	}
}

// libraryCatalog registers a library whose catalogue the Match refresh loads.
func libraryCatalog(h *Server, id string, books ...adapters.CatalogBook) {
	h.series.catalogs = append(h.series.catalogs, seriesCatalog{id: id,
		fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
			for _, book := range books {
				emit(book)
			}
			return nil
		}})
}

func refreshLibraries(t *testing.T, h *Server, clock *fixedClock) {
	t.Helper()
	if err := h.series.refresh(t.Context(), func() time.Time { return clock.now }, map[int]time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func heldFixture(t *testing.T, mode string) (*Server, *fakeLazy, *fixedClock, []adapters.WantedBook) {
	t.Helper()
	h, db, lazy, clock := setupKeeper(t, mode)
	libraryCatalog(h, grimmoryID,
		adapters.CatalogBook{ID: "7", Title: "A Different Printing", Authors: []string{"Mira Calloway"}, ISBNs: []string{"9780000000019"}, Ebook: "owned"},
		adapters.CatalogBook{ID: "8", Title: "Salt and Cinder", Authors: []string{"Tobias Wren"}, Ebook: "owned"})
	libraryCatalog(h, absID,
		adapters.CatalogBook{ID: "fixture-audio", Title: "Salt and Cinder", Authors: []string{"Wren, Tobias"}, Audiobook: "owned"},
		adapters.CatalogBook{ID: "fixture-anthology", Title: "Twelve Tales of the Tideway",
			Authors: []string{"Odile Marsh", "Ines Hartwell", "Corin Vale"}, Audiobook: "owned"})
	isbn := wantedBook("book-isbn", "ebook", "The Lantern Keeper's Daughter", "Mira Calloway")
	isbn.Book.ISBNs = []string{"9780000000019"}
	wanted := []adapters.WantedBook{
		isbn,
		wantedBook("book-audio", "audiobook", "Salt and Cinder", "Tobias Wren"),
		wantedBook("book-anthology", "audiobook", "Twelve Tales of the Tideway", "Various"),
		// Neither a generic title nor an author the copy does not list is evidence.
		wantedBook("book-generic", "audiobook", "Collected Stories", "Various"),
		wantedBook("book-stranger", "audiobook", "Twelve Tales of the Tideway", "Jonas Pell"),
		// The library holds this title as an ebook only, and by another author as audio.
		wantedBook("book-other", "audiobook", "The Lantern Keeper's Daughter", "Mira Calloway"),
		wantedBook("book-missing", "ebook", "Salt and Cinder", "Jonas Pell"),
	}
	saveWantedBooks(t, db, clock.now, h.series.journeySource, wanted...)
	return h, lazy, clock, wanted
}

func TestKeeperAlreadyHeldByMode(t *testing.T) {
	held := []struct{ book, format, reason, kind string }{
		{"book-isbn", "ebook", "isbn_asin", "eBook"},
		{"book-audio", "audiobook", "title_author", "AudioBook"},
		{"book-anthology", "audiobook", "title_contributors", "AudioBook"},
	}
	t.Run("off", func(t *testing.T) {
		h, lazy, clock, wanted := heldFixture(t, KeeperOff)
		refreshLibraries(t, h, clock)
		h.series.keep(t.Context(), wanted)
		if len(keeperDecisions(t, h)) != 0 || len(lazy.sent()) != 0 {
			t.Errorf("the Keeper ran while off: %v", lazy.sent())
		}
	})
	t.Run("observe writes nothing", func(t *testing.T) {
		h, lazy, clock, wanted := heldFixture(t, KeeperObserve)
		var output bytes.Buffer
		original := log.Writer()
		log.SetOutput(&output)
		t.Cleanup(func() { log.SetOutput(original) })
		h.series.keep(t.Context(), wanted)
		if len(keeperDecisions(t, h)) != 0 {
			t.Error("the Keeper decided before the library catalogues loaded")
		}
		refreshLibraries(t, h, clock)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		for _, tc := range held {
			assertDecision(t, h, tc.book, tc.format, keeperHeld, KeeperObserve, keeperObserved, tc.reason)
		}
		if len(keeperDecisions(t, h)) != len(held) {
			t.Errorf("decisions = %+v", keeperDecisions(t, h))
		}
		assertWrites(t, lazy)
		logged := output.String()
		if strings.Count(logged, "keeper action=already_held") != len(held) || !strings.Contains(logged, "mode=observe outcome=observed") ||
			strings.Contains(logged, "test-key") || strings.Contains(logged, lazy.URL) || strings.Contains(logged, "Salt and Cinder") {
			t.Errorf("keeper log = %q", logged)
		}

		// Switching to act carries out what was observed.
		h.series.keeper.Mode = KeeperAct
		h.series.keep(t.Context(), wanted)
		if len(lazy.sent()) != len(held) {
			t.Errorf("writes after switching to act = %q", lazy.sent())
		}
		assertDecision(t, h, "book-isbn", "ebook", keeperHeld, KeeperAct, keeperDone, "isbn_asin")
	})
	t.Run("act is idempotent across restarts", func(t *testing.T) {
		h, lazy, clock, wanted := heldFixture(t, KeeperAct)
		refreshLibraries(t, h, clock)
		h.series.keep(t.Context(), wanted)
		var want []string
		for _, tc := range held {
			d := assertDecision(t, h, tc.book, tc.format, keeperHeld, KeeperAct, keeperDone, tc.reason)
			if d.Title == "" || !strings.HasPrefix(d.Detail, "copy=") || d.Attempts != 1 || !d.CreatedAt.Equal(clock.now) {
				t.Errorf("decision = %+v", d)
			}
			want = append(want, "unqueueBook "+tc.book+" "+tc.kind)
		}
		assertWrites(t, lazy, want...)

		clock.now = clock.now.Add(time.Hour)
		h.series.keep(t.Context(), wanted)
		// A restart keeps the database and loses the catalogues held in memory.
		h.series.shelves = nil
		refreshLibraries(t, h, clock)
		h.series.keep(t.Context(), wanted)
		assertWrites(t, lazy, want...)
		if d := keeperDecisions(t, h)[store.KeeperKey{BookID: "book-isbn", Format: "ebook", Action: keeperHeld}]; !d.UpdatedAt.Equal(journeyTestTime) {
			t.Errorf("a settled decision was rewritten: %+v", d)
		}
	})
	t.Run("a Match the hub already has", func(t *testing.T) {
		h, db, lazy, clock := setupKeeper(t, KeeperAct)
		if err := db.ReplaceMatchResults(t.Context(), absID, []store.BookMatch{
			{BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: "isbn_asin"}}, nil, nil, clock.now); err != nil {
			t.Fatal(err)
		}
		book := wantedBook("book-oz", "audiobook", "The Wonderful Wizard of Oz", "L. Frank Baum")
		book.Book.HardcoverID = 101
		ebook := book
		ebook.Format = "ebook"
		h.series.keep(t.Context(), []adapters.WantedBook{book, ebook})
		d := assertDecision(t, h, "book-oz", "audiobook", keeperHeld, KeeperAct, keeperDone, "matched_copy")
		if d.Detail != "copy=abs:oz-audio" {
			t.Errorf("detail = %q", d.Detail)
		}
		assertWrites(t, lazy, "unqueueBook book-oz AudioBook")
	})
	// A Match counts only when both the wanted record and the library copy
	// were matched to the Book on an identifier.
	for name, tc := range map[string]struct {
		copy, wanted string
		hardcover    int
		held         bool
	}{
		"copy matched on title and author":             {match.TitleAuthor, match.Hardcover, 0, false},
		"copy matched on a normalised title":           {match.NormalizedTitleAuthor, match.Hardcover, 101, false},
		"copy accepted by the model":                   {match.ModelAccepted, match.Hardcover, 101, false},
		"wanted record matched on title and author":    {match.Edition, match.TitleAuthor, 0, false},
		"wanted record matched on an identifier":       {match.Edition, match.Edition, 0, true},
		"wanted record names the Book, copy confirmed": {match.Confirmed, match.TitleAuthor, 101, true},
	} {
		t.Run(name, func(t *testing.T) {
			h, db, lazy, clock := setupKeeper(t, KeeperAct)
			for source, item := range map[string]store.BookMatch{
				absID:           {BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: tc.copy},
				lazyLibrarianID: {BookID: 101, ItemID: "book-oz", Provenance: tc.wanted},
			} {
				if err := db.ReplaceMatchResults(t.Context(), source, []store.BookMatch{item}, nil, nil, clock.now); err != nil {
					t.Fatal(err)
				}
			}
			book := wantedBook("book-oz", "audiobook", "The Wonderful Wizard of Oz", "L. Frank Baum")
			book.Book.HardcoverID = tc.hardcover
			h.series.keep(t.Context(), []adapters.WantedBook{book})
			if _, found := keeperDecisions(t, h)[store.KeeperKey{BookID: "book-oz", Format: "audiobook", Action: keeperHeld}]; found != tc.held {
				t.Errorf("held = %v, want %v; writes %q", found, tc.held, lazy.sent())
			}
		})
	}
	t.Run("a Match does not stand in for a missing catalogue", func(t *testing.T) {
		h, db, lazy, clock := setupKeeper(t, KeeperAct)
		libraryCatalog(h, absID)
		if err := db.ReplaceMatchResults(t.Context(), absID, []store.BookMatch{
			{BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: "isbn_asin"}}, nil, nil, clock.now); err != nil {
			t.Fatal(err)
		}
		book := wantedBook("book-oz", "audiobook", "The Wonderful Wizard of Oz", "L. Frank Baum")
		book.Book.HardcoverID = 101
		// The library has not loaded since the hub started, so the row may be old.
		h.series.keep(t.Context(), []adapters.WantedBook{book})
		if len(keeperDecisions(t, h)) != 0 || len(lazy.sent()) != 0 {
			t.Errorf("the Keeper trusted a stored Match: %q", lazy.sent())
		}
	})
}

// answerMatch stores an Admin's answer about a library copy.
func answerMatch(t *testing.T, db *store.Store, source, item string, bookID int, confirmed bool, now time.Time) {
	t.Helper()
	proposal := store.MatchProposal{BookMatch: store.BookMatch{BookID: bookID, Source: source, ItemID: item}, Title: "Fixture copy"}
	if err := db.SaveMatchResults(t.Context(), source, store.MatchResults{Proposals: []store.MatchProposal{proposal}, Evaluated: []int{bookID}}, now); err != nil {
		t.Fatal(err)
	}
	if err := db.AnswerMatch(t.Context(), source, item, bookID, "test-admin", confirmed, now); err != nil {
		t.Fatal(err)
	}
}

func TestKeeperHeldRespectsAnAdminsAnswers(t *testing.T) {
	h, lazy, clock, wanted := heldFixture(t, KeeperAct)
	db := h.series.db
	refreshLibraries(t, h, clock)
	// The Admin said the library copy is not this Book.
	wanted[1].Book.HardcoverID = 301
	answerMatch(t, db, absID, "fixture-audio", 301, false, clock.now)
	// The Admin said the copy with the same ISBN is another Book.
	wanted[0].Book.HardcoverID = 302
	answerMatch(t, db, grimmoryID, "7", 999, true, clock.now)
	h.series.keep(t.Context(), wanted)
	decisions := keeperDecisions(t, h)
	for _, book := range []string{"book-isbn", "book-audio"} {
		for key := range decisions {
			if key.BookID == book && key.Action == keeperHeld {
				t.Errorf("%s was unqueued against an Admin's answer: %+v", book, decisions[key])
			}
		}
	}
	// A copy nobody answered about still counts.
	assertDecision(t, h, "book-anthology", "audiobook", keeperHeld, KeeperAct, keeperDone, "title_contributors")
	assertWrites(t, lazy, "unqueueBook book-anthology AudioBook")
}

func TestKeeperLeavesAWantThisRequestAlone(t *testing.T) {
	for origin, held := range map[string]bool{store.WantedByAdmin: false, store.WantedByKeeper: true, "": true} {
		t.Run("origin "+origin, func(t *testing.T) {
			h, lazy, clock, _ := heldFixture(t, KeeperAct)
			refreshLibraries(t, h, clock)
			// The library holds this ebook already.
			again := wantedBook("book-again", "ebook", "Salt and Cinder", "Tobias Wren")
			if origin != "" {
				if err := h.series.db.RecordWanted(t.Context(), h.series.journeySource, again, origin, clock.now); err != nil {
					t.Fatal(err)
				}
			}
			saveWantedBooks(t, h.series.db, clock.now, h.series.journeySource, again)
			h.series.keep(t.Context(), []adapters.WantedBook{again})
			if _, found := keeperDecisions(t, h)[store.KeeperKey{BookID: "book-again", Format: "ebook", Action: keeperHeld}]; found != held {
				t.Errorf("already_held = %v, want %v", found, held)
			}
			if held != (len(lazy.sent()) == 1) {
				t.Errorf("writes = %q", lazy.sent())
			}
		})
	}
}

func TestKeeperRetriesAFailedUnqueue(t *testing.T) {
	h, lazy, clock, wanted := heldFixture(t, KeeperAct)
	refreshLibraries(t, h, clock)
	wanted = wanted[:1]
	lazy.rejected["unqueueBook"] = true
	for range keeperAttempts + 2 {
		h.series.keep(t.Context(), wanted)
	}
	d := assertDecision(t, h, "book-isbn", "ebook", keeperHeld, KeeperAct, keeperError, "isbn_asin")
	if d.Attempts != keeperAttempts || !strings.Contains(d.Detail, "unqueue=command_rejected") || len(lazy.sent()) != keeperAttempts {
		t.Errorf("decision = %+v after %q", d, lazy.sent())
	}
}

// manyHeld returns Wanted ebooks the library holds by ISBN.
func manyHeld(t *testing.T, mode string, count int) (*Server, *fakeLazy, []adapters.WantedBook) {
	t.Helper()
	h, db, lazy, clock := setupKeeper(t, mode)
	var copies []adapters.CatalogBook
	var wanted []adapters.WantedBook
	for i := range count {
		isbn := fmt.Sprintf("97800000001%02d", i)
		copies = append(copies, adapters.CatalogBook{ID: fmt.Sprint(i), Title: fmt.Sprintf("Harbour Lights Volume %d", i), ISBNs: []string{isbn}, Ebook: "owned"})
		book := wantedBook(fmt.Sprintf("book-%d", i), "ebook", fmt.Sprintf("Harbour Lights Volume %d", i), "Jonas Pell")
		book.Book.ISBNs = []string{isbn}
		wanted = append(wanted, book)
	}
	libraryCatalog(h, grimmoryID, copies...)
	saveWantedBooks(t, db, clock.now, h.series.journeySource, wanted...)
	refreshLibraries(t, h, clock)
	return h, lazy, wanted
}

func TestKeeperLimitsTheWritesOfOnePass(t *testing.T) {
	t.Run("a pass sends a few writes and the next continues", func(t *testing.T) {
		h, lazy, wanted := manyHeld(t, KeeperAct, keeperWrites+2)
		logged := captureLog(t)
		for pass, want := range []int{keeperWrites, keeperWrites + 2, keeperWrites + 2} {
			h.series.keep(t.Context(), wanted)
			if got := len(lazy.sent()); got != want {
				t.Fatalf("pass %d: %d writes, want %d: %q", pass+1, got, want, lazy.sent())
			}
		}
		for _, book := range wanted {
			assertDecision(t, h, book.Book.ID, "ebook", keeperHeld, KeeperAct, keeperDone, "isbn_asin")
		}
		if strings.Count(logged.String(), "keeper pass deferred work reason=write_limit writes=5") != 1 {
			t.Errorf("log = %q", logged.String())
		}
	})
	t.Run("observe is not limited, because it writes nothing", func(t *testing.T) {
		h, lazy, wanted := manyHeld(t, KeeperObserve, keeperWrites+2)
		h.series.keep(t.Context(), wanted)
		if len(keeperDecisions(t, h)) != len(wanted) || len(lazy.sent()) != 0 {
			t.Errorf("decisions = %d, writes = %q", len(keeperDecisions(t, h)), lazy.sent())
		}
	})
	t.Run("a refile starts only with room for all its writes", func(t *testing.T) {
		h, lazy, wanted := manyHeld(t, KeeperAct, 2)
		const title = "Twelve Tales of the Tideway"
		lazy.authors = []adapters.LazyAuthor{{ID: "author-pell", Name: "Jonas Pell", Status: "Active"}}
		lazy.filed["book-tales"] = "author-pell"
		lazy.results[title] = variousResults
		wanted = append(wanted, wantedBook("book-tales", "ebook", title, "Jonas Pell"))
		saveWantedBooks(t, h.series.db, journeyTestTime, h.series.journeySource, wanted...)
		clock := h.series.clock.(*fixedClock)
		clock.now = clock.now.Add(2 * time.Hour)
		refreshLibraries(t, h, clock)
		h.series.keeper.RefileAfter = time.Hour
		h.series.keep(t.Context(), wanted)
		// Two unqueues leave room for three writes. Adding an author takes four.
		assertWrites(t, lazy, "unqueueBook book-0 eBook", "unqueueBook book-1 eBook")
		if lazy.read("searchItem") != 0 {
			t.Error("the source was searched for a refile that could not start")
		}
		h.series.keep(t.Context(), wanted)
		assertWrites(t, lazy, "unqueueBook book-0 eBook", "unqueueBook book-1 eBook",
			"addAuthor Various", "pauseAuthor added-1", "moveBook book-tales added-1", "searchBook book-tales eBook")
	})
	t.Run("a pass that runs out of time starts nothing new", func(t *testing.T) {
		h, lazy, wanted := manyHeld(t, KeeperAct, 3)
		logged := captureLog(t)
		lazy.delay = 60 * time.Millisecond
		h.series.keeperPassTime = 20 * time.Millisecond
		for pass := 1; pass <= 3; pass++ {
			h.series.keep(t.Context(), wanted)
			// The write in flight finishes. The next one waits for the next pass.
			if got := len(lazy.sent()); got != pass {
				t.Fatalf("pass %d: %d writes: %q", pass, got, lazy.sent())
			}
		}
		for _, book := range wanted {
			assertDecision(t, h, book.Book.ID, "ebook", keeperHeld, KeeperAct, keeperDone, "isbn_asin")
		}
		if !strings.Contains(logged.String(), "keeper pass deferred work reason=time_limit") {
			t.Errorf("log = %q", logged.String())
		}
	})
}

func refileFixture(t *testing.T, mode string, results ...string) (*Server, *store.Store, *fakeLazy, *fixedClock, []adapters.WantedBook) {
	t.Helper()
	h, db, lazy, clock := setupKeeper(t, mode)
	const title = "Twelve Tales of the Tideway"
	lazy.authors = []adapters.LazyAuthor{
		{ID: "author-pell", Name: "Jonas Pell", Status: "Active"},
		{ID: "author-wren", Name: "Tobias Wren", Status: "Active"},
	}
	lazy.filed["book-tales"] = "author-pell"
	lazy.results[title] = results
	wanted := []adapters.WantedBook{
		wantedBook("book-tales", "ebook", title, "Jonas Pell"),
		// Refiling is for ebooks only.
		wantedBook("book-tales", "audiobook", title, "Jonas Pell"),
	}
	saveWantedBooks(t, db, clock.now, h.series.journeySource, wanted...)
	return h, db, lazy, clock, wanted
}

var variousResults = []string{
	"Various Twelve Tales of the Tideway.epub",
	"Various Authors - Twelve Tales of the Tideway (retail).mobi",
	"Odile Marsh, Ines Hartwell & Corin Vale Twelve Tales of the Tideway.epub",
	"Various Twelve Tales of the Tideway.m4b",
	"Various Twelve Tales of the Tideway Volume Two.epub",
}

func TestKeeperRefileAuthor(t *testing.T) {
	t.Run("waits for the configured age", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		clock.now = clock.now.Add(DefaultKeeperRefileAfter)
		h.series.keep(t.Context(), wanted)
		if len(keeperDecisions(t, h)) != 0 || lazy.read("searchItem")+lazy.read("getHistory") != 0 {
			t.Error("the Keeper refiled a Book that was not old enough")
		}
	})
	t.Run("observe writes nothing", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperObserve, variousResults...)
		clock.now = clock.now.Add(7 * time.Hour)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperObserve, keeperObserved, "various")
		if d.Detail != "results=5 matched=3 from=author-pell add_author=true" {
			t.Errorf("detail = %q", d.Detail)
		}
		assertWrites(t, lazy)
		if lazy.read("searchItem") != 1 || lazy.read("findAuthorID") != 0 || len(keeperDecisions(t, h)) != 1 {
			t.Errorf("an observed decision was evaluated %d times", lazy.read("searchItem"))
		}
	})
	t.Run("act adds Various paused, moves and searches", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		clock.now = clock.now.Add(7 * time.Hour)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperDone, "various")
		if d.Detail != "results=5 matched=3 from=author-pell adding=Various added=added-2 paused=added-2 to=added-2" {
			t.Errorf("detail = %q", d.Detail)
		}
		assertWrites(t, lazy, "addAuthor Various", "pauseAuthor added-2", "moveBook book-tales added-2", "searchBook book-tales eBook")
		if added := lazy.authors[2]; added.Name != "Various" || !added.Paused() {
			t.Errorf("added author = %+v", added)
		}
	})
	t.Run("an author that is not paused stops the move and is paused later", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		logged := captureLog(t)
		lazy.noPause = true
		clock.now = clock.now.Add(7 * time.Hour)
		for range 3 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "author_not_paused")
		if !strings.Contains(d.Detail, "from=author-pell adding=Various added=added-2") || strings.Contains(d.Detail, "paused=") {
			t.Errorf("detail = %q", d.Detail)
		}
		// Every pass asks again until the index shows the author Paused.
		assertWrites(t, lazy, "addAuthor Various", "pauseAuthor added-2", "pauseAuthor added-2", "pauseAuthor added-2")
		if lazy.filed["book-tales"] != "author-pell" || strings.Contains(logged.String(), "action=pause_author") {
			t.Errorf("the Book moved to an active author, or a pause was reported: %q", logged.String())
		}
		lazy.noPause = false
		for range 3 {
			h.series.keep(t.Context(), wanted)
		}
		d = assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "interrupted")
		if !strings.HasSuffix(d.Detail, "added=added-2 paused=added-2") {
			t.Errorf("detail = %q", d.Detail)
		}
		pause := assertDecision(t, h, "book-tales", "ebook", keeperPause, KeeperAct, keeperDone, "recovered")
		if pause.Detail != "author=added-2" || pause.Title == "" {
			t.Errorf("pause decision = %+v", pause)
		}
		assertWrites(t, lazy, "addAuthor Various", "pauseAuthor added-2", "pauseAuthor added-2", "pauseAuthor added-2", "pauseAuthor added-2")
		if !lazy.authors[2].Paused() || lazy.filed["book-tales"] != "author-pell" {
			t.Errorf("authors = %+v, filed under %s", lazy.authors, lazy.filed["book-tales"])
		}
		if got := strings.Count(logged.String(), "keeper action=pause_author format=ebook mode=act outcome=done reason=recovered"); got != 1 {
			t.Errorf("recovery logged %d lines: %q", got, logged.String())
		}
	})
	t.Run("a rejected pause stops the move", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		lazy.rejected["pauseAuthor"] = true
		clock.now = clock.now.Add(7 * time.Hour)
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "author_not_paused")
		assertWrites(t, lazy, "addAuthor Various", "pauseAuthor rejected")
		h.series.keep(t.Context(), wanted)
		assertWrites(t, lazy, "addAuthor Various", "pauseAuthor rejected", "pauseAuthor rejected")
	})
	t.Run("an existing author is used as it is", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct,
			"Tobias Wren Twelve Tales of the Tideway.epub",
			"tobias wren - Twelve Tales of the Tideway [2021].azw3",
			"Various Twelve Tales of the Tideway.epub")
		// LazyLibrarian spells the name another way.
		lazy.authors[1].Name = "WREN,  Tobias"
		clock.now = clock.now.Add(7 * time.Hour)
		h.series.keep(t.Context(), wanted)
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperDone, "listed_author")
		if d.Detail != "results=3 matched=3 from=author-pell to=author-wren" {
			t.Errorf("detail = %q", d.Detail)
		}
		assertWrites(t, lazy, "moveBook book-tales author-wren", "searchBook book-tales eBook")
		if lazy.authors[1].Status != "Active" || lazy.read("findAuthorID") != 0 || len(lazy.authors) != 2 {
			t.Errorf("the existing author changed: %+v", lazy.authors)
		}
	})
	t.Run("a name LazyLibrarian resolves to an author it has is not paused or used", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		lazy.alias["Various"] = "author-wren"
		clock.now = clock.now.Add(7 * time.Hour)
		for range 3 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperNoRoute, "author_exists")
		if d.Detail != "results=5 matched=3 from=author-pell existing=author-wren" {
			t.Errorf("detail = %q", d.Detail)
		}
		assertWrites(t, lazy, "addAuthor Various")
		if lazy.authors[1].Status != "Active" || lazy.filed["book-tales"] != "author-pell" || len(keeperDecisions(t, h)) != 1 {
			t.Errorf("authors = %+v, decisions = %+v", lazy.authors, keeperDecisions(t, h))
		}
	})
	t.Run("two authors with the name leave no route", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct,
			"Tobias Wren Twelve Tales of the Tideway.epub", "Tobias Wren Twelve Tales of the Tideway.mobi")
		lazy.authors = append(lazy.authors, adapters.LazyAuthor{ID: "author-wren-2", Name: "Wren, Tobias", Status: "Active"})
		clock.now = clock.now.Add(7 * time.Hour)
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperNoRoute, "ambiguous_author")
		assertWrites(t, lazy)
	})
	t.Run("an interrupted refile pauses its author and stops", func(t *testing.T) {
		h, db, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		lazy.authors = append(lazy.authors, adapters.LazyAuthor{ID: "added-2", Name: "Various", Status: "Active"})
		// The hub stopped after LazyLibrarian added the author.
		if err := db.RecordKeeperDecision(t.Context(), h.series.journeySource, store.KeeperDecision{
			BookID: "book-tales", Format: "ebook", Action: keeperRefile, Title: "Twelve Tales of the Tideway", Reason: "various",
			Mode: KeeperAct, Outcome: keeperStarted, Detail: "results=5 matched=3 from=author-pell added=added-2",
		}, clock.now); err != nil {
			t.Fatal(err)
		}
		clock.now = clock.now.Add(7 * time.Hour)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "interrupted")
		assertWrites(t, lazy, "pauseAuthor added-2")
		if !lazy.authors[2].Paused() || lazy.filed["book-tales"] != "author-pell" {
			t.Errorf("authors = %+v", lazy.authors)
		}
	})
	t.Run("a rejected move is not repeated", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct,
			"Tobias Wren Twelve Tales of the Tideway.epub", "Tobias Wren Twelve Tales of the Tideway.mobi")
		lazy.rejected["moveBook"] = true
		clock.now = clock.now.Add(7 * time.Hour)
		for range 3 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "listed_author")
		if !strings.HasSuffix(d.Detail, "move=command_rejected") {
			t.Errorf("detail = %q", d.Detail)
		}
		assertWrites(t, lazy, "moveBook rejected")
	})
	for name, tc := range map[string]struct {
		results []string
		reason  string
	}{
		"results disagree":              {[]string{"Tobias Wren Twelve Tales of the Tideway.epub", "Odile Marsh Twelve Tales of the Tideway.epub"}, "no_agreement"},
		"results agree with the record": {[]string{"Jonas Pell Twelve Tales of the Tideway.epub", "Jonas Pell Twelve Tales of the Tideway.mobi"}, "current_author_listed"},
		"one result under the record": {[]string{"Tobias Wren Twelve Tales of the Tideway.epub", "Tobias Wren Twelve Tales of the Tideway.mobi",
			"Pell, Jonas - Twelve Tales of the Tideway.epub"}, "current_author_listed"},
		"one upload listed twice":         {[]string{"Tobias Wren Twelve Tales of the Tideway.epub##4096", "Tobias Wren Twelve Tales of the Tideway.epub##4096"}, "no_agreement"},
		"a longer title":                  {[]string{"Tobias Wren - Twelve Tales of the Tideway - The Second Dozen.epub##1", "Tobias Wren - Twelve Tales of the Tideway - The Second Dozen.epub##2"}, "no_results"},
		"a Series joined with of":         {[]string{"Wheel of Tides - Twelve Tales of the Tideway.epub##1", "Wheel of Tides - Twelve Tales of the Tideway.epub##2"}, "no_agreement"},
		"an uploader's tag":               {[]string{"Retail eBooks - Twelve Tales of the Tideway.epub##1", "Retail eBooks - Twelve Tales of the Tideway.epub##2"}, "no_agreement"},
		"the Series the hub knows":        {[]string{"Corin Deepwater - Twelve Tales of the Tideway.epub##1", "Corin Deepwater - Twelve Tales of the Tideway.epub##2"}, "no_agreement"},
		"a name no source knows":          {[]string{"Dragon Riders - Twelve Tales of the Tideway.epub##1", "Dragon Riders - Twelve Tales of the Tideway.epub##2"}, "author_unconfirmed"},
		"a name that is another author's": {[]string{"Odile Marsh - Twelve Tales of the Tideway.epub##1", "Odile Marsh - Twelve Tales of the Tideway.epub##2"}, "author_unconfirmed"},
		"only another Book":               {[]string{"Various Twelve Tales of the Tideway Volume Two.epub", "Various Tales of the Tideway.epub"}, "no_results"},
		"nothing found":                   {nil, "no_results"},
	} {
		t.Run(name, func(t *testing.T) {
			h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, tc.results...)
			wanted[0].Book.Series = []adapters.BookPosition{{Series: "Corin Deepwater"}}
			// The information source knows this name as somebody else.
			lazy.known["Odile Marsh"] = `{"authorid": "fixture-9", "authorlink": "https://books.example.org/authors/odile-marshall"}`
			clock.now = clock.now.Add(7 * time.Hour)
			for range 2 {
				h.series.keep(t.Context(), wanted)
			}
			assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperNoRoute, tc.reason)
			assertWrites(t, lazy)
			if lazy.read("searchItem") != 1 || lazy.read("findAuthorID") > 1 || (lazy.read("findAuthorID") == 1) != (tc.reason == "author_unconfirmed") {
				t.Errorf("source searched %d times, author looked up %d times", lazy.read("searchItem"), lazy.read("findAuthorID"))
			}
		})
	}
	t.Run("an earlier download attempt rules refiling out", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		lazy.history = []map[string]string{
			{"BookID": "book-tales", "AuxInfo": "eBook", "Status": "Failed"},
			{"BookID": "book-tales", "AuxInfo": "eBook", "Status": "Snatched"},
		}
		clock.now = clock.now.Add(7 * time.Hour)
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperNoRoute, "found_before")
		assertWrites(t, lazy)
		if lazy.read("searchItem") != 0 {
			t.Error("the source was searched for a Book LazyLibrarian had found before")
		}
	})
	t.Run("a failed attempt alone does not", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperObserve, variousResults...)
		lazy.history = []map[string]string{
			{"BookID": "book-tales", "AuxInfo": "eBook", "Status": "Failed"},
			{"BookID": "book-tales", "AuxInfo": "AudioBook", "Status": "Processed"},
		}
		clock.now = clock.now.Add(7 * time.Hour)
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperObserve, keeperObserved, "various")
	})
	t.Run("each pass searches the source for a few Books only", func(t *testing.T) {
		h, db, lazy, clock, _ := refileFixture(t, KeeperObserve)
		var wanted []adapters.WantedBook
		for i := range keeperSearches + 3 {
			wanted = append(wanted, wantedBook(fmt.Sprintf("book-%d", i), "ebook", fmt.Sprintf("Harbour Lights Volume %d", i), "Jonas Pell"))
		}
		saveWantedBooks(t, db, clock.now, h.series.journeySource, wanted...)
		clock.now = clock.now.Add(7 * time.Hour)
		h.series.keep(t.Context(), wanted)
		if lazy.read("searchItem") != keeperSearches || lazy.read("getHistory") != 1 {
			t.Errorf("one pass searched %d times", lazy.read("searchItem"))
		}
		for range 3 {
			h.series.keep(t.Context(), wanted)
		}
		if got := len(keeperDecisions(t, h)); got != len(wanted) || lazy.read("searchItem") != len(wanted) {
			t.Errorf("decisions = %d after %d searches", got, lazy.read("searchItem"))
		}
	})
}

// startedRefile stores a refile the hub did not finish.
func startedRefile(t *testing.T, h *Server, clock *fixedClock, outcome, detail string) {
	t.Helper()
	if err := h.series.db.RecordKeeperDecision(t.Context(), h.series.journeySource, store.KeeperDecision{
		BookID: "book-tales", Format: "ebook", Action: keeperRefile, Title: "Twelve Tales of the Tideway", Reason: "various",
		Mode: KeeperAct, Outcome: outcome, Detail: detail,
	}, clock.now); err != nil {
		t.Fatal(err)
	}
}

func TestKeeperRecoversAnAddedAuthor(t *testing.T) {
	t.Run("the reply to addAuthor is lost", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		logged := captureLog(t)
		lazy.lost["addAuthor"] = true
		clock.now = clock.now.Add(7 * time.Hour)
		h.series.keep(t.Context(), wanted)
		// LazyLibrarian added the author. The hub saw a server error.
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "various")
		if d.Detail != "results=5 matched=3 from=author-pell adding=Various add_author=http_error added=added-2 paused=added-2" {
			t.Errorf("detail = %q", d.Detail)
		}
		assertDecision(t, h, "book-tales", "ebook", keeperPause, KeeperAct, keeperDone, "recovered")
		assertWrites(t, lazy, "addAuthor Various", "pauseAuthor added-2")
		if len(lazy.authors) != 3 || !lazy.authors[2].Paused() || lazy.filed["book-tales"] != "author-pell" {
			t.Errorf("authors = %+v", lazy.authors)
		}
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		assertWrites(t, lazy, "addAuthor Various", "pauseAuthor added-2")
		if strings.Count(logged.String(), "keeper action=pause_author") != 1 {
			t.Errorf("log = %q", logged.String())
		}
	})
	t.Run("the reply is lost and the first pause does not take", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		lazy.lost["addAuthor"], lazy.noPause = true, true
		clock.now = clock.now.Add(7 * time.Hour)
		h.series.keep(t.Context(), wanted)
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "author_not_paused")
		if !strings.HasSuffix(d.Detail, "adding=Various add_author=http_error added=added-2") {
			t.Errorf("detail = %q", d.Detail)
		}
		lazy.noPause = false
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "interrupted")
		assertWrites(t, lazy, "addAuthor Various", "pauseAuthor added-2", "pauseAuthor added-2")
		if !lazy.authors[2].Paused() {
			t.Errorf("authors = %+v", lazy.authors)
		}
	})
	// The hub stopped during addAuthor, or after it, in act mode. The author
	// is paused by the next pass whatever the mode is then.
	for _, mode := range []string{KeeperAct, KeeperObserve, KeeperOff} {
		for name, detail := range map[string]string{
			"stopped during addAuthor": "results=5 matched=3 from=author-pell adding=Various",
			"stopped before the pause": "results=5 matched=3 from=author-pell adding=Various added=added-2",
		} {
			t.Run(name+" then "+mode, func(t *testing.T) {
				h, _, lazy, clock, wanted := refileFixture(t, mode, variousResults...)
				logged := captureLog(t)
				lazy.authors = append(lazy.authors, adapters.LazyAuthor{ID: "added-2", Name: "various", Status: "Active"})
				startedRefile(t, h, clock, keeperStarted, detail)
				lazy.noPause = true
				h.series.keep(t.Context(), wanted)
				assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "author_not_paused")
				lazy.noPause = false
				for range 3 {
					h.series.keep(t.Context(), wanted)
				}
				// The refile keeps the mode it ran in, so act mode never repeats it.
				d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "interrupted")
				if !strings.HasSuffix(d.Detail, "added=added-2 paused=added-2") {
					t.Errorf("detail = %q", d.Detail)
				}
				assertDecision(t, h, "book-tales", "ebook", keeperPause, mode, keeperDone, "recovered")
				assertWrites(t, lazy, "pauseAuthor added-2", "pauseAuthor added-2")
				if !lazy.authors[2].Paused() || lazy.filed["book-tales"] != "author-pell" {
					t.Errorf("authors = %+v", lazy.authors)
				}
				if got := strings.Count(logged.String(), "keeper action=pause_author format=ebook mode="+mode+" outcome=done reason=recovered"); got != 1 {
					t.Errorf("recovery logged %d lines: %q", got, logged.String())
				}
				if mode != KeeperAct && lazy.read("searchItem") != 0 {
					t.Error("recovery searched the source")
				}
			})
		}
	}
	t.Run("an author already Paused needs no write", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperObserve, variousResults...)
		lazy.authors = append(lazy.authors, adapters.LazyAuthor{ID: "added-2", Name: "Various", Status: "Paused"})
		startedRefile(t, h, clock, keeperStarted, "results=5 matched=3 from=author-pell adding=Various")
		h.series.keep(t.Context(), wanted)
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "interrupted")
		if !strings.HasSuffix(d.Detail, "adding=Various added=added-2 paused=added-2") || len(keeperDecisions(t, h)) != 1 {
			t.Errorf("decisions = %+v", keeperDecisions(t, h))
		}
		assertWrites(t, lazy)
	})
	t.Run("an author LazyLibrarian never added", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		startedRefile(t, h, clock, keeperError, "results=5 matched=3 from=author-pell adding=Various add_author=timeout")
		clock.now = clock.now.Add(time.Hour)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "various")
		if strings.Contains(d.Detail, "paused=") || lazy.read("getIndex") != 2 {
			t.Errorf("detail = %q after %d index reads", d.Detail, lazy.read("getIndex"))
		}
		// The request may still be running upstream, so the Keeper keeps looking for a day.
		lazy.authors = append(lazy.authors, adapters.LazyAuthor{ID: "added-2", Name: "Various", Status: "Active"})
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperPause, KeeperAct, keeperDone, "recovered")
		assertWrites(t, lazy, "pauseAuthor added-2")
	})
	t.Run("the search for a lost author ends after a day", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		startedRefile(t, h, clock, keeperError, "results=5 matched=3 from=author-pell adding=Various add_author=timeout")
		clock.now = clock.now.Add(keeperLostAuthorAge + time.Minute)
		for range 3 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "various")
		if !strings.HasSuffix(d.Detail, "paused=absent") || lazy.read("getIndex") != 1 {
			t.Errorf("detail = %q after %d index reads", d.Detail, lazy.read("getIndex"))
		}
		assertWrites(t, lazy)
	})
	t.Run("an author someone removed", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		startedRefile(t, h, clock, keeperError, "results=5 matched=3 from=author-pell adding=Various added=added-2")
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperError, "various")
		if !strings.HasSuffix(d.Detail, "paused=gone") || lazy.read("getIndex") != 1 {
			t.Errorf("detail = %q after %d index reads", d.Detail, lazy.read("getIndex"))
		}
		assertWrites(t, lazy)
	})
}

const knownMarsh = `{"authorid": "fixture-9", "authorname": "Odile Marsh", "authorlink": "https://books.example.org/authors/odile-marsh"}`

var marshResults = []string{
	"Odile Marsh Twelve Tales of the Tideway.epub##4096",
	"Odile Marsh Twelve Tales of the Tideway.epub##8192",
	"Odile Marsh & Ines Hartwell Twelve Tales of the Tideway.epub##100",
}

func TestKeeperRefileConfirmsAPersonalName(t *testing.T) {
	for name, reply := range map[string]string{
		"JSON":              knownMarsh,
		"Python dictionary": `{'authorid': 'fixture-9', 'authorname': 'Odile Marsh', 'authorlink': 'https://books.example.org/authors/odile-marsh', 'about': None}`,
	} {
		t.Run("act adds an author the information source knows, "+name, func(t *testing.T) {
			h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, marshResults...)
			lazy.known["Odile Marsh"] = reply
			clock.now = clock.now.Add(7 * time.Hour)
			for range 2 {
				h.series.keep(t.Context(), wanted)
			}
			d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperDone, "listed_author")
			if d.Detail != "results=3 matched=3 from=author-pell adding=Odile+Marsh added=added-2 paused=added-2 to=added-2" {
				t.Errorf("detail = %q", d.Detail)
			}
			assertWrites(t, lazy, "addAuthor Odile Marsh", "pauseAuthor added-2", "moveBook book-tales added-2", "searchBook book-tales eBook")
			if lazy.read("findAuthorID") != 1 || !lazy.authors[2].Paused() {
				t.Errorf("author looked up %d times: %+v", lazy.read("findAuthorID"), lazy.authors)
			}
		})
	}
	t.Run("observe looks the author up once and writes nothing", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperObserve, marshResults...)
		lazy.known["Odile Marsh"] = knownMarsh
		clock.now = clock.now.Add(7 * time.Hour)
		for range 3 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperObserve, keeperObserved, "listed_author")
		if d.Detail != "results=3 matched=3 from=author-pell add_author=true" {
			t.Errorf("detail = %q", d.Detail)
		}
		assertWrites(t, lazy)
		if lazy.read("findAuthorID") != 1 || lazy.read("searchItem") != 1 {
			t.Errorf("searched %d times, looked up %d times", lazy.read("searchItem"), lazy.read("findAuthorID"))
		}
	})
	t.Run("a lost reply for a personal name is found under any spelling", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperOff, marshResults...)
		lazy.authors = append(lazy.authors, adapters.LazyAuthor{ID: "added-2", Name: "Marsh, Odile", Status: "Active"})
		startedRefile(t, h, clock, keeperStarted, "results=3 matched=3 from=author-pell adding=Odile+Marsh")
		h.series.keep(t.Context(), wanted)
		assertWrites(t, lazy, "pauseAuthor added-2")
	})
	t.Run("observe stays within the limits of one pass", func(t *testing.T) {
		h, db, lazy, clock, _ := refileFixture(t, KeeperObserve)
		lazy.known["Odile Marsh"] = knownMarsh
		var wanted []adapters.WantedBook
		for i := range keeperSearches + 3 {
			title := fmt.Sprintf("Harbour Lights Volume %d", i)
			wanted = append(wanted, wantedBook(fmt.Sprintf("book-%d", i), "ebook", title, "Jonas Pell"))
			lazy.filed[fmt.Sprintf("book-%d", i)] = "author-pell"
			lazy.results[title] = []string{"Odile Marsh " + title + ".epub##1", "Odile Marsh " + title + ".epub##2"}
		}
		saveWantedBooks(t, db, clock.now, h.series.journeySource, wanted...)
		clock.now = clock.now.Add(7 * time.Hour)
		for pass := 1; pass <= 5; pass++ {
			h.series.keep(t.Context(), wanted)
			limit := min(pass*keeperSearches, len(wanted))
			if lazy.read("searchItem") != limit || lazy.read("findAuthorID") != limit {
				t.Fatalf("pass %d: searched %d times, looked up %d times, limit %d", pass, lazy.read("searchItem"), lazy.read("findAuthorID"), limit)
			}
		}
		assertWrites(t, lazy)
		for _, book := range wanted {
			assertDecision(t, h, book.Book.ID, "ebook", keeperRefile, KeeperObserve, keeperObserved, "listed_author")
		}
	})
	t.Run("a title too generic to refile is never searched for", func(t *testing.T) {
		h, db, lazy, clock, _ := refileFixture(t, KeeperAct)
		var wanted []adapters.WantedBook
		for i, title := range []string{"Northwind", "The Tide", "Ember"} {
			wanted = append(wanted, wantedBook(fmt.Sprintf("book-%d", i), "ebook", title, "Jonas Pell"))
			lazy.results[title] = []string{"Odile Marsh - " + title + ".epub##1", "Odile Marsh - " + title + ".mobi##2"}
		}
		saveWantedBooks(t, db, clock.now, h.series.journeySource, wanted...)
		clock.now = clock.now.Add(7 * time.Hour)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		for _, book := range wanted {
			assertDecision(t, h, book.Book.ID, "ebook", keeperRefile, KeeperAct, keeperNoRoute, "title_too_generic")
		}
		assertWrites(t, lazy)
		if lazy.read("searchItem")+lazy.read("getHistory")+lazy.read("findAuthorID") != 0 {
			t.Error("LazyLibrarian was asked about a generic title")
		}
	})
}

func TestKeeperRefileBacksOffAFailingSource(t *testing.T) {
	t.Run("the search fails every time", func(t *testing.T) {
		h, db, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		wanted = wanted[:1]
		lazy.garbled["searchItem"] = true
		clock.now = clock.now.Add(73 * time.Hour)
		// Each wait is checked just before it ends, when nothing is sent, and at its end.
		waits := []time.Duration{30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour}
		for attempt := 1; attempt <= keeperRefileTries; attempt++ {
			for range 3 {
				h.series.keep(t.Context(), wanted)
			}
			if lazy.read("searchItem") != attempt {
				t.Fatalf("attempt %d: searched %d times", attempt, lazy.read("searchItem"))
			}
			if attempt == keeperRefileTries {
				break
			}
			d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperWaiting, "source_unavailable")
			if d.Attempts != attempt || d.Detail != "search=invalid_response" {
				t.Errorf("decision = %+v", d)
			}
			// The Keeper does not give up on a Book whose refile is still waiting.
			if len(keeperDecisions(t, h)) != 1 {
				t.Fatalf("decisions = %+v", keeperDecisions(t, h))
			}
			clock.now = clock.now.Add(waits[attempt-1] - time.Minute)
			h.series.keep(t.Context(), wanted)
			if lazy.read("searchItem") != attempt {
				t.Fatalf("attempt %d: searched again before the wait ended", attempt)
			}
			clock.now = clock.now.Add(time.Minute)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperNoRoute, "source_unavailable")
		if d.Attempts != keeperRefileTries {
			t.Errorf("decision = %+v", d)
		}
		clock.now = clock.now.Add(24 * time.Hour)
		h.series.keep(t.Context(), wanted)
		if lazy.read("searchItem") != keeperRefileTries {
			t.Error("a refile with no route searched again")
		}
		assertDecision(t, h, "book-tales", "ebook", keeperGaveUp, KeeperAct, keeperDone, keeperNotFound)
		if j, _ := testJourney(t, db, h.series.journeySource, "book-tales", "ebook"); j.FailedReason != keeperNotFound {
			t.Errorf("Journey = %+v", j)
		}
		assertWrites(t, lazy)
	})
	t.Run("the search works again", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperObserve, variousResults...)
		lazy.garbled["searchItem"] = true
		clock.now = clock.now.Add(7 * time.Hour)
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperObserve, keeperWaiting, "source_unavailable")
		lazy.garbled["searchItem"] = false
		clock.now = clock.now.Add(30 * time.Minute)
		h.series.keep(t.Context(), wanted)
		if d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperObserve, keeperObserved, "various"); d.Attempts != 0 {
			t.Errorf("decision = %+v", d)
		}
	})
	t.Run("the author lookup fails", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, marshResults...)
		lazy.lost["findAuthorID"] = true
		clock.now = clock.now.Add(7 * time.Hour)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperWaiting, "source_unavailable")
		if d.Attempts != 1 || d.Detail != "find_author=http_error" || lazy.read("findAuthorID") != 1 {
			t.Errorf("decision = %+v after %d lookups", d, lazy.read("findAuthorID"))
		}
		assertWrites(t, lazy)
	})
	t.Run("the author index cannot be read", func(t *testing.T) {
		h, _, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		lazy.garbled["getIndex"] = true
		clock.now = clock.now.Add(7 * time.Hour)
		for range 3 {
			h.series.keep(t.Context(), wanted)
		}
		d := assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperWaiting, "source_unavailable")
		if d.Attempts != 1 || d.Detail != "authors=invalid_response" || lazy.read("searchItem") != 1 || lazy.read("getIndex") != 1 {
			t.Errorf("decision = %+v after %d searches and %d index reads", d, lazy.read("searchItem"), lazy.read("getIndex"))
		}
		lazy.garbled["getIndex"] = false
		clock.now = clock.now.Add(30 * time.Minute)
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperDone, "various")
	})
	if refileBackoff(1) != 30*time.Minute || refileBackoff(5) != 8*time.Hour || refileBackoff(6) != 12*time.Hour || refileBackoff(40) != 12*time.Hour {
		t.Error("the wait after a failed source request changed")
	}
}

func TestKeeperGaveUp(t *testing.T) {
	t.Run("observe leaves the Journey alone", func(t *testing.T) {
		h, db, lazy, clock, wanted := refileFixture(t, KeeperObserve)
		clock.now = clock.now.Add(73 * time.Hour)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		assertDecision(t, h, "book-tales", "audiobook", keeperGaveUp, KeeperObserve, keeperObserved, keeperNotFound)
		assertDecision(t, h, "book-tales", "ebook", keeperGaveUp, KeeperObserve, keeperObserved, keeperNotFound)
		if j, _ := testJourney(t, db, h.series.journeySource, "book-tales", "audiobook"); j.Failed || j.FailedReason != "" {
			t.Errorf("observe mode marked the Journey: %+v", j)
		}
		assertWrites(t, lazy)
	})
	t.Run("act marks the Journey and writes nothing to LazyLibrarian", func(t *testing.T) {
		h, db, lazy, clock, wanted := refileFixture(t, KeeperAct)
		source := h.series.journeySource
		clock.now = clock.now.Add(DefaultKeeperGiveUpAfter)
		h.series.keep(t.Context(), wanted)
		if j, _ := testJourney(t, db, source, "book-tales", "audiobook"); j.Failed {
			t.Error("the Keeper gave up at the limit, not after it")
		}
		clock.now = clock.now.Add(time.Hour)
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperNoRoute, "no_results")
		for _, format := range []string{"ebook", "audiobook"} {
			assertDecision(t, h, "book-tales", format, keeperGaveUp, KeeperAct, keeperDone, keeperNotFound)
			if j, _ := testJourney(t, db, source, "book-tales", format); !j.Failed || j.FailedReason != keeperNotFound || j.Hidden {
				t.Errorf("%s Journey = %+v", format, j)
			}
		}
		assertWrites(t, lazy)

		// The next poll rewrites the failed flag from LazyLibrarian's history. The reason stays.
		saveWantedBooks(t, db, clock.now.Add(time.Minute), source, wanted...)
		if j, _ := testJourney(t, db, source, "book-tales", "audiobook"); !j.Failed || j.FailedReason != keeperNotFound {
			t.Errorf("a poll cleared the Keeper's mark: %+v", j)
		}
		// Progress clears it.
		moving := slices.Clone(wanted)
		moving[1].State = "transit"
		saveWantedBooks(t, db, clock.now.Add(2*time.Minute), source, moving...)
		if j, _ := testJourney(t, db, source, "book-tales", "audiobook"); j.Failed || j.FailedReason != "" || j.Stage != store.StageDownloading {
			t.Errorf("a download left the Keeper's mark: %+v", j)
		}
	})
	t.Run("a Format that becomes Wanted again can be given up on again", func(t *testing.T) {
		h, db, lazy, clock, wanted := refileFixture(t, KeeperAct)
		source := h.series.journeySource
		wanted = wanted[1:]
		clock.now = clock.now.Add(73 * time.Hour)
		h.series.keep(t.Context(), wanted)
		first := assertDecision(t, h, "book-tales", "audiobook", keeperGaveUp, KeeperAct, keeperDone, keeperNotFound)
		// LazyLibrarian finds the audiobook, the download fails and it is Wanted again.
		moving := slices.Clone(wanted)
		moving[0].State = "transit"
		saveWantedBooks(t, db, clock.now.Add(time.Hour), source, moving...)
		again := clock.now.Add(2 * time.Hour)
		saveWantedBooks(t, db, again, source, wanted...)
		clock.now = again.Add(DefaultKeeperGiveUpAfter)
		h.series.keep(t.Context(), wanted)
		if j, _ := testJourney(t, db, source, "book-tales", "audiobook"); j.Failed || j.FailedReason != "" || !j.Since.Equal(again) {
			t.Fatalf("the Keeper gave up before the new wait ended: %+v", j)
		}
		clock.now = clock.now.Add(time.Minute)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		second := assertDecision(t, h, "book-tales", "audiobook", keeperGaveUp, KeeperAct, keeperDone, keeperNotFound)
		if first.Detail == second.Detail || second.Detail != "since="+again.Format(time.RFC3339) || !second.UpdatedAt.Equal(clock.now) {
			t.Errorf("decisions = %+v then %+v", first, second)
		}
		if j, _ := testJourney(t, db, source, "book-tales", "audiobook"); j.FailedReason != keeperNotFound {
			t.Errorf("Journey = %+v", j)
		}
		assertWrites(t, lazy)
	})
	t.Run("a refile gets time to work first", func(t *testing.T) {
		h, db, lazy, clock, wanted := refileFixture(t, KeeperAct, variousResults...)
		wanted = wanted[:1]
		clock.now = clock.now.Add(73 * time.Hour)
		for range 2 {
			h.series.keep(t.Context(), wanted)
		}
		assertDecision(t, h, "book-tales", "ebook", keeperRefile, KeeperAct, keeperDone, "various")
		if len(keeperDecisions(t, h)) != 1 || len(lazy.sent()) != 4 {
			t.Errorf("the Keeper gave up straight after refiling: %+v", keeperDecisions(t, h))
		}
		clock.now = clock.now.Add(DefaultKeeperRefileAfter + time.Minute)
		h.series.keep(t.Context(), wanted)
		assertDecision(t, h, "book-tales", "ebook", keeperGaveUp, KeeperAct, keeperDone, keeperNotFound)
		if j, _ := testJourney(t, db, h.series.journeySource, "book-tales", "ebook"); j.FailedReason != keeperNotFound {
			t.Errorf("Journey = %+v", j)
		}
		if len(lazy.sent()) != 4 {
			t.Errorf("giving up wrote to LazyLibrarian: %q", lazy.sent())
		}
	})
	t.Run("a held Book is never given up on", func(t *testing.T) {
		h, lazy, clock, wanted := heldFixture(t, KeeperObserve)
		refreshLibraries(t, h, clock)
		clock.now = clock.now.Add(73 * time.Hour)
		refreshLibraries(t, h, clock)
		h.series.keep(t.Context(), wanted)
		decisions := keeperDecisions(t, h)
		for key := range decisions {
			if (key.BookID == "book-isbn" || key.BookID == "book-audio" || key.BookID == "book-anthology") && key.Action != keeperHeld {
				t.Errorf("held Book got %s", key.Action)
			}
		}
		assertDecision(t, h, "book-other", "audiobook", keeperGaveUp, KeeperObserve, keeperObserved, keeperNotFound)
		assertDecision(t, h, "book-missing", "ebook", keeperRefile, KeeperObserve, keeperNoRoute, "no_results")
		assertWrites(t, lazy)
	})
	t.Run("a stale library catalogue decides nothing", func(t *testing.T) {
		h, _, clock, wanted := heldFixture(t, KeeperObserve)
		refreshLibraries(t, h, clock)
		clock.now = clock.now.Add(73 * time.Hour)
		h.series.keep(t.Context(), wanted)
		// Not even the copies the Match refresh linked to a Journey count.
		if len(keeperDecisions(t, h)) != 0 {
			t.Errorf("decisions = %+v", keeperDecisions(t, h))
		}
	})
}

func keeperPost(t *testing.T, h *Server, path, reader string, admin bool, token string, form url.Values, code int) *httptest.ResponseRecorder {
	t.Helper()
	form.Set("csrf", token)
	req := testRequest(http.MethodPost, "https://hub.example.org"+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://hub.example.org")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-authentik-username", reader)
	if admin {
		req.Header.Set("X-authentik-groups", "test-admins")
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != code {
		t.Errorf("POST %v by %s returned %d, want %d: %s", form, reader, res.Code, code, res.Body)
	}
	return res
}

// caseBookView returns one Book of the bookcase as an Admin sees it.
func caseBookView(t *testing.T, h *Server, id string) *caseBook {
	t.Helper()
	book := caseModel(t, h, "test-admin", true).Books[id]
	if book == nil {
		t.Fatalf("the bookcase has no Book %s", id)
	}
	return book
}

// Try again before the Keeper decided anything still starts a full wait.
func TestRetryBeforeTheKeeperGaveUpRestartsTheWait(t *testing.T) {
	h, db, _, clock, wanted := refileFixture(t, KeeperAct)
	source := h.series.journeySource
	failed := func(format string) bool {
		t.Helper()
		j, _ := testJourney(t, db, source, "book-tales", format)
		return j.FailedReason != ""
	}
	clock.now = clock.now.Add(DefaultKeeperGiveUpAfter - time.Hour)
	retried := clock.now
	for _, format := range []string{"ebook", "audiobook"} {
		if _, found := keeperDecisions(t, h)[store.KeeperKey{BookID: "book-tales", Format: format, Action: keeperGaveUp}]; found {
			t.Fatalf("the Keeper already decided on the %s", format)
		}
		journey, _ := testJourney(t, db, source, "book-tales", format)
		if err := h.series.retryHeld(t.Context(), "book-tales", format, journey); err != nil {
			t.Fatal(err)
		}
		if d := assertDecision(t, h, "book-tales", format, keeperGaveUp, "admin", keeperRetried, keeperNotFound); !d.UpdatedAt.Equal(retried) {
			t.Errorf("%s wait starts at %s, want %s", format, d.UpdatedAt, retried)
		}
	}
	// The Journey is now older than the limit, the retry is not.
	for _, wait := range []time.Duration{2 * time.Hour, DefaultKeeperGiveUpAfter - 2*time.Hour} {
		clock.now = clock.now.Add(wait)
		h.series.keep(t.Context(), wanted)
		for _, format := range []string{"ebook", "audiobook"} {
			if failed(format) {
				t.Errorf("the Keeper gave up on the %s %s after the retry", format, clock.now.Sub(retried))
			}
			assertDecision(t, h, "book-tales", format, keeperGaveUp, "admin", keeperRetried, keeperNotFound)
		}
	}
	clock.now = clock.now.Add(time.Minute)
	h.series.keep(t.Context(), wanted)
	for _, format := range []string{"ebook", "audiobook"} {
		if !failed(format) {
			t.Errorf("the Keeper did not give up on the %s after a full wait", format)
		}
		assertDecision(t, h, "book-tales", format, keeperGaveUp, KeeperAct, keeperDone, keeperNotFound)
	}
}

func TestBookcaseRetryAndDropSettleTheKeeper(t *testing.T) {
	h, db, lazy, clock, wanted := refileFixture(t, KeeperAct)
	source := h.series.journeySource
	clock.now = clock.now.Add(73 * time.Hour)
	// Only the Keeper's mark may make this Book a failure.
	h.journeyLimits.wanted = 100 * 365 * 24 * time.Hour
	h.series.keep(t.Context(), wanted)
	if j, _ := testJourney(t, db, source, "book-tales", "ebook"); j.FailedReason != keeperNotFound {
		t.Fatalf("Journey = %+v", j)
	}
	workshop := caseRequest(t, h, http.MethodGet, "/workshop", "test-admin", true, nil)
	if workshop.Code != http.StatusOK || !strings.Contains(workshop.Body.String(), "The Keeper found no route to the ebook") {
		t.Errorf("Needs attention does not report the Book the Keeper gave up on: %d", workshop.Code)
	}
	// A Journey the Keeper gave up on is a failed Book on the case.
	if book := caseBookView(t, h, "lbook-tales"); !strings.HasPrefix(book.Fail, "Couldn’t find Twelve Tales of the Tideway") {
		t.Errorf("gave-up Book = %+v", book)
	}
	if reader := caseModel(t, h, "test-reader", false).Books["lbook-tales"]; reader != nil && reader.Fail != "" {
		t.Errorf("a Reader saw the failure: %+v", reader)
	}
	form := func() url.Values { return url.Values{"book": {"lbook-tales"}} }
	post := func(action, username string, admin bool, id string) int {
		t.Helper()
		return caseRequest(t, h, http.MethodPost, "/case/"+action, username, admin, url.Values{"book": {id}}).Code
	}
	readerToken := h.csrfToken(reader{Username: "test-reader"})
	keeperPost(t, h, "/case/retry", "test-reader", false, readerToken, form(), http.StatusForbidden)
	keeperPost(t, h, "/case/retry", "test-admin", true, readerToken, form(), http.StatusForbidden)
	if code := post("retry", "test-admin", true, "lbook-unknown"); code != http.StatusNotFound {
		t.Errorf("retry of an unknown Book = %d", code)
	}
	assertWrites(t, lazy)

	lazy.rejected["searchBook"] = true
	if code := post("retry", "test-admin", true, "lbook-tales"); code != http.StatusBadGateway {
		t.Errorf("rejected retry = %d", code)
	}
	if j, _ := testJourney(t, db, source, "book-tales", "ebook"); j.FailedReason != keeperNotFound {
		t.Error("a rejected search cleared the Keeper's mark")
	}
	if book := caseBookView(t, h, "lbook-tales"); book.Fail == "" {
		t.Error("a rejected retry quieted the failure")
	}
	lazy.rejected["searchBook"] = false
	lazy.writes = nil

	if code := post("retry", "test-admin", true, "lbook-tales"); code != http.StatusNoContent {
		t.Fatalf("retry = %d", code)
	}
	assertWrites(t, lazy, "queueBook book-tales eBook", "searchBook book-tales eBook",
		"queueBook book-tales AudioBook", "searchBook book-tales AudioBook")
	for _, format := range []string{"ebook", "audiobook"} {
		if j, _ := testJourney(t, db, source, "book-tales", format); j.Failed || j.FailedReason != "" || j.Hidden {
			t.Errorf("retried %s Journey = %+v", format, j)
		}
		assertDecision(t, h, "book-tales", format, keeperGaveUp, KeeperAct, keeperRetried, keeperNotFound)
	}
	if book := caseBookView(t, h, "lbook-tales"); book.Fail != "" || book.Ebook != caseLook || book.Audio != caseLook {
		t.Errorf("retried Book = %+v", book)
	}
	// The mark the case keeps in memory is not what clears the failure.
	h.shelf.forget(&h.shelf.retried, "lbook-tales")
	if book := caseBookView(t, h, "lbook-tales"); book.Fail != "" {
		t.Errorf("retried Book without the mark = %+v", book)
	}

	// The Keeper waits a full limit after a retry before it gives up again.
	clock.now = clock.now.Add(DefaultKeeperGiveUpAfter)
	h.series.keep(t.Context(), wanted)
	if j, _ := testJourney(t, db, source, "book-tales", "ebook"); j.FailedReason != "" {
		t.Error("the Keeper gave up again too soon")
	}
	clock.now = clock.now.Add(time.Minute)
	h.series.keep(t.Context(), wanted)
	if j, _ := testJourney(t, db, source, "book-tales", "ebook"); j.FailedReason != keeperNotFound {
		t.Error("the Keeper did not give up again after the limit")
	}
	if book := caseBookView(t, h, "lbook-tales"); book.Fail == "" {
		t.Error("the second failure does not show on the case")
	}
	lazy.writes = nil

	if code := post("drop", "test-reader", false, "lbook-tales"); code != http.StatusForbidden {
		t.Errorf("Reader drop = %d", code)
	}
	for range 2 {
		if code := post("drop", "test-admin", true, "lbook-tales"); code != http.StatusNoContent {
			t.Fatalf("drop = %d", code)
		}
	}
	assertWrites(t, lazy, "unqueueBook book-tales eBook", "unqueueBook book-tales AudioBook")
	for _, format := range []string{"ebook", "audiobook"} {
		if j, _ := testJourney(t, db, source, "book-tales", format); !j.Hidden || j.Failed || j.FailedReason != "" {
			t.Errorf("dropped %s Journey = %+v", format, j)
		}
	}
	if book := caseModel(t, h, "test-admin", true).Books["lbook-tales"]; book != nil {
		t.Errorf("a dropped Book stayed on the case: %+v", book)
	}
	select {
	case <-h.series.wake:
	default:
		t.Error("drop did not wake the Match refresh")
	}
}

// caseDropBook is I'll find it myself for one Book of the case.
func caseDropBook(t *testing.T, h *Server, id string) {
	t.Helper()
	if code := caseRequest(t, h, http.MethodPost, "/case/drop", "test-admin", true, url.Values{"book": {id}}).Code; code != http.StatusNoContent {
		t.Fatalf("drop of %s = %d", id, code)
	}
}

func fetchFixture(t *testing.T, mode string, fraction float64, finished bool) (*Server, *store.Store, *fakeLazy) {
	t.Helper()
	h, db, lazy, clock := setupKeeper(t, mode)
	for _, entry := range []adapters.Series{testSeries(t, 17, "Oz"), testSeries(t, 19, "Oz Preview")} {
		// The Keeper wants numbered novels only, so Books 102 and 105 become the second and third.
		for i, position := range map[int]float64{2: 2, 3: 3, 4: 4} {
			entry.Books[i].Position, entry.Books[i].Book.Category = &position, 1
		}
		if err := db.SaveSeries(t.Context(), entry, clock.now); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetFollowed(t.Context(), 17, true); err != nil {
		t.Fatal(err)
	}
	for source, matches := range map[string][]store.BookMatch{
		absID: {
			{BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: "isbn_asin"},
			{BookID: 102, ItemID: "lion-audio", Audiobook: "owned", Provenance: "isbn_asin"},
		},
		lazyLibrarianID: {
			{BookID: 102, ItemID: "book-lion", Provenance: "hardcover_id"},
			{BookID: 105, ItemID: "book-stories", Provenance: "hardcover_id"},
		},
	} {
		if err := db.ReplaceMatchResults(t.Context(), source, matches, nil, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	h.series.readingSnapshots = func() map[string]adapters.Data {
		return map[string]adapters.Data{absID: {Readers: []adapters.Reader{{Username: "test-reader",
			SeriesProgress: map[string]adapters.ReadPosition{"oz-audio": {Fraction: fraction, Finished: finished}}}}}}
	}
	return h, db, lazy
}

func TestKeeperFetchNext(t *testing.T) {
	const next = "hardcover:102"
	t.Run("observe writes nothing", func(t *testing.T) {
		h, db, lazy := fetchFixture(t, KeeperObserve, 0.3, false)
		for range 2 {
			h.series.keep(t.Context(), nil)
		}
		d := assertDecision(t, h, next, "ebook", keeperFetchNext, KeeperObserve, keeperObserved, "reader_in_series")
		if d.Title != "The Cowardly Lion and the Hungry Tiger" || d.Detail != "series=17 after=101" || len(keeperDecisions(t, h)) != 1 {
			t.Errorf("decisions = %+v", keeperDecisions(t, h))
		}
		assertWrites(t, lazy)
		if journeys, _ := db.Journeys(t.Context(), h.series.journeySource, ""); len(journeys) != 0 {
			t.Errorf("observe mode recorded a Journey: %+v", journeys)
		}
	})
	t.Run("act queues the missing Format of the single next Book once", func(t *testing.T) {
		h, db, lazy := fetchFixture(t, KeeperAct, 0.3, false)
		for range 3 {
			h.series.keep(t.Context(), nil)
		}
		// The audiobook is Owned, the Omnibus is skipped and later Books are left alone.
		assertWrites(t, lazy, "queueBook book-lion eBook")
		d := assertDecision(t, h, next, "ebook", keeperFetchNext, KeeperAct, keeperDone, "reader_in_series")
		if d.Attempts != 1 || len(keeperDecisions(t, h)) != 1 {
			t.Errorf("decisions = %+v", keeperDecisions(t, h))
		}
		if j, _ := testJourney(t, db, h.series.journeySource, "book-lion", "ebook"); j.Stage != store.StageWanted || j.Hidden {
			t.Errorf("queued Journey = %+v", j)
		}
		// An Admin who dismisses the Book is not overruled by a later pass.
		caseDropBook(t, h, "h102")
		if err := db.ReplaceMatchResults(t.Context(), lazyLibrarianID, []store.BookMatch{
			{BookID: 102, ItemID: "book-lion", Provenance: "hardcover_id"}}, nil, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
		h.series.keep(t.Context(), nil)
		assertWrites(t, lazy, "queueBook book-lion eBook", "unqueueBook book-lion eBook")
		assertDecision(t, h, next, "ebook", keeperFetchNext, "admin", keeperDismissed, "admin_dismissed")
	})
	t.Run("a Format an Admin dismissed is not wanted again", func(t *testing.T) {
		for _, mode := range []string{KeeperAct, KeeperObserve} {
			h, db, lazy := fetchFixture(t, mode, 0.01, false)
			clock := h.series.clock.(*fixedClock)
			// LazyLibrarian wanted the ebook on its own, before any Reader started the series.
			lion := wantedBook("book-lion", "ebook", "The Cowardly Lion and the Hungry Tiger", "L. Frank Baum")
			saveWantedBooks(t, db, clock.now, h.series.journeySource, lion)
			caseDropBook(t, h, "h102")
			saveWantedBooks(t, db, clock.now.Add(time.Minute), h.series.journeySource)
			// A Reader is now part-way through the Book before it.
			h.series.readingSnapshots = func() map[string]adapters.Data {
				return map[string]adapters.Data{absID: {Readers: []adapters.Reader{{Username: "test-reader",
					SeriesProgress: map[string]adapters.ReadPosition{"oz-audio": {Fraction: 0.3}}}}}}
			}
			for range 2 {
				h.series.keep(t.Context(), nil)
			}
			assertWrites(t, lazy, "unqueueBook book-lion eBook")
			d := assertDecision(t, h, next, "ebook", keeperFetchNext, "admin", keeperDismissed, "admin_dismissed")
			if d.Title == "" || len(keeperDecisions(t, h)) != 1 {
				t.Errorf("%s decisions = %+v", mode, keeperDecisions(t, h))
			}
		}
	})
	t.Run("a Format the Keeper unqueued as held is not wanted again", func(t *testing.T) {
		h, db, lazy := fetchFixture(t, KeeperAct, 0.3, false)
		if err := db.RecordKeeperDecision(t.Context(), h.series.journeySource, store.KeeperDecision{
			BookID: "book-lion", Format: "ebook", Action: keeperHeld, Title: "The Cowardly Lion and the Hungry Tiger",
			Reason: "title_author", Mode: KeeperAct, Outcome: keeperDone, Detail: "copy=grimmory:lion"}, journeyTestTime); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			h.series.keep(t.Context(), nil)
		}
		assertWrites(t, lazy)
		d := assertDecision(t, h, next, "ebook", keeperFetchNext, KeeperAct, keeperNoRoute, keeperHeld)
		if d.Detail != "series=17 after=101 copy=grimmory:lion" {
			t.Errorf("detail = %q", d.Detail)
		}
	})
	t.Run("a Format the library holds is not wanted and then unqueued", func(t *testing.T) {
		h, _, lazy := fetchFixture(t, KeeperAct, 0.3, false)
		// The library holds the ebook, and the hub has no Match for the copy.
		libraryCatalog(h, grimmoryID)
		copy := adapters.CatalogBook{ID: "lion", Title: "The Cowardly Lion and the Hungry Tiger", Authors: []string{"Baum, L. Frank"}, Ebook: "owned"}
		h.series.shelve(grimmoryID, nil)
		h.series.keep(t.Context(), nil)
		assertWrites(t, lazy, "queueBook book-lion eBook")
		lazy.writes = nil

		h, _, lazy = fetchFixture(t, KeeperAct, 0.3, false)
		libraryCatalog(h, grimmoryID)
		h.series.keep(t.Context(), nil)
		if len(keeperDecisions(t, h)) != 0 || len(lazy.sent()) != 0 {
			t.Errorf("the Keeper wanted a Book before the library catalogue loaded: %q", lazy.sent())
		}
		h.series.shelve(grimmoryID, []adapters.CatalogBook{copy})
		for range 2 {
			h.series.keep(t.Context(), nil)
		}
		assertWrites(t, lazy)
		d := assertDecision(t, h, next, "ebook", keeperFetchNext, KeeperAct, keeperNoRoute, keeperHeld)
		if d.Detail != "series=17 after=101 copy=grimmory:lion" {
			t.Errorf("detail = %q", d.Detail)
		}
	})
	for name, tc := range map[string]struct {
		fraction float64
		finished bool
	}{"barely started": {keeperProgress, false}, "finished": {1, true}, "not started": {0, false}} {
		t.Run(name, func(t *testing.T) {
			h, _, lazy := fetchFixture(t, KeeperAct, tc.fraction, tc.finished)
			h.series.keep(t.Context(), nil)
			if len(keeperDecisions(t, h)) != 0 || len(lazy.sent()) != 0 {
				t.Errorf("fetched the next Book: %q", lazy.sent())
			}
		})
	}
	t.Run("a Series that is not Followed is left alone", func(t *testing.T) {
		h, db, lazy := fetchFixture(t, KeeperAct, 0.3, false)
		if err := db.SetFollowed(t.Context(), 17, false); err != nil {
			t.Fatal(err)
		}
		h.series.keep(t.Context(), nil)
		if len(keeperDecisions(t, h)) != 0 || len(lazy.sent()) != 0 {
			t.Errorf("fetched for an unfollowed Series: %q", lazy.sent())
		}
	})
	t.Run("a Book LazyLibrarian does not know waits", func(t *testing.T) {
		h, db, lazy := fetchFixture(t, KeeperAct, 0.3, false)
		if err := db.ReplaceMatchResults(t.Context(), lazyLibrarianID, nil, nil, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		original := log.Writer()
		log.SetOutput(&output)
		t.Cleanup(func() { log.SetOutput(original) })
		for range 3 {
			h.series.keep(t.Context(), nil)
		}
		assertDecision(t, h, next, "ebook", keeperFetchNext, KeeperAct, keeperWaiting, "no_lazylibrarian_match")
		assertWrites(t, lazy)
		if strings.Count(output.String(), "keeper action=fetch_next") != 1 {
			t.Errorf("a waiting decision was logged more than once: %q", output.String())
		}
		// Once LazyLibrarian has the Book, the Keeper queues it.
		if err := db.ReplaceMatchResults(t.Context(), lazyLibrarianID, []store.BookMatch{
			{BookID: 102, ItemID: "book-lion", Provenance: "hardcover_id"}}, nil, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
		h.series.keep(t.Context(), nil)
		assertWrites(t, lazy, "queueBook book-lion eBook")
		assertDecision(t, h, next, "ebook", keeperFetchNext, KeeperAct, keeperDone, "reader_in_series")
	})
	t.Run("progress read through BookBridge counts", func(t *testing.T) {
		h, _, lazy := fetchFixture(t, KeeperAct, 0, false)
		h.series.positions = map[string]map[int]adapters.ReadPosition{"test-reader": {102: {Fraction: 0.4}}}
		h.series.keep(t.Context(), nil)
		// Book 105 follows 102 in the Reading order and neither Format is Owned.
		assertWrites(t, lazy, "queueBook book-stories eBook", "queueBook book-stories AudioBook")
	})
}

func TestKeeperNextNumberedBook(t *testing.T) {
	type member struct {
		id          int
		position    float64
		category    int
		compilation bool
		release     string
	}
	const unnumbered = -1
	for name, tc := range map[string]struct {
		members []member
		current int
		matched []int
		want    int
	}{
		"a fractional companion between two novels is skipped": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 1.5, category: 1}, {id: 3, position: 2, category: 1}},
			current: 1, want: 3},
		"a Reader in a fractional Book gets the next whole number": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 1.5, category: 2}, {id: 3, position: 2, category: 1}},
			current: 2, want: 3},
		"an Omnibus is skipped": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 2, category: 1, compilation: true}, {id: 3, position: 3, category: 1}},
			current: 1, want: 3},
		"a Novella and a short story are skipped": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 2, category: 2}, {id: 3, position: 3, category: 3}, {id: 4, position: 4, category: 1}},
			current: 1, want: 4},
		"a next Book that is not released is not wanted": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 2, category: 1, release: "2026-06-01"}, {id: 3, position: 3, category: 1}},
			current: 1},
		"a released next Book is wanted": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 2, category: 1, release: "2025-06-01"}},
			current: 1, want: 2},
		"a Series without Positions is left alone": {
			members: []member{{id: 1, position: unnumbered, category: 1}, {id: 2, position: unnumbered, category: 1}},
			current: 1},
		"a current Book without a Position is left alone": {
			members: []member{{id: 1, position: unnumbered, category: 1}, {id: 2, position: 2, category: 1}},
			current: 1},
		"the last Book has no next": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 2, category: 1}},
			current: 2},
		"the lowest later Position wins whatever the list order": {
			members: []member{{id: 4, position: 4, category: 1}, {id: 1, position: 1, category: 1}, {id: 3, position: 3, category: 1}},
			current: 1, want: 3},
		"editions sharing a Position yield the first in Reading order": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 2, category: 1}, {id: 3, position: 2, category: 1}},
			current: 1, want: 2},
		"editions sharing a Position yield the one with a Match": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 2, category: 1}, {id: 3, position: 2, category: 1}},
			current: 1, matched: []int{3}, want: 3},
		"an edition that is not released gives way to one that is": {
			members: []member{{id: 1, position: 1, category: 1}, {id: 2, position: 2, category: 1, release: "2026-06-01"}, {id: 3, position: 2, category: 1}},
			current: 1, matched: []int{2}, want: 3},
	} {
		t.Run(name, func(t *testing.T) {
			p := &keeperPass{now: journeyTestTime, matches: make(map[int][]store.BookMatch)}
			for _, id := range tc.matched {
				p.matches[id] = []store.BookMatch{{BookID: id, ItemID: "book-" + strconv.Itoa(id)}}
			}
			var books []adapters.SeriesBook
			var current adapters.SeriesBook
			for _, m := range tc.members {
				entry := adapters.SeriesBook{Compilation: m.compilation,
					Book: adapters.Book{ID: m.id, Title: "Tideway Chronicle " + strconv.Itoa(m.id), Category: m.category, ReleaseDate: m.release}}
				if m.position != unnumbered {
					entry.Position = &m.position
				}
				if m.id == tc.current {
					current = entry
				}
				books = append(books, entry)
			}
			next, found := p.nextNumbered(books, current)
			if found != (tc.want != 0) || next.Book.ID != tc.want {
				t.Errorf("next after %d = %d, %v; want %d", tc.current, next.Book.ID, found, tc.want)
			}
		})
	}
}

// A pass reaches past the picture book Hardcover lists between two novels.
func TestKeeperFetchNextSkipsACompanion(t *testing.T) {
	h, db, lazy, clock := setupKeeper(t, KeeperAct)
	// Book 102 stays the short story at 1.5 and Book 104 is the novel at 3.
	if err := db.SaveSeries(t.Context(), testSeries(t, 17, "Oz"), clock.now); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), 17, true); err != nil {
		t.Fatal(err)
	}
	for source, matches := range map[string][]store.BookMatch{
		absID: {{BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: "isbn_asin"}},
		lazyLibrarianID: {
			{BookID: 102, ItemID: "book-lion", Provenance: "hardcover_id"},
			{BookID: 104, ItemID: "book-third", Provenance: "hardcover_id"},
		},
	} {
		if err := db.ReplaceMatchResults(t.Context(), source, matches, nil, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	h.series.readingSnapshots = func() map[string]adapters.Data {
		return map[string]adapters.Data{absID: {Readers: []adapters.Reader{{Username: "test-reader",
			SeriesProgress: map[string]adapters.ReadPosition{"oz-audio": {Fraction: 0.3}}}}}}
	}
	h.series.keep(t.Context(), nil)
	assertWrites(t, lazy, "queueBook book-third eBook", "queueBook book-third AudioBook")
	if _, wanted := keeperDecisions(t, h)[store.KeeperKey{BookID: "hardcover:102", Format: "ebook", Action: keeperFetchNext}]; wanted {
		t.Errorf("the Keeper wanted the companion: %+v", keeperDecisions(t, h))
	}
}

// The LazyLibrarian poll is the Keeper's only scheduler.
func TestKeeperRunsAfterTheLazyLibrarianPoll(t *testing.T) {
	const title = "Twelve Tales of the Tideway"
	for _, mode := range []string{KeeperOff, KeeperObserve, KeeperAct} {
		t.Run(mode, func(t *testing.T) {
			lazy := newFakeLazy(t)
			lazy.authors = []adapters.LazyAuthor{{ID: "author-pell", Name: "Jonas Pell", Status: "Active"}}
			lazy.filed["book-tales"] = "author-pell"
			lazy.wanted = []map[string]string{{"BookID": "book-tales", "BookName": title, "AuthorName": "Jonas Pell", "Status": "Wanted"}}
			lazy.results[title] = variousResults
			h, err := Open(t.Context(), Options{
				ConfigPath: writeConfig(t, config{Services: []service{}}), DBPath: filepath.Join(t.TempDir(), "hub.db"),
				Upstreams: Upstreams{LazyLibrarianURL: lazy.URL, LazyAPIKey: "test-key", DownloadInterval: 30 * time.Millisecond, Timeout: time.Second},
				Keeper:    KeeperOptions{Mode: mode, RefileAfter: time.Nanosecond},
			})
			if err != nil {
				t.Fatal(err)
			}
			closed := false
			t.Cleanup(func() {
				if !closed {
					h.Close()
				}
			})
			deadline := time.Now().Add(10 * time.Second)
			done := func() bool {
				if mode == KeeperAct {
					// The decision is saved as done after the last write.
					decisions, err := h.series.db.KeeperDecisions(t.Context(), h.series.journeySource)
					return err == nil && len(lazy.sent()) >= 4 &&
						decisions[store.KeeperKey{BookID: "book-tales", Format: "ebook", Action: keeperRefile}].Outcome == keeperDone
				}
				// Two Formats are read on each poll. Wait for several polls.
				return lazy.read("getAllBooks") >= 8
			}
			for !done() {
				if time.Now().After(deadline) {
					t.Fatalf("the poll did not finish: %q", lazy.sent())
				}
				time.Sleep(10 * time.Millisecond)
			}
			decisions, err := h.series.db.KeeperDecisions(t.Context(), h.series.journeySource)
			if err != nil {
				t.Fatal(err)
			}
			closed = true
			if err := h.Close(); err != nil {
				t.Fatal(err)
			}
			d := decisions[store.KeeperKey{BookID: "book-tales", Format: "ebook", Action: keeperRefile}]
			switch mode {
			case KeeperOff:
				assertWrites(t, lazy)
				if len(decisions) != 0 || lazy.read("searchItem")+lazy.read("getIndex") != 0 {
					t.Errorf("the Keeper ran while off: %+v", decisions)
				}
			case KeeperObserve:
				assertWrites(t, lazy)
				if d.Mode != KeeperObserve || d.Outcome != keeperObserved || lazy.read("searchItem") != 1 {
					t.Errorf("decision = %+v after %d searches", d, lazy.read("searchItem"))
				}
			case KeeperAct:
				assertWrites(t, lazy, "addAuthor Various", "pauseAuthor added-1", "moveBook book-tales added-1", "searchBook book-tales eBook")
				if d.Mode != KeeperAct || d.Outcome != keeperDone || d.Reason != "various" {
					t.Errorf("decision = %+v", d)
				}
			}
		})
	}
}

func TestKeeperOptions(t *testing.T) {
	if (KeeperOptions{}).withDefaults() != (KeeperOptions{Mode: KeeperOff, RefileAfter: 6 * time.Hour, GiveUpAfter: 72 * time.Hour}) {
		t.Error("keeper defaults changed")
	}
	if (KeeperOptions{Mode: "everything"}).withDefaults().enabled() || !ValidKeeperMode(KeeperObserve) || ValidKeeperMode("") {
		t.Error("an unknown mode enabled the Keeper")
	}
}
