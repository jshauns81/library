package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func TestKeeperDecisionsKeepTheirFirstTime(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	first := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	d := KeeperDecision{BookID: "fixture-book", Format: "ebook", Action: "already_held", Title: "Salt and Cinder",
		Reason: "isbn_asin", Mode: "observe", Outcome: "observed", Detail: "copy=grimmory:8"}
	if err := db.RecordKeeperDecision(t.Context(), "fixture-source", d, first); err != nil {
		t.Fatal(err)
	}
	d.Mode, d.Outcome, d.Attempts = "act", "done", 1
	if err := db.RecordKeeperDecision(t.Context(), "fixture-source", d, first.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	other := d
	other.Format = "audiobook"
	if err := db.RecordKeeperDecision(t.Context(), "other-source", other, first); err != nil {
		t.Fatal(err)
	}
	got, err := db.KeeperDecisions(t.Context(), "fixture-source")
	d.CreatedAt, d.UpdatedAt = first, first.Add(time.Hour)
	if err != nil || len(got) != 1 || got[d.Key()] != d {
		t.Fatalf("decisions = %+v, %v", got, err)
	}
}

func TestGaveUpJourneyOutlivesPollsUntilItMoves(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	const source = "fixture-source"
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	book := adapters.WantedBook{Format: "ebook", State: "wanted", Book: adapters.CatalogBook{ID: "fixture-book", Title: "Salt and Cinder"}}
	id := JourneyBookKey(source, "fixture-book") + ":ebook"
	journey := func() Journey {
		t.Helper()
		journeys, err := db.Journeys(t.Context(), source, "")
		if err != nil || len(journeys) != 1 {
			t.Fatalf("journeys = %+v, %v", journeys, err)
		}
		return journeys[0]
	}
	poll := func(after time.Duration, books ...adapters.WantedBook) {
		t.Helper()
		if err := db.SaveAcquisition(t.Context(), source, adapters.Data{WantedBooks: books}, at.Add(after), nil); err != nil {
			t.Fatal(err)
		}
	}
	giveUp := func() {
		t.Helper()
		if err := db.GiveUpJourney(t.Context(), id, "not_found_anywhere"); err != nil {
			t.Fatal(err)
		}
	}
	poll(0, book)
	giveUp()
	poll(time.Minute, book)
	if j := journey(); !j.Failed || j.FailedReason != "not_found_anywhere" || !j.Since.Equal(at) {
		t.Fatalf("Journey after a poll = %+v", j)
	}

	if err := db.RecordKeeperDecision(t.Context(), source, KeeperDecision{BookID: "fixture-book", Format: "ebook",
		Action: "gave_up", Mode: "act", Outcome: "done"}, at); err != nil {
		t.Fatal(err)
	}
	if err := db.RetryJourney(t.Context(), source, id, KeeperDecision{BookID: "fixture-book", Format: "ebook",
		Action: "gave_up", Mode: "admin", Outcome: "retried"}, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	decisions, err := db.KeeperDecisions(t.Context(), source)
	d := decisions[KeeperKey{"fixture-book", "ebook", "gave_up"}]
	if j := journey(); err != nil || j.Failed || j.FailedReason != "" || d.Outcome != "retried" || d.Mode != "act" ||
		!d.CreatedAt.Equal(at) || !d.UpdatedAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("retried Journey = %+v, decision = %+v, %v", j, d, err)
	}
	// A retry before the Keeper decided anything still records when the wait began.
	early := KeeperDecision{BookID: "fixture-book", Format: "audiobook", Action: "gave_up", Title: "Salt and Cinder",
		Reason: "not_found_anywhere", Mode: "admin", Outcome: "retried", Detail: "since=2026-01-04T12:00:00Z"}
	if err := db.RetryJourney(t.Context(), source, id, early, at.Add(90*time.Minute)); err != nil {
		t.Fatal(err)
	}
	decisions, err = db.KeeperDecisions(t.Context(), source)
	early.CreatedAt, early.UpdatedAt = at.Add(90*time.Minute), at.Add(90*time.Minute)
	if err != nil || decisions[early.Key()] != early {
		t.Fatalf("early retry = %+v, %v", decisions[early.Key()], err)
	}

	giveUp()
	if err := db.HideJourney(t.Context(), id, at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if j := journey(); !j.Hidden || j.Failed || j.FailedReason != "" {
		t.Fatalf("hidden Journey = %+v", j)
	}
	// A hidden Journey cannot be given up on, and leaving Wanted clears the mark.
	giveUp()
	if j := journey(); j.Failed {
		t.Fatalf("gave up on a hidden Journey: %+v", j)
	}
	poll(3*time.Hour, book)
	giveUp()
	book.State = "transit"
	poll(4*time.Hour, book)
	if j := journey(); j.Failed || j.FailedReason != "" || j.Stage != StageDownloading {
		t.Fatalf("downloading Journey = %+v", j)
	}
}

// The origin of a Journey lasts for one acquisition.
func TestJourneyOriginLastsOneAcquisition(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	const source = "fixture-source"
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	book := adapters.WantedBook{Format: "ebook", State: "wanted", Book: adapters.CatalogBook{ID: "fixture-book", Title: "Salt and Cinder"}}
	origin := func() string {
		t.Helper()
		journeys, err := db.Journeys(t.Context(), source, JourneyBookKey(source, "fixture-book"))
		if err != nil || len(journeys) != 1 {
			t.Fatalf("Journeys = %+v, %v", journeys, err)
		}
		return journeys[0].Origin
	}
	observe := func(minutes int, books ...adapters.WantedBook) {
		t.Helper()
		if err := db.SaveAcquisition(t.Context(), source, adapters.Data{WantedBooks: books}, at.Add(time.Duration(minutes)*time.Minute), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.RecordWanted(t.Context(), source, book, WantedByAdmin, at); err != nil {
		t.Fatal(err)
	}
	observe(1, book)
	if origin() != WantedByAdmin {
		t.Errorf("origin after a poll = %q", origin())
	}
	// A download that fails and returns to Wanted is the same acquisition.
	moving := book
	moving.State = "transit"
	observe(2, moving)
	observe(3, book)
	if origin() != WantedByAdmin {
		t.Errorf("origin after a failed download = %q", origin())
	}
	// The Format leaves LazyLibrarian's lists, and LazyLibrarian wants it again later.
	observe(4)
	observe(5, book)
	if origin() != "" {
		t.Errorf("origin of a Journey LazyLibrarian started = %q", origin())
	}
	// The Keeper queues it after an Admin dismissed it.
	observe(6)
	if err := db.RecordWanted(t.Context(), source, book, WantedByKeeper, at.Add(7*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if origin() != WantedByKeeper {
		t.Errorf("origin of a Journey the Keeper started = %q", origin())
	}
}
