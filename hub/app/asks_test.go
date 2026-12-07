package app

import (
	"encoding/json"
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

	// Later, the ebook arrives in the household library and its Match turns Owned.
	fake.later(time.Hour)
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
	equalCalls(t, "take", pass(t, h, fake), []string{shareEmptyLibrary, assignCall(6, "reader-two", 103)})
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("an answered ask Shared the Book again: %v", wrote)
	}
	h.series.refreshes.Add(1)
	h.workers.Wait()
}

// S2. Asking does not open a Book the household already holds: the ask
// waits for an Admin, who shares it with the ordinary control.
func TestAnAskForABookTheHouseholdHoldsWaitsForAnAdmin(t *testing.T) {
	h, db, fake, calls := askFixture(t)
	fake.later(time.Hour)
	if code := caseRequest(t, h, http.MethodPost, "/case/ask", "reader-two", false, url.Values{"book": {"h104"}}).Code; code != http.StatusNoContent {
		t.Fatalf("ask = %d", code)
	}
	// Only the Format the household lacks is asked of LazyLibrarian.
	for _, call := range calls.list() {
		if strings.Contains(call, " eBook") {
			t.Errorf("LazyLibrarian was asked for an ebook the household holds: %s", call)
		}
	}
	fake.later(time.Hour)
	for range 3 {
		if wrote := pass(t, h, fake); len(wrote) != 0 {
			t.Errorf("a pass after the ask wrote %v", wrote)
		}
	}
	if shares, err := db.Shares(t.Context()); err != nil || len(shares) != 0 {
		t.Fatalf("the ask Shared a Book the household held: %+v, %v", shares, err)
	}
	if ebookHere(t, h, "reader-two", "12") {
		t.Error("the Book is here for the Reader who asked for it")
	}
	if told(t, db, "reader-two", "book_here", "h104:ebook") != 0 {
		t.Error("the Reader was told the Book is here")
	}

	// The Admins are told once, whatever number of passes has run, and the Notice opens the Sharing page.
	notices, err := db.Notices(t.Context(), store.NoticeAdmins, false, 100)
	if err != nil {
		t.Fatal(err)
	}
	var waits []store.Notice
	for _, notice := range notices {
		if notice.Kind == "ask_waiting" {
			waits = append(waits, notice)
		}
	}
	if len(waits) != 1 || waits[0].Title != "Reader Two asked for "+h.bookTitle(t.Context(), 104) || waits[0].URL != "/share/" {
		t.Fatalf("the Admins' Notices of the ask = %+v", waits)
	}
	// A hub that starts again remembers nothing of having told, and still keeps no second Notice.
	h.sharing.toldAsks = nil
	pass(t, h, fake)
	if again, _ := db.Notices(t.Context(), store.NoticeAdmins, false, 100); len(again) != len(notices) {
		t.Errorf("a later pass told the Admins again: %d Notices, then %d", len(notices), len(again))
	}
	if told(t, db, "reader-two", "ask_waiting", waits[0].Subject) != 0 {
		t.Error("the Reader who asked was sent the Admins' Notice")
	}

	// An Admin sees who asked: on the Sharing page, on the Book's Share sheet and under the Reader.
	want := waitingAsk{Reader: "reader-two", Name: "Reader Two", Book: "h104", Title: h.bookTitle(t.Context(), 104), Format: formatEbook}
	if want.Title == "" {
		t.Fatal("the fixture names no Book 104")
	}
	page := sharingPageOf(t, h)
	if !strings.Contains(page, "Ebook, asked for by Reader Two") || !strings.Contains(page, `name="book" value="h104"`) || strings.Contains(page, "Nothing is waiting.") {
		t.Error("the Sharing page does not show the ask")
	}
	if view := shareSheet(t, h, "book=h104"); len(view.Asks) != 1 || view.Asks[0] != want {
		t.Errorf("the Book's sheet says %+v was asked for, want %+v", view.Asks, want)
	}
	if view := readerSheet(t, h, "reader-two"); len(view.Asks) != 1 || view.Asks[0] != want {
		t.Errorf("the Reader's asks = %+v", view.Asks)
	}
	if view := readerSheet(t, h, "reader-one"); len(view.Asks) != 0 {
		t.Errorf("another Reader's asks = %+v", view.Asks)
	}
	if view := shareSheet(t, h, "book=h900"); len(view.Asks) != 0 {
		t.Errorf("another Book's asks = %+v", view.Asks)
	}

	// The page's own Share button is the ordinary give.
	response := caseRequest(t, h, http.MethodPost, "/share/give", "test-admin", true,
		url.Values{"reader": {"reader-two"}, "kind": {"book"}, "format": {"ebook"}, "book": {"h104"}, "back": {"1"}})
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/share/" {
		t.Fatalf("the page's Share = %d to %q", response.Code, response.Header().Get("Location"))
	}
	select {
	case <-h.sharing.wake:
	default:
		t.Error("the page's Share did not ask for a pass")
	}
	pass(t, h, fake)
	pass(t, h, fake)
	if !ebookHere(t, h, "reader-two", "12") {
		t.Error("the Book an Admin Shared is not here for the Reader")
	}
	if page = sharingPageOf(t, h); !strings.Contains(page, "Nothing is waiting.") {
		t.Error("the ask an Admin answered still waits")
	}
	if view := shareSheet(t, h, "book=h104"); len(view.Asks) != 0 {
		t.Errorf("the sheet still says %+v was asked for", view.Asks)
	}
	h.series.refreshes.Add(1)
	h.workers.Wait()
}

