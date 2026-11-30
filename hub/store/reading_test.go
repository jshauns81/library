package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func TestBridgeTimesTrackChangesAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.db")
	db := testDB(t, path)
	ctx := t.Context()
	at := time.Date(2026, 1, 4, 12, 30, 0, 0, time.UTC)
	const reader, source, copy = "reader-one", "fixture", "moth-gate"
	for i, tc := range []struct {
		fraction    float64
		sinceChange time.Duration
	}{{0.2, 0}, {0.2, 0}, {0.1, 2 * time.Minute}, {1, 3 * time.Minute}, {1, 3 * time.Minute}} {
		if i == 1 {
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			db = testDB(t, path)
		}
		positions := map[string]adapters.ReadPosition{copy: {Fraction: tc.fraction}}
		if err := db.SaveBridgePositions(ctx, source, reader, positions, at.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
		got, err := db.BridgePositions(ctx, source, reader)
		if position := got[copy]; err != nil || position.Fraction != tc.fraction || !position.Since.Equal(at) ||
			!position.At.Equal(at.Add(tc.sinceChange)) || position.Finished != (tc.fraction == 1) {
			t.Fatalf("observation %d = %+v, %v", i, got, err)
		}
	}
	for _, tc := range []struct{ source, reader string }{{source, "reader-two"}, {"new-source", reader}} {
		if got, err := db.BridgePositions(ctx, tc.source, tc.reader); err != nil || len(got) != 0 {
			t.Fatalf("position leaked across source or Reader: %+v, %v", got, err)
		}
	}
}

func TestReadingArrivalIsClaimedOncePerReader(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "arrivals.db"))
	ctx := t.Context()
	at := time.Date(2026, 1, 4, 12, 30, 0, 0, time.UTC)
	const id = 31
	audio := BookMatch{BookID: id, Source: "abs", ItemID: "copy-audio", Audiobook: "owned"}
	ebook := BookMatch{BookID: id, Source: "grimmory", ItemID: "copy-ebook", Ebook: "owned"}
	save := func(source string, items []BookMatch, now time.Time) {
		t.Helper()
		if err := db.SaveMatchResults(ctx, source, MatchResults{Items: items, Evaluated: []int{id}}, now); err != nil {
			t.Fatal(err)
		}
	}
	save("abs", []BookMatch{audio}, at)
	save("grimmory", nil, at)
	save("grimmory", []BookMatch{ebook}, at.Add(time.Minute))
	for _, reader := range []string{"reader-one", "reader-two"} {
		events, err := db.ReadingArrivals(ctx, reader, map[int]time.Time{id: at})
		if err != nil || len(events) != 1 || events[0].Format != "ebook" || !events[0].At.Equal(at.Add(time.Minute)) {
			t.Fatalf("arrivals for %s = %+v, %v", reader, events, err)
		}
	}
	if events, err := db.ReadingArrivals(ctx, "reader-one", map[int]time.Time{id: at}); err != nil || len(events) != 0 {
		t.Fatalf("arrival repeated: %+v, %v", events, err)
	}
	if events, err := db.ReadingArrivals(ctx, "reader-late", map[int]time.Time{id: at.Add(2 * time.Minute)}); err != nil || len(events) != 0 {
		t.Fatalf("old arrival shown to a Reader: %+v, %v", events, err)
	}
}
