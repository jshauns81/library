package store

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestReaderCredentials(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	var version int
	if err := db.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != len(migrations) {
		t.Fatalf("schema = %d, want %d, error = %v", version, len(migrations), err)
	}
	if _, err := db.ReaderCredential(ctx, "reader-one", "abs"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing credential answered %v", err)
	}

	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	first := ReaderCredential{Reader: "reader-one", Service: "abs", Account: "account-1", KeyID: "key-1",
		Sealed: []byte{1, 0, 255, 7}, CreatedAt: at, CheckedAt: at}
	if err := db.SaveReaderCredential(ctx, first); err != nil {
		t.Fatal(err)
	}
	got, err := db.ReaderCredential(ctx, "reader-one", "abs")
	if err != nil || got.Account != "account-1" || got.KeyID != "key-1" || !bytes.Equal(got.Sealed, first.Sealed) ||
		!got.CreatedAt.Equal(at) || !got.CheckedAt.Equal(at) {
		t.Fatalf("credential = %+v, error = %v", got, err)
	}

	// Saving again replaces the row; other Readers and Services keep theirs.
	second := first
	second.KeyID, second.Sealed, second.CheckedAt = "key-2", []byte{9}, at.Add(time.Hour)
	other := ReaderCredential{Reader: "reader-two", Service: "abs", Account: "account-2", Sealed: []byte{2}, CreatedAt: at, CheckedAt: at}
	elsewhere := ReaderCredential{Reader: "reader-one", Service: "grimmory", Account: "reader-one", Sealed: []byte{3}, CreatedAt: at, CheckedAt: at}
	for _, c := range []ReaderCredential{second, other, elsewhere} {
		if err := db.SaveReaderCredential(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	got, err = db.ReaderCredential(ctx, "reader-one", "abs")
	if err != nil || got.KeyID != "key-2" || !bytes.Equal(got.Sealed, []byte{9}) || !got.CheckedAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("replaced credential = %+v, error = %v", got, err)
	}
	all, err := db.ReaderCredentials(ctx, "abs")
	if err != nil || len(all) != 2 || all[0].Reader != "reader-one" || all[1].Reader != "reader-two" || all[1].KeyID != "" {
		t.Fatalf("credentials for one Service = %+v, error = %v", all, err)
	}

	if err := db.DeleteReaderCredential(ctx, "reader-one", "abs"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReaderCredential(ctx, "reader-one", "abs"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a deleted credential answered %v", err)
	}
	if _, err := db.ReaderCredential(ctx, "reader-one", "grimmory"); err != nil {
		t.Fatalf("deleting one Service's credential removed another: %v", err)
	}
	if err := db.DeleteReaderCredential(ctx, "reader-one", "abs"); err != nil {
		t.Fatalf("deleting twice failed: %v", err)
	}
}
