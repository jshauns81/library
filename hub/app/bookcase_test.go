package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// caseFixture follows the synthetic Oz Series with one audiobook owned, one
// ebook on its way and one Book LazyLibrarian is looking for.
func caseFixture(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	h, db := setupSeries(t)
	entry := testSeries(t, 17, "Oz")
	h.series.source = &fixtureDirectory{result: entry}
	if err := db.SaveSeries(t.Context(), entry, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), entry.ID, true); err != nil {
		t.Fatal(err)
	}
	for source, matches := range map[string][]store.BookMatch{
		absID: {{BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: "isbn_asin"}},
		lazyLibrarianID: {
			{BookID: 102, ItemID: "lazy-102", Ebook: "transit", Provenance: "hardcover_id"},
			{BookID: 105, ItemID: "lazy-105", Ebook: "wanted", Provenance: "hardcover_id"},
		},
	} {
		if err := db.ReplaceMatchResults(t.Context(), source, matches, nil, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	return h, db
}

func caseRequest(t *testing.T, h *Server, method, path, username string, admin bool, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if method == http.MethodPost {
		form.Set("csrf", h.csrfToken(reader{Username: username}))
		req = testRequest(method, "https://hub.example.org"+path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://hub.example.org")
		req.Header.Set("X-Forwarded-Proto", "https")
	} else {
		req = testRequest(method, "https://hub.example.org"+path, nil)
	}
	req.Header.Set("X-authentik-username", username)
	if admin {
		req.Header.Set("X-authentik-groups", "test-admins")
	}
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	return res
}

func caseModel(t *testing.T, h *Server, username string, admin bool) caseView {
	t.Helper()
	res := caseRequest(t, h, http.MethodGet, "/api/case", username, admin, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("/api/case = %d %s", res.Code, res.Body)
	}
	var view caseView
	if err := json.Unmarshal(res.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func TestBookcaseStandsLiveSeriesOnShelves(t *testing.T) {
	h, _ := caseFixture(t)
	view := caseModel(t, h, "test-admin", true)
	if !view.Admin || !view.Find || len(view.Shelves) != 1 {
		t.Fatalf("view = admin %v find %v shelves %+v", view.Admin, view.Find, view.Shelves)
	}
	shelf := view.Shelves[0]
	if shelf.ID != "17" || shelf.Name != "Oz" || !slices.Equal(shelf.Books, []string{"h101", "h102", "h105", "h104"}) {
		t.Fatalf("shelf = %+v", shelf)
	}
	for id, want := range map[string][2]string{
		"h101": {caseNone, caseHave}, "h102": {caseComing, caseNone}, "h105": {caseLook, caseNone}, "h104": {caseNone, caseNone},
	} {
		book := view.Books[id]
		if book == nil || book.Ebook != want[0] || book.Audio != want[1] {
			t.Errorf("%s = %+v, want ebook %s audiobook %s", id, book, want[0], want[1])
		}
	}
	first := view.Books["h101"]
	if first.Num != "1" || first.Of != 3 || first.Listen != "https://books.example.org/item/oz-audio" || first.Read != "" ||
		first.Cover != "/covers/h101" || first.Author != "L. Frank Baum" {
		t.Errorf("first Book = %+v", first)
	}
	if small := view.Books["h105"]; !small.Small || small.Num != "2.5" {
		t.Errorf("short work = %+v", small)
	}

	page := caseRequest(t, h, http.MethodGet, "/", "test-admin", true, nil)
	body := page.Body.String()
	if page.Code != http.StatusOK || !strings.Contains(body, `id="case"`) || !strings.Contains(body, "/assets/case.js?v=") ||
		strings.Contains(body, "<img src=x>") || !strings.Contains(body, `\u003cimg src=x\u003e`) {
		t.Fatalf("Home = %d, escaped title present %v", page.Code, strings.Contains(body, `\u003cimg src=x\u003e`))
	}
	if policy := page.Header().Get("Content-Security-Policy"); !strings.Contains(policy, "font-src 'self'") || strings.Contains(policy, "unsafe") {
		t.Errorf("policy = %q", policy)
	}

	// A Reader sees the same shelf without anything only an Admin may do.
	reader := caseModel(t, h, "test-reader", false)
	if reader.Admin || reader.Find || len(reader.Down) != 0 || len(reader.Shelves) != 1 || reader.Shelves[0].Connected != "" {
		t.Fatalf("Reader view = %+v", reader)
	}
	if res := caseRequest(t, h, http.MethodGet, "/api/find?q=wizard", "test-reader", false, nil); res.Code != http.StatusNotFound {
		t.Errorf("Reader search = %d", res.Code)
	}
}

func TestBookcaseLeavesQuietSeriesOffTheCase(t *testing.T) {
	h, db := caseFixture(t)
	if err := db.ReplaceMatchResults(t.Context(), lazyLibrarianID, nil, nil, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if view := caseModel(t, h, "test-admin", true); len(view.Shelves) != 0 {
		t.Fatalf("a Series with nothing read and nothing arriving stood on the case: %+v", view.Shelves)
	}
	h.series.positions = map[string]map[int]adapters.ReadPosition{"test-admin": {101: {Fraction: 1, Finished: true, At: time.Now().Add(-24 * time.Hour)}}}
	view := caseModel(t, h, "test-admin", true)
	if len(view.Shelves) != 1 || view.PileTotal != 1 || view.Pile[0].ID != "h101" || !view.Books["h101"].Finished {
		t.Fatalf("recently read Series = %+v pile %+v", view.Shelves, view.Pile)
	}
	h.series.positions["test-admin"] = map[int]adapters.ReadPosition{101: {Fraction: 1, Finished: true, At: time.Now().Add(-caseQuietAfter - time.Hour)}}
	if view := caseModel(t, h, "test-admin", true); len(view.Shelves) != 0 || view.PileTotal != 1 {
		t.Fatalf("a Series untouched for months stayed: %+v", view.Shelves)
	}
}

type lazyCalls struct {
	mutex sync.Mutex
	seen  []string
}

func (c *lazyCalls) list() []string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return slices.Clone(c.seen)
}

func lazyFixture(t *testing.T, h *Server) *lazyCalls {
	t.Helper()
	calls := &lazyCalls{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		calls.mutex.Lock()
		calls.seen = append(calls.seen, strings.TrimSuffix(query.Get("cmd")+" "+query.Get("id")+" "+query.Get("type"), " "))
		calls.mutex.Unlock()
		fmt.Fprint(w, "OK")
	}))
	t.Cleanup(server.Close)
	var err error
	if h.series.lazy, err = adapters.NewLazyLibrarian(server.URL, "test-key", time.Second); err != nil {
		t.Fatal(err)
	}
	h.series.journeySource = sourceFingerprint(server.URL)
	return calls
}

func TestBookcaseActions(t *testing.T) {
	h, _ := caseFixture(t)
	calls := lazyFixture(t, h)
	post := func(action, username string, admin bool, form url.Values) int {
		t.Helper()
		return caseRequest(t, h, http.MethodPost, "/case/"+action, username, admin, form).Code
	}
	book := func(id string) url.Values { return url.Values{"book": {id}} }

	if code := post("get", "test-reader", false, book("h104")); code != http.StatusForbidden {
		t.Errorf("Reader request = %d", code)
	}
	if code := caseRequest(t, h, http.MethodGet, "/case/get", "test-admin", true, nil).Code; code != http.StatusNotFound {
		t.Errorf("GET of an action = %d", code)
	}
	for _, bad := range []string{"", "h", "x104", "h10/4", "ccopy:1", "h0"} {
		if code := post("get", "test-admin", true, book(bad)); code != http.StatusBadRequest && code != http.StatusNotFound {
			t.Errorf("book %q = %d", bad, code)
		}
	}
	// LazyLibrarian has no record of Book 104, and nothing says its IDs are Hardcover's.
	if code := post("get", "test-admin", true, book("h104")); code != http.StatusBadGateway {
		t.Errorf("request without a LazyLibrarian record = %d", code)
	}
	if seen := calls.list(); len(seen) != 0 {
		t.Fatalf("rejected requests reached LazyLibrarian: %v", seen)
	}

	h.series.lazyHardcoverIDs = true
	if code := post("get", "test-admin", true, book("h104")); code != http.StatusNoContent {
		t.Fatalf("request = %d", code)
	}
	want := []string{"addBook 104", "queueBook 104 eBook", "searchBook 104 eBook", "queueBook 104 AudioBook", "searchBook 104 AudioBook"}
	if seen := calls.list(); !slices.Equal(seen, want) {
		t.Fatalf("LazyLibrarian saw %v, want %v", seen, want)
	}
	view := caseModel(t, h, "test-admin", true)
	if asked := view.Books["h104"]; asked.Ebook != caseLook || asked.Audio != caseLook {
		t.Errorf("asked Book = %+v", asked)
	}
	// The request is an Admin's, which the Keeper leaves alone.
	for _, format := range []string{"ebook", "audiobook"} {
		if j, _ := testJourney(t, h.series.db, h.series.journeySource, "104", format); j.Origin != store.WantedByAdmin || j.Stage != store.StageWanted {
			t.Errorf("asked %s Journey = %+v", format, j)
		}
	}

	// The audiobook is here: only the ebook is asked for, under the record LazyLibrarian already has.
	calls.seen = nil
	if code := post("get", "test-admin", true, book("h105")); code != http.StatusNoContent {
		t.Fatalf("request for the other Format = %d", code)
	}
	if seen := calls.list(); !slices.Equal(seen, []string{"queueBook lazy-105 AudioBook", "searchBook lazy-105 AudioBook"}) {
		t.Fatalf("LazyLibrarian saw %v", seen)
	}

	// Try again searches what is still being looked for and leaves a download in flight alone.
	calls.seen = nil
	if code := post("retry", "test-admin", true, book("h102")); code != http.StatusNoContent {
		t.Fatalf("retry of a download = %d", code)
	}
	if seen := calls.list(); len(seen) != 0 {
		t.Fatalf("retry re-queued a Format already downloading: %v", seen)
	}
	if code := post("retry", "test-admin", true, book("h105")); code != http.StatusNoContent {
		t.Fatalf("retry = %d", code)
	}
	if seen := calls.list(); !slices.Contains(seen, "queueBook lazy-105 eBook") || !slices.Contains(seen, "searchBook lazy-105 eBook") {
		t.Fatalf("retry saw %v", seen)
	}

	calls.seen = nil
	if code := post("drop", "test-admin", true, book("h105")); code != http.StatusNoContent {
		t.Fatalf("drop = %d", code)
	}
	if seen := calls.list(); !slices.Contains(seen, "unqueueBook lazy-105 eBook") || slices.ContainsFunc(seen, func(call string) bool { return strings.HasPrefix(call, "queueBook") }) {
		t.Fatalf("drop saw %v", seen)
	}
	// The Keeper must never want by itself what an Admin let go.
	decisions, err := h.series.db.KeeperDecisions(t.Context(), h.series.journeySource)
	// The retry above left the third decision: the wait it started for the audiobook.
	retried := decisions[store.KeeperKey{BookID: "lazy-105", Format: "audiobook", Action: keeperGaveUp}]
	if err != nil || len(decisions) != 3 || retried.Outcome != keeperRetried {
		t.Errorf("decisions after a drop = %+v, %v", decisions, err)
	}
	for _, format := range []string{"ebook", "audiobook"} {
		dropped := decisions[store.KeeperKey{BookID: "hardcover:105", Format: format, Action: keeperFetchNext}]
		if dropped.Outcome != keeperDismissed || dropped.Mode != "admin" || dropped.Title == "" {
			t.Errorf("%s decision after a drop = %+v", format, dropped)
		}
	}
	if code := post("unknown", "test-admin", true, book("h105")); code != http.StatusNotFound {
		t.Errorf("unknown action = %d", code)
	}
}

func TestBookcaseAsksForAWholeSeries(t *testing.T) {
	h, db := caseFixture(t)
	calls := lazyFixture(t, h)
	h.series.lazyHardcoverIDs = true
	if err := db.SetFollowed(t.Context(), 17, false); err != nil {
		t.Fatal(err)
	}
	if code := caseRequest(t, h, http.MethodPost, "/case/get-series", "test-admin", true, url.Values{"series": {"17"}}).Code; code != http.StatusNoContent {
		t.Fatalf("get-series = %d", code)
	}
	if followed, err := db.Follows(t.Context(), 17); err != nil || !followed {
		t.Fatalf("Series followed = %v, %v", followed, err)
	}
	// The requests wait for the next library refresh, so owned Books are known first.
	if seen := calls.list(); len(seen) != 0 {
		t.Fatalf("asked before the refresh: %v", seen)
	}
	h.series.refreshes.Add(1)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !slices.Contains(calls.list(), "searchBook 104 AudioBook") {
		time.Sleep(20 * time.Millisecond)
	}
	h.workers.Wait()
	seen := calls.list()
	for _, want := range []string{"addBook 104", "queueBook 104 eBook", "queueBook 104 AudioBook", "queueBook 101 eBook"} {
		if !slices.Contains(seen, want) {
			t.Errorf("LazyLibrarian did not see %q in %v", want, seen)
		}
	}
	for _, call := range seen {
		// 101's audiobook is owned, 102 is a novella and 105 a short story.
		if call == "queueBook 101 AudioBook" || strings.Contains(call, " 102") || strings.Contains(call, " 105") || strings.Contains(call, " 103") {
			t.Errorf("LazyLibrarian saw %q", call)
		}
	}
}

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestCoversAreFetchedOnceAndOnlyForKnownBooks(t *testing.T) {
	h, db := caseFixture(t)
	held := []store.BookMatch{{BookID: 101, ItemID: "7", Ebook: "owned", Provenance: "isbn_asin"}}
	if err := db.ReplaceMatchResults(t.Context(), grimmoryID, held, nil, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	var fetched int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			fmt.Fprint(w, `{"accessToken":"fixture-session"}`)
			return
		}
		fetched++
		if r.URL.Path != "/api/v1/media/book/7/cover" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(testPNG(t, 600, 1200))
	}))
	grimmory, err := adapters.NewGrimmory(upstream.URL, "fixture-user", "fixture-password", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.covers = newCoverShelf(filepath.Join(t.TempDir(), "hub.db"), upstreamClients{grimmory: grimmory})

	get := func(path, username string) *httptest.ResponseRecorder {
		return caseRequest(t, h, http.MethodGet, path, username, false, nil)
	}
	first := get("/covers/h101", "test-reader")
	if first.Code != http.StatusOK || first.Header().Get("Content-Type") != "image/jpeg" || !strings.Contains(first.Header().Get("Cache-Control"), "private") {
		t.Fatalf("cover = %d %v", first.Code, first.Header())
	}
	if config, _, err := image.DecodeConfig(bytes.NewReader(first.Body.Bytes())); err != nil || config.Height != coverHeight || config.Width != coverHeight/2 {
		t.Fatalf("cover size = %+v, %v", config, err)
	}
	if kept, err := db.Jackets(t.Context(), jacketRule); err != nil || kept["h101"].Ground == "" || kept["h101"].Lettering == "" {
		t.Errorf("jacket kept with the fetched cover = %+v, %v", kept["h101"], err)
	}
	upstream.Close()
	if again := get("/covers/h101", "test-reader"); again.Code != http.StatusOK || !bytes.Equal(again.Body.Bytes(), first.Body.Bytes()) || fetched != 1 {
		t.Fatalf("cached cover = %d after %d fetches", again.Code, fetched)
	}
	for _, path := range []string{"/covers/h999", "/covers/cabs:other-item", "/covers/h10x", "/covers/..%2Fhub.db", "/covers/"} {
		if res := get(path, "test-reader"); res.Code != http.StatusNotFound {
			t.Errorf("%s = %d", path, res.Code)
		}
	}
	if fetched != 1 {
		t.Errorf("unknown Books reached a Service: %d fetches", fetched)
	}
	if res := get("/covers/h101", ""); res.Code != http.StatusUnauthorized {
		t.Errorf("signed-out cover = %d", res.Code)
	}
}

