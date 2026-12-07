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

func TestReaderStateMovesOnlyFromTheStateNamed(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	asked := ReaderRecord{Reader: "new-reader", Name: "New Reader", Email: "new-reader@example.org", SSOID: "8", State: ReaderAsked, AskedAt: at}
	if err := db.SaveReaderRecord(ctx, asked); err != nil {
		t.Fatal(err)
	}
	// Approve and Decline both answer the same request: the first one moves it, the second finds it moved.
	if moved, err := db.DecideReader(ctx, "new-reader", ReaderAsked, ReaderApproving, at.Add(time.Minute), "admin-reader"); err != nil || !moved {
		t.Fatalf("Approve: %v, %v", moved, err)
	}
	if moved, err := db.DecideReader(ctx, "new-reader", ReaderAsked, ReaderDeclined, at.Add(2*time.Minute), "second-admin"); err != nil || moved {
		t.Fatalf("Decline after Approve: %v, %v", moved, err)
	}
	record, err := db.ReaderRecord(ctx, "new-reader")
	if err != nil || record.State != ReaderApproving || record.DecidedBy != "admin-reader" || !record.DecidedAt.Equal(at.Add(time.Minute)) || record.SSOID != "8" {
		t.Fatalf("record = %+v, %v", record, err)
	}
	// A move that keeps the Admin's answer, a move of nobody, and an answer taken back.
	if moved, err := db.MoveReader(ctx, "new-reader", ReaderApproving, ReaderReady); err != nil || !moved {
		t.Fatalf("ready: %v, %v", moved, err)
	}
	if moved, err := db.MoveReader(ctx, "new-reader", ReaderApproving, ReaderReady); err != nil || moved {
		t.Errorf("ready twice: %v, %v", moved, err)
	}
	if moved, err := db.MoveReader(ctx, "nobody", ReaderAsked, ReaderApproving); err != nil || moved {
		t.Errorf("nobody: %v, %v", moved, err)
	}
	if record, _ := db.ReaderRecord(ctx, "new-reader"); record.State != ReaderReady || record.DecidedBy != "admin-reader" {
		t.Errorf("record = %+v", record)
	}
	if moved, err := db.DecideReader(ctx, "new-reader", ReaderReady, ReaderAsked, time.Time{}, ""); err != nil || !moved {
		t.Fatalf("taken back: %v, %v", moved, err)
	}
	if record, _ := db.ReaderRecord(ctx, "new-reader"); record != asked {
		t.Errorf("record = %+v", record)
	}

	// One mark beside the steps is forgotten, and the rest are kept.
	for _, step := range []string{"abs_user", "made:abs_user"} {
		if err := db.SaveReaderStep(ctx, ReaderStep{Reader: "new-reader", Step: step, State: StepDone, UpdatedAt: at}, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.DeleteReaderStep(ctx, "new-reader", "made:abs_user"); err != nil {
		t.Fatal(err)
	}
	if steps, err := db.ReaderSteps(ctx, "new-reader"); err != nil || len(steps) != 1 || steps["abs_user"].State != StepDone {
		t.Errorf("steps = %+v, %v", steps, err)
	}
}
