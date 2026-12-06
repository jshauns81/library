package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/store"
)

func weaveTestMember(id int, title string, position float64, series ...int) adapters.SeriesBook {
	book := adapters.Book{ID: id, Title: title, Category: 1}
	for _, id := range series {
		var member adapters.BookSeries
		member.Series.ID = id
		member.Series.Books = id * 10
		book.Series = append(book.Series, member)
	}
	return adapters.SeriesBook{Position: &position, Book: book}
}

func weaveTestSeries(id int, name string, members ...adapters.SeriesBook) adapters.Series {
	return adapters.Series{SeriesInfo: adapters.SeriesInfo{ID: id, Name: name}, Books: members, Picking: adapters.SeriesPicking}
}

func weaveFixture() (adapters.Series, adapters.Series, adapters.Series, adapters.Series) {
	north := weaveTestMember(1, "North Lantern", 1, 1)
	pier := weaveTestMember(2, "Paper Pier", 1.5, 1, 2)
	pier.Book.Category = 2
	gate := weaveTestMember(3, "The Lantern Gate", 2, 1, 2, 3)
	shore := weaveTestMember(4, "A Shore of Glass", 3, 1, 4)
	omnibus := weaveTestMember(5, "The Lantern Collection", 3, 1)
	omnibus.Compilation, omnibus.Details = true, "1–3"
	bridge := weaveTestMember(6, "Bridge of Ink", 2, 2)
	market := weaveTestMember(7, "The Copper Market", 1, 3, 5)
	river := weaveTestMember(8, "The River Archive", 3, 3)
	harbor := weaveTestMember(9, "The Quiet Harbor", 2, 4)
	vault := weaveTestMember(10, "The Tide Vault", 3, 4, 5)
	pierInUmbrella, gateInUmbrella := pier, gate
	pierPos, gatePos := 3.5, 4.0
	pierInUmbrella.Position, gateInUmbrella.Position = &pierPos, &gatePos
	return weaveTestSeries(1, "Lantern Stories", north, pier, gate, shore, omnibus),
		weaveTestSeries(2, "Atlas of Lanterns", bridge, pierInUmbrella, gateInUmbrella),
		weaveTestSeries(3, "The River City", market, gate, river),
		weaveTestSeries(4, "Harbor Tales", harbor, shore, vault)
}

func TestWeaveLayoutAndCaps(t *testing.T) {
	h, db := setupSeries(t)
	main, umbrella, branch, harbor := weaveFixture()
	now := time.Now()
	for _, entry := range []adapters.Series{main, umbrella, branch, harbor} {
		if err := db.SaveSeries(t.Context(), entry, now); err != nil {
			t.Fatal(err)
		}
	}
	b := weaveBuilder{hub: h.series, ctx: t.Context()}
	root := store.CachedSeries{Series: main}
	view := layoutWeave(b.lines(root, main.Books[1].Book, false), 2, false, seriesReader{})
	if len(view.Lines) != 4 || view.Lines[0].Branch || view.Lines[1].Branch || !view.Lines[2].Branch || !view.Lines[3].Branch {
		t.Fatalf("unexpected lines: %+v", view.Lines)
	}
	a, u := view.Lines[0].Stops[1], view.Lines[1].Stops[1]
	if a.Position != "Position 1.5" || u.Position != "Position 3.5" || a.weaveStop != u.weaveStop ||
		!a.Interchange || !a.Current || a.Radius >= view.Lines[0].Stops[0].Radius {
		t.Fatalf("incorrect shared Novella: %+v / %+v", a, u)
	}
	for _, line := range view.Lines {
		for i := 1; i < len(line.Stops); i++ {
			if line.Stops[i-1].X >= line.Stops[i].X {
				t.Fatalf("Reading order has non-increasing coordinates in %s", line.Name)
			}
		}
	}
	if again := layoutWeave(b.lines(root, main.Books[1].Book, false), 2, false, seriesReader{}); !reflect.DeepEqual(view, again) {
		t.Fatal("layout changed for the same input")
	}

	// Books on the faint lines have their own cross memberships. They never
	// start additional lookups, even when they would fit the branch cap.
	h.series.source = &fixtureDirectory{}
	b.lines(root, main.Books[1].Book, false)
	if len(h.series.loads) != 0 {
		t.Fatal("looked up a Series more than one hop from a main line")
	}

	center := weaveTestMember(100, "Central Lamp", 10, 1, 2, 3, 4, 5, 6, 7)
	var books []adapters.SeriesBook
	for i := 1; i <= 19; i++ {
		book := weaveTestMember(100+i, fmt.Sprintf("Lamp %d", i), float64(i), 1, 10+i)
		if i == 10 {
			book = center
		}
		books = append(books, book)
	}
	many := weaveTestSeries(1, "Lamp Route", books...)
	_ = b.lines(store.CachedSeries{Series: many}, center.Book, false)
	if len(h.series.loads) != weaveBranchLines {
		t.Fatalf("queued %d crossings, want %d", len(h.series.loads), weaveBranchLines)
	}
	for len(h.series.loads) > 0 {
		if id := <-h.series.loads; id < 11 {
			t.Fatalf("a direct Series outside the main cap was queued as a faint line: %d", id)
		}
	}
	window := weaveWindow(books, center.Book.ID, weaveMainStops)
	if len(window) != weaveMainStops || window[weaveMainStops/2].Book.ID != center.Book.ID {
		t.Fatalf("incorrect main window: %+v", window)
	}
	for i := range books {
		books[i].Book.Series = nil
	}
	books[12].Book.Series = harbor.Books[1].Book.Series
	lines := b.lines(store.CachedSeries{Series: many}, adapters.Book{}, false)
	if len(lines) != 2 || lines[0].members[weaveMainStops/2].Book.ID != books[12].Book.ID ||
		!lines[1].branch || len(lines[1].members) > weaveBranchStops {
		t.Fatalf("Series map omitted a crossing after the first window: %+v", lines)
	}
}

