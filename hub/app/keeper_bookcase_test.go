package app

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/store"
)

func TestBookcaseGetIsAnAdminsWant(t *testing.T) {
	h, lazy, clock, _ := heldFixture(t, KeeperAct)
	h.journeyLimits.wanted = 100 * 365 * 24 * time.Hour
	refreshLibraries(t, h, clock)
	source := h.series.journeySource
	// LazyLibrarian's last try for an audiobook the library holds failed.
	anthology := wantedBook("book-anthology", "audiobook", "Twelve Tales of the Tideway", "Various")
	anthology.Failed = true
	// LazyLibrarian also wants the audiobook of a Book whose ebook the library
	// holds under another title. The hub has not tied that copy to the Book.
	again := wantedBook("book-again", "audiobook", "The Lantern Keeper's Daughter", "Mira Calloway")
	again.Book.ISBNs = []string{"9780000000019"}
	saveWantedBooks(t, h.series.db, clock.now, source, anthology, again)
	if book := caseBookView(t, h, "lbook-anthology"); book.Fail == "" || book.Audio != caseLook {
		t.Fatalf("Book before the Keeper = %+v", book)
	}

	// An Admin asks for the ebook all the same.
	if code := caseRequest(t, h, http.MethodPost, "/case/get", "test-admin", true, url.Values{"book": {"lbook-again"}}).Code; code != http.StatusNoContent {
		t.Fatalf("get = %d", code)
	}
	assertWrites(t, lazy, "queueBook book-again eBook", "searchBook book-again eBook")
	if j, _ := testJourney(t, h.series.db, source, "book-again", "ebook"); j.Origin != store.WantedByAdmin {
		t.Fatalf("requested Journey = %+v", j)
	}

	// The next poll reports both as Wanted and the Keeper runs.
	ebook := again
	ebook.Format = "ebook"
	saveWantedBooks(t, h.series.db, clock.now, source, anthology, again, ebook)
	for range 2 {
		h.series.keep(t.Context(), []adapters.WantedBook{anthology, again, ebook})
	}
	// Only the search LazyLibrarian began by itself is ended.
	assertWrites(t, lazy, "queueBook book-again eBook", "searchBook book-again eBook", "unqueueBook book-anthology AudioBook")
	assertDecision(t, h, "book-anthology", "audiobook", keeperHeld, KeeperAct, keeperDone, "title_contributors")
	if _, found := keeperDecisions(t, h)[store.KeeperKey{BookID: "book-again", Format: "ebook", Action: keeperHeld}]; found {
		t.Error("the Keeper undid a request made from the bookcase")
	}
	if j, _ := testJourney(t, h.series.db, source, "book-again", "ebook"); j.Origin != store.WantedByAdmin || j.Hidden {
		t.Errorf("requested Journey after the pass = %+v", j)
	}

	// Before the next poll hides the search the Keeper ended, the case no
	// longer shows it as failed or as looked for.
	view := caseModel(t, h, "test-admin", true)
	if book := view.Books["lbook-anthology"]; book != nil {
		t.Errorf("held Book after the Keeper = %+v", book)
	}
	if book := view.Books["lbook-again"]; book == nil || book.Fail != "" || book.Audio != caseLook || book.Ebook != caseLook {
		t.Errorf("requested Book = %+v", book)
	}
}

