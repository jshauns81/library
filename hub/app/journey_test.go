package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

var journeyTestTime = time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)

func saveWantedBooks(t *testing.T, db *store.Store, at time.Time, source string, books ...adapters.WantedBook) {
	t.Helper()
	if err := db.SaveAcquisition(t.Context(), source, adapters.Data{WantedBooks: books}, at, nil); err != nil {
		t.Fatal(err)
	}
}

func testJourney(t *testing.T, db *store.Store, source, id, format string) (store.Journey, []store.JourneyStep) {
	t.Helper()
	journeys, err := db.Journeys(t.Context(), source, store.JourneyBookKey(source, id))
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range journeys {
		if j.Format == format {
			steps, err := db.JourneySteps(t.Context(), j.ID)
			if err != nil {
				t.Fatal(err)
			}
			return j, steps
		}
	}
	t.Fatalf("missing Journey for %s in %s", id, format)
	return store.Journey{}, nil
}

func TestJourneyTransitionsRestartAndRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	db := testDB(t, path)
	const source = "synthetic-source"
	created := journeyTestTime
	book := adapters.CatalogBook{ID: "oz", Title: "The Wonderful Wizard of Oz", HardcoverID: 101}
	wantedEbook := adapters.WantedBook{Book: book, Format: "ebook", State: "wanted"}
	wantedAudio := adapters.WantedBook{Book: book, Format: "audiobook", State: "wanted"}
	saveWantedBooks(t, db, created, source, wantedEbook, wantedAudio)
	saveWantedBooks(t, db, created.Add(time.Minute), source, wantedEbook, wantedAudio)
	downloading := created.Add(time.Hour)
	snatch := wantedEbook
	snatch.State = "transit"
	// A change mid-poll can return both observations for the same Format.
	saveWantedBooks(t, db, downloading, source, snatch, wantedEbook, wantedAudio)

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = testDB(t, path)
	saveWantedBooks(t, db, downloading.Add(time.Minute), source, wantedAudio)
	j, steps := testJourney(t, db, source, "oz", "ebook")
	if j.Stage != store.StageDownloading || !j.Hidden || !slices.Equal(steps, []store.JourneyStep{
		{Stage: store.StageWanted, At: created}, {Stage: store.StageDownloading, At: downloading},
	}) {
		t.Fatalf("Journey after restart: %+v, steps %+v", j, steps)
	}

	h := &seriesHub{db: db, journeySource: source}
	entry := testSeries(t, 17, "Oz")
	index := indexSeries([]store.CachedSeries{{Series: entry}})
	targets, err := h.journeyTargets(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	arrived := downloading.Add(time.Hour)
	ebookShelf := seriesCatalog{id: grimmoryID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "20", HardcoverID: 101, Ebook: "owned"})
		return errors.New("synthetic partial catalogue failure")
	}}
	if err := h.refreshMatches(t.Context(), ebookShelf, index, targets, nil, func() time.Time { return arrived }); err == nil {
		t.Fatal("partial catalogue refresh should fail")
	}
	if current, _ := testJourney(t, db, source, "oz", "ebook"); current.Stage != store.StageDownloading {
		t.Fatal("a Match from a partial catalogue recorded arrival")
	}
	ebookShelf.fetch = func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "20", HardcoverID: 101, Ebook: "owned"})
		return nil
	}
	for _, at := range []time.Time{arrived, arrived.Add(time.Minute)} {
		if err := h.refreshMatches(t.Context(), ebookShelf, index, targets, nil, func() time.Time { return at }); err != nil {
			t.Fatal(err)
		}
	}
	j, steps = testJourney(t, db, source, "oz", "ebook")
	if j.Stage != store.StageLibrary || !j.Since.Equal(arrived) || !slices.Equal(steps, []store.JourneyStep{
		{Stage: store.StageWanted, At: created}, {Stage: store.StageDownloading, At: downloading}, {Stage: store.StageLibrary, At: arrived},
	}) {
		t.Fatalf("arrived Journey: %+v, steps %+v", j, steps)
	}
	if audio, _ := testJourney(t, db, source, "oz", "audiobook"); audio.Stage != store.StageWanted {
		t.Fatalf("ebook arrival changed the audiobook: %+v", audio)
	}
	links, err := db.JourneyLinks(t.Context(), source, j.BookKey)
	if err != nil || len(links) != 1 || links[0].ItemID != "20" {
		t.Fatalf("Journey links: %+v, %v", links, err)
	}

	saveWantedBooks(t, db, arrived.Add(time.Hour), source, snatch, wantedAudio)
	if err := db.ExpireJourneys(t.Context(), arrived.Add(store.JourneyRetention-time.Second)); err != nil {
		t.Fatal(err)
	}
	testJourney(t, db, source, "oz", "ebook")
	expiry := arrived.Add(store.JourneyRetention)
	if err := db.ExpireJourneys(t.Context(), expiry); err != nil {
		t.Fatal(err)
	}
	saveWantedBooks(t, db, expiry.Add(time.Minute), source, snatch, wantedAudio)
	remaining, err := db.Journeys(t.Context(), source, "")
	if err != nil || len(remaining) != 1 || remaining[0].Format != "audiobook" {
		t.Fatalf("Journeys after retention: %+v, %v", remaining, err)
	}
	if steps, err := db.JourneySteps(t.Context(), j.ID); err != nil || len(steps) != 0 {
		t.Fatalf("expired stage history remained: %v, %v", steps, err)
	}

}

