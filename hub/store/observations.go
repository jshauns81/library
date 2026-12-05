package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func (s *Store) RecordJourneyObservations(ctx context.Context, source, stage string, now time.Time, complete bool,
	match func([]Journey) map[string]time.Time) (map[string]time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	journeys, err := readJourneys(ctx, tx, source, "")
	if err != nil {
		return nil, err
	}
	open := slices.DeleteFunc(journeys, func(j Journey) bool { return j.Stage == StageLibrary })
	matches := match(open)
	var active map[string]bool
	for _, j := range open {
		if j.Stage == StageBookdrop && stage == StageSyncing {
			continue
		}
		observed, found := matches[j.ID]
		switch {
		case found:
			if err := recordJourneyObservation(ctx, tx, j, stage, now, observed); err != nil {
				return nil, err
			}
		case complete && j.Stage == stage && !j.Hidden:
			if active == nil {
				active, err = activeAcquisitions(ctx, tx, source)
				if err != nil {
					return nil, err
				}
			}
			if !active[j.ID] {
				if _, err := tx.ExecContext(ctx, "UPDATE book_journeys SET hidden_at = ? WHERE id = ?",
					now.UTC().Format(time.RFC3339), j.ID); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return matches, nil
}

func recordJourneyObservation(ctx context.Context, tx *sql.Tx, j Journey, stage string, now, observed time.Time) error {
	if j.Stage == stage {
		if j.Hidden {
			_, err := tx.ExecContext(ctx, "UPDATE book_journeys SET hidden_at = NULL WHERE id = ?", j.ID)
			return err
		}
		return nil
	}
	if observed.IsZero() || observed.After(now) {
		observed = now
	}
	if observed.Before(j.Since) {
		observed = j.Since
	}
	at := observed.UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, `
		UPDATE book_journeys SET stage = ?, updated_at = ?, hidden_at = NULL, failed = 0, failed_reason = '' WHERE id = ?
	`, stage, at, j.ID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO book_journey_stages (journey_id, stage, observed_at) VALUES (?, ?, ?)", j.ID, stage, at)
	return err
}

func activeAcquisitions(ctx context.Context, tx *sql.Tx, source string) (map[string]bool, error) {
	active := make(map[string]bool)
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT payload FROM adapter_snapshots WHERE adapter = ? AND source = ?",
		LazyLibrarianID, source).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return active, nil
	}
	if err != nil {
		return nil, err
	}
	var data adapters.Data
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil, err
	}
	for _, wanted := range data.WantedBooks {
		if journeyStage(wanted.State) != "" {
			active[JourneyBookKey(source, wanted.Book.ID)+":"+wanted.Format] = true
		}
	}
	return active, nil
}
