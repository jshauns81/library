package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

func sampleReadingSeries(t *testing.T) adapters.Series {
	t.Helper()
	var result adapters.Series
	if err := json.Unmarshal([]byte(`{"id":7,"name":"Harbor Cycle","author":{"name":"Example Writer"},"books":[
		{"position":1,"book":{"id":31,"title":"The Moth Gate","release_date":"2026-01-07","editions":[{"isbn_13":"9780000000019"}]}},
		{"position":2,"book":{"id":32,"title":"Cipher Tide","release_date":"2026-02-10","editions":[{"isbn_13":"9780000000019"}]}},
		{"position":3,"book":{"id":33,"title":"Beyond the Breakwater","release_date":"2026-12-10"}}
	]}`), &result); err != nil {
		t.Fatal(err)
	}
	result.Picking = adapters.SeriesPicking
	return result
}

func setReadingSeries(t *testing.T, db *store.Store, now time.Time) adapters.Series {
	t.Helper()
	series := sampleReadingSeries(t)
	if err := db.SaveSeries(t.Context(), series, now); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), series.ID, true); err != nil {
		t.Fatal(err)
	}
	return series
}

func readingRequest(t *testing.T, h *Server, username, path, action string, admin bool, origin, token string) *httptest.ResponseRecorder {
	t.Helper()
	method, body := http.MethodGet, ""
	if action != "" {
		method = http.MethodPost
		body = url.Values{"action": {action}, "csrf": {token}}.Encode()
	}
	req := testRequestWithContext(t.Context(), method, "https://hub.example.org"+path, strings.NewReader(body))
	req.Header.Set("X-authentik-username", username)
	if admin {
		req.Header.Set("X-authentik-groups", "test-admins")
	}
	if method == http.MethodPost {
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	return res
}

func TestContinueQuestionAnswersAndAdminUndo(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Date(2026, 1, 10, 12, 30, 0, 0, time.UTC)
	h.poller = poll.New(&fakeClock{now: now})
	series := setReadingSeries(t, db, now)
	fraction := 0.42
	h.poller.Seed(absID, poll.Snapshot{UpdatedAt: now, Data: adapters.Data{Readers: []adapters.Reader{
		{Username: "reader-one", Items: []adapters.Item{{ID: "copy-one", Title: "Spoken Harbor", Kind: "Audiobook", Time: now, Progress: &fraction}}},
	}}})
	index := indexSeries([]store.CachedSeries{{Series: series}})
	copy := adapters.CatalogBook{ID: "copy-one", Title: "Spoken Harbor", Audiobook: "owned", ISBNs: []string{"9780000000019"}}
	catalog := seriesCatalog{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(copy)
		return nil
	}}
	refresh := func() {
		t.Helper()
		if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, nil, func() time.Time { return now }); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	const first = "/matches/abs/copy-one/31"
	const second = "/matches/abs/copy-one/32"
	const origin = "https://hub.example.org"
	assertPage := func(username, path string, admin bool, status int, want ...string) string {
		t.Helper()
		res := readingRequest(t, h, username, path, "", admin, "", "")
		body := res.Body.String()
		if res.Code != status {
			t.Fatalf("%s as %s returned %d: %s", path, username, res.Code, body)
		}
		for _, text := range want {
			if !strings.Contains(body, text) {
				t.Errorf("%s as %s missing %q", path, username, text)
			}
		}
		return body
	}
	post := func(username, path, action string, admin bool, status int, from, token string) {
		t.Helper()
		res := readingRequest(t, h, username, path, action, admin, from, token)
		if res.Code != status {
			t.Fatalf("%s as %s returned %d: %s", action, username, res.Code, res.Body)
		}
	}

	assertPage("reader-one", workshopPath, false, http.StatusOK, "Audiobook · 42%", "Is this Spoken Harbor the audiobook of The Moth Gate?", "Pick another", second+"?confirm=match-yes")
	assertPage("reader-one", first+"?confirm=match-no", false, http.StatusOK, "Reject this pairing?", h.csrfToken(reader{Username: "reader-one"}))
	assertPage("reader-two", first+"?confirm=match-no", false, http.StatusNotFound)
	assertPage("reader-admin", first+"?confirm=match-no", true, http.StatusOK, "Reject this pairing?")
	readerToken := h.csrfToken(reader{Username: "reader-one"})
	adminToken := h.csrfToken(reader{Username: "reader-admin"})
	post("reader-two", first, "match-yes", false, http.StatusForbidden, origin, readerToken)
	post("reader-two", first, "match-yes", false, http.StatusNotFound, origin, h.csrfToken(reader{Username: "reader-two"}))
	post("reader-one", first, "match-no", false, http.StatusForbidden, "https://other.example.org", readerToken)
	post("reader-one", first, "match-no", false, http.StatusSeeOther, origin, readerToken)
	refresh()
	body := assertPage("reader-one", workshopPath, false, http.StatusOK, "Is this Spoken Harbor the audiobook of Cipher Tide?")
	if strings.Contains(body, first+"?confirm=match-yes") {
		t.Fatal("Rejected pairing was proposed after refresh")
	}
	post("reader-admin", second, "match-yes", true, http.StatusSeeOther, origin, adminToken)
	copy.HardcoverID = 31
	refresh()
	matches, err := db.Matches(t.Context())
	if err != nil || len(matches[31]) != 0 || len(matches[32]) != 1 || matches[32][0].Provenance != match.Confirmed {
		t.Fatalf("confirmed answer did not outrank a Hardcover ID: %+v, %v", matches, err)
	}
	assertPage("reader-admin", "/series/7/books/32", true, http.StatusOK, "Confirmed Match", "ISBN or ASIN", "reader-admin", "Spoken Harbor", second+"?confirm=undo-confirmation")
	assertPage("reader-admin", "/series/7/books/31", true, http.StatusOK, "Rejected pairing", "reader-one", first+"?confirm=undo-rejection")
	assertPage("reader-admin", second+"?confirm=undo-confirmation", true, http.StatusOK, "Undo this Confirmed Match?")
	post("reader-one", second, "undo-confirmation", false, http.StatusNotFound, origin, readerToken)
	post("reader-admin", second, "undo-confirmation", true, http.StatusSeeOther, origin, adminToken)
	refresh()
	if matches, err := db.Matches(t.Context()); err != nil || len(matches) != 0 {
		t.Fatalf("rejected candidate was reused after Undo: %+v, %v", matches, err)
	}
	post("reader-admin", first, "undo-rejection", true, http.StatusSeeOther, origin, adminToken)
	refresh()
	if matches, err := db.Matches(t.Context()); err != nil || len(matches[31]) != 1 || matches[31][0].Provenance != match.Hardcover {
		t.Fatalf("Undo did not restore automatic matching: %+v, %v", matches, err)
	}
}

