package store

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
	got, atTime, err := store.LoadSnapshot(t.Context(), "abs", "fixture")
	if err != nil || atTime.Format(time.RFC3339) != storedTime || len(got.Counts) != 1 || got.Counts[0].Value != 7 {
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
	if store, err := Open(t.Context(), path); err == nil {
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

func testDB(t *testing.T, path string) *Store {
	t.Helper()
	store, err := Open(t.Context(), path)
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

	const id, source = "abs", "fixture"
	when := time.Date(2024, 8, 1, 12, 0, 0, 123, time.UTC)
	original := adapters.Data{
		Counts: []adapters.Count{{Label: "Books", Value: 7}},
		Recent: []adapters.Item{{ID: "book", Title: "Treasure Island"}},
	}
	if err := store.SaveSnapshot(t.Context(), id, source, original, when); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Close(); err != nil {
		t.Fatal(err)
	}
	store = testDB(t, path)
	saved, at, err := store.LoadSnapshot(t.Context(), id, source)
	if err != nil || !at.Equal(when) ||
		len(saved.Recent) != 1 || saved.Recent[0].Title != "Treasure Island" || saved.Counts[0].Value != 7 {
		t.Fatalf("unexpected saved value %+v, %v", saved, err)
	}

	missing, missingAt, err := store.LoadSnapshot(t.Context(), id, "other")
	if err != nil || !missingAt.IsZero() {
		t.Fatalf("loaded snapshot for the wrong upstream: %+v, %v", missing, err)
	}
}

func TestLegacyBookdropStageAndJourneyLinkRetention(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	const source, itemID = "fixture", "garden"
	key := JourneyBookKey(source, itemID)
	id := key + ":ebook"
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	timestamp := at.Format(time.RFC3339)

	if _, err := db.db.ExecContext(ctx, `
		INSERT INTO book_journeys (id, kind, title, stage, created_at, updated_at, source, book_key)
			VALUES (?, 'ebook', 'The Secret Garden', 'inbox', ?, ?, ?, ?);
		INSERT INTO book_journey_stages (journey_id, stage, observed_at) VALUES (?, 'inbox', ?);
	`, id, timestamp, timestamp, source, key, id, timestamp); err != nil {
		t.Fatal(err)
	}
	journeys, err := db.Journeys(ctx, source, key)
	if err != nil || len(journeys) != 1 || journeys[0].Format != "ebook" || journeys[0].Stage != StageBookdrop {
		t.Fatalf("legacy Bookdrop Journey = %+v, %v", journeys, err)
	}
	steps, err := db.JourneySteps(ctx, id)
	if err != nil || len(steps) != 1 || steps[0].Stage != StageBookdrop {
		t.Fatalf("legacy Bookdrop history = %+v, %v", steps, err)
	}

	if err := db.ReplaceMatchResults(ctx, "grimmory", nil, nil, map[string][]Arrival{
		id: {{ItemID: itemID, Ebook: true}},
	}, at); err != nil {
		t.Fatal(err)
	}
	if err := db.ExpireJourneys(ctx, at.Add(JourneyRetention)); err != nil {
		t.Fatal(err)
	}
	var orphanLinks int
	if err := db.db.QueryRow("SELECT count(*) FROM book_journey_links WHERE journey_id = ?", id).Scan(&orphanLinks); err != nil || orphanLinks != 0 {
		t.Fatalf("expired Journey kept %d Service links: %v", orphanLinks, err)
	}
}

func TestSnapshotDatabaseUpgradesFromHub0111(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub-v3.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	if _, err := old.Exec(migrations[0] + migrations[1] + migrations[2] + `
		PRAGMA user_version = 3;
		INSERT INTO adapter_snapshots VALUES ('abs', 'fixture', '2026-01-04T12:00:00Z',
			'{"readers":[{"username":"reader-one","series_progress":{"copy-one":{"Fraction":1,"Finished":true}}}]}');
		INSERT INTO series_cache VALUES (7, 1767528000, '{"id":7,"name":"Harbor Cycle"}');
		INSERT INTO followed_series VALUES (7);
		INSERT INTO series_matches VALUES (31, 'abs', 'copy-one', '', 'owned', 'isbn_asin');
		INSERT INTO series_match_issues VALUES (31, 'abs', 'ambiguous');
		INSERT INTO series_read VALUES ('reader-one', 31);
	`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db := testDB(t, path)
	ctx := t.Context()
	var version int
	if err := db.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("schema version = %d, error = %v", version, err)
	}
	saved, _, err := db.LoadSnapshot(ctx, "abs", "fixture")
	if err != nil || len(saved.Readers) != 1 || !saved.Readers[0].SeriesProgress["copy-one"].Finished {
		t.Fatalf("snapshot not preserved: %+v, %v", saved, err)
	}
	followed, err := db.Followed(ctx)
	if err != nil || len(followed) != 1 || followed[0].ID != 7 {
		t.Fatalf("Followed series not preserved: %+v, %v", followed, err)
	}
	if !followed[0].FetchedAt.Equal(time.Unix(0, 0)) {
		t.Fatalf("cached Series fetched at %s, want it due for refresh so the Weave gets memberships", followed[0].FetchedAt)
	}
	matched, err := db.Matches(ctx)
	if err != nil || len(matched[31]) != 1 || matched[31][0].Provenance != "isbn_asin" {
		t.Fatalf("Match not preserved: %+v, %v", matched, err)
	}
	issues, err := db.MatchIssues(ctx)
	if err != nil || len(issues) != 1 || issues[0].Reason != "ambiguous" {
		t.Fatalf("Match issue not preserved: %+v, %v", issues, err)
	}
	reads, err := db.ManualReads(ctx, "reader-one")
	if at, found := reads[31]; err != nil || !found || !at.IsZero() {
		t.Fatalf("manual Read with no historical timestamp not preserved: %+v, %v", reads, err)
	}

	now := time.Date(2026, 1, 4, 12, 30, 0, 0, time.UTC)
	result := MatchResults{Proposals: []MatchProposal{
		{BookMatch: BookMatch{BookID: 31, Source: "abs", ItemID: "new-copy", Ebook: "owned", Provenance: "title_author"}, Title: "The Moth Gate"},
	}}
	if err := db.SaveMatchResults(ctx, "abs", result, now); err != nil {
		t.Fatal(err)
	}
	if err := db.AnswerMatch(ctx, "abs", "new-copy", 31, "reader-one", true, now); err != nil {
		t.Fatal(err)
	}
	answers, err := db.MatchAnswers(ctx, "abs", 31)
	if err != nil || len(answers) != 1 || !answers[0].Confirmed || !answers[0].At.Equal(now) {
		t.Fatalf("could not use new Match records: %+v, %v", answers, err)
	}
}

func TestSnapshotDatabaseUpgradesFromHub0120(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub-v4.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	if _, err := old.Exec(migrations[0] + migrations[1] + migrations[2] + migrations[3] + `
		PRAGMA user_version = 4;
		INSERT INTO confirmed_matches VALUES ('abs', 'copy-one', 31, 'reader-one', 1767528000, 'The Moth Gate', 'isbn_asin');
		INSERT INTO rejected_pairings VALUES ('abs', 'copy-two', 31, 'reader-one', 1767528000, 'Cipher Tide', 'title_author');
		INSERT INTO match_proposals VALUES ('abs', 'copy-two', 32, 'Cipher Tide', 'Example Writer', '', 'owned', 'title_author');
		INSERT INTO series_matches VALUES (31, 'abs', 'copy-one', '', 'owned', 'confirmed');
		INSERT INTO bridge_positions VALUES ('fixture', 'reader-one', 'copy-one', 0.25, 1767528000, 1767528000);
	`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	db := testDB(t, path)
	ctx := t.Context()
	var version int
	if err := db.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("schema version = %d, error = %v", version, err)
	}
	answers, err := db.MatchAnswers(ctx, "abs", 31)
	if err != nil || len(answers) != 2 || !answers[0].Confirmed || answers[1].Confirmed {
		t.Fatalf("answers not preserved: %+v, %v", answers, err)
	}
	proposals, err := db.MatchProposals(ctx)
	if err != nil || len(proposals) != 1 || proposals[0].BookID != 32 || proposals[0].ModelKey != "" || proposals[0].Preferred {
		t.Fatalf("rule question not preserved: %+v, %v", proposals, err)
	}
	positions, err := db.BridgePositions(ctx, "fixture", "reader-one")
	if err != nil || positions["copy-one"].Fraction != 0.25 {
		t.Fatalf("progress not preserved: %+v, %v", positions, err)
	}
	now := time.Date(2026, 1, 4, 12, 30, 0, 0, time.UTC)
	if err := db.AnswerMatch(ctx, "abs", "copy-two", 32, "reader-one", true, now); err != nil {
		t.Fatal(err)
	}
	matches, err := db.Matches(ctx)
	if err != nil || len(matches[31]) != 1 || len(matches[32]) != 1 ||
		matches[31][0].Provenance != "confirmed" || matches[32][0].Provenance != "confirmed" {
		t.Fatalf("confirmed Matches after upgrade: %+v, %v", matches, err)
	}
	log, err := db.ModelProposalLog(ctx)
	if err != nil || len(log) != 0 {
		t.Fatalf("rule-only answers appeared in the model log: %+v, %v", log, err)
	}
}
