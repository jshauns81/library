package app

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func TestSnapshotDatabaseUpgradesVersionOneWithData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub-v1.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	const storedTime = "2026-01-04T12:00:00Z"
	_, err = old.Exec(migrations[0]+`
		PRAGMA user_version = 1;
		INSERT INTO adapter_snapshots VALUES ('abs', 'fixture', ?, '{"Counts":[{"Label":"Books","Value":7}]}');
		INSERT INTO book_journeys (id, kind, title, stage, created_at, updated_at)
			VALUES ('legacy', 'ebook', 'The Secret Garden', 'wanted', ?, ?);
	`, storedTime, storedTime, storedTime)
	if err != nil {
		t.Fatal(err)
	}
	store := testDB(t, path)
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("upgraded schema = %d, error = %v", version, err)
	}
	got, err := store.load(t.Context(), adapterJob{id: absID, sourceKey: "fixture"})
	if err != nil || got.updatedAt.Format(time.RFC3339) != storedTime || len(got.data.Counts) != 1 || got.data.Counts[0].Value != 7 {
		t.Fatalf("legacy snapshot = %+v, error = %v", got, err)
	}
	var title, at string
	err = store.db.QueryRow("SELECT title, updated_at FROM book_journeys WHERE id = 'legacy' AND hidden_at IS NULL").Scan(&title, &at)
	if err != nil || title != "The Secret Garden" || at != storedTime {
		t.Fatalf("legacy Journey = %q at %s, error = %v", title, at, err)
	}
}

func TestSnapshotDatabaseRefusesNewerVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub-future.db")
	future, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer future.Close()
	want := len(migrations) + 1
	if _, err := future.Exec(fmt.Sprintf("PRAGMA user_version = %d", want)); err != nil {
		t.Fatal(err)
	}
	if store, err := openSnapshotDB(t.Context(), path); err == nil {
		store.db.Close()
		t.Fatal("opened a database with a newer schema")
	} else if err.Error() != "snapshot database schema is newer than this hub" {
		t.Fatal(err)
	}
	var version, tables int
	if err := future.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != want {
		t.Fatalf("future schema = %d, want %d, error = %v", version, want, err)
	}
	if err := future.QueryRow("SELECT count(*) FROM sqlite_schema").Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("future schema has %d objects, error = %v", tables, err)
	}
}

func TestSnapshotDatabaseUpgradesVersionTwoWithData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub-v2.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	if _, err := old.Exec(migrations[0] + migrations[1] + `
		PRAGMA user_version = 2;
		INSERT INTO adapter_snapshots VALUES ('abs', 'fixture', '2026-01-04T12:00:00Z', '{"Counts":[{"Label":"Books","Value":7}]}');
		INSERT INTO book_journeys (id, kind, title, stage, created_at, updated_at)
			VALUES ('legacy', 'ebook', 'The Secret Garden', 'wanted', '2026-01-04T12:00:00Z', '2026-01-04T12:00:00Z');
		INSERT INTO series_cache VALUES (17, 1767528000, '{"id":17,"name":"Oz"}');
		INSERT INTO followed_series VALUES (17);
		INSERT INTO series_matches VALUES (101, 'abs', 'oz-audio', '', 'owned', 'isbn_asin');
		INSERT INTO series_match_sources VALUES ('abs', 'fixture');
		INSERT INTO series_read VALUES ('test-reader', 101);
	`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	store := testDB(t, path)
	var version int
	if err := store.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) || version <= 2 {
		t.Fatalf("upgraded schema = %d, %v", version, err)
	}
	for _, query := range []string{
		`SELECT count(*) FROM adapter_snapshots WHERE adapter = 'abs' AND source = 'fixture'`,
		`SELECT count(*) FROM book_journeys WHERE id = 'legacy' AND title = 'The Secret Garden' AND source = '' AND book_key = '' AND failed = 0 AND hidden_at IS NULL`,
		`SELECT count(*) FROM followed_series JOIN series_cache USING (id) WHERE id = 17 AND json_extract(payload, '$.name') = 'Oz'`,
		`SELECT count(*) FROM series_matches WHERE book_id = 101 AND item_id = 'oz-audio' AND audiobook = 'owned'`,
		`SELECT count(*) FROM series_match_sources WHERE source = 'abs' AND fingerprint = 'fixture'`,
		`SELECT count(*) FROM series_read WHERE reader = 'test-reader' AND book_id = 101`,
	} {
		var count int
		if err := store.db.QueryRow(query).Scan(&count); err != nil || count != 1 {
			t.Errorf("migration did not preserve sample data for %s: count %d, error %v", query, count, err)
		}
	}
}

func testDB(t *testing.T, path string) *snapshotDB {
	t.Helper()
	store, err := openSnapshotDB(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.db.Close() })
	return store
}

func TestSnapshotDatabaseUpgradesVersionZeroAndReloads(t *testing.T) {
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