func TestShrinkCoverRefusesWhatItCannotServe(t *testing.T) {
	if shrinkCover([]byte("<html>not an image</html>")) != nil {
		t.Error("kept a body that is not an image")
	}
	small := testPNG(t, 300, 450)
	if got := shrinkCover(small); !bytes.Equal(got, small) {
		t.Error("re-encoded a cover that was already small")
	}
	if shrinkCover(testPNG(t, 3000, 4500)) != nil {
		t.Error("decoded an image past the pixel limit")
	}
	for _, address := range []string{"http://assets.hardcover.app/a.jpg", "https://hardcover.app.example.org/a.jpg", "https://example.org/a.jpg"} {
		if u, err := url.Parse(address); err != nil || hardcoverImageHost(u) {
			t.Errorf("%s was accepted as a Hardcover image host", address)
		}
	}
}

func TestFindBringsASeriesToVisit(t *testing.T) {
	h, db := caseFixture(t)
	if err := db.SetFollowed(t.Context(), 17, false); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMatchResults(t.Context(), absID, nil, nil, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	// The library holds a copy the hub never matched: Oz is not followed.
	h.series.owned.note(absID, []adapters.CatalogBook{
		{ID: "loose-oz", Title: "The Wonderful Wizard of Oz (Unabridged)", Authors: []string{"L. Frank Baum"}, Audiobook: "owned"},
		{ID: "other", Title: "The Wonderful Wizard of Oz", Authors: []string{"Someone Else"}, Ebook: "owned"},
	})
	res := caseRequest(t, h, http.MethodGet, "/api/find?q=the+oz", "test-admin", true, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("find = %d %s", res.Code, res.Body)
	}
	var found findResult
	if err := json.Unmarshal(res.Body.Bytes(), &found); err != nil {
		t.Fatal(err)
	}
	if found.Shelf == nil || !found.Shelf.Visit || found.Shelf.Name != "Oz" || !slices.Equal(found.Shelf.Books, []string{"h101", "h102", "h105", "h104"}) {
		t.Fatalf("visiting shelf = %+v", found.Shelf)
	}
	if owned := found.Books["h101"]; owned.Audio != caseHave || owned.Ebook != caseNone || owned.Listen == "" {
		t.Errorf("owned Book on a visiting shelf = %+v", owned)
	}
	if missing := found.Books["h104"]; missing.Audio != caseNone || missing.Ebook != caseNone {
		t.Errorf("missing Book = %+v", missing)
	}
	if res := caseRequest(t, h, http.MethodGet, "/api/find?q=oz", "test-admin", true, nil); res.Code != http.StatusNotFound {
		t.Errorf("a two-letter query searched the catalogue: %d", res.Code)
	}
	if _, ok := bestSeries("!!!", []adapters.SeriesInfo{{ID: 1, Name: "Oz"}}); ok {
		t.Error("a query with no words chose a Series")
	}
}

func TestFindNamesAFollowedSeriesWithoutItsArticle(t *testing.T) {
	h, db := caseFixture(t)
	road := testSeries(t, 40, "The Lantern Road")
	if err := db.SaveSeries(t.Context(), road, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), road.ID, true); err != nil {
		t.Fatal(err)
	}
	source := &bookSearchSource{fixtureDirectory: h.series.source.(*fixtureDirectory)}
	h.series.source = source
	res := caseRequest(t, h, http.MethodGet, "/api/find?q=lantern+road", "test-admin", true, nil)
	var found findResult
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &found) != nil {
		t.Fatalf("find = %d %s", res.Code, res.Body)
	}
	if source.searches != 0 || found.Shelf == nil || found.Shelf.ID != "40" {
		t.Fatalf("a followed Series named without its article was missed: %d searches, shelf %+v", source.searches, found.Shelf)
	}
}

