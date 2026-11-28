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
	return books
}

type fixtureDirectory struct {
	result adapters.Series
	calls  int
	err    error
}

func (f *fixtureDirectory) Series(context.Context, int) (adapters.Series, error) {
	f.calls++
	return f.result, f.err
}

func (f *fixtureDirectory) Search(context.Context, string) ([]adapters.SeriesInfo, error) {
	return []adapters.SeriesInfo{f.result.SeriesInfo}, f.err
}

func setupSeries(t *testing.T) (*Server, *snapshotDB) {
	t.Helper()
	db, err := openSnapshotDB(t.Context(), filepath.Join(t.TempDir(), "series.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.db.Close() })
	cfg := writeConfig(t, config{Services: []service{
		{ID: absID, Name: "Audiobookshelf", URL: "https://books.example.org/"},
		{ID: lazyLibrarianID, Name: "Synthetic Admin Tile", Admin: true},
	}})
	server := &Server{configPath: cfg, adminGroup: "test-admins", csrfKey: [32]byte{17},
		series:    &seriesHub{db: db, lazySlot: make(chan struct{}, 1), wake: make(chan struct{}, 1)},
		intervals: map[string]time.Duration{absID: time.Minute},
		poller:    &poller{clock: wallClock{}, data: make(map[string]snapshot)}}
	return server, db
}

func TestFollowedCacheRefresh(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Now().Truncate(time.Second)
	entry := testSeries(t, 17, "Oz")
	source := &fixtureDirectory{result: entry}
	h.series.source = source

	for range 2 {
		got, err := h.series.lookup(t.Context(), entry.ID, true)
		if err != nil || got.Name != "Oz" {
			t.Fatalf("lookup = %+v, %v", got, err)
		}
	}
	if source.calls != 1 {
		t.Fatalf("lookup fetched %d times", source.calls)
	}
	if err := db.saveSeries(t.Context(), entry, now.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.setFollowed(t.Context(), entry.ID, true); err != nil {
		t.Fatal(err)
	}
	attempts := make(map[int]time.Time)
	source.err = errors.New("synthetic failure")
	if err := h.series.refresh(t.Context(), now, attempts); err != nil {
		t.Fatal(err)
	}
	got, err := db.getSeries(t.Context(), entry.ID)
	if err != nil || got.Name != "Oz" || !got.fetchedAt.Equal(now.Add(-25*time.Hour)) {
		t.Fatalf("failed refresh overwrote cache: %+v, %v", got, err)
	}
	source.err = nil
	source.result.Name = "The Oz Books"
	for _, elapsed := range []time.Duration{time.Minute, time.Hour, 2 * time.Hour} {
		if err := h.series.refresh(t.Context(), now.Add(elapsed), attempts); err != nil {
			t.Fatal(err)
		}
	}
	got, err = db.getSeries(t.Context(), entry.ID)
	if err != nil || got.Name != source.result.Name || source.calls != 3 || !got.fetchedAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("cache = %+v, calls = %d, err = %v", got, source.calls, err)
	}
}

func TestSeriesMatchingTiers(t *testing.T) {
	entry := testSeries(t, 17, "Oz")
	also := testSeries(t, 18, "Oz Companion Reading")
	index := indexSeries([]cachedSeries{{Series: entry}, {Series: also}})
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
		id, via := index.find(test.book)
		if id != test.id || via != test.via {
			t.Errorf("match %+v = %d/%s, want %d/%s", test.book, id, via, test.id, test.via)
		}
	}
	duplicate := testSeries(t, 19, "Alternate Oz")
	duplicate.Books[0].Book.ID = 999
	index = indexSeries([]cachedSeries{{Series: entry}, {Series: duplicate}})
	if id, via := index.find(adapters.CatalogBook{ASINs: []string{"B0000000OZ"}}); id != 0 || via != "" {
		t.Errorf("ambiguous edition produced a match: %d/%s", id, via)
	}
}

func TestSeriesReadingAndActions(t *testing.T) {
	h, db := setupSeries(t)
	h.series.source = &fixtureDirectory{result: testSeries(t, 17, "Oz")}
	for _, entry := range []adapters.Series{testSeries(t, 17, "Oz"), testSeries(t, 18, "Oz Companion Reading"), testSeries(t, 19, "Oz Preview")} {
		if err := db.saveSeries(t.Context(), entry, time.Now()); err != nil {
			t.Fatal(err)
		}
		if entry.ID != 19 {
			if err := db.setFollowed(t.Context(), entry.ID, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	for source, matches := range map[string][]bookMatch{
		absID: {
			{BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: "isbn_asin"},
			{BookID: 103, ItemID: "omnibus-ebook", Ebook: "owned", Provenance: "title_author"},
		},
		lazyLibrarianID: {
			{BookID: 102, ItemID: "test-private-catalog-id", Ebook: "transit", Provenance: "hardcover_id"},
		},
	} {
		if err := db.replaceMatches(t.Context(), source, matches); err != nil {
			t.Fatal(err)
		}
	}
	h.poller.data[absID] = snapshot{updatedAt: time.Now(), data: adapters.Data{
		Readers: []adapters.Reader{{Username: "test-reader", SeriesProgress: map[string]adapters.ReadPosition{
			"oz-audio": {Fraction: 0.9, Finished: true},
		}}},
	}}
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

	get := func(path, reader string, admin bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://hub.example.org"+path, nil)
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
		req := httptest.NewRequest(http.MethodPost, "http://hub.example.org"+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-Forwarded-Proto", "https")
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
	const reader = "test-reader"
	const book = "/series/17/books/102"
	readerToken := h.csrfToken(visitor{Username: reader})
	adminToken := h.csrfToken(visitor{Username: "test-admin"})
	assertPage(get("/", reader, false),
		[]string{"Next in your series", "2 of 4 read", "/series/18/books/102"},
		[]string{"Synthetic Admin Tile", "Find a series", "Oz Preview"})
	assertPage(get("/series/17", reader, false),
		[]string{"Novels only", "Short story", "Novella", "1–3", "is-omnibus", "Ebook: Missing", "Audio: Owned", "In progress · 70%", "&lt;script&gt;", "&lt;img src=x&gt;"},
		[]string{"<script>title</script>", "<img src=x>", "Want this", "Unfollow series", "test-private-catalog-id"})
	assertPage(get(book, reader, false), []string{"In progress · 70%", "Ebook: On the way", "Mark as read?"}, []string{"Want this"})
	assertPage(get(book, "test-admin", true), []string{"Request this book?", "name=\"format\" value=\"audiobook\"", "Unread"}, []string{"value=\"ebook\""})
	assertPage(get("/series/17/books/101", reader, false), []string{"Audio: Owned", "Ebook: Missing", "reading-state read"}, []string{"Mark as read?"})
	assertPage(get("/series/17/books/103", reader, false), []string{"Ebook: Owned", "Range 1–3"}, nil)

	post(book, reader, domain, readerToken, false, "want", http.StatusForbidden)
	post(book, "", domain, readerToken, true, "want", http.StatusUnauthorized)
	post(book, "test-admin", "https://elsewhere.example.org", adminToken, true, "want", http.StatusForbidden)
	post(book, "test-admin", "http://hub.example.org", adminToken, true, "want", http.StatusForbidden)
	post(book, "test-admin", "", adminToken, true, "want", http.StatusForbidden)
	post(book, "test-admin", domain, readerToken, true, "want", http.StatusForbidden)
	post(book, "test-admin", domain, "", true, "want", http.StatusForbidden)
	post(book, reader, domain, "", false, "read", http.StatusForbidden)
	if queued.Load() != 0 {
		t.Fatalf("rejected requests reached LazyLibrarian: %d", queued.Load())
	}
	for range 2 {
		post(book, "test-admin", domain, adminToken, true, "want", http.StatusSeeOther)
		post(book, reader, domain, readerToken, false, "read", http.StatusSeeOther)
	}
	if queued.Load() != 1 {
		t.Fatalf("duplicate request reached LazyLibrarian: %d", queued.Load())
	}
	assertPage(get("/series/18/books/102", reader, false), []string{"Audio: Wanted", "reading-state read"}, []string{"Mark as read?"})
	assertPage(get(book, "test-other", false), []string{"Unread", "Mark as read?"}, []string{"In progress · 70%"})
	if get("/series/19", reader, false).Code != http.StatusNotFound {
		t.Fatal("unfollowed series was visible to a non-admin")
	}
	post("/series/17", reader, domain, readerToken, false, "unfollow", http.StatusForbidden)
	post("/series/17", "test-admin", domain, adminToken, true, "unfollow", http.StatusSeeOther)
	if get("/series/17", reader, false).Code != http.StatusNotFound {
		t.Fatal("unfollowed series remained visible")
	}
	post("/series/17", "test-admin", domain, adminToken, true, "follow", http.StatusSeeOther)
	assertPage(get("/series/17", reader, false), []string{"2.5", "3 of 4 read"}, nil)
	assertPage(get("/series/search?q=Oz", "test-admin", true), []string{"Find a series", "/series/17"}, nil)
}