func TestAdminUndoesStoredAnswersAfterUnfollowing(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Now()
	series := setReadingSeries(t, db, now)
	proposals := []store.MatchProposal{
		{BookMatch: store.BookMatch{BookID: 31, Source: absID, ItemID: "copy-one"}, Title: "Spoken Harbor"},
		{BookMatch: store.BookMatch{BookID: 32, Source: absID, ItemID: "copy-two"}, Title: "Spoken Cipher"},
	}
	if err := db.SaveMatchResults(t.Context(), absID, store.MatchResults{Proposals: proposals, Evaluated: []int{31, 32}}, now); err != nil {
		t.Fatal(err)
	}
	if err := db.AnswerMatch(t.Context(), absID, "copy-one", 31, "reader-one", true, now); err != nil {
		t.Fatal(err)
	}
	if err := db.AnswerMatch(t.Context(), absID, "copy-two", 32, "reader-one", false, now); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), series.ID, false); err != nil {
		t.Fatal(err)
	}
	h.series.journeySource = "fixture-source"
	saveWantedBooks(t, db, now, h.series.journeySource, adapters.WantedBook{
		Book:   adapters.CatalogBook{ID: "pending-cipher", Title: "Cipher Tide", HardcoverID: 32},
		Format: "audiobook",
		State:  "transit",
	})
	for _, tc := range []struct {
		bookPath, actionPath, action, copyTitle string
	}{
		{"/series/7/books/31", "/matches/abs/copy-one/31", "undo-confirmation", "Spoken Harbor"},
		{acquisitionBookPath(store.JourneyBookKey(h.series.journeySource, "pending-cipher")), "/matches/abs/copy-two/32", "undo-rejection", "Spoken Cipher"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			confirmPath := tc.actionPath + "?confirm=" + tc.action
			page := readingRequest(t, h, "reader-admin", tc.bookPath, "", true, "", "")
			if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), confirmPath) {
				t.Fatalf("Book page returned %d or omitted Undo", page.Code)
			}
			if got := readingRequest(t, h, "reader-one", confirmPath, "", false, "", ""); got.Code != http.StatusNotFound {
				t.Fatalf("Reader opened Admin Undo with status %d", got.Code)
			}
			got := readingRequest(t, h, "reader-admin", confirmPath, "", true, "", "")
			if got.Code != http.StatusOK || !strings.Contains(got.Body.String(), tc.copyTitle) {
				t.Errorf("Admin Undo confirmation returned %d or omitted %q", got.Code, tc.copyTitle)
			}
			got = readingRequest(t, h, "reader-admin", tc.actionPath, tc.action, true, "https://hub.example.org",
				h.csrfToken(reader{Username: "reader-admin"}))
			if got.Code != http.StatusSeeOther || got.Header().Get("Location") != "/" {
				t.Errorf("Admin Undo returned %d, Location %q", got.Code, got.Header().Get("Location"))
			}
		})
	}
	if answers, err := db.MatchAnswers(t.Context(), "", 0); err != nil || len(answers) != 0 {
		t.Fatalf("stored answers after Undo: %+v, %v", answers, err)
	}
}

