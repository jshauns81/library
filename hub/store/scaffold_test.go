package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// The tables Join requests, Sharing and Notices stand on are all made by the
// time the schema reaches its last migration.
func TestFamilyTablesExist(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	var version int
	if err := db.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("schema = %d, want %d, error = %v", version, len(migrations), err)
	}
	for _, table := range []string{"readers", "reader_steps", "provisioning_log", "library_copies", "share_libraries", "shares",
		"share_items", "book_asks", "reader_follows", "notices", "push_subscriptions"} {
		var count int
		if err := db.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Errorf("%s: %d rows, error = %v", table, count, err)
		}
	}
}

func TestReaderRecords(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	if _, err := db.ReaderRecord(ctx, "new-reader"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing record answered %v", err)
	}
	asked := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	first := ReaderRecord{Reader: "new-reader", Name: "New Reader", Email: "new-reader@example.org", SSOID: "41",
		State: ReaderAsked, AskedAt: asked}
	earlier := ReaderRecord{Reader: "young-reader", State: ReaderReady, Young: true, AskedAt: asked.Add(-time.Hour),
		DecidedAt: asked, DecidedBy: "admin-reader"}
	for _, record := range []ReaderRecord{first, earlier} {
		if err := db.SaveReaderRecord(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := db.ReaderRecord(ctx, "new-reader"); err != nil || got != first {
		t.Fatalf("record = %+v, error = %v", got, err)
	}

	// Saving again replaces the record and makes no second one.
	first.State, first.ABSAccount, first.GrimmoryAccount = ReaderApproving, "account-1", "7"
	first.ABSLibrary, first.GrimmoryLibrary, first.DecidedAt, first.DecidedBy = "lib-1", "12", asked.Add(time.Minute), "admin-reader"
	if err := db.SaveReaderRecord(ctx, first); err != nil {
		t.Fatal(err)
	}
	all, err := db.ReaderRecords(ctx)
	if err != nil || len(all) != 2 || all[0] != earlier || all[1] != first {
		t.Fatalf("records = %+v, error = %v", all, err)
	}
}

func TestAddNoticeTellsOnce(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	notice := Notice{Reader: "new-reader", Kind: "book_here", Subject: "h12", Title: "Ember Ledger is here", Body: "The ebook has arrived."}
	for i, want := range []bool{true, false} {
		if added, err := db.AddNotice(ctx, notice); err != nil || added != want {
			t.Fatalf("attempt %d: added = %v, error = %v", i+1, added, err)
		}
	}
	// The same news for the Admins, or of another kind, is its own Notice.
	for _, other := range []Notice{
		{Reader: NoticeAdmins, Kind: "book_here", Subject: "h12", Title: "t", Body: "b", URL: "/readers"},
		{Reader: "new-reader", Kind: "shared", Subject: "h12", Title: "t", Body: "b"},
	} {
		if added, err := db.AddNotice(ctx, other); err != nil || !added {
			t.Fatalf("%+v: added = %v, error = %v", other, added, err)
		}
	}
	var count int
	var url string
	var created, seen int64
	if err := db.db.QueryRow("SELECT count(*) FROM notices").Scan(&count); err != nil || count != 3 {
		t.Fatalf("notices = %d, error = %v", count, err)
	}
	err := db.db.QueryRow("SELECT url, created_at, seen_at FROM notices WHERE reader = 'new-reader' AND kind = 'book_here'").Scan(&url, &created, &seen)
	if err != nil || url != "/" || created == 0 || seen != 0 {
		t.Errorf("url = %q, created = %d, seen = %d, error = %v", url, created, seen, err)
	}
}

func TestReaderItem(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	share := func(id int, reader string, ended int) {
		exec("INSERT INTO shares (id, reader, kind, format, book_id, given_by, reason, created_at, ended_at) VALUES (?, ?, 'book', 'ebook', ?, 'admin-reader', 'admin', 1, ?)",
			id, reader, id, ended)
	}
	item := func(shareID int, itemID, readerItem, state string) {
		exec("INSERT INTO share_items (share_id, source, item_id, reader_item, state, updated_at) VALUES (?, 'grimmory', ?, ?, ?, 1)",
			shareID, itemID, readerItem, state)
	}
	share(1, "new-reader", 0)
	item(1, "12", "31", ShareItemApplied)
	share(2, "new-reader", 0)
	item(2, "13", "32", ShareItemPending)
	share(3, "new-reader", 5)
	item(3, "14", "33", ShareItemApplied)
	share(4, "young-reader", 0)
	item(4, "15", "34", ShareItemApplied)

	if got, err := db.ReaderItem(ctx, "new-reader", "grimmory", "12"); err != nil || got != "31" {
		t.Errorf("a Shared Book: %q, %v", got, err)
	}
	for name, id := range map[string]string{"not yet applied": "13", "share ended": "14", "another Reader's": "15", "never Shared": "99"} {
		if got, err := db.ReaderItem(ctx, "new-reader", "grimmory", id); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if _, err := db.ReaderItem(ctx, "new-reader", "abs", "12"); !errors.Is(err, ErrNotFound) {
		t.Errorf("another Service: %v", err)
	}
}