func blFixture(t *testing.T) *adapters.BLCatalog {
	t.Helper()
	works := map[string]string{
		"Storm Gate":  `{"work":{"id":"w_storm","title":{"value":"Storm Gate"},"type":{"value":"novel"},"authors":[{"name":"Ada Example","role":"author"}],"series":[{"id":9,"name":"Warhammer 40,000","position":null},{"id":4,"name":"The Synthetic Crusade","position":2.0}],"identifiers":[],"cover":null}}`,
		"Iron Tide":   `{"work":{"id":"w_iron","title":{"value":"Iron Tide"},"type":{"value":"novel"},"authors":[],"series":[{"id":4,"name":"The Synthetic Crusade","position":1.0}],"identifiers":[],"cover":null}}`,
		"Lone Lander": `{"work":{"id":"w_lone","title":{"value":"Lone Lander"},"type":{"value":"novel"},"authors":[],"series":[{"id":9,"name":"Warhammer 40,000","position":null}],"identifiers":[],"cover":null}}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if title := r.URL.Query().Get("title"); r.URL.Path == "/v1/search" {
			if _, known := works[title]; known {
				fmt.Fprintf(w, `{"results":[{"id":%q,"title":%q,"type":"novel","authors":[],"score":1.0}]}`, title, title)
			} else {
				fmt.Fprint(w, `{"results":[{"id":"w_other","title":"Something Else","type":"novel","authors":[],"score":0.4}]}`)
			}
			return
		}
		if body, known := works[strings.TrimPrefix(r.URL.Path, "/v1/work/")]; known {
			fmt.Fprint(w, body)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	catalog, err := adapters.NewBLCatalog(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func TestBLCatalogPlacesLooseBooksOnTheirSeries(t *testing.T) {
	catalog := blFixture(t)
	now := time.Now()
	place := blLookup(t.Context(), catalog, blWant{title: "Storm Gate", author: "Ada Example"}, now)
	if place.Series != 4 || place.Name != "The Synthetic Crusade" || place.Position != 2 || place.Work != "w_storm" {
		t.Fatalf("place = %+v", place)
	}
	if lone := blLookup(t.Context(), catalog, blWant{title: "Lone Lander"}, now); lone.Series != 0 || lone.Work != "w_lone" {
		t.Fatalf("a Book only on a catch-all shelf got a Series: %+v", lone)
	}
	if unknown := blLookup(t.Context(), catalog, blWant{title: "Not In The Catalogue"}, now); unknown.Work != "" || unknown.Series != 0 {
		t.Fatalf("unknown Book = %+v", unknown)
	}

	h := &Server{series: &seriesHub{clock: poll.WallClock{}, bl: catalog}}
	book := func(id, title, num string) *caseBook {
		return &caseBook{ID: id, Title: title, Spine: title, Num: num, Ebook: caseHave, Audio: caseNone, Of: 2}
	}
	b := caseBuilder{h: h, ctx: t.Context(), now: now, view: caseView{Books: map[string]*caseBook{
		"h1": book("h1", "Iron Tide", "1"), "h2": book("h2", "Storm Gate", "5"),
		"l7": book("l7", "Third Wave", ""), "l8": book("l8", "Lone Lander", ""), "l9": book("l9", "Storm Gate", ""),
	}, Shelves: []caseShelf{
		{ID: "30", Name: "Der synthetische Kreuzzug", Books: []string{"h2", "h1"}},
		{ID: caseLooseShelf, Style: -1, Books: []string{"l7", "l8", "l9"}},
	}}}
	b.view.Books["l9"].Ebook, b.view.Books["l9"].Audio, b.view.Books["l9"].Fail = caseNone, caseLook, "Couldn’t find the audiobook of Storm Gate."
	for title, known := range map[string]blPlace{
		"Iron Tide": {Series: 4, Name: "The Synthetic Crusade", Position: 1, Work: "w_iron"}, "Storm Gate": {Series: 4, Name: "The Synthetic Crusade", Position: 2, Work: "w_storm"},
		"Third Wave": {Series: 4, Name: "The Synthetic Crusade", Position: 3, Work: "w_third"}, "Lone Lander": {Work: "w_lone"},
	} {
		known.until = now.Add(time.Hour)
		h.shelf.bl.keep(blKey(title, ""), known)
	}
	b.blackLibrary()
	shelf := b.view.Shelves[0]
	if shelf.Name != "The Synthetic Crusade" || !slices.Equal(shelf.Books, []string{"h1", "h2", "l7"}) {
		t.Fatalf("shelf = %+v", shelf)
	}
	if loose := b.view.Shelves[1]; !slices.Equal(loose.Books, []string{"l8"}) {
		t.Fatalf("loose shelf = %+v", loose.Books)
	}
	if held := b.view.Books["h2"]; held.Num != "2" || held.Audio != caseLook || held.Fail == "" || held.Of != 0 {
		t.Errorf("the copy that is here lost what its stray was waiting for: %+v", held)
	}
	if _, kept := b.view.Books["l9"]; kept {
		t.Error("one Book stands twice")
	}
	if third := b.view.Books["l7"]; third.Num != "3" || third.Series != "30" {
		t.Errorf("moved Book = %+v", third)
	}
}

func TestBLOwnSeriesNamesTheSameSeriesWhateverTheOrder(t *testing.T) {
	two, nine := 2.0, 9.0
	english := adapters.BLSeries{ID: 40, Name: "The Example Wars", Position: &two}
	translated := adapters.BLSeries{ID: 12, Name: "Die Beispielkriege – Erzählung", Position: &two}
	everything := adapters.BLSeries{ID: 7, Name: "Warhammer 40,000"}
	order := adapters.BLSeries{ID: 41, Name: "The Example Wars - recommended reading order", Position: &nine}
	for _, listed := range [][]adapters.BLSeries{
		{english, translated, order, everything},
		{everything, translated, order, english},
	} {
		if got, found := blOwnSeries(listed); !found || got.ID != english.ID {
			t.Fatalf("blOwnSeries = %+v, %v", got, found)
		}
	}
	if _, found := blOwnSeries([]adapters.BLSeries{everything, order}); found {
		t.Fatal("a catch-all shelf was taken for a Series")
	}
}

func TestBestSeriesPrefersTheWidelyReadOfTwoWithOneName(t *testing.T) {
	var obscure, read adapters.SeriesInfo
	if err := json.Unmarshal([]byte(`{"id":5,"name":"The Example","top":[{"book":{"users_count":3}}]}`), &obscure); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"id":9,"name":"The Example","top":[{"book":{"users_count":4000}}]}`), &read); err != nil {
		t.Fatal(err)
	}
	longer := adapters.SeriesInfo{ID: 11, Name: "The Example Companion"}
	if got, ok := bestSeries("example", []adapters.SeriesInfo{obscure, longer, read}); !ok || got.ID != 9 {
		t.Fatalf("bestSeries = %+v, %v", got, ok)
	}
}