func TestHomeMergesFormatsAndShowsUpNextArrivedAndComing(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Date(2026, 1, 10, 12, 30, 0, 0, time.UTC)
	h.poller = poll.New(&fakeClock{now: now})
	h.configPath = writeConfig(t, config{Services: []service{
		{ID: absID, Name: "Audiobookshelf", URL: "https://audio.example.org"},
		{ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org"},
	}})
	_ = setReadingSeries(t, db, now)
	h.series.lazy, _ = adapters.NewLazyLibrarian("https://lazy.example.org", "fixture-token", time.Second)
	started, listened, read := now.Add(-time.Hour), now.Add(-10*time.Minute), now.Add(-2*time.Minute)
	fraction := 0.35
	seed := func(finished bool) {
		h.poller.Seed(absID, poll.Snapshot{UpdatedAt: now, Data: adapters.Data{Readers: []adapters.Reader{
			{Username: "reader-one", Items: []adapters.Item{{ID: "audio-31", Title: "Moth Gate (Unabridged)", Kind: "Audiobook", Time: listened, Progress: &fraction}},
				SeriesProgress: map[string]adapters.ReadPosition{"audio-31": {Fraction: fraction, At: listened, Since: started, Finished: finished}}},
		}}})
	}
	seed(false)
	h.series.bridgeCopies = map[string]map[string]adapters.ReadPosition{
		"reader-one": {"booklore:ebook-31": {Fraction: 0.48, At: read, Since: started}},
	}
	results := func(source string, at time.Time, copies ...store.BookMatch) {
		t.Helper()
		if err := db.SaveMatchResults(t.Context(), source, store.MatchResults{Items: copies, Evaluated: []int{31, 32, 33}}, at); err != nil {
			t.Fatal(err)
		}
	}
	results(absID, started, store.BookMatch{BookID: 31, Source: absID, ItemID: "audio-31", Audiobook: "owned"})
	results(grimmoryID, started, store.BookMatch{BookID: 32, Source: grimmoryID, ItemID: "ebook-32", Ebook: "owned"})
	results(grimmoryID, read, store.BookMatch{BookID: 32, Source: grimmoryID, ItemID: "ebook-32", Ebook: "owned"},
		store.BookMatch{BookID: 31, Source: grimmoryID, ItemID: "ebook-31", Ebook: "owned"})
	results(lazyLibrarianID, started, store.BookMatch{BookID: 32, Source: lazyLibrarianID, ItemID: "wanted-32", Provenance: match.Hardcover})
	if err := h.series.matchBridge(t.Context()); err != nil {
		t.Fatal(err)
	}
	home := func(admin bool, refresh bool) string {
		t.Helper()
		path := workshopPath
		if refresh {
			path += "?refresh=1"
		}
		res := readingRequest(t, h, "reader-one", path, "", admin, "", "")
		if res.Code != http.StatusOK {
			t.Fatalf("Home returned %d: %s", res.Code, res.Body)
		}
		return res.Body.String()
	}
	first := home(false, true)
	if strings.Contains(first, `id="arrived-title"`) {
		t.Fatal("background refresh claimed an Arrived notice")
	}
	body := home(false, false)
	for _, want := range []string{`class="reading-position">Ebook · 48%`, "Audiobook · 35%", "2m ago",
		`href="https://audio.example.org/item/audio-31">Open in Audiobookshelf`, `id="arrived-title"`, "Ebook is now Owned", `id="coming-title"`, "10 February 2026"} {
		if !strings.Contains(body, want) {
			t.Errorf("Home missing %q", want)
		}
	}
	if strings.Count(body, `class="book reading-card"`) != 1 || strings.Contains(body, "Beyond the Breakwater") {
		t.Fatal("Home should show one Continue card and only releases near today")
	}
	if strings.Contains(home(false, false), `id="arrived-title"`) {
		t.Fatal("Arrived notice repeated")
	}

	seed(true)
	body = home(false, false)
	if !strings.Contains(body, "Up next") || !strings.Contains(body, "Cipher Tide") || !strings.Contains(body, "Ebook: Owned") ||
		strings.Contains(body, "Want this") || strings.Contains(body, "Missing") || strings.Contains(body, "48%") {
		t.Fatalf("incorrect Reader Up next: %s", body)
	}
	body = home(true, false)
	if strings.Count(body, ">Want this</a>") != 1 || !strings.Contains(body, `data-dialog="want" data-audiobook`) || strings.Contains(body, "Audiobook: Missing") {
		t.Fatalf("incorrect Admin Up next: %s", body)
	}
}

type readingFixture struct {
	*fixtureDirectory
	books     []adapters.Book
	lookupErr error
	lookups   int
}

func (f *readingFixture) ReadingBooks(context.Context, match.Identity) ([]adapters.Book, error) {
	f.lookups++
	return f.books, f.lookupErr
}

func TestHardcoverDiscoveryFailureSurvivesSuccessfulSeriesRefresh(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Now()
	series := setReadingSeries(t, db, now.Add(-2*seriesRefresh))
	failure := adapters.Failure{Code: "connection_error"}
	remote := &readingFixture{fixtureDirectory: &fixtureDirectory{result: series}, lookupErr: failure}
	h.series.source = remote
	h.series.readingSnapshots = func() map[string]adapters.Data {
		return map[string]adapters.Data{absID: {Readers: []adapters.Reader{
			{Items: []adapters.Item{{ID: "copy-one", Time: now}}},
		}}}
	}
	h.series.catalogs = []seriesCatalog{{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "copy-one", Title: "Spoken Harbor", Authors: []string{"Example Writer"}})
		return nil
	}}}
	err := h.series.refresh(t.Context(), func() time.Time { return now }, make(map[int]time.Time))
	if !errors.Is(err, failure) || remote.calls != 1 {
		t.Fatalf("refresh err = %v, Series fetches = %d", err, remote.calls)
	}
	if got := h.series.observerHealth.Failures()[poll.HardcoverObserver]; got != failure {
		t.Fatalf("Hardcover health = %+v, want %+v", got, failure)
	}
}

