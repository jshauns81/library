package store

import (
	"context"
	"time"
)

// ReaderStep is how far one step of Approve has come for one Reader. Detail
// is a code the hub chose, never text a Service sent.
type ReaderStep struct {
	Reader, Step, State, Detail string
	Attempts                    int
	UpdatedAt                   time.Time
}

// The states of a step.
const (
	StepWaiting = "waiting"
	StepDone    = "done"
	StepFailed  = "failed"
	StepChoice  = "choice"
)

// ReaderSteps returns the steps kept for one Reader, by step.
func (s *Store) ReaderSteps(ctx context.Context, reader string) (map[string]ReaderStep, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT reader, step, state, detail, attempts, updated_at FROM reader_steps WHERE reader = ?", reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	steps := make(map[string]ReaderStep)
	for rows.Next() {
		var step ReaderStep
		var updated int64
		if err := rows.Scan(&step.Reader, &step.Step, &step.State, &step.Detail, &step.Attempts, &updated); err != nil {
			return nil, err
		}
		step.UpdatedAt = unixTime(updated)
		steps[step.Step] = step
	}
	return steps, rows.Err()
}

// SaveReaderStep keeps the state of one step, replacing what was kept. ran
// says the step was run just now, which counts one more attempt; Attempts
// in step is not read.
func (s *Store) SaveReaderStep(ctx context.Context, step ReaderStep, ran bool) error {
	attempt := 0
	if ran {
		attempt = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO reader_steps (reader, step, state, detail, attempts, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(reader, step) DO UPDATE SET
			state = excluded.state, detail = excluded.detail, attempts = attempts + excluded.attempts, updated_at = excluded.updated_at
	`, step.Reader, step.Step, step.State, step.Detail, attempt, timeUnix(step.UpdatedAt))
	return err
}

// DeleteReaderSteps forgets every step of one Reader, for a request that starts over.
func (s *Store) DeleteReaderSteps(ctx context.Context, reader string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM reader_steps WHERE reader = ?", reader)
	return err
}

// ProvisioningEntry is one line of the record of what Approve did: which
// Admin's request ran which step for which Reader, and how it ended.
type ProvisioningEntry struct {
	Seq                          int64
	At                           time.Time
	Admin, Reader, Step, Outcome string
}

// LogProvisioning adds one line to the record.
func (s *Store) LogProvisioning(ctx context.Context, e ProvisioningEntry) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO provisioning_log (at, admin, reader, step, outcome) VALUES (?, ?, ?, ?, ?)",
		timeUnix(e.At), e.Admin, e.Reader, e.Step, e.Outcome)
	return err
}

// ProvisioningLog returns the record for one Reader, the earliest line first.
func (s *Store) ProvisioningLog(ctx context.Context, reader string) ([]ProvisioningEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT seq, at, admin, reader, step, outcome FROM provisioning_log WHERE reader = ? ORDER BY seq", reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var log []ProvisioningEntry
	for rows.Next() {
		var e ProvisioningEntry
		var at int64
		if err := rows.Scan(&e.Seq, &at, &e.Admin, &e.Reader, &e.Step, &e.Outcome); err != nil {
			return nil, err
		}
		e.At = unixTime(at)
		log = append(log, e)
	}
	return log, rows.Err()
}
