package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

const JourneyRetention = 90 * 24 * time.Hour

const (
	StageWanted      = "wanted"
	StageDownloading = "downloading"
	StageSyncing     = "syncing"
	StageBookdrop    = "inbox" // Existing storage value. Its display label depends on the Format.
	StageLibrary     = "in_library"
)

// Who asked for a Journey's acquisition. A Journey the hub first saw in
// LazyLibrarian has no origin.
const (
	WantedByAdmin  = "want_this"
	WantedByKeeper = "keeper"
)

type Journey struct {
	ID, BookKey, Format, Stage string
	Book                       adapters.CatalogBook
	Since                      time.Time
	Failed, Hidden             bool
	// FailedReason is set when the Keeper gave up on the Journey.
	FailedReason string
	// Origin is WantedByAdmin or WantedByKeeper when the hub queued the
	// acquisition. It lasts until the Journey arrives or is hidden.
	Origin string
}

type JourneyStep struct {
	Stage string
	At    time.Time
}

func JourneyBookKey(source, id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(source+"\x00"+id)))
}

func journeyStage(state string) string {
	switch state {
	case "wanted":
		return StageWanted
	case "transit":
		return StageDownloading
	default:
		return ""
	}
}

func (s *Store) SaveAcquisition(ctx context.Context, source string, data adapters.Data, at time.Time, observed func(Journey) bool) error {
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
		LazyLibrarianID, source).Scan(&raw)
	switch {
	case err == nil:
		if err := json.Unmarshal([]byte(raw), &previous); err != nil {
			return err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if err := observeJourneys(ctx, tx, source, at, previous.WantedBooks, data.WantedBooks, observed); err != nil {
		return err
	}
	if err := saveSnapshot(ctx, tx, LazyLibrarianID, source, data, at); err != nil {
		return err
	}
	return tx.Commit()
}

func observeJourneys(ctx context.Context, tx *sql.Tx, source string, now time.Time, previous, current []adapters.WantedBook, observed func(Journey) bool) error {
	existing, err := readJourneys(ctx, tx, source, "")
	if err != nil {
		return err
	}
	old := make(map[string]Journey, len(existing))
	for _, j := range existing {
		old[j.ID] = j
	}
	seenBefore := make(map[string]string, len(previous))
	for _, book := range previous {
		id := JourneyBookKey(source, book.Book.ID) + ":" + book.Format
		if seenBefore[id] != StageDownloading {
			seenBefore[id] = journeyStage(book.State)
		}
	}

	want := make(map[string]adapters.WantedBook, len(current))
	for _, book := range current {
		id := JourneyBookKey(source, book.Book.ID) + ":" + book.Format
		if want[id].State != "transit" {
			want[id] = book
		}
	}
	var matched map[int][]BookMatch
	var lazyIDs map[string]int
	var linked map[string][]BookMatch
	if len(want) != 0 {
		matched, err = readMatches(ctx, tx)
		if err != nil {
			return err
		}
		lazyIDs = HardcoverByWantedItem(matched)
		linked, err = readJourneyLinks(ctx, tx, source, "")
		if err != nil {
			return err
		}
	}
	at := now.UTC().Format(time.RFC3339)
	for id, book := range want {
		stage := journeyStage(book.State)
		if stage == "" {
			continue
		}
		last, exists := old[id]
		// Keep identifiers from a successful earlier lookup if the optional
		// details request was unavailable (including after a Hub restart).
		if book.Book.HardcoverID == 0 {
			book.Book.HardcoverID = last.Book.HardcoverID
		}
		if len(book.Book.ASINs) == 0 {
			book.Book.ASINs = last.Book.ASINs
		}
		bookID := book.Book.HardcoverID
		if bookID == 0 {
			bookID = lazyIDs[book.Book.ID]
		}
		bookKey := JourneyBookKey(source, book.Book.ID)
		copies := matched[bookID]
		owned := Availability(copies, book.Format) == "owned" || Availability(linked[bookKey], book.Format) == "owned"
		if !exists && seenBefore[id] == stage && (owned || stage == StageDownloading) {
			continue
		}
		if owned {
			stage, book.Failed = StageLibrary, false
		} else if last.Stage == StageSyncing || last.Stage == StageBookdrop {
			if !last.Hidden || seenBefore[id] != "" || stage != StageWanted {
				// LazyLibrarian may keep reporting a Book as Snatched after
				// another Service has observed the next stage.
				continue
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM book_journey_stages WHERE journey_id = ?", id); err != nil {
				return err
			}
		} else if last.Stage == StageLibrary {
			if stage == StageDownloading && seenBefore[id] == StageDownloading {
				continue
			}
			// The previous acquisition is over. Reuse the Book URL with a
			// fresh timeline so a repeat Want this can arrive and expire again.
			if _, err := tx.ExecContext(ctx, "DELETE FROM book_journey_stages WHERE journey_id = ?", id); err != nil {
				return err
			}
		}
		if !exists || stage != last.Stage || last.Hidden {
			if err := insertJourneyStep(ctx, tx, id, stage, at, book, source); err != nil {
				return err
			}
			if owned {
				for _, copy := range slices.Concat(copies, linked[bookKey]) {
					ebook, audio := copy.Ebook == "owned", copy.Audiobook == "owned"
					if ebook || audio {
						if err := linkJourneyCopy(ctx, tx, id, copy.Source, copy.ItemID, ebook, audio); err != nil {
							return err
						}
					}
				}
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
		// Leaving both active lists ends the observation. A later library Match
		// can still record arrival during the retention period.
		if journeyStage(want[id].State) == "" && j.Stage != StageLibrary && !j.Hidden && (observed == nil || !observed(j)) {
			if _, err := tx.ExecContext(ctx, "UPDATE book_journeys SET hidden_at = ?, failed = 0, failed_reason = '' WHERE id = ?", at, id); err != nil {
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
	var arrivedAt any
	if stage == StageLibrary {
		arrivedAt = at
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO book_journeys (id, kind, title, stage, created_at, updated_at, details, source, book_key, failed, arrived_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET stage=excluded.stage, updated_at=excluded.updated_at,
			created_at=CASE WHEN book_journeys.arrived_at IS NOT NULL THEN excluded.created_at ELSE book_journeys.created_at END,
			title=excluded.title, details=excluded.details, failed=excluded.failed, failed_reason='',
			origin=CASE WHEN book_journeys.arrived_at IS NOT NULL OR book_journeys.hidden_at IS NOT NULL THEN '' ELSE book_journeys.origin END,
			hidden_at=NULL, arrived_at=excluded.arrived_at
	`, id, want.Format, want.Book.Title, stage, at, at, string(details), source,
		JourneyBookKey(source, want.Book.ID), want.Failed, arrivedAt); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO book_journey_stages (journey_id, stage, observed_at) VALUES (?, ?, ?)", id, stage, at)
	return err
}

type journeyQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) Journeys(ctx context.Context, source, bookKey string) ([]Journey, error) {
	return readJourneys(ctx, s.db, source, bookKey)
}

func (s *Store) JourneyLinksByBook(ctx context.Context, source string) (map[string][]BookMatch, error) {
	return readJourneyLinks(ctx, s.db, source, "")
}

func readJourneys(ctx context.Context, db journeyQuery, source, bookKey string) ([]Journey, error) {
	if source == "" {
		return nil, nil
	}
	query := `SELECT id, book_key, kind, stage, updated_at, details, failed, hidden_at IS NOT NULL, failed_reason, origin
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
	var result []Journey
	for rows.Next() {
		var j Journey
		var at, details string
		if err := rows.Scan(&j.ID, &j.BookKey, &j.Format, &j.Stage, &at, &details, &j.Failed, &j.Hidden, &j.FailedReason, &j.Origin); err != nil {
			return nil, err
		}
		j.Failed = j.Failed || j.FailedReason != ""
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

func (s *Store) JourneySteps(ctx context.Context, id string) ([]JourneyStep, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT stage, observed_at FROM book_journey_stages WHERE journey_id = ? ORDER BY seq", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []JourneyStep
	for rows.Next() {
		var step JourneyStep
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

func (s *Store) ExpireJourneys(ctx context.Context, now time.Time) error {
	cutoff := now.UTC().Add(-JourneyRetention).Format(time.RFC3339)
	_, err := s.db.ExecContext(ctx, "DELETE FROM book_journeys WHERE arrived_at <= ? OR hidden_at <= ?", cutoff, cutoff)
	return err
}

// arrivedCopies lets a scan recheck known copies without matching arrived Journeys again.
func (s *Store) ArrivedCopies(ctx context.Context, source, serviceID string) (map[string][]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT l.item_id, l.journey_id FROM book_journey_links l
		JOIN book_journeys j ON j.id = l.journey_id
		WHERE j.source = ? AND l.source = ? AND j.arrived_at IS NOT NULL
	`, source, serviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	copies := make(map[string][]string)
	for rows.Next() {
		var item, id string
		if err := rows.Scan(&item, &id); err != nil {
			return nil, err
		}
		copies[item] = append(copies[item], id)
	}
	return copies, rows.Err()
}

func recordArrivals(ctx context.Context, tx *sql.Tx, serviceID string, matches map[string][]Arrival, now time.Time) error {
	at := now.UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, "DELETE FROM book_journey_links WHERE source = ?", serviceID); err != nil {
		return err
	}
	for id, copies := range matches {
		ebook, audio := false, false
		for _, copy := range copies {
			if err := linkJourneyCopy(ctx, tx, id, serviceID, copy.ItemID, copy.Ebook, copy.Audiobook); err != nil {
				return err
			}
			ebook, audio = ebook || copy.Ebook, audio || copy.Audiobook
		}
		result, err := tx.ExecContext(ctx, `
			UPDATE book_journeys SET stage = ?, arrived_at = MAX(updated_at, ?), updated_at = MAX(updated_at, ?), hidden_at = NULL, failed = 0, failed_reason = ''
			WHERE id = ? AND arrived_at IS NULL AND ((kind = 'ebook' AND ?) OR (kind = 'audiobook' AND ?))
		`, StageLibrary, at, at, id, ebook, audio)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil {
			return err
		} else if count != 0 {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO book_journey_stages (journey_id, stage, observed_at)
				SELECT id, stage, arrived_at FROM book_journeys WHERE id = ?
			`, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func linkJourneyCopy(ctx context.Context, tx *sql.Tx, id, source, itemID string, ebook, audio bool) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO book_journey_links (journey_id, source, item_id, ebook, audiobook)
		SELECT id, ?, ?, ?, ? FROM book_journeys WHERE id = ?
		ON CONFLICT DO NOTHING
	`, source, itemID, ebook, audio, id)
	return err
}

func readJourneyLinks(ctx context.Context, db journeyQuery, source, bookKey string) (map[string][]BookMatch, error) {
	query := `SELECT DISTINCT j.book_key, l.source, l.item_id, l.ebook, l.audiobook FROM book_journey_links l
		JOIN book_journeys j ON l.journey_id = j.id WHERE j.source = ?`
	args := []any{source}
	if bookKey != "" {
		query += " AND j.book_key = ?"
		args = append(args, bookKey)
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY l.source, l.item_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string][]BookMatch)
	for rows.Next() {
		var key string
		var link BookMatch
		var ebook, audio bool
		if err := rows.Scan(&key, &link.Source, &link.ItemID, &ebook, &audio); err != nil {
			return nil, err
		}
		if ebook {
			link.Ebook = "owned"
		}
		if audio {
			link.Audiobook = "owned"
		}
		result[key] = append(result[key], link)
	}
	return result, rows.Err()
}

func (s *Store) JourneyLinks(ctx context.Context, source, bookKey string) ([]BookMatch, error) {
	links, err := readJourneyLinks(ctx, s.db, source, bookKey)
	return links[bookKey], err
}
