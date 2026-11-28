package store

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func TestSaveAcquisitionRollsBackJourneyWhenSnapshotFails(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	const source = "fixture"
	wantedAt := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	downloadAt := wantedAt.Add(time.Minute)
	book := adapters.CatalogBook{ID: "harbor", Title: "Harbor of Lanterns", HardcoverID: 101}
	wanted := adapters.Data{WantedBooks: []adapters.WantedBook{{Book: book, Format: "ebook", State: "wanted"}}}
	if err := db.SaveAcquisition(ctx, source, wanted, wantedAt, nil); err != nil {
		t.Fatal(err)
	}

	// Fail the snapshot write after Journey changes have been made.
	if _, err := db.db.ExecContext(ctx, `
		CREATE TRIGGER reject_snapshot BEFORE UPDATE ON adapter_snapshots BEGIN
			SELECT RAISE(ABORT, 'fixture snapshot write failed');
		END;
	`); err != nil {
		t.Fatal(err)
	}
	download := adapters.Data{WantedBooks: []adapters.WantedBook{{Book: book, Format: "ebook", State: "transit"}}}
	if err := db.SaveAcquisition(ctx, source, download, downloadAt, nil); err == nil || !strings.Contains(err.Error(), "fixture snapshot write failed") {
		t.Fatalf("SaveAcquisition error = %v, want snapshot write failure", err)
	}

	id := JourneyBookKey(source, book.ID) + ":ebook"
	wantedStep := JourneyStep{Stage: StageWanted, At: wantedAt}
	check := func(data adapters.Data, at time.Time, stage string, steps []JourneyStep) {
		t.Helper()
		snapshot, savedAt, err := db.LoadSnapshot(ctx, LazyLibrarianID, source)
		if err != nil || !savedAt.Equal(at) || !reflect.DeepEqual(snapshot, data) {
			t.Fatalf("snapshot = %+v at %v, error = %v", snapshot, savedAt, err)
		}
		journeys, err := db.Journeys(ctx, source, JourneyBookKey(source, book.ID))
		if err != nil || len(journeys) != 1 || journeys[0].Stage != stage || journeys[0].ID != id ||
			!journeys[0].Since.Equal(at) || journeys[0].Book.HardcoverID != 101 {
			t.Fatalf("Journeys = %+v, error = %v, want %s at %v", journeys, err, stage, at)
		}
		if got, err := db.JourneySteps(ctx, id); err != nil || !reflect.DeepEqual(got, steps) {
			t.Fatalf("Journey steps = %+v, error = %v, want %+v", got, err, steps)
		}
	}
	check(wanted, wantedAt, StageWanted, []JourneyStep{wantedStep})
	if _, err := db.db.ExecContext(ctx, "DROP TRIGGER reject_snapshot"); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveAcquisition(ctx, source, download, downloadAt, nil); err != nil {
		t.Fatal(err)
	}
	check(download, downloadAt, StageDownloading, []JourneyStep{wantedStep, {Stage: StageDownloading, At: downloadAt}})
}
