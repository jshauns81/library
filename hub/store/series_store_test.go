package store

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
)

func TestFollowedSeriesPersistsAndCanBeUnfollowed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	db := testDB(t, path)
	ctx := t.Context()
	const seriesID = 17
	if err := db.SetFollowed(ctx, seriesID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("follow uncached Series: %v, want ErrNotFound", err)
	}
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	series := adapters.Series{SeriesInfo: adapters.SeriesInfo{ID: seriesID, Name: "Harbor Series"}}
	if err := db.SaveSeries(ctx, series, at); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.SetFollowed(ctx, seriesID, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = testDB(t, path)
	got, err := db.Followed(ctx)
	if err != nil || len(got) != 1 || got[0].ID != seriesID || got[0].Name != "Harbor Series" || !got[0].FetchedAt.Equal(at) {
		t.Fatalf("Followed = %+v, error = %v", got, err)
	}
	if err := db.SetFollowed(ctx, seriesID, false); err != nil {
		t.Fatal(err)
	}
	if got, err := db.Followed(ctx); err != nil || len(got) != 0 {
		t.Fatalf("Followed after unfollow = %+v, error = %v", got, err)
	}
}

func TestMarkReadAndUnreadAreReaderScopedAndRequireFollowedSeries(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	const seriesID, bookID = 17, 101
	const first, second = "reader-one", "reader-two"
	check := func(reader string, want bool) {
		t.Helper()
		got, err := db.ManualReads(ctx, reader)
		if err != nil || got[bookID] != want {
			t.Fatalf("ManualReads(%q) = %v, error = %v, want read = %t", reader, got, err, want)
		}
	}
	if err := db.MarkRead(ctx, first, seriesID, bookID); err != nil {
		t.Fatal(err)
	}
	check(first, false)
	series := adapters.Series{SeriesInfo: adapters.SeriesInfo{ID: seriesID}}
	if err := db.SaveSeries(ctx, series, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(ctx, seriesID, true); err != nil {
		t.Fatal(err)
	}
	for _, reader := range []string{first, first, second} {
		if err := db.MarkRead(ctx, reader, seriesID, bookID); err != nil {
			t.Fatal(err)
		}
		check(reader, true)
	}
	if err := db.MarkUnread(ctx, first, seriesID+1, bookID); err != nil {
		t.Fatal(err)
	}
	check(first, true)
	if err := db.MarkUnread(ctx, first, seriesID, bookID); err != nil {
		t.Fatal(err)
	}
	check(first, false)
	check(second, true)
}

func TestMatchResultsAndWantedPersistBySourceAndFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	db := testDB(t, path)
	ctx := t.Context()
	const bookID = 101
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	lazy := BookMatch{BookID: bookID, Source: LazyLibrarianID, ItemID: "harbor", Provenance: match.Edition}
	other := BookMatch{BookID: bookID, Source: "grimmory", ItemID: lazy.ItemID, Ebook: "owned", Provenance: match.Hardcover}
	issue := MatchIssue{BookID: bookID + 1, Source: LazyLibrarianID, Reason: match.Conflict}
	if err := db.ReplaceMatchResults(ctx, lazy.Source, []BookMatch{lazy}, map[MatchIssue]bool{issue: true}, nil, at); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMatchResults(ctx, other.Source, []BookMatch{other}, nil, nil, at); err != nil {
		t.Fatal(err)
	}
	check := func(want ...BookMatch) {
		t.Helper()
		got, err := db.Matches(ctx)
		if err != nil || !reflect.DeepEqual(got, map[int][]BookMatch{bookID: want}) {
			t.Fatalf("Matches = %+v, error = %v, want %+v", got, err, want)
		}
	}
	if err := db.RecordWanted(ctx, bookID, lazy.ItemID, match.Audiobook); err != nil {
		t.Fatal(err)
	}
	lazy.Audiobook = "wanted"
	check(other, lazy)
	if err := db.RecordWanted(ctx, bookID, lazy.ItemID, match.Ebook); err != nil {
		t.Fatal(err)
	}
	lazy.Ebook = "wanted"
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = testDB(t, path)
	check(other, lazy)
	if got, err := db.MatchIssues(ctx); err != nil || !slices.Equal(got, []MatchIssue{issue}) {
		t.Fatalf("Match issues = %+v, error = %v, want %+v", got, err, issue)
	}

	if err := db.ReplaceMatchResults(ctx, lazy.Source, nil, nil, nil, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	check(other)
	if got, err := db.MatchIssues(ctx); err != nil || len(got) != 0 {
		t.Fatalf("Match issues after replacement = %+v, error = %v", got, err)
	}
}
