package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestReaderSteps(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	if steps, err := db.ReaderSteps(ctx, "new-reader"); err != nil || len(steps) != 0 {
		t.Fatalf("steps of nobody = %+v, %v", steps, err)
	}
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	// A step that ran counts an attempt; one that was only marked does not.
	if err := db.SaveReaderStep(ctx, ReaderStep{Reader: "new-reader", Step: "abs_user", State: StepWaiting, UpdatedAt: at}, false); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveReaderStep(ctx, ReaderStep{Reader: "new-reader", Step: "abs_user", State: StepFailed, Detail: "no_answer", UpdatedAt: at.Add(time.Second)}, true); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveReaderStep(ctx, ReaderStep{Reader: "new-reader", Step: "abs_user", State: StepDone, UpdatedAt: at.Add(time.Minute)}, true); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveReaderStep(ctx, ReaderStep{Reader: "young-reader", Step: "abs_user", State: StepChoice, Detail: "found", UpdatedAt: at}, true); err != nil {
		t.Fatal(err)
	}
	steps, err := db.ReaderSteps(ctx, "new-reader")
	want := ReaderStep{Reader: "new-reader", Step: "abs_user", State: StepDone, Attempts: 2, UpdatedAt: at.Add(time.Minute)}
	if err != nil || len(steps) != 1 || steps["abs_user"] != want {
		t.Fatalf("steps = %+v, %v", steps, err)
	}
	if err := db.DeleteReaderSteps(ctx, "new-reader"); err != nil {
		t.Fatal(err)
	}
	if steps, err := db.ReaderSteps(ctx, "new-reader"); err != nil || len(steps) != 0 {
		t.Fatalf("steps after starting over = %+v, %v", steps, err)
	}
	if steps, err := db.ReaderSteps(ctx, "young-reader"); err != nil || steps["abs_user"].State != StepChoice || steps["abs_user"].Detail != "found" {
		t.Fatalf("another Reader's steps = %+v, %v", steps, err)
	}
}

func TestProvisioningLog(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	for i, outcome := range []string{"failed:no_answer", "done"} {
		entry := ProvisioningEntry{At: at.Add(time.Duration(i) * time.Minute), Admin: "admin-reader", Reader: "new-reader", Step: "abs_user", Outcome: outcome}
		if err := db.LogProvisioning(ctx, entry); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.LogProvisioning(ctx, ProvisioningEntry{At: at, Admin: "admin-reader", Reader: "young-reader", Step: "ready", Outcome: "done"}); err != nil {
		t.Fatal(err)
	}
	log, err := db.ProvisioningLog(ctx, "new-reader")
	if err != nil || len(log) != 2 || log[0].Outcome != "failed:no_answer" || log[1].Outcome != "done" || log[1].Seq <= log[0].Seq ||
		!log[1].At.Equal(at.Add(time.Minute)) || log[0].Admin != "admin-reader" || log[0].Step != "abs_user" {
		t.Fatalf("log = %+v, %v", log, err)
	}
}