func TestJourneyHiddenWantedCanReturn(t *testing.T) {
	_, db := setupSeries(t)
	const source = "synthetic-source"
	book := adapters.WantedBook{Book: adapters.CatalogBook{ID: "island", Title: "Treasure Island"},
		Format: "audiobook", State: "wanted"}
	saveWantedBooks(t, db, journeyTestTime, source, book)
	saveWantedBooks(t, db, journeyTestTime.Add(time.Minute), source)
	current, _ := testJourney(t, db, source, book.Book.ID, book.Format)
	if !current.Hidden {
		t.Fatalf("Journey absent from LazyLibrarian should be hidden: %+v", current)
	}
	returned := journeyTestTime.Add(3 * time.Hour)
	saveWantedBooks(t, db, returned, source, book)
	current, steps := testJourney(t, db, source, book.Book.ID, book.Format)
	if current.Hidden || !current.Since.Equal(returned) || len(steps) != 2 {
		t.Fatalf("Journey returned with wrong stage history: %+v, %+v", current, steps)
	}
}

func TestJourneyDownloadThatDisappearsExpiresWithoutArrival(t *testing.T) {
	_, db := setupSeries(t)
	const source = "synthetic-source"
	book := adapters.WantedBook{Book: adapters.CatalogBook{ID: "garden", Title: "The Secret Garden"},
		Format: "ebook", State: "transit"}
	ended := journeyTestTime.Add(time.Hour)
	saveWantedBooks(t, db, journeyTestTime, source, book)
	saveWantedBooks(t, db, ended, source)
	saveWantedBooks(t, db, ended.Add(time.Hour), source)
	j, _ := testJourney(t, db, source, book.Book.ID, book.Format)
	if j.Stage != store.StageDownloading || !j.Hidden {
		t.Fatalf("disappeared Downloading Journey: %+v", j)
	}
	if err := db.ExpireJourneys(t.Context(), ended.Add(store.JourneyRetention-time.Second)); err != nil {
		t.Fatal(err)
	}
	testJourney(t, db, source, book.Book.ID, book.Format)
	if err := db.ExpireJourneys(t.Context(), ended.Add(store.JourneyRetention)); err != nil {
		t.Fatal(err)
	}
	if journeys, err := db.Journeys(t.Context(), source, ""); err != nil || len(journeys) != 0 {
		t.Fatalf("ended Journey survived expiry: %+v, %v", journeys, err)
	}
}