func TestTitleSeriesOpensTheSeriesOfTheBookNamed(t *testing.T) {
	member := func(id, books int, position float64) adapters.BookSeries {
		var m adapters.BookSeries
		m.Series.ID, m.Series.Books, m.Position = id, books, &position
		return m
	}
	novel := adapters.Book{ID: 1, Title: "The Lantern Road", Readers: 90000,
		Series: []adapters.BookSeries{member(30, 15, 1), member(31, 400, 3)}}
	comic := adapters.Book{ID: 2, Title: "The Lantern Road", Readers: 300, Series: []adapters.BookSeries{member(60, 6, 1)}}
	other := adapters.Book{ID: 3, Title: "The Lantern Road Companion", Readers: 900000}
	adaptation := adapters.SeriesInfo{ID: 60, Name: "The Lantern Road"}
	adaptation.Top = append(adaptation.Top, struct {
		Book struct {
			UsersCount int `json:"users_count"`
		} `json:"book"`
	}{})
	adaptation.Top[0].Book.UsersCount = 300

	books := []adapters.Book{comic, other, novel}
	if id, ok := titleSeries("the lantern road", books, adaptation, nil); !ok || id != 30 {
		t.Fatalf("a Book title opened %d, %v; want the novel's own Series", id, ok)
	}
	// People leave off a leading "The".
	if id, ok := titleSeries("lantern road", books, adaptation, nil); !ok || id != 30 {
		t.Fatalf("a title without its article opened %d, %v; want the novel's own Series", id, ok)
	}
	followed := []store.CachedSeries{{Series: adapters.Series{SeriesInfo: adapters.SeriesInfo{ID: 31}}}}
	if id, ok := titleSeries("The Lantern Road", books, adaptation, followed); !ok || id != 31 {
		t.Fatalf("a followed Series of the Book was passed over: %d, %v", id, ok)
	}
	// A Series read more widely than any Book of that title keeps the answer.
	adaptation.Top[0].Book.UsersCount = 100000
	if _, ok := titleSeries("the lantern road", books, adaptation, nil); ok {
		t.Fatal("a widely read Series lost to a Book of the same name")
	}
	if _, ok := titleSeries("lantern", books, adapters.SeriesInfo{}, nil); ok {
		t.Fatal("a partial title opened a Series")
	}
}

