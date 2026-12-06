package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

func testSeries(t *testing.T, id int, name string) adapters.Series {
	t.Helper()
	data := fmt.Sprintf(`{"id":%d,"name":%q,"author":{"name":"L. Frank Baum"},"description":"<script>title</script>","books":[
		{"position":1,"book":{"id":101,"title":"The Wonderful Wizard of Oz","book_category_id":1,
			"editions":[{"isbn_13":"9780000000019","asin":"B0000000OZ"}]}},
		{"position":1,"details":"1–3","compilation":true,"book":{"id":103,"title":"The First Three Oz Tales","book_category_id":8}},
		{"position":1.5,"book":{"id":102,"title":"The Cowardly Lion and the Hungry Tiger","book_category_id":3}},
		{"position":2.5,"book":{"id":105,"title":"Little Wizard Stories of Oz","book_category_id":2}},
		{"position":3,"book":{"id":104,"title":"<img src=x>","book_category_id":1}}
	]}`, id, name)
	var books adapters.Series
	if err := json.Unmarshal([]byte(data), &books); err != nil {
		t.Fatal(err)
	}
	books.Picking = adapters.SeriesPicking
	return books
}

type fixtureDirectory struct {
	result       adapters.Series
	calls        int
	err          error
	beforeReturn func()
}

func (f *fixtureDirectory) Series(context.Context, int) (adapters.Series, error) {
	f.calls++
	if f.beforeReturn != nil {
		f.beforeReturn()
	}
	return f.result, f.err
}

func (f *fixtureDirectory) Search(context.Context, string) ([]adapters.SeriesInfo, error) {
	return []adapters.SeriesInfo{f.result.SeriesInfo}, f.err
}

func setupSeries(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	db := testDB(t, filepath.Join(t.TempDir(), "series.db"))
	cfg := writeConfig(t, config{Services: []service{
		{ID: absID, Name: "Audiobookshelf", URL: "https://books.example.org/"},
		{ID: lazyLibrarianID, Name: "Synthetic Admin Tile", Admin: true},
	}})
	server := &Server{configPath: cfg, adminGroup: "test-admins", csrfKey: [32]byte{17},
		series: &seriesHub{clock: poll.WallClock{}, db: db, lazySlot: make(chan struct{}, 1), wake: make(chan struct{}, 1),
			lazyWake: make(chan struct{}, 1),
			loads:    make(chan int, 8), loading: make(map[int]seriesLoad)},
		intervals: map[string]time.Duration{absID: time.Minute},
		poller:    poll.New(poll.WallClock{})}
	return server, db
}

func TestFollowedCacheRefresh(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Now().Truncate(time.Second)
	entry := testSeries(t, 17, "Oz")
	source := &fixtureDirectory{result: entry}
	h.series.source = source

	if err := h.series.loadPreview(t.Context(), entry.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, err := h.series.lookup(t.Context(), entry.ID, true)
		if err != nil || got.Name != "Oz" {
			t.Fatalf("lookup = %+v, %v", got, err)
		}
	}
	if source.calls != 1 {
		t.Fatalf("lookup fetched %d times", source.calls)
	}
	if err := db.SaveSeries(t.Context(), entry, now.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), entry.ID, true); err != nil {
		t.Fatal(err)
	}
	attempts := make(map[int]time.Time)
	source.err = errors.New("synthetic failure")
	if err := h.series.refresh(t.Context(), func() time.Time { return now }, attempts); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSeries(t.Context(), entry.ID)
	if err != nil || got.Name != "Oz" || !got.FetchedAt.Equal(now.Add(-25*time.Hour)) {
		t.Fatalf("failed refresh overwrote cache: %+v, %v", got, err)
	}
	source.err = nil
	source.result.Name = "The Oz Books"
	for _, elapsed := range []time.Duration{time.Minute, time.Hour, 2 * time.Hour} {
		if err := h.series.refresh(t.Context(), func() time.Time { return now.Add(elapsed) }, attempts); err != nil {
			t.Fatal(err)
		}
	}
	got, err = db.GetSeries(t.Context(), entry.ID)
	if err != nil || got.Name != source.result.Name || source.calls != 3 || !got.FetchedAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("cache = %+v, calls = %d, err = %v", got, source.calls, err)
	}

	// A Series a release before 0.17.0 cached was picked by the old rule and
	// is fetched again at once, however recent the copy.
	old := got.Series
	old.Picking = 0
	if err := db.SaveSeries(t.Context(), old, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := h.series.refresh(t.Context(), func() time.Time { return now.Add(3 * time.Hour) }, attempts); err != nil {
		t.Fatal(err)
	}
	if got, err = db.GetSeries(t.Context(), entry.ID); err != nil || source.calls != 4 || got.Picking != adapters.SeriesPicking {
		t.Fatalf("old-rule cache was not fetched again: calls = %d, picking = %d, err = %v", source.calls, got.Picking, err)
	}
}