func TestOwnedFormatRecordsArrivalAndCanBeRequestedAgain(t *testing.T) {
	_, db := setupSeries(t)
	ctx := t.Context()
	const source = "synthetic-source"
	book := adapters.CatalogBook{ID: "garden", Title: "The Secret Garden"}
	request := adapters.WantedBook{Book: book, Format: "ebook", State: "wanted"}
	snatched := request
	snatched.State = "transit"
	at := journeyTestTime
	if err := db.ReplaceMatchResults(ctx, lazyLibrarianID, []store.BookMatch{
		{BookID: 41, ItemID: book.ID, Provenance: "title_author"},
	}, nil, nil, at); err != nil {
		t.Fatal(err)
	}
	copy := store.BookMatch{BookID: 41, ItemID: "12", Ebook: "owned", Provenance: "hardcover_id"}
	if err := db.ReplaceMatchResults(ctx, grimmoryID, []store.BookMatch{copy}, nil, nil, at); err != nil {
		t.Fatal(err)
	}
	saveWantedBooks(t, db, at, source, request)
	saveWantedBooks(t, db, at.Add(time.Hour), source, snatched)
	j, steps := testJourney(t, db, source, book.ID, request.Format)
	if j.Stage != store.StageLibrary || !slices.Equal(steps, []store.JourneyStep{{Stage: store.StageLibrary, At: at}}) {
		t.Fatalf("already Owned Journey recorded active stages: %+v, steps %+v", j, steps)
	}
	retry := at.Add(2 * time.Hour)
	if err := db.ReplaceMatchResults(ctx, grimmoryID, nil, nil, map[string][]store.Arrival{}, retry); err != nil {
		t.Fatal(err)
	}
	saveWantedBooks(t, db, retry, source, request)
	j, steps = testJourney(t, db, source, book.ID, request.Format)
	if j.Stage != store.StageWanted || !slices.Equal(steps, []store.JourneyStep{{Stage: store.StageWanted, At: retry}}) {
		t.Fatalf("new request did not start a fresh Journey: %+v, steps %+v", j, steps)
	}
	arrivedAgain := retry.Add(time.Hour)
	arrivals := map[string][]store.Arrival{j.ID: {{ItemID: copy.ItemID, Ebook: true}}}
	if err := db.ReplaceMatchResults(ctx, grimmoryID, []store.BookMatch{copy}, nil, arrivals, arrivedAgain); err != nil {
		t.Fatal(err)
	}
	j, steps = testJourney(t, db, source, book.ID, request.Format)
	if j.Stage != store.StageLibrary || !slices.Equal(steps, []store.JourneyStep{{Stage: store.StageWanted, At: retry}, {Stage: store.StageLibrary, At: arrivedAgain}}) {
		t.Fatalf("new request did not record a second arrival: %+v, steps %+v", j, steps)
	}
}