func TestWeaveKeepsAHeldOmnibus(t *testing.T) {
	h, db := setupSeries(t)
	main, _, _, _ := weaveFixture()
	if err := db.SaveSeries(t.Context(), main, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Books 1–3 stand alone, so the Omnibus leaves the reading list unless
	// the Reader holds it, as on that Omnibus's own Book page.
	omnibus := main.Books[4].Book
	root := store.CachedSeries{Series: main}
	stops := func(b weaveBuilder) (ids []int) {
		for _, line := range b.lines(root, omnibus, false) {
			if line.id == main.ID {
				for _, member := range line.members {
					ids = append(ids, member.Book.ID)
				}
			}
		}
		return ids
	}
	if got := stops(weaveBuilder{hub: h.series, ctx: t.Context()}); slices.Contains(got, omnibus.ID) {
		t.Fatalf("an Omnibus nobody holds stayed a stop: %v", got)
	}
	held := weaveBuilder{hub: h.series, ctx: t.Context(), keep: func(member adapters.SeriesBook) bool { return member.Book.ID == omnibus.ID }}
	if got := stops(held); !slices.Contains(got, omnibus.ID) {
		t.Fatalf("the held Omnibus left its Series line: %v", got)
	}
}

func TestWeaveConflictingReadingOrders(t *testing.T) {
	a := weaveTestMember(1, "A River Lantern", 1)
	b := weaveTestMember(2, "A Harbor Lantern", 2)
	view := layoutWeave([]weaveSeries{
		{id: 1, members: []adapters.SeriesBook{a, b}},
		{id: 2, members: []adapters.SeriesBook{b, a}},
	}, 1, false, seriesReader{})
	if len(view.Stops) != 3 || len(view.Transfers) != 1 || view.Lines[1].Stops[0].X >= view.Lines[1].Stops[1].X {
		t.Fatalf("layout did not preserve conflicting Reading orders: %+v", view)
	}
}

func TestWeaveRenderingAndReaderVisibility(t *testing.T) {
	h, db := setupSeries(t)
	main, umbrella, branch, harbor := weaveFixture()
	main.Books[1].Book.Title = `Paper <script> & "Pier"`
	main.Name = "Lantern Stories <Lantern>"
	now := time.Now()
	for _, entry := range []adapters.Series{main, umbrella, branch, harbor} {
		if err := db.SaveSeries(t.Context(), entry, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetFollowed(t.Context(), main.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkRead(t.Context(), "reader-one", main.ID, 2, now); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMatchResults(t.Context(), grimmoryID, []store.BookMatch{
		{BookID: 2, Source: grimmoryID, ItemID: "synthetic-copy", Ebook: "owned"},
	}, nil, nil, now); err != nil {
		t.Fatal(err)
	}

	get := func(path, name string, admin bool) (int, string) {
		t.Helper()
		req := testRequestWithContext(t.Context(), http.MethodGet, path, nil)
		req.Header.Set("X-Authentik-Username", name)
		if admin {
			req.Header.Set("X-Authentik-Groups", h.adminGroup)
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		return res.Code, res.Body.String()
	}
	path := "/series/1/books/2?weave-fragment=1"
	code, html := get(path, "reader-one", false)
	if code != http.StatusOK {
		t.Fatalf("Book response = %d", code)
	}
	for _, want := range []string{
		"<svg ", "<title id=\"weave-title\"", "<desc id=\"weave-description\"", "Connected series as a list",
		`aria-label="Paper &lt;script&gt; &amp; &#34;Pier&#34;, Read, Owned ebook, Novella, interchange"`,
		"aria-current=\"page\"", "r=\"22\"", "Position 1.5", "Position 3.5",
		"Lantern Stories &lt;Lantern&gt;", `href="/series/4/books/9?weave=1"`, `href="/series/4?weave=1"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("Reader Weave does not contain %q", want)
		}
	}
	// The Lantern Collection bundles Books 1–3, which stand on the line one by one.
	for _, hidden := range []string{"Missing", "<script>", "<Lantern>", "Want this", "reader-one", "Omnibus 1–3"} {
		if strings.Contains(html, hidden) {
			t.Errorf("Reader Weave exposes %q", hidden)
		}
	}
	if _, other := get(path, "reader-two", false); !strings.Contains(other, ", Unread, Owned ebook") || strings.Contains(other, ", Read, Owned ebook") {
		t.Fatal("second Reader got the first Reader's Read state")
	}
	if _, admin := get(path, "reader-one", true); !strings.Contains(admin, ", Read, Owned ebook, Missing audiobook") {
		t.Fatal("Admin Weave is missing the visible Format and Read states")
	}
	if code, _ := get("/series/4", "reader-one", false); code != http.StatusNotFound {
		t.Fatalf("ordinary unfollowed Series URL returned %d", code)
	}
	if code, _ := get("/series/4/books/9?weave=1&confirm=read", "reader-one", false); code != http.StatusNotFound {
		t.Fatalf("read-only Series preview opened a write confirmation, status %d", code)
	}
	if code, series := get("/series/4?weave=1", "reader-one", false); code != http.StatusOK ||
		!strings.Contains(series, `href="/series/4/books/9?weave=1"`) {
		t.Fatalf("Series URL from the Weave returned %d or lost preview navigation", code)
	}
	if code, book := get("/series/4/books/9?weave=1", "reader-one", false); code != http.StatusOK ||
		!strings.Contains(book, `aria-current="page"`) || !strings.Contains(book, `href="/series/4?weave=1"`) {
		t.Fatalf("Book URL from the Weave returned %d or did not re-center", code)
	}
	code, collapsed := get("/series/1/books/1?weave-fragment=1", "reader-one", false)
	if code != http.StatusOK || !strings.Contains(collapsed, "<svg ") {
		t.Fatalf("Book with nearby crossings returned %d without a map", code)
	}
}

func TestWeaveLoadsUnfollowedSeriesOnceAndUsesCache(t *testing.T) {
	h, db := setupSeries(t)
	main, umbrella, _, _ := weaveFixture()
	main.Books = main.Books[:2]
	umbrella.Books = umbrella.Books[:2]
	now := time.Now()
	if err := db.SaveSeries(t.Context(), main, now); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), main.ID, true); err != nil {
		t.Fatal(err)
	}
	directory := &fixtureDirectory{result: umbrella}
	h.series.source = directory
	path := "/series/1/books/2?weave-fragment=1"
	request := testRequestWithContext(t.Context(), http.MethodGet, path, nil)
	who := reader{Username: "test-reader"}
	root := store.CachedSeries{Series: main, FetchedAt: now}
	for range 2 {
		view := h.buildWeave(request, who, seriesReader{}, root, main.Books[1].Book)
		if view == nil || !view.Pending || len(view.Lines) != 1 || len(h.series.loads) != 1 {
			t.Fatalf("unexpected pending view or queue size: %+v / %d", view, len(h.series.loads))
		}
	}
	h.series.loadNextPreview(t.Context())
	view := h.buildWeave(request, who, seriesReader{}, root, main.Books[1].Book)
	if view == nil || view.Pending || len(view.Lines) != 2 || directory.calls != 1 {
		t.Fatalf("unexpected cached view or lookup count: %+v / %d", view, directory.calls)
	}
	root.Books = root.Books[:1]
	if view := h.buildWeave(request, who, seriesReader{}, root, main.Books[0].Book); view != nil {
		t.Fatalf("single line without crossings was not hidden: %+v", view)
	}
	if view := h.buildWeave(request, who, seriesReader{}, root, adapters.Book{}); view != nil {
		t.Fatalf("Series page without crossings was not hidden: %+v", view)
	}
}
