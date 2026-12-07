package app

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/store"
)

func askFixture(t *testing.T) (*Server, *store.Store, *fakeServices, *lazyCalls) {
	t.Helper()
	h, db, fake := shareFixture(t)
	calls := lazyFixture(t, h)
	h.series.lazyHardcoverIDs = true
	settle(t, h, fake)
	return h, db, fake, calls
}

func askedBooks(t *testing.T, db *store.Store, reader string) []int {
	t.Helper()
	asks, err := db.BookAsksBy(t.Context(), reader)
	if err != nil {
		t.Fatal(err)
	}
	books := []int{}
	for _, ask := range asks {
		books = append(books, ask.BookID)
	}
	slices.Sort(books)
	return books
}

func TestAnAskedBookIsSharedAndToldOnceWhenItArrives(t *testing.T) {
	h, db, fake, calls := askFixture(t)
	response := caseRequest(t, h, http.MethodPost, "/case/ask", "reader-two", false, url.Values{"book": {"h105"}, "series": {"17"}})
	if response.Code != http.StatusNoContent {
		t.Fatalf("ask = %d %s", response.Code, response.Body)
	}
	if seen := calls.list(); !slices.Contains(seen, "queueBook lazy-105 AudioBook") {
		t.Errorf("LazyLibrarian was asked %v", seen)
	}
	if follows, err := db.ReaderFollows(t.Context(), "reader-two"); err != nil || !follows[17] {
		t.Errorf("the Reader follows %v, %v", follows, err)
	}
	if got := askedBooks(t, db, "reader-two"); !slices.Equal(got, []int{105}) {
		t.Errorf("asked = %v", got)
	}
	select {
	case <-h.sharing.wake:
	default:
		t.Error("an ask did not ask for a pass")
	}

	// Nothing has arrived: nothing is Shared.
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("a pass before the Book arrived wrote %v", wrote)
	}
	if shares, _ := db.Shares(t.Context()); len(shares) != 0 {
		t.Fatalf("Shared before the Book arrived: %+v", shares)
	}

	// The ebook arrives in the household library and its Match turns Owned.
	fake.grimBooks = append(fake.grimBooks, &fakeGrimBook{17, 1, "/books/Quill/Short/Little/little.epub"})
	matches := []store.BookMatch{
		{BookID: 101, ItemID: "11", Ebook: "owned", Provenance: "isbn_asin"}, {BookID: 104, ItemID: "12", Ebook: "owned", Provenance: "isbn_asin"},
		{BookID: 900, ItemID: "13", Ebook: "owned", Provenance: "isbn_asin"}, {BookID: 105, ItemID: "17", Ebook: "owned", Provenance: "isbn_asin"},
	}
	if err := db.ReplaceMatchResults(t.Context(), grimmoryID, matches, nil, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	equalCalls(t, "the pass that finds it", pass(t, h, fake), []string{
		`grimmory POST /api/v1/libraries {"icon":"book","iconType":"LUCIDE","name":"Share: Short / Little","paths":[{"path":"/books/Quill/Short/Little"}],"watch":false}`,
		assignCall(6, "reader-two", 101),
	})
	for range 3 {
		if wrote := pass(t, h, fake); len(wrote) != 0 {
			t.Errorf("a later pass wrote %v", wrote)
		}
	}
	shares, err := db.Shares(t.Context())
	if err != nil || len(shares) != 1 || shares[0].Reader != "reader-two" || shares[0].Kind != store.ShareBook || shares[0].BookID != 105 ||
		shares[0].Format != formatEbook || shares[0].Reason != store.ShareAsked {
		t.Fatalf("shares = %+v, %v", shares, err)
	}
	if item := itemsOf(t, db, shares[0].ID)["grimmory 17"]; item.State != store.ShareItemApplied || item.ReaderItem != "102" {
		t.Errorf("item = %+v", item)
	}
	if !noticed(t, db, "reader-two", "book_here", "h105:ebook") {
		t.Error("the Reader was not told the Book is here")
	}
	// One Notice: not also the one an Admin's share sends, and none for the Format still looked for.
	if noticed(t, db, "reader-two", "shared", "share:1") || noticed(t, db, "reader-two", "book_here", "h105:audiobook") {
		t.Error("the Reader was told more than once")
	}
	// The audiobook is still waited for.
	open, err := db.OpenBookAsks(t.Context())
	if err != nil || len(open) != 1 || open[0].EbookAt.IsZero() || !open[0].AudioAt.IsZero() {
		t.Errorf("open asks = %+v, %v", open, err)
	}
	// Taking it away does not bring it back: the ask is answered.
	take(t, h, shares[0].ID)
	equalCalls(t, "take", pass(t, h, fake), []string{assignCall(6, "reader-two")})
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("an answered ask Shared the Book again: %v", wrote)
	}
	h.series.refreshes.Add(1)
	h.workers.Wait()
}