func TestJourneyPagesAndNeedsAttention(t *testing.T) {
	h, db := setupSeries(t)
	h.series.journeySource = "synthetic-source"
	h.configPath = writeConfig(t, config{Services: []service{
		{ID: absID, Name: "Audiobookshelf", URL: "https://audio.example.org/"},
		{ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org/"},
		{ID: lazyLibrarianID, Name: "<LazyLibrarian>", URL: "https://staff.example.org/seedbox/", Admin: true},
	}})
	h.intervals[grimmoryID] = time.Minute
	now := journeyTestTime
	h.poller = poll.New(&fakeClock{now: now})
	h.poller.Seed(absID, poll.Snapshot{StaleSince: now, UpdatedAt: now.Add(-time.Minute), Data: adapters.Data{
		Readers: []adapters.Reader{{Username: "test-reader", SeriesProgress: map[string]adapters.ReadPosition{
			"audio-104": {Fraction: 0.45},
		}}}}})
	h.poller.Seed(grimmoryID, poll.Snapshot{StaleSince: now})

	series := testSeries(t, 17, "Oz")
	if err := db.SaveSeries(t.Context(), series, now); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), series.ID, true); err != nil {
		t.Fatal(err)
	}
	want := adapters.WantedBook{Format: "ebook", State: "wanted",
		Book: adapters.CatalogBook{ID: "oz-104", HardcoverID: 104, Title: "Other display title"}}
	snatch := adapters.WantedBook{Format: "audiobook", State: "transit",
		Book: adapters.CatalogBook{ID: "island", Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}}
	fail := adapters.WantedBook{Format: "ebook", State: "wanted", Failed: true,
		Book: adapters.CatalogBook{ID: "synthetic-external", Title: "<script>external</script>", Authors: []string{"Example Author"}}}
	saveWantedBooks(t, db, now.Add(-80*time.Hour), h.series.journeySource, want)
	saveWantedBooks(t, db, now.Add(-26*time.Hour), h.series.journeySource, want, snatch)
	saveWantedBooks(t, db, now, h.series.journeySource, want, snatch, fail)

	index := indexSeries([]store.CachedSeries{{Series: series}})
	targets, err := h.series.journeyTargets(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	catalog := seriesCatalog{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "audio-104", HardcoverID: 104, Audiobook: "owned"})
		emit(adapters.CatalogBook{ID: "conflict", HardcoverID: 9001, Title: "The Cowardly Lion and the Hungry Tiger",
			Authors: []string{"L. Frank Baum"}, Audiobook: "owned"})
		return nil
	}}
	if err := h.series.refreshMatches(t.Context(), catalog, index, targets, nil, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}

	get := func(path, identity string, admin bool) *httptest.ResponseRecorder {
		t.Helper()
		req := testRequest(http.MethodGet, "https://hub.example.org"+path, nil)
		req.Header.Set("X-authentik-username", identity)
		if admin {
			req.Header.Set("X-authentik-groups", "test-admins")
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if got := out.Header().Get("Content-Security-Policy"); got != contentSecurityPolicy {
			t.Errorf("CSP = %q", got)
		}
		return out
	}
	assertBody := func(response *httptest.ResponseRecorder, includes, excludes []string) {
		t.Helper()
		if response.Code != http.StatusOK {
			t.Fatalf("page returned %d: %s", response.Code, response.Body)
		}
		for _, want := range includes {
			if !strings.Contains(response.Body.String(), want) {
				t.Errorf("page missing %q", want)
			}
		}
		for _, unwanted := range excludes {
			if strings.Contains(response.Body.String(), unwanted) {
				t.Errorf("page exposed %q", unwanted)
			}
		}
	}
	const path = "/series/17/books/104"
	external := acquisitionBookPath(store.JourneyBookKey(h.series.journeySource, fail.Book.ID))
	adminHome := get(workshopPath, "test-admin", true)
	body := adminHome.Body.String()
	attentionIndex, continueIndex := strings.Index(body, `id="needs-attention"`), strings.Index(body, `id="continue"`)
	if attentionIndex < 0 || continueIndex < 0 || attentionIndex >= continueIndex {
		t.Fatal("Needs attention must appear before Continue when it has items")
	}
	assertBody(adminHome,
		[]string{"On the way", "Needs attention", "Wanted past the wait limit", "Downloading past the wait limit",
			"failed or was rejected", "could not be matched", "Stale since", "could not reach this Service", "Fix in LazyLibrarian", ">Failed</span>", ">Wait limit</span>", ">Match</span>",
			"&lt;img src=x&gt;", "&lt;script&gt;external&lt;/script&gt;", "&lt;LazyLibrarian&gt;", path, external,
			"https://staff.example.org/seedbox/history"},
		[]string{"<img src=x>", "<script>external</script>", fail.Book.ID})
	assertBody(get(path, "test-admin", true),
		[]string{"Journey timeline", "Ebook: Wanted", "Audiobook: Owned", "2026-01-01T04:00:00Z", "Syncing", "Bookdrop",
			"Not observed · Syncing, Bookdrop", "Fix in LazyLibrarian", "https://audio.example.org/item/audio-104"},
		[]string{"<img src=x>", "In progress · 45%"})
	assertBody(get(path, "test-reader", false),
		[]string{"In progress · 45%", "Audiobook: Owned", ">Mark as read</a>", "https://audio.example.org/item/audio-104"},
		[]string{"Wanted", "Downloading", "Journey timeline", "Syncing", "Want this", "2026-01-01T04:00:00Z"})
	assertBody(get(workshopPath, "test-reader", false), nil,
		[]string{"id=\"on-the-way\"", "Needs attention", "Harbor of Lanterns", "staff.example.org", external, "Waiting for"})
	assertBody(get(external, "test-admin", true), []string{"Journey timeline", "&lt;script&gt;external&lt;/script&gt;"}, nil)
	for identity, want := range map[string]int{"test-reader": http.StatusNotFound, "": http.StatusUnauthorized} {
		if response := get(external, identity, identity == ""); response.Code != want {
			t.Errorf("restricted Book page for %q = %d", identity, response.Code)
		}
	}
}

