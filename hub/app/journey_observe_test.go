package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

func TestBookdropQueue(t *testing.T) {
	h, db := setupSeries(t)
	h.configPath = writeConfig(t, config{Services: []service{{
		ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org/",
	}}})
	clock := &fakeClock{now: journeyTestTime}
	h.poller = poll.New(clock)
	const limit = 30 * time.Minute
	h.journeyLimits.bookdrop = limit
	var empty, notificationUnavailable atomic.Bool
	var notificationRequests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			fmt.Fprint(w, `{"accessToken":"fixture-token"}`)
		case "/api/v1/bookdrop/files":
			if empty.Load() {
				fmt.Fprint(w, `{"content":[],"page":{"totalPages":0,"totalElements":0}}`)
			} else if r.URL.Query().Get("page") == "0" {
				fmt.Fprintf(w, `{"content":[{"status":"PENDING_REVIEW","fileName":"recent.epub","createdAt":%q},
					{"status":"PENDING_REVIEW","fileName":"undated.epub"}],"page":{"totalPages":2,"totalElements":3}}`,
					journeyTestTime.Add(limit-5*time.Minute).Format(time.RFC3339))
			} else {
				fmt.Fprintf(w, `{"content":[{"status":"PENDING_REVIEW","fileName":"oldest.epub","createdAt":%q}],
					"page":{"totalPages":2,"totalElements":3}}`, journeyTestTime.Format(time.RFC3339))
			}
		case "/api/v1/bookdrop/notification":
			notificationRequests.Add(1)
			if notificationUnavailable.Load() {
				http.NotFound(w, r)
				return
			}
			count := 3
			if empty.Load() {
				count = 0
			}
			fmt.Fprintf(w, `{"pendingCount":%d,"totalCount":7,"lastUpdatedAt":%q}`, count, journeyTestTime.Add(limit).Format(time.RFC3339))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	clients := Upstreams{GrimmoryURL: upstream.URL, GrimmoryUsername: "fixture-reader",
		GrimmoryPassword: "fixture-password", GrimmoryBookdrop: true}.connect()
	var err error
	h.series, err = newSeriesHub(t.Context(), db, clients, clock)
	if err != nil {
		t.Fatal(err)
	}
	refresh := func() {
		t.Helper()
		if err := h.series.refreshBookdrop(t.Context(), clock); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path, username, group string) string {
		t.Helper()
		req := testRequest(http.MethodGet, "https://hub.example.org"+path, nil)
		req.Header.Set("X-authentik-username", username)
		req.Header.Set("X-authentik-groups", group)
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != http.StatusOK {
			t.Fatalf("page %s returned %d", path, out.Code)
		}
		return out.Body.String()
	}
	const title = "3 books waiting in Bookdrop"
	const count = "Pending in Bookdrop 3"
	refresh()
	if notificationRequests.Load() != 1 {
		t.Fatal("the Bookdrop observer should request the notification count")
	}
	clock.now = journeyTestTime.Add(limit)
	home := get(workshopPath, "fixture-reader", "test-admins")
	if strings.Contains(home, title) || !strings.Contains(home, count) {
		t.Fatal("at the wait limit, the tile should show the count without an attention item")
	}
	clock.now = clock.now.Add(time.Second)
	home = get(workshopPath, "fixture-reader", "test-admins")
	if strings.Count(home, title) != 1 || !strings.Contains(home, count) ||
		!strings.Contains(home, `href="https://read.example.org/bookdrop">Review in Grimmory`) {
		t.Fatal("admin home should show one overdue queue item, its review link, and the tile count")
	}
	if services := get("/api/services", "fixture-reader", "test-admins"); !strings.Contains(services, `"label":"Pending in Bookdrop","value":3`) {
		t.Fatal("admin services API should show the count")
	}
	for _, path := range []string{workshopPath, "/api/services"} {
		body := get(path, "fixture-reader", "")
		if strings.Contains(body, title) || strings.Contains(body, "Pending in Bookdrop") {
			t.Errorf("Bookdrop queue visible to a Reader at %s", path)
		}
	}
	notificationUnavailable.Store(true)
	refresh()
	if home := get(workshopPath, "fixture-reader", "test-admins"); !strings.Contains(home, title) || !strings.Contains(home, count) {
		t.Fatal("pending file pages should supply the count when the notification endpoint is unavailable")
	}
	empty.Store(true)
	notificationUnavailable.Store(false)
	refresh()
	if home := get(workshopPath, "fixture-reader", "test-admins"); strings.Contains(home, "waiting in Bookdrop") ||
		!strings.Contains(home, "Pending in Bookdrop 0") {
		t.Fatal("clearing the queue should remove the item and reset the tile count")
	}
}