// bookSearchSource answers a Book search and counts Series searches.
type bookSearchSource struct {
	*fixtureDirectory
	books    []adapters.Book
	byText   map[string][]adapters.Book // when set, the Books each search text finds
	searches int
	asked    []int
	texts    []string
}

func (s *bookSearchSource) Search(ctx context.Context, query string) ([]adapters.SeriesInfo, error) {
	s.searches++
	return s.fixtureDirectory.Search(ctx, query)
}

func (s *bookSearchSource) FindBooks(_ context.Context, text string, count int) ([]adapters.Book, error) {
	s.asked = append(s.asked, count)
	s.texts = append(s.texts, text)
	books := s.books
	if s.byText != nil {
		books = s.byText[text]
	}
	return books[:min(count, len(books))], nil
}

// Hardcover ranks a title differently with its leading "The": the novel can
// be missing from one answer and first in the other.
func TestFindAsksForATitleWithAndWithoutItsArticle(t *testing.T) {
	h, _ := caseFixture(t)
	var comic, novel []adapters.Book
	if err := json.Unmarshal([]byte(`[{"id":301,"title":"The Lantern Road: The Graphic Novel","users_count":40,
		"contributions":[{"author":{"name":"Bea Example"}}],"editions":[{"isbn_13":"9780000000040"}]}]`), &comic); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`[{"id":302,"title":"The Lantern Road","users_count":9000,
		"contributions":[{"author":{"name":"Ada Example"}}],"editions":[{"isbn_13":"9780000000057"}]},
		{"id":301,"title":"The Lantern Road: The Graphic Novel","users_count":40,
		"contributions":[{"author":{"name":"Bea Example"}}],"editions":[{"isbn_13":"9780000000040"}]}]`), &novel); err != nil {
		t.Fatal(err)
	}
	source := &bookSearchSource{fixtureDirectory: h.series.source.(*fixtureDirectory),
		byText: map[string][]adapters.Book{"The Lantern Road": comic, "Lantern Road": novel}}
	h.series.source = source
	res := caseRequest(t, h, http.MethodGet, "/api/find?q=The+Lantern+Road&book=1", "test-admin", true, nil)
	var found findResult
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &found) != nil {
		t.Fatalf("Book search = %d %s", res.Code, res.Body)
	}
	if !slices.Equal(source.texts, []string{"The Lantern Road", "Lantern Road"}) {
		t.Fatalf("searched the catalogue for %q", source.texts)
	}
	// Each Book once, the most read first.
	if !slices.Equal(found.Hits, []string{"h302", "h301"}) {
		t.Fatalf("Book search hits = %v", found.Hits)
	}

	// A title without an article is asked once.
	source.texts = nil
	caseRequest(t, h, http.MethodGet, "/api/find?q=Lantern+Road&book=1", "test-admin", true, nil)
	if !slices.Equal(source.texts, []string{"Lantern Road"}) {
		t.Fatalf("searched the catalogue for %q", source.texts)
	}
}

