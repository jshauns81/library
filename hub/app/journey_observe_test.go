package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func TestJourneyObserversAndBookdropAttention(t *testing.T) {
	h, db := setupSeries(t)
	h.configPath = writeConfig(t, config{Services: []service{{
		ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org/",
	}}})
	clock := &fakeClock{now: journeyTestTime}
	h.poller.clock = clock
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
	h.series.observations.syncthing = func(context.Context) ([]adapters.FolderTransfer, error) {
		return []adapters.FolderTransfer{
			{Folder: "ebook-demo", Paths: []string{"Example Writer/Harbor of Lanterns/harbor.epub"}},
			{Folder: "audio-demo", Paths: []string{"Writer, Example/Harbor of Lanterns/Disc 1/track.mp3", "ambiguous-track.mp3"}},
		}, nil
	}
	if err := h.series.refreshSyncthing(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	bookdropAt := syncedAt.Add(time.Minute)
	clock.now = bookdropAt.Add(time.Hour + time.Second)
	pendingBook := adapters.BookdropFile{FileName: "harbor.m4b", CreatedAt: bookdropAt,
		Metadata: []adapters.CatalogBook{{Title: "A Different Title", ISBNs: book.ISBNs}}}
	h.series.observations.bookdrop = func(context.Context) ([]adapters.BookdropFile, error) {
		return []adapters.BookdropFile{pendingBook}, nil
	}
	if err := h.series.refreshBookdrop(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if j, steps := testJourney(t, db, source, book.ID, "ebook"); j.Stage != stageSyncing || len(steps) != 3 {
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
	if j.Stage != stageInbox || j.Failed || j.Hidden || !j.Since.Equal(bookdropAt) ||
		!slices.Equal(steps, []journeyStep{{stageWanted, journeyTestTime}, {stageDownloading, journeyTestTime.Add(time.Minute)},
			{stageSyncing, syncedAt}, {stageInbox, bookdropAt}}) {
		t.Fatalf("ebook Journey = %+v, steps %+v", j, steps)
	}
	if j, steps := testJourney(t, db, source, book.ID, "audiobook"); j.Stage != stageSyncing || len(steps) != 3 {
		t.Fatalf("audio Journey = %+v, steps %+v", j, steps)
	}
	get := func(path string, admin bool) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://hub.example.org"+path, nil)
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
	for _, want := range []string{"Waiting in Bookdrop. Open Grimmory to review it.", "https://read.example.org/bookdrop",
		"Syncthing is syncing folder audio-demo.", "Syncing<span>Passed</span>", "Bookdrop<span>Current</span>"} {
		if !strings.Contains(get("/", true), want) {
			t.Errorf("admin home missing %q", want)
		}
	}
	if strings.Contains(get("/", false), "audio-demo") || strings.Contains(get("/", true), "ambiguous-track.mp3") {
		t.Fatal("raw transfer path or restricted folder was visible")
	}
	if timeline := get(acquisitionBookPath(j.BookKey), true); !strings.Contains(timeline, "Not observed · Audiobook inbox") {
		t.Fatal("Audiobook inbox should be listed as unobserved")
	}
	h.journeyLimits.bookdrop = 2 * time.Hour
	if strings.Contains(get("/", true), "Waiting in Bookdrop") {
		t.Fatal("Bookdrop threshold ignored")
	}
	h.journeyLimits.bookdrop = 0
	h.series.observations.bookdrop = func(context.Context) ([]adapters.BookdropFile, error) {
		return nil, adapters.Failure{Code: "http_error", Status: http.StatusForbidden}
	}
	for attempt := 1; attempt <= 3; attempt++ {
		if err := h.series.refreshBookdrop(t.Context(), clock); err == nil {
			t.Fatal("expected an upstream failure")
		}
		if visible := strings.Contains(get("/", true), "Waiting in Bookdrop"); visible != (attempt < 3) {
			t.Fatalf("Bookdrop wait warning visibility = %t after %d failures", visible, attempt)
		}
	}

	saveWantedBooks(t, db, clock.now, source, audio)
	h.series.observations.bookdrop = func(context.Context) ([]adapters.BookdropFile, error) { return nil, nil }
	if err := h.series.refreshBookdrop(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if j, _ := testJourney(t, db, source, book.ID, "ebook"); !j.Hidden || j.Stage != stageInbox {
		t.Fatalf("ebook should leave On the way with its last observation preserved: %+v", j)
	}
	index := newMatchIndex()
	targets, err := h.series.journeyTargets(t.Context(), index)
	if err != nil {
		t.Fatal(err)
	}
	library := seriesCatalog{id: grimmoryID, fetch: func(_ context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
		book.ID, book.Ebook = "fixture-library-copy", "owned"
		emit(book)
		return nil
	}}
	if err := h.series.refreshMatches(t.Context(), library, index, targets, clock.Now); err != nil {
		t.Fatal(err)
	}
	if j, steps := testJourney(t, db, source, "harbor", "ebook"); j.Stage != stageLibrary || j.Hidden || len(steps) != 5 {
		t.Fatalf("arrival should end the ebook Journey: %+v, steps %+v", j, steps)
	}
}

func TestJourneyObservationOptionalAndAmbiguous(t *testing.T) {
	_, db := setupSeries(t)
	u := Upstreams{LazyLibrarianURL: "https://downloads.example.org", GrimmoryURL: "https://read.example.org", GrimmoryUsername: "fixture-reader",
		SyncthingURL: "https://sync.example.org", SyncthingFolders: "ebooks"}
	h, err := newSeriesHub(t.Context(), db, u.connect(), wallClock{})
	if err != nil || h.observations.bookdrop != nil || h.observations.syncthing != nil {
		t.Fatalf("disabled observers enabled or returned an error: %v", err)
	}
	u.GrimmoryBookdrop, u.SyncthingAPIKey = true, "fixture-key"
	h, err = newSeriesHub(t.Context(), db, u.connect(), wallClock{})
	if err != nil || h.observations.bookdrop == nil || h.observations.syncthing == nil {
		t.Fatalf("configured observers unavailable: %v", err)
	}

	now := journeyTestTime
	book := adapters.CatalogBook{Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	unique := journey{ID: "one", Format: "ebook", Book: book}
	other := journey{ID: "two", Format: "ebook", Book: book}
	file := adapters.BookdropFile{FileName: "harbor.epub", CreatedAt: now, Metadata: []adapters.CatalogBook{book}}
	if got := matchBookdrop([]journey{unique}, []adapters.BookdropFile{file}); len(got) != 1 || !got["one"].Equal(now) {
		t.Errorf("title and author match = %v", got)
	}
	if got := matchBookdrop([]journey{unique, other}, []adapters.BookdropFile{file}); len(got) != 0 {
		t.Errorf("ambiguous match advanced a journey: %v", got)
	}
	transfers := []adapters.FolderTransfer{{Folder: "demo", Paths: []string{"Example Writer/Harbor of Lanterns/harbor.epub"}}}
	if got, folders := matchTransfers([]journey{unique, other}, transfers, now); len(got) != 0 || !slices.Equal(folders, []string{"demo"}) {
		t.Errorf("ambiguous transfer = %v, %v", got, folders)
	}
}

func TestBookdropAuthorAndHardcoverMatching(t *testing.T) {
	book := adapters.CatalogBook{Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}, HardcoverID: 101}
	target := journey{ID: "harbor", Format: "ebook", Book: book}
	surnameOnly := journey{ID: "surname", Format: "ebook", Book: adapters.CatalogBook{
		Title: book.Title, Authors: []string{"Writer"},
	}}
	for _, test := range []struct {
		name, author string
		hardcoverID  int
		journeys     []journey
		want         string
	}{
		{name: "different given name", author: "Another Writer", journeys: []journey{target}},
		{name: "full name preferred", author: "Writer, Example", journeys: []journey{target, surnameOnly}, want: target.ID},
		{name: "surname-only metadata", author: "Writer", journeys: []journey{target}, want: target.ID},
		{name: "conflicting Hardcover ID", author: book.Authors[0], hardcoverID: 102, journeys: []journey{target}},
		{name: "exact Hardcover ID", hardcoverID: 101, journeys: []journey{target}, want: target.ID},
	} {
		t.Run(test.name, func(t *testing.T) {
			file := adapters.BookdropFile{FileName: "harbor.epub", CreatedAt: journeyTestTime,
				Metadata: []adapters.CatalogBook{{Title: book.Title, Authors: []string{test.author}, HardcoverID: test.hardcoverID}}}
			got := matchBookdrop(test.journeys, []adapters.BookdropFile{file})
			if test.want == "" {
				if len(got) != 0 {
					t.Fatalf("unexpected Bookdrop Match: %v", got)
				}
			} else if len(got) != 1 || !got[test.want].Equal(journeyTestTime) {
				t.Fatalf("Bookdrop Matches = %v, want %s", got, test.want)
			}
		})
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
	h.series.observations.syncthing = func(context.Context) ([]adapters.FolderTransfer, error) {
		return []adapters.FolderTransfer{{Folder: "demo", Paths: paths}}, nil
	}
	clock.now = clock.now.Add(time.Minute)
	if err := h.series.refreshSyncthing(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if j, steps := testJourney(t, db, source, book.ID, "ebook"); j.Stage != stageWanted || j.Hidden || len(steps) != 1 {
		t.Fatalf("companion PDF advanced the ebook Journey: %+v, steps %+v", j, steps)
	}
	if j, _ := testJourney(t, db, source, book.ID, "audiobook"); j.Stage != stageSyncing {
		t.Fatalf("audiobook transfer did not advance its Journey: %+v", j)
	}

	clock.now = clock.now.Add(time.Minute)
	saveWantedBooks(t, db, clock.now, source, audio)
	paths = []string{dir + "harbor.epub"}
	if err := h.series.refreshSyncthing(t.Context(), clock); err != nil {
		t.Fatal(err)
	}
	if j, steps := testJourney(t, db, source, book.ID, "ebook"); j.Stage != stageWanted || !j.Hidden || len(steps) != 1 {
		t.Fatalf("Syncthing revived a Hidden Wanted Journey: %+v, steps %+v", j, steps)
	}
}

func TestSyncthingPDFInSeparateFolderIsAnEbook(t *testing.T) {
	book := adapters.CatalogBook{Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	journeys := []journey{{ID: "ebook", Format: "ebook", Book: book}, {ID: "audio", Format: "audiobook", Book: book}}
	transfers := []adapters.FolderTransfer{
		{Folder: "audio", Paths: []string{"Example Writer/Harbor of Lanterns/track.m4b"}},
		{Folder: "ebooks", Paths: []string{"Example Writer/Harbor of Lanterns/harbor.pdf"}},
	}
	got, folders := matchTransfers(journeys, transfers, journeyTestTime)
	if len(got) != 2 || !got["ebook"].Equal(journeyTestTime) || !got["audio"].Equal(journeyTestTime) || len(folders) != 0 {
		t.Fatalf("transfers = %v, unmatched folders = %v", got, folders)
	}
}

func TestDroppedJourneyNeedsActiveObservation(t *testing.T) {
	for _, stage := range []string{stageSyncing, stageInbox} {
		for _, observer := range []string{"disabled", "failing", "active", "empty"} {
			t.Run(stage+"/"+observer, func(t *testing.T) {
				h, db := setupSeries(t)
				h.series.journeySource = "fixture-source"
				clock := &fakeClock{now: journeyTestTime}
				book := adapters.CatalogBook{ID: "fixture", Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
				wanted := adapters.WantedBook{Book: book, State: "transit", Format: "ebook"}
				job := adapterJob{id: lazyLibrarianID, sourceKey: h.series.journeySource, observed: h.series.observations.active}
				save := func(want ...adapters.WantedBook) {
					t.Helper()
					if err := db.save(t.Context(), job, snapshot{updatedAt: clock.now, data: adapters.Data{WantedBooks: want}}); err != nil {
						t.Fatal(err)
					}
				}
				save(wanted)
				clock.now = clock.now.Add(time.Minute)
				var failure error
				var empty bool
				h.series.observations.bookdrop = func(context.Context) ([]adapters.BookdropFile, error) {
					if failure != nil || empty {
						return nil, failure
					}
					return []adapters.BookdropFile{{FileName: "harbor.epub", Metadata: []adapters.CatalogBook{book}}}, nil
				}
				h.series.observations.syncthing = func(context.Context) ([]adapters.FolderTransfer, error) {
					if failure != nil || empty {
						return nil, failure
					}
					return []adapters.FolderTransfer{{Paths: []string{"Example Writer/Harbor of Lanterns/harbor.epub"}}}, nil
				}
				refresh := h.series.refreshSyncthing
				if stage == stageInbox {
					refresh = h.series.refreshBookdrop
				}
				if err := refresh(t.Context(), clock); err != nil {
					t.Fatal(err)
				}
				check := func(hidden bool) {
					t.Helper()
					j, steps := testJourney(t, db, job.sourceKey, book.ID, wanted.Format)
					if j.Stage != stage || j.Hidden != hidden || len(steps) != 2 {
						t.Fatalf("after LazyLibrarian dropped the Format: Journey = %+v, steps = %+v", j, steps)
					}
				}
				clock.now = clock.now.Add(time.Minute)
				switch observer {
				case "disabled":
					// A restart with the observer disabled has no active observations.
					h.series.observations = journeyObservations{}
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
