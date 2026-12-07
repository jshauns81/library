package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func firstSeen(t *testing.T, db *Store) map[string]time.Time {
	t.Helper()
	copies, err := db.LibraryCopies(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]time.Time)
	for _, copy := range copies {
		seen[copy.Source+" "+copy.ItemID] = copy.FirstSeen
	}
	return seen
}

// When a copy was first listed decides whether an ask opens it, so it has to
// outlive a listing the copy is missing from.
func TestACopyKeepsWhenItWasFirstListed(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	held := LibraryCopy{Source: "abs", ItemID: "held", Library: "lib-household", Folder: "Marrow Quill/Ember Ledger"}
	arrived := LibraryCopy{Source: "abs", ItemID: "arrived", Library: "lib-household", Folder: "Marrow Quill/Glass Tide"}

	// Everything in the first listing a Service ever gives was the household's before the hub looked.
	if err := db.ReplaceLibraryCopies(ctx, "abs", []LibraryCopy{held}, at); err != nil {
		t.Fatal(err)
	}
	if got := firstSeen(t, db); !got["abs held"].IsZero() {
		t.Fatalf("a copy in the first listing was first seen %v, want never", got["abs held"])
	}
	// What a later listing adds is new then.
	later := at.Add(time.Hour)
	if err := db.ReplaceLibraryCopies(ctx, "abs", []LibraryCopy{held, arrived}, later); err != nil {
		t.Fatal(err)
	}
	if got := firstSeen(t, db); !got["abs held"].IsZero() || !got["abs arrived"].Equal(later) {
		t.Fatalf("first seen = %v", got)
	}
	// A listing that leaves both out, and the next that has them again, makes neither new.
	if err := db.ReplaceLibraryCopies(ctx, "abs", nil, later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceLibraryCopies(ctx, "abs", []LibraryCopy{held, arrived}, later.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := firstSeen(t, db); !got["abs held"].IsZero() || !got["abs arrived"].Equal(later) {
		t.Fatalf("after a listing without them: %v", got)
	}
	// A Service that had listed nothing but an empty library is not listing for the first time.
	if err := db.ReplaceLibraryCopies(ctx, "grimmory", nil, at); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceLibraryCopies(ctx, "grimmory", []LibraryCopy{{Source: "grimmory", ItemID: "12", Library: "2"}}, later); err != nil {
		t.Fatal(err)
	}
	if got := firstSeen(t, db); !got["grimmory 12"].Equal(later) {
		t.Fatalf("the first copy of a Service listed before = %v, want %v", got["grimmory 12"], later)
	}
}

func TestHouseholdLibrariesAreTheOnesMarked(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	if marked, err := db.HouseholdLibraries(ctx); err != nil || len(marked) != 0 {
		t.Fatalf("nothing is marked at first: %v, %v", marked, err)
	}
	for range 2 {
		if err := db.MarkHousehold(ctx, "abs", "lib-household", true, "admin-reader", at); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MarkHousehold(ctx, "grimmory", "2", true, "admin-reader", at); err != nil {
		t.Fatal(err)
	}
	if err := db.MarkHousehold(ctx, "grimmory", "2", false, "admin-reader", at); err != nil {
		t.Fatal(err)
	}
	marked, err := db.HouseholdLibraries(ctx)
	if err != nil || !reflect.DeepEqual(marked, map[[2]string]bool{{"abs", "lib-household"}: true}) {
		t.Fatalf("marked = %v, %v", marked, err)
	}
}

func TestAssignedLibrariesAreKeptByReader(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	if err := db.SetAssignedLibraries(ctx, "reader-one", "grimmory", []string{"2", "21"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetAssignedLibraries(ctx, "reader-two", "grimmory", []string{"21"}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetAssignedLibraries(ctx, "reader-one", "grimmory", []string{"2"}); err != nil {
		t.Fatal(err)
	}
	got, err := db.AssignedLibraries(ctx, "grimmory")
	want := map[string]map[string]bool{"reader-one": {"2": true}, "reader-two": {"21": true}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("assigned = %v, %v", got, err)
	}
}

func TestBookAsksAreCountedByReader(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 2, 3, 9, 0, 0, 0, time.UTC)
	for book, asked := range map[int]time.Time{11: at.Add(-48 * time.Hour), 12: at.Add(-time.Hour), 13: at} {
		if err := db.AddBookAsk(ctx, BookAsk{Reader: "new-reader", BookID: book, AskedAt: asked}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AddBookAsk(ctx, BookAsk{Reader: "reader-two", BookID: 11, AskedAt: at}); err != nil {
		t.Fatal(err)
	}
	asks, err := db.BookAsksBy(ctx, "new-reader")
	if err != nil {
		t.Fatal(err)
	}
	for _, ask := range asks {
		if ask.BookID == 12 { // both Formats came: no longer open
			for _, format := range []string{"ebook", "audiobook"} {
				if err := db.StampBookAsk(ctx, ask.ID, format, at); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	open, recent, err := db.CountBookAsks(ctx, "new-reader", at.Add(-24*time.Hour))
	if err != nil || open != 2 || recent != 2 {
		t.Fatalf("open = %d, in a day = %d, %v; want 2 and 2", open, recent, err)
	}
	if open, recent, err = db.CountBookAsks(ctx, "nobody", at); err != nil || open != 0 || recent != 0 {
		t.Fatalf("a Reader who asked for nothing: %d, %d, %v", open, recent, err)
	}
}

// On upgrade nothing is the household's but the libraries a whole-library
// share already names, and every copy the hub knew was held before any ask.
func TestTheSharingReviewMigrationMarksOnlyWhatIsSharedWhole(t *testing.T) {
	review := -1
	for i, migration := range migrations {
		if strings.Contains(migration, "CREATE TABLE household_libraries") {
			review = i
		}
	}
	if review < 0 {
		t.Fatal("no migration makes household_libraries")
	}
	path := filepath.Join(t.TempDir(), "hub-before.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = old.Close() })
	if _, err := old.Exec(strings.Join(migrations[:review], "") + fmt.Sprintf("PRAGMA user_version = %d;", review) + `
		INSERT INTO library_copies (source, item_id, library, folder, file, seen_at) VALUES
			('abs', 'held-audio', 'lib-household', 'Marrow Quill/Ember Ledger', '', 1767528000),
			('grimmory', '12', '2', '/books/household/Ember', '/books/household/Ember/ember.epub', 1767528000),
			('grimmory', '31', '7', '/books/other/Glass', '/books/other/Glass/glass.epub', 1767528000);
		INSERT INTO shares (id, reader, kind, format, book_id, source, library, given_by, reason, created_at, ended_at) VALUES
			(1, 'reader-one', 'library', '', 0, 'grimmory', '2', 'admin-reader', 'admin', 1767528000, 0),
			(2, 'reader-one', 'library', '', 0, 'abs', 'lib-ended', 'admin-reader', 'admin', 1767528000, 1767529000),
			(3, 'reader-two', 'book', 'ebook', 12, '', '', 'admin-reader', 'admin', 1767528000, 0),
			(4, 'reader-two', 'all', '', 0, '', '', 'admin-reader', 'admin', 1767528000, 0);
		INSERT INTO share_items (share_id, source, item_id, reader_item, state, updated_at) VALUES
			(1, 'grimmory', '12', '12', 'applied', 1767528000),
			(3, 'grimmory', '31', '45', 'applied', 1767528000),
			(4, 'grimmory', '31', '31', 'applied', 1767528000),
			(4, 'abs', 'held-audio', 'held-audio', 'applied', 1767528000);
	`); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db := testDB(t, path)
	ctx := t.Context()
	marked, err := db.HouseholdLibraries(ctx)
	if err != nil || !reflect.DeepEqual(marked, map[[2]string]bool{{"grimmory", "2"}: true}) {
		t.Fatalf("marked on upgrade = %v, %v; want only the library a standing whole-library share names", marked, err)
	}
	for key, at := range firstSeen(t, db) {
		if !at.IsZero() {
			t.Errorf("%s, known before the upgrade, was first seen %v", key, at)
		}
	}
	// A copy that arrives after the upgrade is new, as the Service had been listed before.
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	if err := db.ReplaceLibraryCopies(ctx, "abs", []LibraryCopy{{Source: "abs", ItemID: "held-audio", Library: "lib-household"},
		{Source: "abs", ItemID: "new-audio", Library: "lib-household"}}, now); err != nil {
		t.Fatal(err)
	}
	if got := firstSeen(t, db); !got["abs held-audio"].IsZero() || !got["abs new-audio"].Equal(now) {
		t.Errorf("after the upgrade: %v", got)
	}
	// The Grimmory libraries the hub had assigned for a whole library or
	// everything are its own to take away; the parent of a Shared Book is not.
	assigned, err := db.AssignedLibraries(ctx, "grimmory")
	want := map[string]map[string]bool{"reader-one": {"2": true}, "reader-two": {"7": true}}
	if err != nil || !reflect.DeepEqual(assigned, want) {
		t.Errorf("assigned on upgrade = %v, %v; want %v", assigned, err, want)
	}
}