func TestSingleBooksKeepsAuthorsWhoShareASurname(t *testing.T) {
	var books []adapters.Book
	if err := json.Unmarshal([]byte(`[
		{"id":1,"title":"The Lantern Road","users_count":40,"contributions":[{"author":{"name":"Ada Smith"}}]},
		{"id":2,"title":"The Lantern Road","users_count":30,"contributions":[{"author":{"name":"Morgan Smith"}}]},
		{"id":3,"title":"The Lantern Road","users_count":20,"contributions":[{"author":{"name":"Smith, Ada"}}]}
	]`), &books); err != nil {
		t.Fatal(err)
	}
	var ids []int
	for _, book := range singleBooks(books, 8) {
		ids = append(ids, book.ID)
	}
	// Two people named Smith are two Books; an inverted spelling of one is not.
	if !slices.Equal(ids, []int{1, 2}) {
		t.Fatalf("single Books = %v, want [1 2]", ids)
	}
}

func TestBookModeFindsSingleEnglishBooks(t *testing.T) {
	h, _ := caseFixture(t)
	calls := lazyFixture(t, h)
	h.series.lazyHardcoverIDs = true
	var books []adapters.Book
	if err := json.Unmarshal([]byte(`[
		{"id":201,"title":"The Lantern Road","users_count":300,
		 "contributions":[{"author":{"name":"Ada Example"}},{"author":{"name":"Bea Example"}}],"editions":[{"isbn_13":"9780000000019"}]},
		{"id":202,"title":"The Lantern Road","users_count":90000,
		 "contributions":[{"author":{"name":"Ada Example"}}],"editions":[{"isbn_13":"9780000000026"}]},
		{"id":203,"title":"The Lantern Road","users_count":50,
		 "contributions":[{"author":{"name":"Ada Example"}}],"editions":[{"isbn_13":"9780000000033"}]},
		{"id":204,"title":"Die Laternenstraße","users_count":800,
		 "contributions":[{"author":{"name":"Ada Example"}}],"editions":[{"isbn_13":"9783000000001"}]}
	]`), &books); err != nil {
		t.Fatal(err)
	}
	source := &bookSearchSource{fixtureDirectory: h.series.source.(*fixtureDirectory), books: books}
	h.series.source = source
	// The library holds the novel under a plain title, matched to nothing yet.
	h.series.owned.note(absID, []adapters.CatalogBook{
		{ID: "lantern-audio", Title: "The Lantern Road", Authors: []string{"Ada Example"}, Audiobook: "owned"},
	})

	res := caseRequest(t, h, http.MethodGet, "/api/find?q=the+lantern+road&book=1", "test-admin", true, nil)
	var found findResult
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &found) != nil {
		t.Fatalf("Book search = %d %s", res.Code, res.Body)
	}
	if source.searches != 0 || found.Shelf != nil {
		t.Fatalf("Book mode looked for a Series: %d searches, shelf %+v", source.searches, found.Shelf)
	}
	// The most read record of each title and author, English only.
	if !slices.Equal(found.Hits, []string{"h202", "h201"}) {
		t.Fatalf("Book search hits = %v", found.Hits)
	}
	// Two Books share the title, so a copy matched by title alone claims neither.
	for _, id := range found.Hits {
		if book := found.Books[id]; book.Audio != caseNone {
			t.Errorf("%s claimed the title-only copy: %+v", id, book)
		}
	}

	// Series mode reads as deep a list as Book mode: the novel a Series of
	// adaptations is named after can rank below its comic issues. A title
	// with "The" is asked with and without it in each mode.
	caseRequest(t, h, http.MethodGet, "/api/find?q=the+lantern+road", "test-admin", true, nil)
	if !slices.Equal(source.asked, []int{findBookHits, findBookHits, findBookHits, findBookHits}) {
		t.Fatalf("Find asked for %v Books, want %d twice in both modes", source.asked, findBookHits)
	}

	// A Book whose ISBNs are all in another language is never asked for.
	h.shelf.remember(adapters.CatalogBook{HardcoverID: 204, Title: "Die Laternenstraße", Authors: []string{"Ada Example"},
		ISBNs: []string{"9783000000001"}})
	if code := caseRequest(t, h, http.MethodPost, "/case/get", "test-admin", true, url.Values{"book": {"h204"}}).Code; code != http.StatusUnprocessableEntity {
		t.Fatalf("German Book request = %d", code)
	}
	if seen := calls.list(); len(seen) != 0 {
		t.Fatalf("a German Book reached LazyLibrarian: %v", seen)
	}
}
