package poll

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/store"
)

var journeyTestTime = time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)

func TestObserverHealth(t *testing.T) {
	var health ObserverHealth
	if got := health.Failures(); len(got) != 0 {
		t.Fatalf("new observer health = %v", got)
	}
	timeout := adapters.Failure{Code: "timeout"}
	health.Record(BookdropObserver, fmt.Errorf("fetch: %w", &timeout))
	health.Record(SyncthingObserver, errors.New("fixture failure"))
	health.Record(HardcoverObserver, adapters.Failure{Code: "http_error", Status: 503})
	failures := health.Failures()
	if len(failures) != 3 || failures[BookdropObserver] != timeout ||
		failures[SyncthingObserver].Code != "adapter_error" || failures[HardcoverObserver].Status != 503 {
		t.Fatalf("failures = %v", failures)
	}
	delete(failures, SyncthingObserver)
	health.Record(HardcoverObserver, adapters.Failure{Code: "series_not_found"})
	health.Record(BookdropObserver, nil)
	if got := health.Failures(); len(got) != 1 || got[SyncthingObserver].Code != "adapter_error" {
		t.Fatalf("failures after recovery = %v, want retained Syncthing failure", got)
	}
}

func TestBookdropObserverGrace(t *testing.T) {
	ctx := t.Context()
	clock := &fakeClock{now: journeyTestTime.Add(time.Minute)}
	earlier := adapters.CatalogBook{ID: "harbor", Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	later := adapters.CatalogBook{ID: "machine", Title: "The Time Machine", Authors: []string{"Example Reader"}}
	db := observerStore(t, earlier, later)
	earlierID := store.JourneyBookKey("fixture", earlier.ID) + ":ebook"
	laterID := store.JourneyBookKey("fixture", later.ID) + ":ebook"
	file := func(book adapters.CatalogBook) []adapters.BookdropFile {
		return []adapters.BookdropFile{{FileName: book.ID + ".epub", CreatedAt: journeyTestTime, Metadata: []adapters.CatalogBook{book}}}
	}
	var observers JourneyObservers
	refresh := func(files []adapters.BookdropFile, wantErr error, wantEarlier, wantLater bool) {
		t.Helper()
		observers.Bookdrop = func(context.Context) ([]adapters.BookdropFile, error) { return files, wantErr }
		if err := observers.RefreshBookdrop(ctx, clock, db, "fixture"); !errors.Is(err, wantErr) {
			t.Fatalf("refresh error = %v, want %v", err, wantErr)
		}
		since, earlierPending := observers.PendingSince(earlierID)
		_, laterPending := observers.PendingSince(laterID)
		if earlierPending != wantEarlier || laterPending != wantLater || (wantEarlier && !since.Equal(journeyTestTime)) {
			t.Fatalf("pending = (%t since %v, %t), want (%t, %t)", earlierPending, since, laterPending, wantEarlier, wantLater)
		}
	}
	failure := errors.New("partial response")
	refresh(file(earlier), nil, true, false)
	refresh(file(later), failure, true, false)
	refresh(file(later), failure, true, false)
	refresh(file(later), failure, false, false)
	refresh(file(later), nil, false, true)
	refresh(nil, failure, false, true)
}

func TestSyncthingObserverGraceKeepsPartialObservations(t *testing.T) {
	ctx := t.Context()
	clock := &fakeClock{now: journeyTestTime.Add(time.Minute)}
	earlier := adapters.CatalogBook{ID: "harbor", Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	later := adapters.CatalogBook{ID: "machine", Title: "The Time Machine", Authors: []string{"Example Reader"}}
	db := observerStore(t, earlier, later)
	journey := func(book adapters.CatalogBook) store.Journey {
		return store.Journey{ID: store.JourneyBookKey("fixture", book.ID) + ":ebook", Stage: store.StageSyncing}
	}
	transfer := func(book adapters.CatalogBook) []adapters.FolderTransfer {
		return []adapters.FolderTransfer{{Folder: book.ID, Paths: []string{
			book.Authors[0] + "/" + book.Title + "/book.epub", "other-file",
		}}}
	}
	var observers JourneyObservers
	refresh := func(transfers []adapters.FolderTransfer, wantErr error, wantEarlier, wantLater bool, wantFolders ...string) {
		t.Helper()
		observers.Syncthing = func(context.Context) ([]adapters.FolderTransfer, error) { return transfers, wantErr }
		if err := observers.RefreshSyncthing(ctx, clock, db, "fixture"); !errors.Is(err, wantErr) {
			t.Fatalf("refresh error = %v, want %v", err, wantErr)
		}
		first, second, folders := observers.Active(journey(earlier)), observers.Active(journey(later)), observers.SyncingFolders()
		if first != wantEarlier || second != wantLater || !slices.Equal(folders, wantFolders) {
			t.Fatalf("active = (%t, %t), folders = %v, want (%t, %t), %v", first, second, folders, wantEarlier, wantLater, wantFolders)
		}
	}
	failure := errors.New("partial response")
	refresh(transfer(earlier), nil, true, false, "harbor")
	refresh(transfer(later), failure, true, true, "harbor", "machine")
	refresh(transfer(later), failure, true, true, "harbor", "machine")
	refresh(transfer(later), failure, false, true, "machine")
	got, err := db.Journeys(ctx, "fixture", store.JourneyBookKey("fixture", later.ID))
	if err != nil || len(got) != 1 || got[0].Stage != store.StageSyncing || got[0].Hidden {
		t.Fatalf("partial response did not persist Syncing: %v, %v", got, err)
	}
	refresh(transfer(earlier), nil, true, false, "harbor")
	refresh(nil, failure, true, false, "harbor")
}

func observerStore(t *testing.T, books ...adapters.CatalogBook) *store.Store {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var data adapters.Data
	for _, book := range books {
		data.WantedBooks = append(data.WantedBooks, adapters.WantedBook{Book: book, Format: "ebook", State: "transit"})
	}
	if err := db.SaveAcquisition(t.Context(), "fixture", data, journeyTestTime, nil); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestBookdropAuthorAndHardcoverMatching(t *testing.T) {
	book := adapters.CatalogBook{Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}, HardcoverID: 101}
	target := store.Journey{ID: "harbor", Format: "ebook", Book: book}
	surnameOnly := store.Journey{ID: "surname", Format: "ebook", Book: adapters.CatalogBook{
		Title: book.Title, Authors: []string{"Writer"},
	}}
	for _, test := range []struct {
		name, author string
		hardcoverID  int
		journeys     []store.Journey
		want         string
	}{
		{name: "different given name", author: "Another Writer", journeys: []store.Journey{target}},
		{name: "full name preferred", author: "Writer, Example", journeys: []store.Journey{target, surnameOnly}, want: target.ID},
		{name: "surname-only metadata", author: "Writer", journeys: []store.Journey{target}, want: target.ID},
		{name: "conflicting Hardcover ID", author: book.Authors[0], hardcoverID: 102, journeys: []store.Journey{target}},
		{name: "exact Hardcover ID", hardcoverID: 101, journeys: []store.Journey{target}, want: target.ID},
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

func TestSyncthingPDFInSeparateFolderIsAnEbook(t *testing.T) {
	book := adapters.CatalogBook{Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	journeys := []store.Journey{{ID: "ebook", Format: "ebook", Book: book}, {ID: "audio", Format: "audiobook", Book: book}}
	transfers := []adapters.FolderTransfer{
		{Folder: "audio", Paths: []string{"Example Writer/Harbor of Lanterns/track.m4b"}},
		{Folder: "ebooks", Paths: []string{"Example Writer/Harbor of Lanterns/harbor.pdf"}},
	}
	got, folders := matchTransfers(journeys, transfers, journeyTestTime)
	if len(got) != 2 || !got["ebook"].Equal(journeyTestTime) || !got["audio"].Equal(journeyTestTime) || len(folders) != 0 {
		t.Fatalf("transfers = %v, unmatched folders = %v", got, folders)
	}
}

func TestSyncthingMatchesFolderAuthors(t *testing.T) {
	const title = "Harbor of Lanterns"
	for _, test := range []struct {
		name, pathAuthor, pathTitle string
		authors                     []string
		want                        bool
	}{
		{"reordered name without comma", "Writer Example", title, []string{"Example Writer"}, true},
		{"surname with unique matching title", "Writer", title, []string{"Example Writer"}, true},
		{"surname with different title", "Writer", "The Time Machine", []string{"Example Writer"}, false},
		{"surname with ambiguous matching title", "Writer", title, []string{"Writer", "Example Writer"}, false},
		{"suffix omitted from folder", "Casey Sample", title, []string{"Casey Sample Jr."}, true},
		{"different full name with same surname", "Other Writer", title, []string{"Example Writer"}, false},
		{"reordered full names with ambiguous title", "Writer Example", title, []string{"Example Writer", "Writer Example"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var journeys []store.Journey
			for _, author := range test.authors {
				journeys = append(journeys, store.Journey{ID: author, Format: "ebook", Book: adapters.CatalogBook{
					Title: title, Authors: []string{author},
				}})
			}
			transfers := []adapters.FolderTransfer{{Folder: "ebooks", Paths: []string{
				test.pathAuthor + "/" + test.pathTitle + "/harbor.epub",
			}}}
			got, folders := matchTransfers(journeys, transfers, journeyTestTime)
			if test.want {
				if len(got) != 1 || !got[journeys[0].ID].Equal(journeyTestTime) || len(folders) != 0 {
					t.Fatalf("Matches = %v, unmatched folders = %v, want Journey %q", got, folders, journeys[0].ID)
				}
			} else if len(got) != 0 || !slices.Equal(folders, []string{"ebooks"}) {
				t.Fatalf("Matches = %v, unmatched folders = %v, want only folder activity", got, folders)
			}
		})
	}
}

func TestObserversRejectAmbiguousMatches(t *testing.T) {
	now := journeyTestTime
	book := adapters.CatalogBook{Title: "Harbor of Lanterns", Authors: []string{"Example Writer"}}
	unique := store.Journey{ID: "one", Format: "ebook", Book: book}
	other := store.Journey{ID: "two", Format: "ebook", Book: book}
	file := adapters.BookdropFile{FileName: "harbor.epub", CreatedAt: now, Metadata: []adapters.CatalogBook{book}}
	if got := matchBookdrop([]store.Journey{unique}, []adapters.BookdropFile{file}); len(got) != 1 || !got["one"].Equal(now) {
		t.Errorf("title and author match = %v", got)
	}
	if got := matchBookdrop([]store.Journey{unique, other}, []adapters.BookdropFile{file}); len(got) != 0 {
		t.Errorf("ambiguous match advanced a journey: %v", got)
	}
	transfers := []adapters.FolderTransfer{{Folder: "demo", Paths: []string{"Example Writer/Harbor of Lanterns/harbor.epub"}}}
	if got, folders := matchTransfers([]store.Journey{unique, other}, transfers, now); len(got) != 0 || !slices.Equal(folders, []string{"demo"}) {
		t.Errorf("ambiguous transfer = %v, %v", got, folders)
	}
}
