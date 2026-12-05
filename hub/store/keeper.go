package store

import (
	"context"
	"time"
)

// KeeperDecision records one action the Keeper decided on for one Format of
// one Book. BookID is the LazyLibrarian ID, or "hardcover:<id>" for a Book
// LazyLibrarian has no record of yet.
type KeeperDecision struct {
	BookID, Format, Action       string
	Title, Reason, Mode, Outcome string
	Detail                       string
	Attempts                     int
	CreatedAt, UpdatedAt         time.Time
}

type KeeperKey struct{ BookID, Format, Action string }

func (d KeeperDecision) Key() KeeperKey { return KeeperKey{d.BookID, d.Format, d.Action} }

func (s *Store) KeeperDecisions(ctx context.Context, source string) (map[KeeperKey]KeeperDecision, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT book_id, format, action, title, reason, mode, outcome, detail, attempts, created_at, updated_at
		FROM keeper_decisions WHERE source = ?
	`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[KeeperKey]KeeperDecision)
	for rows.Next() {
		var d KeeperDecision
		var created, updated string
		if err := rows.Scan(&d.BookID, &d.Format, &d.Action, &d.Title, &d.Reason, &d.Mode, &d.Outcome,
			&d.Detail, &d.Attempts, &created, &updated); err != nil {
			return nil, err
		}
		if d.CreatedAt, err = time.Parse(time.RFC3339, created); err != nil {
			return nil, err
		}
		if d.UpdatedAt, err = time.Parse(time.RFC3339, updated); err != nil {
			return nil, err
		}
		result[d.Key()] = d
	}
	return result, rows.Err()
}

// RecordKeeperDecision stores the latest state of a decision and keeps the
// time it was first made.
func (s *Store) RecordKeeperDecision(ctx context.Context, source string, d KeeperDecision, now time.Time) error {
	at := now.UTC().Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO keeper_decisions (source, book_id, format, action, title, reason, mode, outcome, detail, attempts, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (source, book_id, format, action) DO UPDATE SET title=excluded.title, reason=excluded.reason,
			mode=excluded.mode, outcome=excluded.outcome, detail=excluded.detail, attempts=excluded.attempts,
			updated_at=excluded.updated_at
	`, source, d.BookID, d.Format, d.Action, d.Title, d.Reason, d.Mode, d.Outcome, d.Detail, d.Attempts, at, at)
	return err
}

// GiveUpJourney marks an active Wanted Journey as failed with the Keeper's reason.
func (s *Store) GiveUpJourney(ctx context.Context, id, reason string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE book_journeys SET failed_reason = ? WHERE id = ? AND stage = ? AND hidden_at IS NULL
	`, reason, id, StageWanted)
	return err
}

// RetryJourney clears the Keeper's mark after an Admin asked for another
// search, and restarts the wait before the Keeper may give up again. The
// decision is stored even when the Keeper had made none, so a retry before
// the first give-up starts a wait too. An earlier decision keeps everything
// but its outcome and the time it changed.
func (s *Store) RetryJourney(ctx context.Context, source, id string, d KeeperDecision, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE book_journeys SET failed_reason = '' WHERE id = ?", id); err != nil {
		return err
	}
	at := now.UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO keeper_decisions (source, book_id, format, action, title, reason, mode, outcome, detail, attempts, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (source, book_id, format, action) DO UPDATE SET outcome=excluded.outcome, updated_at=excluded.updated_at
	`, source, d.BookID, d.Format, d.Action, d.Title, d.Reason, d.Mode, d.Outcome, d.Detail, d.Attempts, at, at); err != nil {
		return err
	}
	return tx.Commit()
}

// HideJourney ends a Journey an Admin dismissed.
func (s *Store) HideJourney(ctx context.Context, id string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE book_journeys SET hidden_at = ?, failed = 0, failed_reason = '' WHERE id = ? AND hidden_at IS NULL
	`, now.UTC().Format(time.RFC3339), id)
	return err
}