// S3. One Reader asks for only so much.
func TestAReaderAsksForOnlySoManyBooks(t *testing.T) {
	refused := func(t *testing.T, h *Server, target string, form url.Values, code string) {
		t.Helper()
		response := caseRequest(t, h, http.MethodPost, target, "reader-two", false, form)
		var body struct{ Error, Message string }
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusTooManyRequests ||
			body.Error != code || body.Message == "" || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("POST %s %v = %d %s, want 429 %s with a message", target, form, response.Code, response.Body, code)
		}
		select {
		case <-h.sharing.wake:
			t.Error("a refused ask asked for a pass")
		default:
		}
	}
	untouched := func(t *testing.T, h *Server, db *store.Store, calls *lazyCalls, asked int) {
		t.Helper()
		if seen := calls.list(); len(seen) != 0 {
			t.Errorf("a refused ask reached LazyLibrarian: %v", seen)
		}
		if got := askedBooks(t, db, "reader-two"); len(got) != asked {
			t.Errorf("a refused ask was kept: %d asks, want %d", len(got), asked)
		}
		if follows, err := db.ReaderFollows(t.Context(), "reader-two"); err != nil || len(follows) != 0 {
			t.Errorf("a refused ask followed %v, %v", follows, err)
		}
		h.series.refreshes.Add(1)
		h.workers.Wait()
	}
	fill := func(t *testing.T, db *store.Store, count int, at time.Time, answered bool) {
		t.Helper()
		for book := 5001; book <= 5000+count; book++ {
			if err := db.AddBookAsk(t.Context(), store.BookAsk{Reader: "reader-two", BookID: book, AskedAt: at}); err != nil {
				t.Fatal(err)
			}
		}
		asks, err := db.BookAsksBy(t.Context(), "reader-two")
		if err != nil {
			t.Fatal(err)
		}
		for _, ask := range asks {
			for _, format := range []string{formatEbook, formatAudiobook} {
				if answered {
					if err := db.StampBookAsk(t.Context(), ask.ID, format, at); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}

	t.Run("open asks", func(t *testing.T) {
		h, db, fake, calls := askFixture(t)
		fill(t, db, askMostOpen, fake.now.Add(-72*time.Hour), false)
		refused(t, h, "/case/ask", url.Values{"book": {"h105"}, "series": {"17"}}, "too_many_asks")
		refused(t, h, "/case/ask-series", url.Values{"series": {"17"}}, "too_many_asks")
		untouched(t, h, db, calls, askMostOpen)
	})
	t.Run("asks in a day", func(t *testing.T) {
		h, db, fake, calls := askFixture(t)
		fill(t, db, askMostDaily, fake.now.Add(-time.Hour), true)
		refused(t, h, "/case/ask", url.Values{"book": {"h105"}, "series": {"17"}}, "too_many_today")
		refused(t, h, "/case/ask-series", url.Values{"series": {"17"}}, "too_many_today")
		untouched(t, h, db, calls, askMostDaily)
		// A day later they may ask again.
		fake.later(24 * time.Hour)
		if code := caseRequest(t, h, http.MethodPost, "/case/ask", "reader-two", false, url.Values{"book": {"h105"}}).Code; code != http.StatusNoContent {
			t.Errorf("an ask a day later = %d", code)
		}
		h.series.refreshes.Add(1)
		h.workers.Wait()
	})
	t.Run("a Series that would pass the limit", func(t *testing.T) {
		h, db, fake, calls := askFixture(t)
		// Series 17 has two novels: one more than the day has left.
		fill(t, db, askMostDaily-1, fake.now.Add(-time.Hour), true)
		refused(t, h, "/case/ask-series", url.Values{"series": {"17"}}, "too_many_today")
		untouched(t, h, db, calls, askMostDaily-1)
	})
	t.Run("the same Book again", func(t *testing.T) {
		h, db, fake, calls := askFixture(t)
		form := func() url.Values { return url.Values{"book": {"h105"}} }
		if code := caseRequest(t, h, http.MethodPost, "/case/ask", "reader-two", false, form()).Code; code != http.StatusNoContent {
			t.Fatalf("ask = %d", code)
		}
		<-h.sharing.wake
		// Once more is let through, as when LazyLibrarian did not answer the first time.
		if code := caseRequest(t, h, http.MethodPost, "/case/ask", "reader-two", false, form()).Code; code != http.StatusNoContent {
			t.Fatalf("ask again = %d", code)
		}
		<-h.sharing.wake
		before := len(calls.list())
		refused(t, h, "/case/ask", form(), "asked_already")
		if after := len(calls.list()); after != before {
			t.Errorf("an ask repeated at once reached LazyLibrarian %d more times", after-before)
		}
		fake.later(askAgainAfter)
		if code := caseRequest(t, h, http.MethodPost, "/case/ask", "reader-two", false, form()).Code; code != http.StatusNoContent {
			t.Errorf("ask again after a while = %d", code)
		}
		if got := askedBooks(t, db, "reader-two"); !slices.Equal(got, []int{105}) {
			t.Errorf("asked = %v", got)
		}
		h.series.refreshes.Add(1)
		h.workers.Wait()
	})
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

func TestAnAskedBookIsNamedAsTheHouseholdsCopyWhenTheCatalogueForgotIt(t *testing.T) {
	copies := []store.LibraryCopy{{ItemID: "a", Title: " "}, {ItemID: "b", Title: "The Brass Sparrow"}}
	for _, c := range []struct {
		known  string
		copies []store.LibraryCopy
		want   string
	}{
		{"Ember Ledger", copies, "Ember Ledger"},
		{"", copies, "The Brass Sparrow"},
		{" ", nil, "A Book"},
	} {
		if got := askTitle(c.known, c.copies); got != c.want {
			t.Errorf("askTitle(%q) = %q, want %q", c.known, got, c.want)
		}
	}
}