func TestJourneyWaitLimits(t *testing.T) {
	now := journeyTestTime
	clock := &fakeClock{now: now}
	for _, tc := range []struct {
		stage  string
		wait   time.Duration
		hidden bool
		limits journeyLimits
		want   bool
	}{
		{store.StageWanted, 72 * time.Hour, false, journeyLimits{}, false},
		{store.StageWanted, 72*time.Hour + time.Second, false, journeyLimits{}, true},
		{store.StageDownloading, 24 * time.Hour, false, journeyLimits{}, false},
		{store.StageDownloading, 24*time.Hour + time.Second, false, journeyLimits{}, true},
		{store.StageWanted, 75 * time.Hour, true, journeyLimits{}, false},
		{store.StageLibrary, 90 * 24 * time.Hour, false, journeyLimits{}, false},
		{store.StageDownloading, 2 * time.Hour, false, journeyLimits{downloading: time.Hour}, true},
		{store.StageWanted, 2 * time.Hour, false, journeyLimits{wanted: 3 * time.Hour}, false},
	} {
		if got := tc.limits.stuck(store.Journey{Stage: tc.stage, Since: now.Add(-tc.wait), Hidden: tc.hidden}, clock.Now()); got != tc.want {
			t.Errorf("%+v: stuck returned %t", tc, got)
		}
	}
}