func TestBookBridgeStartFollowsMostSpecificSeriesAndCachesLookup(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Date(2026, 1, 10, 12, 30, 0, 0, time.UTC)
	series := sampleReadingSeries(t)
	var book adapters.Book
	if err := json.Unmarshal([]byte(`{"id":31,"title":"The Moth Gate","contributions":[{"author":{"name":"Example Writer"}}],
		"book_series":[{"series":{"id":19,"name":"Coastal Library","books_count":40}},{"series":{"id":7,"name":"Harbor Cycle","books_count":3}}]}`), &book); err != nil {
		t.Fatal(err)
	}
	remote := &readingFixture{fixtureDirectory: &fixtureDirectory{result: series}, books: []adapters.Book{book}}
	h.series.source = remote
	h.series.bridgeCopies = map[string]map[string]adapters.ReadPosition{"reader-one": {"booklore:moth-ebook": {Fraction: 0.45, At: now}}}
	h.series.catalogs = []seriesCatalog{{id: grimmoryID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "moth-ebook", Title: "The Moth Gate", Authors: []string{"Example Writer"}, Ebook: "owned"})
		return nil
	}}}
	for range 2 {
		if err := h.series.refresh(t.Context(), func() time.Time { return now }, make(map[int]time.Time)); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
	}
	followed, err := db.Followed(t.Context())
	if err != nil || len(followed) != 1 || followed[0].ID != 7 || remote.lookups != 1 || remote.calls != 1 {
		t.Fatalf("followed %#v, %v, remote lookups=%d series fetches=%d", followed, err, remote.lookups, remote.calls)
	}
	matches, err := db.Matches(t.Context())
	if err != nil || len(matches[31]) != 1 || matches[31][0].ItemID != "moth-ebook" {
		t.Fatalf("started Book was not matched: %+v, %v", matches, err)
	}
}
