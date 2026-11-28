package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

const journeyRetention = 90 * 24 * time.Hour

const (
	stageWanted      = "wanted"
	stageDownloading = "downloading"
	stageSyncing     = "syncing"
	stageInbox       = "inbox"
	stageLibrary     = "in_library"
)

var journeyStages = []struct{ ID, Label string }{
	{stageWanted, "Wanted"}, {stageDownloading, "Downloading"},
	{stageSyncing, "Syncing"}, {stageInbox, "Inbox"}, {stageLibrary, "In the library"},
}

type journey struct {
	ID, BookKey, Format, Stage string
	Book                       adapters.CatalogBook
	Since                      time.Time
	Failed, Hidden             bool
}

type journeyStep struct {
	Stage string
	At    time.Time
}

func journeyBookKey(source, id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(source+"\x00"+id)))
}

func journeyStage(state string) string {
	switch state {
	case "wanted":
		return stageWanted
	case "transit":
		return stageDownloading
	default:
		return ""
	}
}

func (s *snapshotDB) saveAcquisition(ctx context.Context, job adapterJob, value snapshot) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Read the previous durable observation in the same transaction. A completed
	// Format that remains Snatched after retention does not start a new Journey.
	var raw string
	var previous adapters.Data
	err = tx.QueryRowContext(ctx, "SELECT payload FROM adapter_snapshots WHERE adapter = ? AND source = ?",
		job.id, job.sourceKey).Scan(&raw)
	switch {
	case err == nil:
		if err := json.Unmarshal([]byte(raw), &previous); err != nil {
			return err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if err := observeJourneys(ctx, tx, job.sourceKey, value.updatedAt, previous.WantedBooks, value.data.WantedBooks); err != nil {
		return err
	}
	if err := saveSnapshot(ctx, tx, job, value); err != nil {
		return err
	}
	return tx.Commit()
}

func observeJourneys(ctx context.Context, tx *sql.Tx, source string, now time.Time, previous, current []adapters.WantedBook) error {
	existing, err := readJourneys(ctx, tx, source, "")
	if err != nil {
		return err
	}
	old := make(map[string]journey, len(existing))
	for _, j := range existing {
		old[j.ID] = j
	}
	seenBefore := make(map[string]bool, len(previous))
	for _, book := range previous {
		seenBefore[journeyBookKey(source, book.Book.ID)+":"+book.Format] = true
	}

	want := make(map[string]adapters.WantedBook, len(current))
	for _, book := range current {
		id := journeyBookKey(source, book.Book.ID) + ":" + book.Format
		if want[id].State != "transit" {
			want[id] = book
		}
	}
	at := now.UTC().Format(time.RFC3339)
	for id, book := range want {
		stage := journeyStage(book.State)
		if stage == "" {
			continue
		}
		last, exists := old[id]
		if last.Stage == stageLibrary || (!exists && seenBefore[id]) {
			continue
		}
		if !exists || stage != last.Stage || last.Hidden {
			if err := insertJourneyStep(ctx, tx, id, stage, at, book, source); err != nil {
				return err
			}
		} else {
			details, err := json.Marshal(book.Book)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE book_journeys SET title = ?, details = ?, failed = ?
				WHERE id = ? AND (details != ? OR failed != ?)
			`, book.Book.Title, string(details), book.Failed, id, string(details), book.Failed); err != nil {
				return err
			}
		}
	}
	for id, j := range old {
		// A download can leave LazyLibrarian's active lists before a Service
		// imports it. Keep tracking that last observed stage until arrival.
		if _, present := want[id]; !present && j.Stage == stageWanted && !j.Hidden {
			if _, err := tx.ExecContext(ctx, "UPDATE book_journeys SET hidden_at = ?, failed = 0 WHERE id = ?", at, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func insertJourneyStep(ctx context.Context, tx *sql.Tx, id, stage, at string, want adapters.WantedBook, source string) error {
	details, err := json.Marshal(want.Book)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO book_journeys (id, kind, title, stage, created_at, updated_at, details, source, book_key, failed)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET stage=excluded.stage, updated_at=excluded.updated_at,
			title=excluded.title, details=excluded.details, failed=excluded.failed, hidden_at=NULL
	`, id, want.Format, want.Book.Title, stage, at, at, string(details), source,
		journeyBookKey(source, want.Book.ID), want.Failed); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO book_journey_stages (journey_id, stage, observed_at) VALUES (?, ?, ?)", id, stage, at)
	return err
}

type journeyQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readJourneys(ctx context.Context, db journeyQuery, source, bookKey string) ([]journey, error) {
	if source == "" {
		return nil, nil
	}
	query := `SELECT id, book_key, kind, stage, updated_at, details, failed, hidden_at IS NOT NULL
		FROM book_journeys WHERE source = ?`
	args := []any{source}
	if bookKey != "" {
		query += " AND book_key = ?"
		args = append(args, bookKey)
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY updated_at DESC, id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []journey
	for rows.Next() {
		var j journey
		var at, details string
		if err := rows.Scan(&j.ID, &j.BookKey, &j.Format, &j.Stage, &at, &details, &j.Failed, &j.Hidden); err != nil {
			return nil, err
		}
		j.Since, err = time.Parse(time.RFC3339, at)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(details), &j.Book); err != nil {
			return nil, err
		}
		result = append(result, j)
	}
	return result, rows.Err()
}

func (s *snapshotDB) journeySteps(ctx context.Context, id string) ([]journeyStep, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT stage, observed_at FROM book_journey_stages WHERE journey_id = ? ORDER BY seq", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []journeyStep
	for rows.Next() {
		var step journeyStep
		var at string
		if err := rows.Scan(&step.Stage, &at); err != nil {
			return nil, err
		}
		step.At, err = time.Parse(time.RFC3339, at)
		if err != nil {
			return nil, err
		}
		result = append(result, step)
	}
	return result, rows.Err()
}

func (s *snapshotDB) expireJourneys(ctx context.Context, now time.Time) error {
	cutoff := now.UTC().Add(-journeyRetention).Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, "DELETE FROM book_journeys WHERE arrived_at <= ? OR hidden_at <= ?", cutoff, cutoff)
	return err
}

func recordArrivals(ctx context.Context, tx *sql.Tx, serviceID string, matches map[string][]journeyLibraryMatch, now time.Time) error {
	at := now.UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, "DELETE FROM book_journey_links WHERE source = ?", serviceID); err != nil {
		return err
	}
	for id, copies := range matches {
		ebook, audio := false, false
		for _, copy := range copies {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO book_journey_links (journey_id, source, item_id, ebook, audiobook)
				SELECT id, ?, ?, ?, ? FROM book_journeys WHERE id = ?
				ON CONFLICT DO NOTHING
			`, serviceID, copy.ItemID, copy.Ebook, copy.Audiobook, id); err != nil {
				return err
			}
			ebook, audio = ebook || copy.Ebook, audio || copy.Audiobook
		}
		result, err := tx.ExecContext(ctx, `
			UPDATE book_journeys SET stage = ?, arrived_at = ?, updated_at = ?, hidden_at = NULL, failed = 0
			WHERE id = ? AND arrived_at IS NULL AND ((kind = 'ebook' AND ?) OR (kind = 'audiobook' AND ?))
		`, stageLibrary, at, at, id, ebook, audio)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count != 0 {
			if _, err := tx.ExecContext(ctx, "INSERT INTO book_journey_stages (journey_id, stage, observed_at) VALUES (?, ?, ?)",
				id, stageLibrary, at); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *snapshotDB) journeyLinks(ctx context.Context, bookKey string) ([]bookMatch, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT l.source, l.item_id, l.ebook, l.audiobook FROM book_journey_links l
		JOIN book_journeys j ON l.journey_id = j.id WHERE j.book_key = ? ORDER BY l.source, l.item_id
	`, bookKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []bookMatch
	for rows.Next() {
		var link bookMatch
		var ebook, audio bool
		if err := rows.Scan(&link.Source, &link.ItemID, &ebook, &audio); err != nil {
			return nil, err
		}
		if ebook {
			link.Ebook = "owned"
		}
		if audio {
			link.Audiobook = "owned"
		}
		result = append(result, link)
	}
	return result, rows.Err()
}