func TestJourneyObserversAndBookdropAttention(t *testing.T) {
	h, db := setupSeries(t)
	h.configPath = writeConfig(t, config{Services: []service{{
		ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org/",
	}}})
	clock := &fakeClock{now: journeyTestTime}
	h.poller = poll.New(clock)
	const source = "synthetic-source"
	h.series.journeySource = source
	book := adapters.CatalogBook{ID: "harbor", Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}, ISBNs: []string{"9780000000019"}}
	ebook := adapters.WantedBook{Book: book, Format: "ebook", State: "wanted"}
	audio := adapters.WantedBook{Book: book, Format: "audiobook", State: "wanted"}
	saveWantedBooks(t, db, clock.now, source, ebook, audio)
	ebook.State, audio.State = "transit", "transit"
	clock.now = clock.now.Add(time.Minute)
	saveWantedBooks(t, db, clock.now, source, ebook, audio)

	clock.now = clock.now.Add(time.Minute)
	syncedAt := clock.now
	h.series.observations.Syncthing = func(context.Context) ([]adapters.FolderTransfer, error) {
		return []adapters.FolderTransfer{
			{Folder: "ebook-demo", Paths: []string{"Example Writer/Harbor of Lanterns/harbor.epub"}},
			{Folder: "audio-demo", Paths: []string{"Writer, Example/Harbor of Lanterns/Disc 1/track.mp3", "ambiguous-track.mp3"}},
		}, nil
	}
	if err := h.series.refreshSyncthing(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	bookdropAt := syncedAt.Add(-time.Hour - time.Second)
	pendingBook := adapters.BookdropFile{FileName: "harbor.m4b", CreatedAt: bookdropAt,
		Metadata: []adapters.CatalogBook{{Title: "A Different Title", ISBNs: book.ISBNs}}}
	h.series.observations.Bookdrop = func(context.Context) ([]adapters.BookdropFile, error) {
		return []adapters.BookdropFile{pendingBook}, nil
	}
	if err := h.series.refreshBookdrop(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if j, steps := testJourney(t, db, source, book.ID, "ebook"); j.Stage != store.StageSyncing || len(steps) != 3 {
		t.Fatalf("Bookdrop audiobook advanced the ebook Journey: %+v, steps %+v", j, steps)
	}
	pendingBook.FileName = "harbor.EPUB"
	ebook.Failed = true
	saveWantedBooks(t, db, clock.now, source, ebook, audio)
	if err := h.series.refreshSyncthing(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if err := h.series.refreshBookdrop(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	j, steps := testJourney(t, db, source, book.ID, "ebook")
	if j.Stage != store.StageBookdrop || j.Failed || j.Hidden || !j.Since.Equal(syncedAt) ||
		!slices.Equal(steps, []store.JourneyStep{{Stage: store.StageWanted, At: journeyTestTime}, {Stage: store.StageDownloading, At: journeyTestTime.Add(time.Minute)},
			{Stage: store.StageSyncing, At: syncedAt}, {Stage: store.StageBookdrop, At: syncedAt}}) {
		t.Fatalf("ebook Journey = %+v, steps %+v", j, steps)
	}
	if j, steps := testJourney(t, db, source, book.ID, "audiobook"); j.Stage != store.StageSyncing || len(steps) != 3 {
		t.Fatalf("audio Journey = %+v, steps %+v", j, steps)
	}
	get := func(path string, admin bool) string {
		t.Helper()
		req := testRequest(http.MethodGet, "https://hub.example.org"+path, nil)
		req.Header.Set("X-authentik-username", "fixture-reader")
		if admin {
			req.Header.Set("X-authentik-groups", "test-admins")
		}
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != http.StatusOK {
			t.Fatalf("page %s returned %d", path, out.Code)
		}
		return out.Body.String()
	}
	reviewLink := `href="https://read.example.org/bookdrop">Review in Grimmory`
	for _, want := range []string{"Waiting in Bookdrop. Open Grimmory to review it.", reviewLink,
		"Since <time datetime=\"" + bookdropAt.Format(time.RFC3339) + "\"",
		"Syncthing is syncing folder audio-demo.", "Syncing<span>Passed</span>", "Bookdrop<span>Current</span>"} {
		if !strings.Contains(get(workshopPath, true), want) {
			t.Errorf("admin home missing %q", want)
		}
	}
	if strings.Contains(get(workshopPath, false), "audio-demo") || strings.Contains(get("/", true), "ambiguous-track.mp3") {
		t.Fatal("raw transfer path or restricted folder was visible")
	}
	if timeline := get(acquisitionBookPath(j.BookKey), true); !strings.Contains(timeline, "Not observed · Audiobook inbox") ||
		!strings.Contains(timeline, "<span>Bookdrop</span> <time datetime=\""+bookdropAt.Format(time.RFC3339)+"\"") ||
		!strings.Contains(timeline, reviewLink) {
		t.Fatal("Book Page should show the effective Bookdrop timestamp, review link, and unobserved Audiobook inbox")
	}
	h.journeyLimits.bookdrop = 2 * time.Hour
	if strings.Contains(get(workshopPath, true), "Waiting in Bookdrop") {
		t.Fatal("Bookdrop threshold ignored")
	}
	h.journeyLimits.bookdrop = 0
	h.series.observations.Bookdrop = func(context.Context) ([]adapters.BookdropFile, error) {
		return nil, adapters.Failure{Code: "http_error", Status: http.StatusForbidden}
	}
	for attempt := 1; attempt <= 3; attempt++ {
		if err := h.series.refreshBookdrop(t.Context(), clock); err == nil {
			t.Fatal("expected an upstream failure")
		}
		if visible := strings.Contains(get(workshopPath, true), "Waiting in Bookdrop"); visible != (attempt < 3) {
			t.Fatalf("Bookdrop wait warning visibility = %t after %d failures", visible, attempt)
		}
	}

	saveWantedBooks(t, db, clock.now, source, audio)
	h.series.observations.Bookdrop = func(context.Context) ([]adapters.BookdropFile, error) { return nil, nil }
	if err := h.series.refreshBookdrop(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if j, _ := testJourney(t, db, source, book.ID, "ebook"); !j.Hidden || j.Stage != store.StageBookdrop {
		t.Fatalf("ebook should leave On the way with its last observation preserved: %+v", j)
	}
	index := match.NewIndex[int]()
	targets, err := h.series.journeyTargets(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	library := seriesCatalog{id: grimmoryID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		book.ID, book.Ebook = "fixture-library-copy", "owned"
		emit(book)
		return nil
	}}
	if err := h.series.refreshMatches(t.Context(), library, index, targets, nil, clock.Now); err != nil {
		t.Fatal(err)
	}
	if j, steps := testJourney(t, db, source, "harbor", "ebook"); j.Stage != store.StageLibrary || j.Hidden || len(steps) != 5 {
		t.Fatalf("arrival should end the ebook Journey: %+v, steps %+v", j, steps)
	}
}

func TestJourneyObservationOptionalAndAmbiguous(t *testing.T) {
	_, db := setupSeries(t)
	u := Upstreams{LazyLibrarianURL: "https://downloads.example.org", GrimmoryURL: "https://read.example.org", GrimmoryUsername: "fixture-reader",
		SyncthingURL: "https://sync.example.org", SyncthingFolders: "ebooks"}
	h, err := newSeriesHub(t.Context(), db, u.connect(), poll.WallClock{})
	if err != nil || h.observations.Bookdrop != nil || h.observations.Syncthing != nil {
		t.Fatalf("disabled observers enabled or returned an error: %v", err)
	}
	u.GrimmoryBookdrop, u.SyncthingAPIKey = true, "fixture-key"
	h, err = newSeriesHub(t.Context(), db, u.connect(), poll.WallClock{})
	if err != nil || h.observations.Bookdrop == nil || h.observations.Syncthing == nil {
		t.Fatalf("configured observers unavailable: %v", err)
	}
}

func TestSyncthingPDFCompanionAndHiddenWanted(t *testing.T) {
	h, db := setupSeries(t)
	const source = "synthetic-source"
	h.series.journeySource = source
	clock := &fakeClock{now: journeyTestTime}
	book := adapters.CatalogBook{ID: "harbor", Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	ebook := adapters.WantedBook{Book: book, Format: "ebook", State: "wanted"}
	audio := adapters.WantedBook{Book: book, Format: "audiobook", State: "wanted"}
	saveWantedBooks(t, db, clock.now, source, ebook, audio)

	const dir = "Example Writer/Harbor of Lanterns/"
	paths := []string{dir + "Booklet.pdf", dir + "Disc 1/track.opus"}
	h.series.observations.Syncthing = func(context.Context) ([]adapters.FolderTransfer, error) {
		return []adapters.FolderTransfer{{Folder: "demo", Paths: paths}}, nil
	}
	clock.now = clock.now.Add(time.Minute)
	if err := h.series.refreshSyncthing(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if j, steps := testJourney(t, db, source, book.ID, "ebook"); j.Stage != store.StageWanted || j.Hidden || len(steps) != 1 {
		t.Fatalf("companion PDF advanced the ebook Journey: %+v, steps %+v", j, steps)
	}
	if j, _ := testJourney(t, db, source, book.ID, "audiobook"); j.Stage != store.StageSyncing {
		t.Fatalf("audiobook transfer did not advance its Journey: %+v", j)
	}

	clock.now = clock.now.Add(time.Minute)
	saveWantedBooks(t, db, clock.now, source, audio)
	paths = []string{dir + "harbor.epub"}
	if err := h.series.refreshSyncthing(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if j, steps := testJourney(t, db, source, book.ID, "ebook"); j.Stage != store.StageWanted || !j.Hidden || len(steps) != 1 {
		t.Fatalf("Syncthing revived a Hidden Wanted Journey: %+v, steps %+v", j, steps)
	}
}

func TestDroppedJourneyNeedsActiveObservation(t *testing.T) {
	for _, stage := range []string{store.StageSyncing, store.StageBookdrop} {
		for _, observer := range []string{"disabled", "failing", "active", "empty"} {
			t.Run(stage+"/"+observer, func(t *testing.T) {
				h, db := setupSeries(t)
				h.series.journeySource = "fixture-source"
				clock := &fakeClock{now: journeyTestTime}
				book := adapters.CatalogBook{ID: "fixture", Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
				wanted := adapters.WantedBook{Book: book, State: "transit", Format: "ebook"}
				source := h.series.journeySource
				save := func(want ...adapters.WantedBook) {
					t.Helper()
					if err := db.SaveAcquisition(t.Context(), source, adapters.Data{WantedBooks: want}, clock.now, h.series.observations.Active); err != nil {
						t.Fatal(err)
					}
				}
				save(wanted)
				clock.now = clock.now.Add(time.Minute)
				var failure error
				var empty bool
				h.series.observations.Bookdrop = func(context.Context) ([]adapters.BookdropFile, error) {
					if failure != nil || empty {
						return nil, failure
					}
					return []adapters.BookdropFile{{FileName: "harbor.epub", Metadata: []adapters.CatalogBook{book}}}, nil
				}
				h.series.observations.Syncthing = func(context.Context) ([]adapters.FolderTransfer, error) {
					if failure != nil || empty {
						return nil, failure
					}
					return []adapters.FolderTransfer{{Paths: []string{"Example Writer/Harbor of Lanterns/harbor.epub"}}}, nil
				}
				refresh := h.series.refreshSyncthing
				if stage == store.StageBookdrop {
					refresh = h.series.refreshBookdrop
				}
				if err := refresh(t.Context(), clock); err != nil {
					t.Fatal(err)
				}
				check := func(hidden bool) {
					t.Helper()
					j, steps := testJourney(t, db, source, book.ID, wanted.Format)
					if j.Stage != stage || j.Hidden != hidden || len(steps) != 2 {
						t.Fatalf("after LazyLibrarian dropped the Format: Journey = %+v, steps = %+v", j, steps)
					}
				}
				clock.now = clock.now.Add(time.Minute)
				switch observer {
				case "disabled":
					// A restart with the observer disabled has no active observations.
					h.series.observations = poll.JourneyObservers{}
				case "failing":
					fail := func() {
						t.Helper()
						failure = adapters.Failure{Code: "timeout"}
						if err := refresh(t.Context(), clock); err == nil {
							t.Fatal("expected observer failure")
						}
						save()
					}
					fail()
					fail()
					check(false)
					failure = nil
					if err := refresh(t.Context(), clock); err != nil {
						t.Fatal(err)
					}
					fail()
					fail()
					check(false)
					fail()
				case "empty":
					empty = true
					if err := refresh(t.Context(), clock); err != nil {
						t.Fatal(err)
					}
				}

				save()
				check(observer != "active")
			})
		}
	}
}
