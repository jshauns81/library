package store

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestLibraryCopiesAreReplacedBySource(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	audio := []LibraryCopy{
		{Source: "abs", ItemID: "item-1", Library: "lib-household", Folder: "Marrow Quill/Ember Ledger", Tags: []string{"hoard:lib:1a2b3c4d", "favourite"}},
		{Source: "abs", ItemID: "item-2", Library: "lib-household", Folder: "Marrow Quill/Glass Tide", Tags: []string{}},
	}
	ebooks := []LibraryCopy{{Source: "grimmory", ItemID: "12", Library: "2", Folder: "/books/household/Marrow Quill/Ember Ledger",
		File: "/books/household/Marrow Quill/Ember Ledger/Ember Ledger.epub", Tags: []string{}}}
	if err := db.ReplaceLibraryCopies(ctx, "abs", audio, at); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceLibraryCopies(ctx, "grimmory", ebooks, at); err != nil {
		t.Fatal(err)
	}
	got, err := db.LibraryCopies(ctx)
	if err != nil || !reflect.DeepEqual(got, append(append([]LibraryCopy{}, audio...), ebooks...)) {
		t.Fatalf("copies = %+v, error = %v", got, err)
	}
	// What a Service lists next takes the place of what it listed, and leaves the other Service's alone.
	if err := db.ReplaceLibraryCopies(ctx, "abs", audio[1:], at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err = db.LibraryCopies(ctx); err != nil || len(got) != 2 || got[0].ItemID != "item-2" || got[1].ItemID != "12" {
		t.Fatalf("after a second listing: %+v, %v", got, err)
	}
}

func TestSharesStandOnceAndEndWithoutBeingForgotten(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	share := Share{Reader: "new-reader", Kind: ShareBook, Format: "ebook", BookID: 12, GivenBy: "admin-reader", Reason: ShareByAdmin, CreatedAt: at}
	id, added, err := db.AddShare(ctx, share)
	if err != nil || !added || id == 0 {
		t.Fatalf("AddShare = %d %v %v", id, added, err)
	}
	if again, added, err := db.AddShare(ctx, share); err != nil || added || again != id {
		t.Fatalf("the same share again = %d %v %v", again, added, err)
	}
	other := share
	other.Format = "audiobook"
	second, added, err := db.AddShare(ctx, other)
	if err != nil || !added || second == id {
		t.Fatalf("another Format = %d %v %v", second, added, err)
	}
	share.ID = id
	if got, err := db.GetShare(ctx, id); err != nil || got != share {
		t.Fatalf("GetShare = %+v, %v", got, err)
	}
	if _, err := db.GetShare(ctx, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a share that is not there answered %v", err)
	}

	item := ShareItem{ShareID: id, Source: "grimmory", ItemID: "12", State: ShareItemPending, UpdatedAt: at}
	if err := db.SaveShareItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	item.ReaderItem, item.State = "31", ShareItemApplied
	if err := db.SaveShareItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if items, err := db.ShareItems(ctx); err != nil || !reflect.DeepEqual(items, []ShareItem{item}) {
		t.Fatalf("items = %+v, %v", items, err)
	}
	if got, err := db.ReaderItem(ctx, "new-reader", "grimmory", "12"); err != nil || got != "31" {
		t.Fatalf("ReaderItem = %q, %v", got, err)
	}

	// An ended share is still listed until its copies are taken back, and the Reader's record closes at once.
	if ended, err := db.EndShare(ctx, id, at.Add(time.Hour)); err != nil || !ended {
		t.Fatalf("EndShare = %v, %v", ended, err)
	}
	if ended, err := db.EndShare(ctx, id, at.Add(2*time.Hour)); err != nil || ended {
		t.Fatalf("ending twice = %v, %v", ended, err)
	}
	if _, err := db.ReaderItem(ctx, "new-reader", "grimmory", "12"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an ended share still opens: %v", err)
	}
	if shares, err := db.Shares(ctx); err != nil || len(shares) != 2 || shares[0].EndedAt.IsZero() {
		t.Fatalf("shares with work left = %+v, %v", shares, err)
	}
	item.State = ShareItemRemoved
	if err := db.SaveShareItem(ctx, item); err != nil {
		t.Fatal(err)
	}
	if shares, err := db.Shares(ctx); err != nil || len(shares) != 1 || shares[0].ID != second {
		t.Fatalf("shares after the copy was taken back = %+v, %v", shares, err)
	}
	if items, err := db.ShareItems(ctx); err != nil || len(items) != 0 {
		t.Fatalf("items after the copy was taken back = %+v, %v", items, err)
	}
	// Sharing the same Book again is a new share: the old one is history.
	if again, added, err := db.AddShare(ctx, share); err != nil || !added || again == id {
		t.Fatalf("sharing again = %d %v %v", again, added, err)
	}
}

func TestReaderCopiesHoldsThePersonalLibraryAndAppliedShares(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	if err := db.ReplaceLibraryCopies(ctx, "abs", []LibraryCopy{
		{Source: "abs", ItemID: "mine", Library: "lib-new"}, {Source: "abs", ItemID: "theirs", Library: "lib-young"},
		{Source: "abs", ItemID: "house-1", Library: "lib-household"}, {Source: "abs", ItemID: "house-2", Library: "lib-household"},
	}, at); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceLibraryCopies(ctx, "grimmory", []LibraryCopy{{Source: "grimmory", ItemID: "40", Library: "9"}, {Source: "grimmory", ItemID: "12", Library: "2"}}, at); err != nil {
		t.Fatal(err)
	}
	add := func(reader, source, item, state string, ended bool) {
		t.Helper()
		id, _, err := db.AddShare(ctx, Share{Reader: reader, Kind: ShareBook, Format: "x", BookID: len(item) + len(source) + len(state), Source: item, GivenBy: "admin-reader", Reason: ShareByAdmin, CreatedAt: at})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SaveShareItem(ctx, ShareItem{ShareID: id, Source: source, ItemID: item, ReaderItem: item, State: state, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
		if ended {
			if _, err := db.EndShare(ctx, id, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	add("new-reader", "abs", "house-1", ShareItemApplied, false)
	add("new-reader", "abs", "house-2", ShareItemPending, false)
	add("new-reader", "grimmory", "12", ShareItemApplied, true)
	add("young-reader", "abs", "house-2", ShareItemApplied, false)

	got, err := db.ReaderCopies(ctx, "new-reader", "lib-new", "9")
	want := map[[2]string]bool{{"abs", "mine"}: true, {"grimmory", "40"}: true, {"abs", "house-1"}: true}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("here = %v, error = %v", got, err)
	}
	// A Reader with no Personal library holds no copy filed under an empty library name.
	if got, err = db.ReaderCopies(ctx, "nobody", "", ""); err != nil || len(got) != 0 {
		t.Fatalf("a Reader with nothing = %v, %v", got, err)
	}
}

func TestBookAsksAndReaderFollows(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	for range 2 {
		if err := db.AddBookAsk(ctx, BookAsk{Reader: "new-reader", BookID: 12, SeriesID: 45, AskedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AddBookAsk(ctx, BookAsk{Reader: "reader-two", BookID: 12, AskedAt: at}); err != nil {
		t.Fatal(err)
	}
	open, err := db.OpenBookAsks(ctx)
	if err != nil || len(open) != 2 || open[0].Reader != "new-reader" || open[0].SeriesID != 45 || !open[0].EbookAt.IsZero() {
		t.Fatalf("open asks = %+v, %v", open, err)
	}
	if err := db.StampBookAsk(ctx, open[0].ID, "ebook", at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if open, err = db.OpenBookAsks(ctx); err != nil || len(open) != 2 || !open[0].EbookAt.Equal(at.Add(time.Hour)) || !open[0].AudioAt.IsZero() {
		t.Fatalf("after the ebook: %+v, %v", open, err)
	}
	// A second stamp does not move the first, and both Formats close the ask.
	if err := db.StampBookAsk(ctx, open[0].ID, "ebook", at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.StampBookAsk(ctx, open[0].ID, "audiobook", at.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if open, err = db.OpenBookAsks(ctx); err != nil || len(open) != 1 || open[0].Reader != "reader-two" {
		t.Fatalf("after both Formats: %+v, %v", open, err)
	}
	mine, err := db.BookAsksBy(ctx, "new-reader")
	if err != nil || len(mine) != 1 || !mine[0].EbookAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("one Reader's asks = %+v, %v", mine, err)
	}

	for range 2 {
		if err := db.FollowAsReader(ctx, "new-reader", 45, at); err != nil {
			t.Fatal(err)
		}
	}
	if follows, err := db.ReaderFollows(ctx, "new-reader"); err != nil || !reflect.DeepEqual(follows, map[int]bool{45: true}) {
		t.Fatalf("follows = %v, %v", follows, err)
	}
	if follows, err := db.ReaderFollows(ctx, "reader-two"); err != nil || len(follows) != 0 {
		t.Fatalf("another Reader's follows = %v, %v", follows, err)
	}

	libraries := []ShareLibrary{{Library: "21", Parent: "2", Folder: "/books/household/Marrow Quill/Ember Ledger", Kind: ShareBook, CreatedAt: at}}
	for range 2 {
		if err := db.SaveShareLibrary(ctx, libraries[0]); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.MarkShareLibraryScanned(ctx, "21", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := db.ShareLibraries(ctx)
	if err != nil || len(got) != 1 || got[0].Library != "21" || got[0].Parent != "2" || !got[0].ScannedAt.Equal(at.Add(time.Minute)) {
		t.Fatalf("Share libraries = %+v, %v", got, err)
	}
}