func TestOldRuleSeriesIsFetchedAgainOnDemand(t *testing.T) {
	h, db := setupSeries(t)
	entry := testSeries(t, 18, "Oz")
	source := &fixtureDirectory{result: entry}
	h.series.source = source
	// An unfollowed Series an earlier release cached minutes ago.
	old := entry
	old.Picking = 0
	if err := db.SaveSeries(t.Context(), old, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := h.series.lookup(t.Context(), entry.ID, true)
	if err != nil || got.Name != "Oz" {
		t.Fatalf("the cached copy was not served while it refreshes: %+v, %v", got, err)
	}
	select {
	case id := <-h.series.loads:
		if id != entry.ID {
			t.Fatalf("queued Series %d", id)
		}
	default:
		t.Fatal("an old-rule Series was not queued for fetching again")
	}
	if err := h.series.loadPreview(t.Context(), entry.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = db.GetSeries(t.Context(), entry.ID); err != nil || source.calls != 1 || got.Picking != adapters.SeriesPicking {
		t.Fatalf("old-rule cache kept: calls = %d, picking = %d, err = %v", source.calls, got.Picking, err)
	}
	// Under the current rule a fresh copy is left alone, here and in the Weave.
	h.series.loading = make(map[int]seriesLoad)
	if _, err := h.series.lookup(t.Context(), entry.ID, true); err != nil {
		t.Fatal(err)
	}
	(&weaveBuilder{hub: h.series, ctx: t.Context()}).load(entry.ID)
	if len(h.series.loads) != 0 {
		t.Fatal("a current Series was queued again")
	}
}

func TestBridgeItemID(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{absID, "fixture-book"},
		{grimmoryID, "booklore:fixture-book"},
		{lazyLibrarianID, ""},
	} {
		if got := bridgeItemID(store.BookMatch{Source: tc.source, ItemID: "fixture-book"}); got != tc.want {
			t.Errorf("%s bridge item ID = %q, want %q", tc.source, got, tc.want)
		}
	}
}

func TestSeriesActionErrors(t *testing.T) {
	for _, tc := range []struct {
		name, action, format string
		admin, followed      bool
		bookID, status       int
		closeDB              bool
	}{
		{name: "reader follows", action: "follow", status: http.StatusForbidden},
		{name: "follow from book", action: "follow", admin: true, bookID: 101, status: http.StatusForbidden},
		{name: "expired preview", action: "follow", admin: true, status: http.StatusSeeOther},
		{name: "follow write fails", action: "follow", admin: true, closeDB: true, status: http.StatusInternalServerError},
		{name: "reader wants", action: "want", followed: true, bookID: 101, status: http.StatusForbidden},
		{name: "read unfollowed book", action: "read", bookID: 101, status: http.StatusNotFound},
		{name: "read without book", action: "read", followed: true, status: http.StatusNotFound},
		{name: "read write fails", action: "read", followed: true, bookID: 101, closeDB: true, status: http.StatusInternalServerError},
		{name: "unread write fails", action: "unread", followed: true, bookID: 101, closeDB: true, status: http.StatusInternalServerError},
		{name: "invalid format", action: "want", format: "unknown", admin: true, followed: true, bookID: 101, status: http.StatusBadRequest},
		{name: "unavailable queue", action: "want", format: "ebook", admin: true, followed: true, bookID: 101, status: http.StatusServiceUnavailable},
		{name: "unknown action", action: "unknown", admin: true, status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, db := setupSeries(t)
			if tc.closeDB {
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			const seriesID = 17
			path := seriesPath(seriesID)
			if tc.bookID != 0 {
				path = seriesBookPath(seriesID, tc.bookID)
			}
			r := testRequestWithContext(t.Context(), http.MethodPost, path, nil)
			r.PostForm = url.Values{"action": {tc.action}, "format": {tc.format}}
			w := httptest.NewRecorder()
			h.seriesAction(w, r, reader{Username: "test-reader", Admin: tc.admin}, seriesID,
				adapters.CatalogBook{HardcoverID: tc.bookID}, tc.followed)
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if w.Code == http.StatusSeeOther && w.Header().Get("Location") != path {
				t.Errorf("redirect = %q, want %q", w.Header().Get("Location"), path)
			}
		})
	}
}

type blockingDirectory struct {
	fixtureDirectory
	started chan struct{}
	release chan struct{}
}

func (f *blockingDirectory) Series(ctx context.Context, _ int) (adapters.Series, error) {
	close(f.started)
	select {
	case <-f.release:
		return f.result, nil
	case <-ctx.Done():
		return adapters.Series{}, ctx.Err()
	}
}

func TestSeriesPreviewLoadsAfterRequestEnds(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Date(2026, 1, 4, 12, 0, 0, 0, time.FixedZone("Fixture", 3600))
	h.series.clock = &fakeClock{now: now}
	source := &blockingDirectory{
		fixtureDirectory: fixtureDirectory{result: testSeries(t, 17, "Example Series")},
		started:          make(chan struct{}), release: make(chan struct{}),
	}
	h.series.source = source
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan bool, 1)
	go func() {
		defer close(done)
		done <- h.series.loadNextPreview(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	get := func(admin bool) *httptest.ResponseRecorder {
		requestCtx, finish := context.WithCancel(t.Context())
		defer finish()
		req := testRequestWithContext(requestCtx, http.MethodGet, "/series/17", nil)
		req.Header.Set("X-Authentik-Username", "test-reader")
		if admin {
			req.Header.Set("X-Authentik-Groups", "test-admins")
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		return res
	}
	if res := get(true); res.Code != http.StatusAccepted || !strings.Contains(res.Body.String(), "Loading series") {
		t.Fatalf("initial preview = %d %s", res.Code, res.Body)
	}
	await(t, source.started)
	if res := get(true); res.Code != http.StatusAccepted {
		t.Fatalf("second preview = %d", res.Code)
	}
	if res := get(false); res.Code != http.StatusNotFound {
		t.Fatalf("unfollowed preview visible to reader: %d", res.Code)
	}
	close(source.release)
	if !await(t, done) {
		t.Fatal("preview worker exited before loading the Series")
	}
	if got, err := db.GetSeries(t.Context(), 17); err != nil || got.FetchedAt != now.UTC() {
		t.Fatalf("preview timestamp = %v, error = %v", got.FetchedAt, err)
	}
	if res := get(true); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "Example Series") {
		t.Fatalf("loaded preview = %d %s", res.Code, res.Body)
	}
}

func TestSeriesPreviewRetriesUsingClock(t *testing.T) {
	h, _ := setupSeries(t)
	clock := &fakeClock{now: time.Date(2026, 1, 4, 12, 0, 0, 0, time.FixedZone("Fixture", 3600))}
	h.series.clock = clock
	failure := errors.New("fixture failure")
	h.series.source = &fixtureDirectory{err: failure}
	const id = 17
	lookup := func(want error) {
		t.Helper()
		if _, err := h.series.lookup(t.Context(), id, true); !errors.Is(err, want) {
			t.Fatalf("lookup error = %v, want %v", err, want)
		}
	}
	lookup(errSeriesLoading)
	if !h.series.loadNextPreview(t.Context()) {
		t.Fatal("preview worker did not consume the request")
	}
	if got, want := h.series.loading[id].retryAt, clock.now.UTC().Add(10*time.Second); got != want {
		t.Fatalf("retry at %v, want %v", got, want)
	}
	clock.now = clock.now.Add(9 * time.Second)
	lookup(failure)
	clock.now = clock.now.Add(time.Second)
	lookup(errSeriesLoading)
}

func TestFollowUpdatesWhileLazyLibrarianIsBusy(t *testing.T) {
	h, db := setupSeries(t)
	entry := testSeries(t, 17, "Example Series")
	if err := db.SaveSeries(t.Context(), entry, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := h.series.acquireLazy(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer h.series.releaseLazy()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, follow := range []bool{true, false} {
		if err := h.series.setFollowed(ctx, entry.ID, follow); err != nil {
			t.Fatal(err)
		}
		if got, err := db.Follows(ctx, entry.ID); err != nil || got != follow {
			t.Fatalf("followed = %v, %v, want %v", got, err, follow)
		}
	}
}

func TestSeriesPreviewExpiry(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Now()
	for _, id := range []int{17, 18, 19} {
		fetched := now
		if id != 19 {
			fetched = now.Add(-seriesPreviewTTL - time.Hour)
		}
		if err := db.SaveSeries(t.Context(), testSeries(t, id, "Example Series"), fetched); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetFollowed(t.Context(), 18, true); err != nil {
		t.Fatal(err)
	}
	if err := h.series.refresh(t.Context(), func() time.Time { return now }, make(map[int]time.Time)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetSeries(t.Context(), 17); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired preview lookup = %v", err)
	}
	if err := db.SetFollowed(t.Context(), 17, true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("following an expired preview = %v", err)
	}
	for _, id := range []int{18, 19} {
		if _, err := db.GetSeries(t.Context(), id); err != nil {
			t.Fatalf("preview %d removed too soon: %v", id, err)
		}
	}
}

func TestSeriesMatchingTiers(t *testing.T) {
	entry := testSeries(t, 17, "Oz")
	also := testSeries(t, 18, "Oz Companion Reading")
	index := indexSeries([]store.CachedSeries{{Series: entry}, {Series: also}})
	for _, test := range []struct {
		book adapters.CatalogBook
		id   int
		via  string
	}{
		{adapters.CatalogBook{HardcoverID: 103, ASINs: []string{"B0000000OZ"}}, 103, "hardcover_id"},
		{adapters.CatalogBook{ISBNs: []string{"978-0-00000001-9"}, Title: "The First Three Oz Tales", Authors: []string{"L. Frank Baum"}}, 101, "isbn_asin"},
		{adapters.CatalogBook{ASINs: []string{"b0000000oz"}}, 101, "isbn_asin"},
		{adapters.CatalogBook{Title: "THE Cowardly Lion—and the Hungry Tiger!", Authors: []string{"Baum"}}, 102, "title_author"},
		{adapters.CatalogBook{Title: "The Cowardly Lion and the Hungry Tiger", Authors: []string{"Test Author"}}, 0, ""},
	} {
		match := index.Resolve(test.book.Identity())
		id, via := match.ID, match.Provenance
		if id != test.id || via != test.via {
			t.Errorf("match %+v = %d/%s, want %d/%s", test.book, id, via, test.id, test.via)
		}
	}
	duplicate := testSeries(t, 19, "Alternate Oz")
	duplicate.Books[0].Book.ID = 999
	index = indexSeries([]store.CachedSeries{{Series: entry}, {Series: duplicate}})
	if match := index.Resolve((adapters.CatalogBook{ASINs: []string{"B0000000OZ"}}).Identity()); match.ID != 0 || match.Provenance != "" {
		t.Errorf("ambiguous edition produced a match: %+v", match)
	}
}

func TestSeriesReadingAndActions(t *testing.T) {
	h, db := setupSeries(t)
	h.series.source = &fixtureDirectory{result: testSeries(t, 17, "Oz")}
	for _, entry := range []adapters.Series{testSeries(t, 17, "Oz"), testSeries(t, 18, "Oz Companion Reading"), testSeries(t, 19, "Oz Preview")} {
		if err := db.SaveSeries(t.Context(), entry, time.Now()); err != nil {
			t.Fatal(err)
		}
		if entry.ID != 19 {
			if err := db.SetFollowed(t.Context(), entry.ID, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	for source, matches := range map[string][]store.BookMatch{
		absID: {
			{BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: "isbn_asin"},
			{BookID: 103, ItemID: "omnibus-ebook", Ebook: "owned", Provenance: "title_author"},
		},
		lazyLibrarianID: {
			{BookID: 102, ItemID: "test-private-catalog-id", Ebook: "transit", Provenance: "hardcover_id"},
		},
	} {
		if err := db.ReplaceMatchResults(t.Context(), source, matches, nil, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	h.poller.Seed(absID, poll.Snapshot{UpdatedAt: time.Now(), Data: adapters.Data{
		Readers: []adapters.Reader{{Username: "test-reader", SeriesProgress: map[string]adapters.ReadPosition{
			"oz-audio": {Fraction: 0.9, Finished: true},
		}}},
	}})
	h.series.positions = map[string]map[int]adapters.ReadPosition{
		"test-reader": {102: {Fraction: 0.7}, 105: {Fraction: 1, Finished: true}},
	}
	var queued atomic.Int32
	lazy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queued.Add(1)
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/api" ||
			query.Get("cmd") != "queueBook" || query.Get("id") != "test-private-catalog-id" ||
			query.Get("type") != "AudioBook" || query.Get("apikey") != "test-key" {
			t.Errorf("unexpected LazyLibrarian request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, "OK")
	}))
	defer lazy.Close()
	var err error
	h.series.lazy, err = adapters.NewLazyLibrarian(lazy.URL, "test-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.series.journeySource = sourceFingerprint(lazy.URL)

	get := func(path, reader string, admin bool) *httptest.ResponseRecorder {
		t.Helper()
		req := testRequest(http.MethodGet, "https://hub.example.org"+path, nil)
		req.Header.Set("X-authentik-username", reader)
		if admin {
			req.Header.Set("X-authentik-groups", "test-admins")
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		return res
	}
	post := func(path, reader, origin, token string, admin bool, action string, code int) *httptest.ResponseRecorder {
		t.Helper()
		form := url.Values{"csrf": {token}, "action": {action}, "format": {"audiobook"}, "username": {"test-other"}}
		req := testRequest(http.MethodPost, "http://hub.example.org"+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-Forwarded-Proto", " HTTPS , http")
		req.Header.Set("X-authentik-username", reader)
		if admin {
			req.Header.Set("X-authentik-groups", "test-admins")
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		if res.Code != code {
			t.Errorf("%s for %s returned %d, wanted %d: %s", action, reader, res.Code, code, res.Body)
		}
		return res
	}
	assertPage := func(res *httptest.ResponseRecorder, includes, excludes []string) {
		t.Helper()
		if res.Code != http.StatusOK {
			t.Fatalf("page response: %d %s", res.Code, res.Body)
		}
		body := res.Body.String()
		for _, want := range includes {
			if !strings.Contains(body, want) {
				t.Errorf("page missing %q", want)
			}
		}
		for _, bad := range excludes {
			if strings.Contains(body, bad) {
				t.Errorf("page contains %q", bad)
			}
		}
	}
	const domain = "https://hub.example.org"
	const username = "test-reader"
	const book = "/series/17/books/102"
	readerToken := h.csrfToken(reader{Username: username})
	adminToken := h.csrfToken(reader{Username: "test-admin"})
	assertPage(get(workshopPath, username, false),
		[]string{"Continue"},
		[]string{"Next in your series", "Synthetic Admin Tile", "Find a series", "Oz Preview"})
	assertPage(get("/series/17", username, false),
		[]string{"Novels only", "Short story", "Novella", "1–3", "is-omnibus", "Audiobook: Owned", "In progress · 70%", "&lt;script&gt;", "&lt;img src=x&gt;"},
		[]string{"<script>title</script>", "<img src=x>", "Want this", "Unfollow series", "test-private-catalog-id"})
	assertPage(get(book, username, false), []string{"In progress · 70%", ">Mark as read</a>"}, []string{"Want this", "Ebook: On the way", "Journey timeline"})
	assertPage(get(book, "test-admin", true), []string{`data-dialog="want" data-audiobook`, "Unread"}, []string{"data-ebook"})
	assertPage(get(book+"?confirm=want", "test-admin", true), []string{"Want this Book?", `name="format" value="audiobook"`}, []string{`value="ebook"`})
	assertPage(get("/series/17/books/101", username, false), []string{"Audiobook: Owned", "reading-state read"}, []string{">Mark as read</a>"})
	assertPage(get("/series/17/books/103", username, false), []string{"Ebook: Owned", "Range 1–3"}, nil)

	assertPage(get(book+"?confirm=read&novels=1&return=timeline", username, false),
		[]string{"Mark as read?", `name="return" value="timeline"`, `action="/series/17/books/102?novels=1"`, `href="/series/17?novels=1#book-102"`, readerToken},
		[]string{`<dialog`, `name="format"`})
	if got := get(book+"?confirm=want", username, false); got.Code != http.StatusNotFound {
		t.Fatalf("Reader could open the Admin confirmation: %d", got.Code)
	}
	timeline := get("/series/17", "test-admin", true).Body.String()
	if strings.Count(timeline, "<dialog ") != 1 || strings.Count(timeline, `<form method="post"`) != 2 {
		t.Fatal("Series must render one shared action dialog and the Follow form")
	}
	assertPage(get("/series/17?novels=1", username, false),
		[]string{"1 of 2 read", `href="/series/17/books/104?novels=1"`, `href="/series/18?novels=1"`},
		[]string{"Little Wizard Stories", "The Cowardly Lion"})

	post(book, username, domain, readerToken, false, "want", http.StatusForbidden)
	post(book, "", domain, readerToken, true, "want", http.StatusUnauthorized)
	post(book, "test-admin", "https://elsewhere.example.org", adminToken, true, "want", http.StatusForbidden)
	post(book, "test-admin", "http://hub.example.org", adminToken, true, "want", http.StatusForbidden)
	post(book, "test-admin", "", adminToken, true, "want", http.StatusForbidden)
	post(book, "test-admin", domain, readerToken, true, "want", http.StatusForbidden)
	post(book, "test-admin", domain, "", true, "want", http.StatusForbidden)
	post(book, username, domain, "", false, "read", http.StatusForbidden)
	if queued.Load() != 0 {
		t.Fatalf("rejected requests reached LazyLibrarian: %d", queued.Load())
	}
	for range 2 {
		post(book, "test-admin", domain, adminToken, true, "want", http.StatusSeeOther)
		post(book, username, domain, readerToken, false, "read", http.StatusSeeOther)
	}
	if queued.Load() != 1 {
		t.Fatalf("duplicate request reached LazyLibrarian: %d", queued.Load())
	}
	assertPage(get(book, "test-admin", true), []string{"Audiobook: Wanted", "Audiobook · Wanted", "<li><span>Wanted</span>"}, []string{"No Journey recorded."})
	if home := get(workshopPath, "test-admin", true).Body.String(); !strings.Contains(home, "journey-card") ||
		!strings.Contains(home, "The Cowardly Lion and the Hungry Tiger") {
		t.Fatal("queued Book is missing from On the way")
	}
	select {
	case <-h.series.lazyWake:
	default:
		t.Fatal("queue action did not wake the LazyLibrarian poll")
	}
	assertPage(get("/series/18/books/102", username, false), []string{"reading-state read"}, []string{">Mark as read</a>", "Audiobook: Wanted"})
	assertPage(get(book, "test-other", false), []string{"Unread", ">Mark as read</a>"}, []string{"In progress · 70%"})
	if get("/series/19", username, false).Code != http.StatusNotFound {
		t.Fatal("unfollowed series was visible to a non-admin")
	}
	post("/series/17", username, domain, readerToken, false, "unfollow", http.StatusForbidden)
	post("/series/17", "test-admin", domain, adminToken, true, "unfollow", http.StatusSeeOther)
	if get("/series/17", username, false).Code != http.StatusNotFound {
		t.Fatal("unfollowed series remained visible")
	}
	post("/series/17", "test-admin", domain, adminToken, true, "follow", http.StatusSeeOther)
	assertPage(get("/series/17", username, false), []string{"2.5", "3 of 4 read"}, nil)
	assertPage(get("/series/search?q=Oz", "test-admin", true), []string{"Find a series", "/series/17", `class="tag">Followed`}, nil)
	assertPage(get("/series/search", "test-admin", true), []string{"Followed series", "Oz Companion Reading"}, []string{"Oz Preview"})

	const other = "test-other"
	otherToken := h.csrfToken(reader{Username: other})
	post(book, other, domain, otherToken, false, "read", http.StatusSeeOther)
	assertPage(get(book+"?confirm=unread", username, false), []string{"Mark as unread?", readerToken}, []string{otherToken})
	post(book, username, domain, otherToken, false, "unread", http.StatusForbidden)
	post(book, username, "https://elsewhere.example.org", readerToken, false, "unread", http.StatusForbidden)
	assertPage(get(book, username, false), []string{"Mark as unread", "reading-state read"}, nil)
	post(book, username, domain, readerToken, false, "unread", http.StatusSeeOther)
	post(book, username, domain, readerToken, false, "unread", http.StatusSeeOther)
	assertPage(get(book, username, false), []string{"In progress · 70%"}, []string{"Mark as unread"})
	assertPage(get(book, other, false), []string{"Mark as unread", "reading-state read"}, nil)
	const upstreamRead = "/series/17/books/101"
	post(upstreamRead, username, domain, readerToken, false, "read", http.StatusSeeOther)
	post(upstreamRead, username, domain, readerToken, false, "unread", http.StatusSeeOther)
	assertPage(get(upstreamRead, username, false), []string{"reading-state read"}, []string{"Mark as unread"})
	if got := get(book+"?confirm=unread", username, false); got.Code != http.StatusNotFound {
		t.Fatalf("Reader without a manual mark could open the undo confirmation: %d", got.Code)
	}
}