func TestActiveJourneysOnSeriesAndNextCards(t *testing.T) {
	h, db := setupSeries(t)
	h.series.journeySource = "synthetic-source"
	series := testSeries(t, 17, "Oz")
	preview := testSeries(t, 18, "Oz Preview")
	for _, result := range []adapters.Series{series, preview} {
		if err := db.SaveSeries(t.Context(), result, journeyTestTime); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetFollowed(t.Context(), series.ID, true); err != nil {
		t.Fatal(err)
	}
	book := adapters.CatalogBook{ID: "oz", HardcoverID: 101, Title: "The Wonderful Wizard of Oz"}
	saveWantedBooks(t, db, journeyTestTime, h.series.journeySource,
		adapters.WantedBook{Book: book, Format: "ebook", State: "wanted"},
		adapters.WantedBook{Book: book, Format: "audiobook", State: "transit"})
	if err := db.ReplaceMatchResults(t.Context(), lazyLibrarianID, []store.BookMatch{
		{BookID: book.HardcoverID, ItemID: book.ID, Provenance: "hardcover_id"},
	}, nil, nil, journeyTestTime); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("an active Journey should block stale request forms")
		http.Error(w, "unexpected request", http.StatusConflict)
	}))
	t.Cleanup(upstream.Close)
	lazy, err := adapters.NewLazyLibrarian(upstream.URL, "test-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.series.lazy = lazy
	if code, err := h.series.want(t.Context(), series.ID, book, "audiobook"); err != nil || code != http.StatusSeeOther {
		t.Fatalf("repeat request for On the way Format = %d, %v", code, err)
	}
	get := func(path string) string {
		t.Helper()
		req := testRequest(http.MethodGet, "https://hub.example.org"+path, nil)
		req.Header.Set("X-authentik-username", "test-reader")
		req.Header.Set("X-authentik-groups", "test-admins")
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != http.StatusOK {
			t.Fatalf("%s returned %d: %s", path, out.Code, out.Body)
		}
		return out.Body.String()
	}
	home := get(workshopPath)
	for _, label := range []string{"Ebook: Wanted", "Audiobook: On the way", "Missing"} {
		if strings.Contains(home, label) {
			t.Errorf("Home shows acquisition badge %q", label)
		}
	}
	for _, path := range []string{"/series/17", "/series/17/books/101"} {
		body := get(path)
		for _, want := range []string{"Ebook: Wanted", "Audiobook: On the way"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
	}
	activePreview := get("/series/18/books/101")
	if !strings.Contains(activePreview, "Journey timeline") || !strings.Contains(activePreview, "Audiobook inbox") ||
		!strings.Contains(activePreview, "Bookdrop") || strings.Contains(activePreview, "No Journey recorded.") {
		t.Fatal("unfollowed Book page missed its Journey history")
	}
	if strings.Contains(get("/series/18/books/102"), "Journey timeline") {
		t.Fatal("unfollowed Book page showed an empty Journey timeline")
	}
}

func TestAcquisitionBookUsesEnrichedHardcoverIDForProgress(t *testing.T) {
	h, db := setupSeries(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/status/progress" {
			if r.Header.Get("X-Test-Reader") != "test-reader" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"mappings":[{"abs_id":"booklore:27","states":{"kosync":{"percentage":42}}}]}`)
			return
		}
		q := r.URL.Query()
		switch q.Get("cmd") {
		case "getAllBooks":
			if q.Get("status") == "Snatched" {
				fmt.Fprint(w, `[{"BookID":"garden","BookName":"The Secret Garden","AuthorName":"Frances Hodgson Burnett"}]`)
			} else {
				fmt.Fprint(w, `[]`)
			}
		case "getHistory":
			fmt.Fprint(w, `[]`)
		case "getBook":
			if q.Get("id") != "garden" {
				t.Error("wrong LazyLibrarian Book requested")
			}
			fmt.Fprint(w, `{"book":[{"BookID":"garden","hc_id":702}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	lazy, err := adapters.NewLazyLibrarian(upstream.URL, "test-token", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.series.bridge, err = adapters.NewBookBridgeProgress(upstream.URL, "test-reader", "X-Test-Reader", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.series.positions = make(map[string]map[int]adapters.ReadPosition)
	data, err := lazy.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	source := sourceFingerprint(upstream.URL)
	h.series.journeySource = source
	saveWantedBooks(t, db, journeyTestTime, source, data.WantedBooks...)
	index := indexSeries(nil)
	targets, err := h.series.journeyTargets(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	catalog := seriesCatalog{id: grimmoryID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "27", HardcoverID: 702, Ebook: "owned"})
		return nil
	}}
	if err := h.series.refreshMatches(t.Context(), catalog, index, targets, nil, func() time.Time { return journeyTestTime }); err != nil {
		t.Fatal(err)
	}
	if err := h.series.refreshBridge(t.Context(), index); err != nil {
		t.Fatal(err)
	}
	path := acquisitionBookPath(store.JourneyBookKey(source, "garden"))
	req := testRequest(http.MethodGet, "https://hub.example.org"+path, nil)
	req.Header.Set("X-authentik-username", "test-reader")
	req.Header.Set("X-authentik-groups", "test-admins")
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	if out.Code != http.StatusOK || !strings.Contains(out.Body.String(), "In progress · 42%") ||
		!strings.Contains(out.Body.String(), "Ebook: Owned") || !strings.Contains(out.Body.String(), "Frances Hodgson Burnett") {
		t.Fatalf("acquisition Book page missed reading state or ownership: %d %s", out.Code, out.Body)
	}
}

func TestJourneyOutsideFollowedSeriesRetainsAllOwningServiceLinks(t *testing.T) {
	h, db := setupSeries(t)
	h.series.journeySource = "synthetic-source"
	at := journeyTestTime
	book := adapters.CatalogBook{ID: "island", Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	want := adapters.WantedBook{Book: book, Format: "ebook", State: "transit"}
	saveWantedBooks(t, db, at, h.series.journeySource, want)
	index := indexSeries(nil)
	targets, err := h.series.journeyTargets(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{absID, grimmoryID} {
		catalog := seriesCatalog{id: source, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
			copy := book
			if source == absID {
				copy.ID, copy.Audiobook = "island-audio", "owned"
			} else {
				copy.ID, copy.Ebook = "22", "owned"
			}
			emit(copy)
			return nil
		}}
		if err := h.series.refreshMatches(t.Context(), catalog, index, targets, nil, func() time.Time { return at.Add(time.Hour) }); err != nil {
			t.Fatal(err)
		}
		if j, _ := testJourney(t, db, h.series.journeySource, want.Book.ID, want.Format); source == absID && j.Stage != store.StageDownloading {
			t.Fatal("owning the audiobook ended the ebook Journey")
		}
	}
	j, _ := testJourney(t, db, h.series.journeySource, want.Book.ID, want.Format)
	links, err := db.JourneyLinks(t.Context(), h.series.journeySource, j.BookKey)
	if err != nil || len(links) != 2 || j.Stage != store.StageLibrary ||
		store.Availability(links, "ebook") != "owned" || store.Availability(links, "audiobook") != "owned" {
		t.Fatalf("Journey = %+v, links = %+v, error = %v", j, links, err)
	}
	audio := adapters.WantedBook{Book: book, Format: "audiobook", State: "wanted"}
	saveWantedBooks(t, db, at.Add(2*time.Hour), h.series.journeySource, want, audio)
	if j, steps := testJourney(t, db, h.series.journeySource, book.ID, audio.Format); j.Stage != store.StageLibrary || len(steps) != 1 {
		t.Fatalf("arrival link should complete already-Owned audio: %+v, steps %+v", j, steps)
	}
}

func TestJourneyMatchIssueResolution(t *testing.T) {
	h, db := setupSeries(t)
	series := testSeries(t, 17, "Oz")
	series.Books[2].Book.Editions = series.Books[0].Book.Editions
	index := indexSeries([]store.CachedSeries{{Series: series}})
	catalog := seriesCatalog{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "ambiguous", ISBNs: []string{"9780000000019"}, Audiobook: "owned"})
		return nil
	}}
	clock := func() time.Time { return journeyTestTime }
	if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, nil, clock); err != nil {
		t.Fatal(err)
	}
	issues, err := db.MatchIssues(t.Context())
	if want := []store.MatchIssue{{BookID: 101, Source: absID, Reason: "ambiguous"}, {BookID: 102, Source: absID, Reason: "ambiguous"}}; err != nil || !slices.Equal(issues, want) {
		t.Fatalf("Match issues = %+v, error %v, want %+v", issues, err, want)
	}
	catalog.fetch = func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "ambiguous", HardcoverID: 101, ISBNs: []string{"9780000000019"}, Audiobook: "owned"})
		return nil
	}
	if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, nil, clock); err != nil {
		t.Fatal(err)
	}
	if issues, err := db.MatchIssues(t.Context()); err != nil || len(issues) != 0 {
		t.Fatalf("resolved Match issues = %+v, error %v", issues, err)
	}
}