func TestAnAskForABookTheHouseholdHoldsIsSharedAtOnce(t *testing.T) {
	h, db, fake, calls := askFixture(t)
	if code := caseRequest(t, h, http.MethodPost, "/case/ask", "reader-two", false, url.Values{"book": {"h104"}}).Code; code != http.StatusNoContent {
		t.Fatalf("ask = %d", code)
	}
	// Only the Format the household lacks is asked of LazyLibrarian.
	for _, call := range calls.list() {
		if strings.Contains(call, " eBook") {
			t.Errorf("LazyLibrarian was asked for an ebook the household holds: %s", call)
		}
	}
	pass(t, h, fake)
	pass(t, h, fake)
	if got := hereFor(t, h, "reader-two", false, []store.BookMatch{{BookID: 104, Source: grimmoryID, ItemID: "12", Ebook: "owned"}}); len(got) != 1 {
		t.Errorf("the Book is not here for the Reader who asked: %v", got)
	}
	if !noticed(t, db, "reader-two", "book_here", "h104:ebook") {
		t.Error("the Reader was not told")
	}
	h.series.refreshes.Add(1)
	h.workers.Wait()
}

func TestOnlyAReaderTheHubSetUpAndNotYoungAsks(t *testing.T) {
	h, db, fake, calls := askFixture(t)
	saveReader(t, db, store.ReaderRecord{Reader: "reader-young", State: store.ReaderReady, Young: true, GrimmoryAccount: "reader-two"})
	saveReader(t, db, store.ReaderRecord{Reader: "reader-waiting", State: store.ReaderAsked})
	for _, who := range []struct {
		name  string
		admin bool
	}{{"reader-young", false}, {"reader-waiting", false}, {"reader-nine", false}, {"test-admin", true}} {
		for target, form := range map[string]url.Values{"/case/ask": {"book": {"h104"}, "series": {"17"}}, "/case/ask-series": {"series": {"17"}}} {
			response := caseRequest(t, h, http.MethodPost, target, who.name, who.admin, form)
			if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "not_allowed") {
				t.Errorf("%s POST %s = %d %s", who.name, target, response.Code, response.Body)
			}
		}
		if got := askedBooks(t, db, who.name); len(got) != 0 {
			t.Errorf("%s asked for %v", who.name, got)
		}
	}
	if seen := calls.list(); len(seen) != 0 {
		t.Errorf("a refused ask reached LazyLibrarian: %v", seen)
	}
	if view := caseModel(t, h, "reader-young", false); view.Ask || view.Find {
		t.Error("the case offers a young Reader to ask")
	}
	if view := caseModel(t, h, "reader-two", false); !view.Ask || view.Admin {
		t.Error("the case does not offer a Reader to ask")
	}

	// An ask a young Reader's record holds from before they were marked young opens nothing.
	if err := db.AddBookAsk(t.Context(), store.BookAsk{Reader: "reader-young", BookID: 104, AskedAt: fake.now}); err != nil {
		t.Fatal(err)
	}
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("a young Reader's ask wrote %v", wrote)
	}
	if shares, _ := db.Shares(t.Context()); len(shares) != 0 {
		t.Errorf("a young Reader's ask was Shared: %+v", shares)
	}

	for _, form := range []url.Values{{"book": {"104"}}, {"book": {""}}, {"book": {"h0"}}} {
		if code := caseRequest(t, h, http.MethodPost, "/case/ask", "reader-two", false, form).Code; code != http.StatusBadRequest {
			t.Errorf("ask %v = %d", form, code)
		}
	}
	if code := caseRequest(t, h, http.MethodPost, "/case/ask-series", "reader-two", false, url.Values{"series": {"x"}}).Code; code != http.StatusBadRequest {
		t.Errorf("ask for no Series = %d", code)
	}
	if code := caseRequest(t, h, http.MethodGet, "/case/ask", "reader-two", false, nil).Code; code != http.StatusNotFound {
		t.Errorf("GET of an ask = %d", code)
	}
}

func TestAskingForASeriesAsksForItsNovels(t *testing.T) {
	h, db, _, _ := askFixture(t)
	if code := caseRequest(t, h, http.MethodPost, "/case/ask-series", "reader-two", false, url.Values{"series": {"17"}}).Code; code != http.StatusNoContent {
		t.Fatalf("ask-series = %d", code)
	}
	// 102 is a novella, 105 a short story and 103 a collection.
	if got := askedBooks(t, db, "reader-two"); !slices.Equal(got, []int{101, 104}) {
		t.Errorf("asked = %v", got)
	}
	if follows, err := db.ReaderFollows(t.Context(), "reader-two"); err != nil || !follows[17] {
		t.Errorf("the Reader follows %v, %v", follows, err)
	}
	if follows, err := db.ReaderFollows(t.Context(), "reader-one"); err != nil || follows[17] {
		t.Errorf("another Reader follows %v, %v", follows, err)
	}
	h.series.refreshes.Add(1)
	h.workers.Wait()
}
