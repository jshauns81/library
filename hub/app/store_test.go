package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func testDB(t *testing.T, path string) *snapshotDB {
	t.Helper()
	store, err := openSnapshotDB(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.db.Close() })
	return store
}

func TestSnapshotDatabaseMigrationAndReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub snapshots.db")
	store := testDB(t, path)
	var version, records int
	var journal string
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("unexpected schema version %d, %v", version, err)
	}
	if err := store.db.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil || journal != "wal" {
		t.Fatalf("unexpected journal mode %q, %v", journal, err)
	}
	if err := store.db.QueryRow("SELECT count(*) FROM book_journeys").Scan(&records); err != nil || records != 0 {
		t.Fatalf("unexpected journey table contents %d, %v", records, err)
	}
	if store.db.Stats().MaxOpenConnections != 1 {
		t.Error("database must use a single connection")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("database file permissions are not private: %v, %v", info, err)
	}

	job := adapterJob{id: absID, sourceKey: "fixture"}
	when := time.Date(2024, 8, 1, 12, 0, 0, 123, time.UTC)
	original := snapshot{
		updatedAt: when,
		data: adapters.Data{
			Counts: []adapters.Count{{Label: "Books", Value: 7}},
			Recent: []adapters.Item{{ID: "book", Title: "Treasure Island"}},
		},
	}
	if err := store.save(t.Context(), job, original); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store = testDB(t, path)
	saved, err := store.load(t.Context(), job)
	if err != nil || !saved.updatedAt.Equal(when) || !saved.staleSince.Equal(when) ||
		len(saved.data.Recent) != 1 || saved.data.Recent[0].Title != "Treasure Island" || saved.data.Counts[0].Value != 7 {
		t.Fatalf("unexpected saved value %+v, %v", saved, err)
	}

	job.sourceKey = "other"
	missing, err := store.load(t.Context(), job)
	if err != nil || !missing.updatedAt.IsZero() {
		t.Fatalf("loaded snapshot for the wrong upstream: %+v, %v", missing, err)
	}
}