func TestCommonTitleAcrossLargeCatalogDoesNotCreateMatchIssues(t *testing.T) {
	h, db := setupSeries(t)
	index := indexSeries([]store.CachedSeries{{Series: testSeries(t, 17, "Oz")}})
	catalog := seriesCatalog{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		for n := range 5000 {
			id := fmt.Sprintf("copy-%d", n)
			emit(adapters.CatalogBook{ID: id, Title: "The Wonderful Wizard of Oz", HardcoverID: 1000 + n,
				Authors: []string{fmt.Sprintf("Writer Synthetic%d", n)}, Audiobook: "owned"})
		}
		return nil
	}}
	if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, nil, func() time.Time { return journeyTestTime }); err != nil {
		t.Fatal(err)
	}
	if issues, err := db.MatchIssues(t.Context()); err != nil || len(issues) != 0 {
		t.Fatalf("unrelated authors should leave no Match issues: %+v, %v", issues, err)
	}
}

func TestArrivedJourneyAloneDoesNotScanCatalogues(t *testing.T) {
	server, db := setupSeries(t)
	h := server.series
	h.journeySource = "fixture-source"
	book := adapters.CatalogBook{ID: "fixture", Title: "Fixture Book", Authors: []string{"Example Writer"}}
	want := adapters.WantedBook{Book: book, Format: "ebook", State: "transit"}
	saveWantedBooks(t, db, journeyTestTime, h.journeySource, want)
	calls := 0
	missing := false
	h.catalogs = []seriesCatalog{{id: grimmoryID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		calls++
		if !missing {
			copy := book
			copy.ID, copy.Ebook = "fixture-copy", "owned"
			emit(copy)
		}
		return nil
	}}}
	refresh := func(at time.Time) {
		t.Helper()
		if err := h.refresh(t.Context(), func() time.Time { return at }, nil); err != nil {
			t.Fatal(err)
		}
	}
	refresh(journeyTestTime)
	j, _ := testJourney(t, db, h.journeySource, book.ID, want.Format)
	if j.Stage != store.StageLibrary || calls != 1 {
		t.Fatalf("active Journey did not arrive, stage = %s, calls = %d", j.Stage, calls)
	}
	refresh(journeyTestTime.Add(time.Minute))
	links, err := db.JourneyLinks(t.Context(), h.journeySource, j.BookKey)
	if calls != 1 || err != nil || len(links) != 1 || links[0].ItemID != "fixture-copy" {
		t.Fatalf("refresh scanned for an arrived Journey or lost its saved link: calls = %d, links = %+v, error = %v", calls, links, err)
	}

	// A scan for a separate active Journey can still detect removal of the known copy.
	missing = true
	other := want
	other.Book.ID, other.Book.Title = "another-fixture", "Another Fixture Book"
	saveWantedBooks(t, db, journeyTestTime.Add(2*time.Minute), h.journeySource, want, other)
	refresh(journeyTestTime.Add(2 * time.Minute))
	links, err = db.JourneyLinks(t.Context(), h.journeySource, j.BookKey)
	if calls != 2 || err != nil || len(links) != 0 {
		t.Fatalf("catalogue scan kept a removed copy: calls = %d, links = %+v, error = %v", calls, links, err)
	}
}