func TestBookcaseShowsACopyTheKeeperFound(t *testing.T) {
	h, db := caseFixture(t)
	lazyFixture(t, h)
	if book := caseBookView(t, h, "h105"); book.Ebook != caseLook {
		t.Fatalf("Book = %+v", book)
	}
	record := func(mode, outcome string) {
		t.Helper()
		if err := db.RecordKeeperDecision(t.Context(), h.series.journeySource, store.KeeperDecision{
			BookID: "lazy-105", Format: "ebook", Action: keeperHeld, Title: "Little Wizard Stories of Oz",
			Reason: "isbn_asin", Mode: mode, Outcome: outcome, Detail: "copy=abs:stories"}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	copy := adapters.CatalogBook{ID: "stories", Title: "A Different Printing", Ebook: "owned"}
	h.series.owned.note(absID, []adapters.CatalogBook{copy})
	// What observe mode would do, or a write still in doubt, changes nothing.
	for _, state := range [][2]string{{KeeperObserve, keeperObserved}, {KeeperAct, keeperStarted}, {KeeperAct, keeperError}} {
		record(state[0], state[1])
		if book := caseBookView(t, h, "h105"); book.Ebook != caseLook {
			t.Errorf("%v: Book = %+v", state, book)
		}
	}
	record(KeeperAct, keeperDone)
	book := caseBookView(t, h, "h105")
	if book.Ebook != caseHave || book.Audio != caseNone || book.Fail != "" || !strings.HasSuffix(book.Read, "stories") {
		t.Errorf("held Book = %+v", book)
	}
	// The decision stands only while the library still lists the copy.
	h.series.owned.note(absID, nil)
	if book := caseBookView(t, h, "h105"); book.Ebook != caseLook {
		t.Errorf("Book after the copy left = %+v", book)
	}
}

func TestKeeperYieldsToAWaitingAdmin(t *testing.T) {
	h, lazy, wanted := manyHeld(t, KeeperAct, 3)
	logged := captureLog(t)
	h.series.lazyWaiting.Add(1)
	h.series.keep(t.Context(), wanted)
	if len(lazy.sent()) != 0 || !strings.Contains(logged.String(), "keeper pass deferred work reason=admin_waiting") {
		t.Fatalf("writes = %q, log = %q", lazy.sent(), logged.String())
	}
	h.series.lazyWaiting.Add(-1)
	h.series.keep(t.Context(), wanted)
	if len(lazy.sent()) != 3 {
		t.Errorf("writes after the Admin's turn = %q", lazy.sent())
	}

	// A request counts as waiting only until it has the slot.
	if err := h.series.acquireLazyAdmin(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h.series.lazyWaiting.Load() != 0 {
		t.Error("a request that holds the slot still counts as waiting")
	}
	blocked := make(chan error, 1)
	go func() { blocked <- h.series.acquireLazyAdmin(t.Context()) }()
	deadline := time.Now().Add(5 * time.Second)
	for h.series.lazyWaiting.Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if h.series.lazyWaiting.Load() != 1 {
		t.Fatal("a blocked request does not count as waiting")
	}
	h.series.releaseLazy()
	if err := <-blocked; err != nil {
		t.Fatal(err)
	}
	h.series.releaseLazy()
}

// A whole Series asked for from the case, the poll with its Keeper pass and
// an Admin's own request all take the same slot in turn.
func TestBookcaseSeriesRequestSharesTheSlotWithTheKeeper(t *testing.T) {
	h, db, lazy := fetchFixture(t, KeeperAct, 0.3, false)
	h.series.source = &fixtureDirectory{result: testSeries(t, 17, "Oz")}
	h.series.lazyHardcoverIDs = true
	lazy.delay = 2 * time.Millisecond
	// The Keeper wants the Reader's next Book before the case asks for the Series,
	// so whose want it is does not depend on which of them reaches it first.
	h.series.keep(t.Context(), nil)
	if code := caseRequest(t, h, http.MethodPost, "/case/get-series", "test-admin", true, url.Values{"series": {"17"}}).Code; code != http.StatusNoContent {
		t.Fatalf("get-series = %d", code)
	}
	stop, polled := make(chan struct{}), make(chan int, 1)
	go func() {
		passes := 0
		for {
			select {
			case <-stop:
				polled <- passes
				return
			default:
			}
			if err := h.series.acquireLazy(t.Context()); err != nil {
				polled <- passes
				return
			}
			h.series.keep(t.Context(), nil)
			h.series.releaseLazy()
			passes++
			time.Sleep(time.Millisecond)
		}
	}()
	h.series.refreshes.Add(1)
	done := make(chan struct{})
	go func() {
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) && !slices.Contains(lazy.sent(), "searchBook 104 AudioBook") {
			time.Sleep(5 * time.Millisecond)
		}
		h.workers.Wait()
		close(done)
	}()
	// An Admin's own request gets its turn while the Series is being asked for.
	if code := caseRequest(t, h, http.MethodPost, "/case/retry", "test-admin", true, url.Values{"book": {"h105"}}).Code; code != http.StatusNoContent {
		t.Errorf("retry during a Series request = %d", code)
	}
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the Series request did not finish")
	}
	close(stop)
	if passes := <-polled; passes == 0 {
		t.Error("the poll never got the slot")
	}
	h.series.keep(t.Context(), nil)

	sent := lazy.sent()
	for _, want := range []string{"queueBook book-lion eBook", "addBook 104", "queueBook 104 eBook", "queueBook 104 AudioBook", "queueBook 101 eBook"} {
		if count := len(slices.DeleteFunc(slices.Clone(sent), func(call string) bool { return call != want })); count != 1 {
			t.Errorf("LazyLibrarian saw %q %d times in %q", want, count, sent)
		}
	}
	// The Keeper wanted the next Book for the Reader. The case asked for the rest.
	if j, _ := testJourney(t, db, h.series.journeySource, "book-lion", "ebook"); j.Origin != store.WantedByKeeper {
		t.Errorf("the Keeper's Journey = %+v", j)
	}
	if j, _ := testJourney(t, db, h.series.journeySource, "104", "ebook"); j.Origin != store.WantedByAdmin {
		t.Errorf("the case's Journey = %+v", j)
	}
	if h.series.lazyWaiting.Load() != 0 {
		t.Error("a finished request still counts as waiting")
	}
}
