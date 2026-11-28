package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

var journeyTestTime = time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)

func saveWantedBooks(t *testing.T, db *snapshotDB, at time.Time, source string, books ...adapters.WantedBook) {
	t.Helper()
	if err := db.save(t.Context(), adapterJob{id: lazyLibrarianID, sourceKey: source},
		snapshot{data: adapters.Data{WantedBooks: books}, updatedAt: at}); err != nil {
		t.Fatal(err)
	}
}

func testJourney(t *testing.T, db *snapshotDB, source, id, format string) (journey, []journeyStep) {
	t.Helper()
	journeys, err := readJourneys(t.Context(), db.db, source, journeyBookKey(source, id))
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range journeys {
		if j.Format == format {
			steps, err := db.journeySteps(t.Context(), j.ID)
			if err != nil {
				t.Fatal(err)
			}
			return j, steps
		}
	}
	t.Fatalf("missing Journey for %s in %s", id, format)
	return journey{}, nil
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

	if err := db.db.Close(); err != nil {
		t.Fatal(err)
	}
	db = testDB(t, path)
	saveWantedBooks(t, db, downloading.Add(time.Minute), source, wantedAudio)
	j, steps := testJourney(t, db, source, "oz", "ebook")
	if j.Stage != stageDownloading || j.Hidden || !slices.Equal(steps, []journeyStep{
		{stageWanted, created}, {stageDownloading, downloading},
	}) {
		t.Fatalf("Journey after restart: %+v, steps %+v", j, steps)
	}

	h := &seriesHub{db: db, journeySource: source}
	entry := testSeries(t, 17, "Oz")
	index := indexSeries([]cachedSeries{{Series: entry}})
	targets, err := h.journeyTargets(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	arrived := downloading.Add(time.Hour)
	ebookShelf := seriesCatalog{id: grimmoryID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "20", HardcoverID: 101, Ebook: "owned"})
		return errors.New("synthetic partial catalogue failure")
	}}
	if err := h.refreshMatches(t.Context(), ebookShelf, index, targets, func() time.Time { return arrived }); err == nil {
		t.Fatal("partial catalogue refresh should fail")
	}
	if current, _ := testJourney(t, db, source, "oz", "ebook"); current.Stage != stageDownloading {
		t.Fatal("a Match from a partial catalogue recorded arrival")
	}
	ebookShelf.fetch = func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "20", HardcoverID: 101, Ebook: "owned"})
		return nil
	}
	for _, at := range []time.Time{arrived, arrived.Add(time.Minute)} {
		if err := h.refreshMatches(t.Context(), ebookShelf, index, targets, func() time.Time { return at }); err != nil {
			t.Fatal(err)
		}
	}
	j, steps = testJourney(t, db, source, "oz", "ebook")
	if j.Stage != stageLibrary || !j.Since.Equal(arrived) || !slices.Equal(steps, []journeyStep{
		{stageWanted, created}, {stageDownloading, downloading}, {stageLibrary, arrived},
	}) {
		t.Fatalf("arrived Journey: %+v, steps %+v", j, steps)
	}
	if audio, _ := testJourney(t, db, source, "oz", "audiobook"); audio.Stage != stageWanted {
		t.Fatalf("ebook arrival changed the audiobook: %+v", audio)
	}
	links, err := db.journeyLinks(t.Context(), j.BookKey)
	if err != nil || len(links) != 1 || links[0].ItemID != "20" {
		t.Fatalf("Journey links: %+v, %v", links, err)
	}

	saveWantedBooks(t, db, arrived.Add(time.Hour), source, snatch, wantedAudio)
	if err := db.expireJourneys(t.Context(), arrived.Add(journeyRetention-time.Second)); err != nil {
		t.Fatal(err)
	}
	testJourney(t, db, source, "oz", "ebook")
	expiry := arrived.Add(journeyRetention)
	if err := db.expireJourneys(t.Context(), expiry); err != nil {
		t.Fatal(err)
	}
	saveWantedBooks(t, db, expiry.Add(time.Minute), source, snatch, wantedAudio)
	remaining, err := readJourneys(t.Context(), db.db, source, "")
	if err != nil || len(remaining) != 1 || remaining[0].Format != "audiobook" {
		t.Fatalf("Journeys after retention: %+v, %v", remaining, err)
	}
	if steps, err := db.journeySteps(t.Context(), j.ID); err != nil || len(steps) != 0 {
		t.Fatalf("expired stage history remained: %v, %v", steps, err)
	}
	var orphanLinks int
	if err := db.db.QueryRow("SELECT count(*) FROM book_journey_links WHERE journey_id = ?", j.ID).Scan(&orphanLinks); err != nil || orphanLinks != 0 {
		t.Fatalf("expired Journey kept %d Service links: %v", orphanLinks, err)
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
	h.poller.clock = &fakeClock{now: now}
	h.poller.data[absID] = snapshot{staleSince: now, updatedAt: now.Add(-time.Minute), data: adapters.Data{
		Readers: []adapters.Reader{{Username: "test-reader", SeriesProgress: map[string]adapters.ReadPosition{
			"audio-104": {Fraction: 0.45},
		}}}}}
	h.poller.data[grimmoryID] = snapshot{staleSince: now}

	series := testSeries(t, 17, "Oz")
	if err := db.saveSeries(t.Context(), series, now); err != nil {
		t.Fatal(err)
	}
	if err := db.setFollowed(t.Context(), series.ID, true); err != nil {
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

	index := indexSeries([]cachedSeries{{Series: series}})
	targets, err := h.series.journeyTargets(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	catalog := seriesCatalog{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "audio-104", HardcoverID: 104, Audiobook: "owned"})
		emit(adapters.CatalogBook{ID: "no-identity", Title: "The Cowardly Lion and the Hungry Tiger", Audiobook: "owned"})
		return nil
	}}
	if err := h.series.refreshMatches(t.Context(), catalog, index, targets, func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}

	get := func(path, identity string, admin bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://hub.example.org"+path, nil)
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
	external := acquisitionBookPath(journeyBookKey(h.series.journeySource, fail.Book.ID))
	assertBody(get("/", "test-admin", true),
		[]string{"On the way", "Needs attention", "Wanted past the wait limit", "Downloading past the wait limit",
			"failed or was rejected", "could not be matched", "Stale data since", "could not reach this Service",
			"&lt;img src=x&gt;", "&lt;script&gt;external&lt;/script&gt;", "&lt;LazyLibrarian&gt;", path, external,
			"https://staff.example.org/seedbox/history"},
		[]string{"<img src=x>", "<script>external</script>", fail.Book.ID})
	assertBody(get(path, "test-admin", true),
		[]string{"Journey timeline", "Ebook: Wanted", "Audiobook: Owned", "2026-01-01T04:00:00Z", "Syncing", "Inbox",
			"Not observed", "https://audio.example.org/item/audio-104"},
		[]string{"<img src=x>", "In progress · 45%"})
	assertBody(get(path, "test-reader", false),
		[]string{"In progress · 45%", "Audiobook: Owned", "Mark as read?", "https://audio.example.org/item/audio-104"},
		[]string{"Wanted", "Downloading", "Journey timeline", "Syncing", "Want this", "2026-01-01T04:00:00Z"})
	assertBody(get("/", "test-reader", false), nil,
		[]string{"id=\"on-the-way\"", "Needs attention", "Harbor of Lanterns", "staff.example.org", external, "Waiting for"})
	assertBody(get(external, "test-admin", true), []string{"Journey timeline", "&lt;script&gt;external&lt;/script&gt;"}, nil)
	for _, identity := range []string{"test-reader", ""} {
		if response := get(external, identity, identity == ""); response.Code != http.StatusNotFound {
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
		{stageWanted, 72 * time.Hour, false, journeyLimits{}, false},
		{stageWanted, 72*time.Hour + time.Second, false, journeyLimits{}, true},
		{stageDownloading, 24 * time.Hour, false, journeyLimits{}, false},
		{stageDownloading, 24*time.Hour + time.Second, false, journeyLimits{}, true},
		{stageWanted, 75 * time.Hour, true, journeyLimits{}, false},
		{stageLibrary, 90 * 24 * time.Hour, false, journeyLimits{}, false},
		{stageDownloading, 2 * time.Hour, false, journeyLimits{downloading: time.Hour}, true},
		{stageWanted, 2 * time.Hour, false, journeyLimits{wanted: 3 * time.Hour}, false},
	} {
		if got := tc.limits.stuck(journey{Stage: tc.stage, Since: now.Add(-tc.wait), Hidden: tc.hidden}, clock.Now()); got != tc.want {
			t.Errorf("%+v: stuck returned %t", tc, got)
		}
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
		if err := h.series.refreshMatches(t.Context(), catalog, index, targets, func() time.Time { return at.Add(time.Hour) }); err != nil {
			t.Fatal(err)
		}
		if j, _ := testJourney(t, db, h.series.journeySource, want.Book.ID, want.Format); source == absID && j.Stage != stageDownloading {
			t.Fatal("owning the audiobook ended the ebook Journey")
		}
	}
	j, _ := testJourney(t, db, h.series.journeySource, want.Book.ID, want.Format)
	links, err := db.journeyLinks(t.Context(), j.BookKey)
	if err != nil || len(links) != 2 || j.Stage != stageLibrary ||
		availability(links, "ebook") != "owned" || availability(links, "audiobook") != "owned" {
		t.Fatalf("Journey = %+v, links = %+v, error = %v", j, links, err)
	}
}

func TestJourneyMatchIssueResolution(t *testing.T) {
	h, db := setupSeries(t)
	series := testSeries(t, 17, "Oz")
	series.Books[2].Book.Editions = series.Books[0].Book.Editions
	index := indexSeries([]cachedSeries{{Series: series}})
	catalog := seriesCatalog{id: absID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "ambiguous", ISBNs: []string{"9780000000019"}, Audiobook: "owned"})
		return nil
	}}
	clock := func() time.Time { return journeyTestTime }
	if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, clock); err != nil {
		t.Fatal(err)
	}
	issues, err := db.matchIssues(t.Context())
	if want := []matchIssue{{101, absID, "ambiguous"}, {102, absID, "ambiguous"}}; err != nil || !slices.Equal(issues, want) {
		t.Fatalf("Match issues = %+v, error %v, want %+v", issues, err, want)
	}
	catalog.fetch = func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		emit(adapters.CatalogBook{ID: "ambiguous", HardcoverID: 101, ISBNs: []string{"9780000000019"}, Audiobook: "owned"})
		return nil
	}
	if err := h.series.refreshMatches(t.Context(), catalog, index, journeyTargets{}, clock); err != nil {
		t.Fatal(err)
	}
	if issues, err := db.matchIssues(t.Context()); err != nil || len(issues) != 0 {
		t.Fatalf("resolved Match issues = %+v, error %v", issues, err)
	}
}
