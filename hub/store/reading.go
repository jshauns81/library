package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
)

type MatchProposal struct {
	BookMatch
	Title, Author string
	ModelKey      string
	Preferred     bool
}

type MatchAnswer struct {
	BookID                                        int
	Source, ItemID, Reader, CopyTitle, Provenance string
	At                                            time.Time
	Confirmed                                     bool
}

func (s *Store) MatchAnswers(ctx context.Context, source string, bookID int) ([]MatchAnswer, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT source, item_id, book_id, reader, answered_at, copy_title, provenance, 1 FROM confirmed_matches
		WHERE (? = '' OR source = ?) AND (? = 0 OR book_id = ?)
		UNION ALL
		SELECT source, item_id, book_id, reader, answered_at, copy_title, provenance, 0 FROM rejected_pairings
		WHERE (? = '' OR source = ?) AND (? = 0 OR book_id = ?)
		ORDER BY 1, 2, 3
	`, source, source, bookID, bookID, source, source, bookID, bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var answers []MatchAnswer
	for rows.Next() {
		var answer MatchAnswer
		var at int64
		if err := rows.Scan(&answer.Source, &answer.ItemID, &answer.BookID, &answer.Reader, &at, &answer.CopyTitle, &answer.Provenance, &answer.Confirmed); err != nil {
			return nil, err
		}
		answer.At = time.Unix(at, 0).UTC()
		answers = append(answers, answer)
	}
	return answers, rows.Err()
}

func (s *Store) MatchProposals(ctx context.Context) ([]MatchProposal, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT source, item_id, book_id, title, author, ebook, audiobook, provenance, model_key, preferred
		FROM match_proposals ORDER BY source, item_id, preferred DESC, book_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var proposals []MatchProposal
	for rows.Next() {
		var p MatchProposal
		if err := rows.Scan(&p.Source, &p.ItemID, &p.BookID, &p.Title, &p.Author, &p.Ebook, &p.Audiobook, &p.Provenance, &p.ModelKey, &p.Preferred); err != nil {
			return nil, err
		}
		proposals = append(proposals, p)
	}
	return proposals, rows.Err()
}

func (s *Store) AnswerMatch(ctx context.Context, source, item string, bookID int, reader string, confirmed bool, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var title, ebook, audio, provenance, modelKey string
	err = tx.QueryRowContext(ctx, `
		SELECT title, ebook, audiobook, provenance, model_key FROM match_proposals WHERE source = ? AND item_id = ? AND book_id = ?
	`, source, item, bookID).Scan(&title, &ebook, &audio, &provenance, &modelKey)
	if err != nil {
		return err
	}
	if confirmed {
		if _, err := tx.ExecContext(ctx, "INSERT INTO confirmed_matches VALUES (?, ?, ?, ?, ?, ?, ?)",
			source, item, bookID, reader, now.Unix(), title, provenance); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM series_matches WHERE source = ? AND item_id = ?", source, item); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO series_matches VALUES (?, ?, ?, ?, ?, ?)",
			bookID, source, item, ebook, audio, match.Confirmed); err != nil {
			return err
		}
		if err := recordFormatChanges(ctx, tx, source, time.Unix(0, 0)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM match_proposals WHERE source = ? AND item_id = ?", source, item); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx, "INSERT INTO rejected_pairings VALUES (?, ?, ?, ?, ?, ?, ?)",
			source, item, bookID, reader, now.Unix(), title, provenance); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM match_proposals WHERE source = ? AND item_id = ? AND book_id = ?", source, item, bookID); err != nil {
			return err
		}
	}
	if modelKey != "" {
		outcome := "answered_no"
		if confirmed {
			outcome = "answered_yes"
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_proposal_events (proposal_key, outcome, book_id, reader, at)
			VALUES (?, ?, ?, ?, ?)`, modelKey, outcome, bookID, reader, now.Unix()); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE model_proposals SET active = 0 WHERE source = ? AND item_id = ? AND active = 1", source, item); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UndoMatch(ctx context.Context, source, item string, bookID int, confirmed bool, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	query := "DELETE FROM rejected_pairings WHERE source = ? AND item_id = ? AND book_id = ? RETURNING answered_at"
	outcome := "answered_no"
	if confirmed {
		query = "DELETE FROM confirmed_matches WHERE source = ? AND item_id = ? AND book_id = ? RETURNING answered_at"
		outcome = "answered_yes"
	}
	var answeredAt int64
	if err := tx.QueryRowContext(ctx, query, source, item, bookID).Scan(&answeredAt); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO model_proposal_events (proposal_key, outcome, book_id, at)
		SELECT e.proposal_key, 'undone', e.book_id, ? FROM model_proposal_events e
		JOIN model_proposals p ON p.key = e.proposal_key
		WHERE p.source = ? AND p.item_id = ? AND e.book_id = ? AND e.outcome = ? AND e.at = ?
		ORDER BY e.id DESC LIMIT 1`, now.Unix(), source, item, bookID, outcome, answeredAt); err != nil {
		return err
	}
	if confirmed {
		if _, err := tx.ExecContext(ctx, "DELETE FROM series_matches WHERE source = ? AND item_id = ? AND book_id = ? AND provenance = ?",
			source, item, bookID, match.Confirmed); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ReadingLookup(ctx context.Context, identity string, since time.Time) ([]adapters.Book, error) {
	var payload string
	if err := s.db.QueryRowContext(ctx, "SELECT payload FROM reading_lookups WHERE identity = ? AND fetched_at > ?", identity, since.Unix()).Scan(&payload); err != nil {
		return nil, err
	}
	var books []adapters.Book
	return books, json.Unmarshal([]byte(payload), &books)
}

func (s *Store) SaveReadingLookup(ctx context.Context, identity string, books []adapters.Book, now time.Time) error {
	payload, err := json.Marshal(books)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO reading_lookups VALUES (?, ?, ?)
		ON CONFLICT(identity) DO UPDATE SET fetched_at=excluded.fetched_at, payload=excluded.payload
	`, identity, now.Unix(), string(payload)); err != nil {
		return err
	}
	for _, book := range books {
		data, err := json.Marshal(book)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO reading_books VALUES (?, ?) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload",
			book.ID, string(data)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ReadingBook(ctx context.Context, id int) (adapters.Book, error) {
	var book adapters.Book
	var payload string
	if err := s.db.QueryRowContext(ctx, "SELECT payload FROM reading_books WHERE id = ?", id).Scan(&payload); err != nil {
		return book, err
	}
	return book, json.Unmarshal([]byte(payload), &book)
}

func (s *Store) ReadingBooks(ctx context.Context) (map[int]adapters.Book, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT payload FROM reading_books")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int]adapters.Book)
	for rows.Next() {
		var payload string
		var book adapters.Book
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &book); err != nil {
			return nil, err
		}
		result[book.ID] = book
	}
	return result, rows.Err()
}

func (s *Store) SaveBridgePositions(ctx context.Context, source, reader string, positions map[string]adapters.ReadPosition, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	previous, err := bridgePositions(ctx, tx, source, reader)
	if err != nil {
		return err
	}
	for id, position := range positions {
		at, since := now, now
		if old, exists := previous[id]; exists {
			since = old.Since
			if old.Fraction == position.Fraction {
				at = old.At
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO bridge_positions VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(source, reader, item_id) DO UPDATE SET fraction=excluded.fraction, changed_at=excluded.changed_at
		`, source, reader, id, position.Fraction, at.UnixNano(), since.UnixNano()); err != nil {
			return err
		}
	}
	for id := range previous {
		if _, found := positions[id]; !found {
			if _, err := tx.ExecContext(ctx, "DELETE FROM bridge_positions WHERE source = ? AND reader = ? AND item_id = ?", source, reader, id); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) BridgePositions(ctx context.Context, source, reader string) (map[string]adapters.ReadPosition, error) {
	return bridgePositions(ctx, s.db, source, reader)
}

func bridgePositions(ctx context.Context, db journeyQuery, source, reader string) (map[string]adapters.ReadPosition, error) {
	rows, err := db.QueryContext(ctx, "SELECT item_id, fraction, changed_at, started_at FROM bridge_positions WHERE source = ? AND reader = ?", source, reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	positions := make(map[string]adapters.ReadPosition)
	for rows.Next() {
		var id string
		var fraction float64
		var at, since int64
		if err := rows.Scan(&id, &fraction, &at, &since); err != nil {
			return nil, err
		}
		positions[id] = adapters.ReadPosition{Fraction: fraction, Finished: fraction == 1, At: time.Unix(0, at).UTC(), Since: time.Unix(0, since).UTC()}
	}
	return positions, rows.Err()
}

type FormatArrival struct {
	BookID int
	Format string
	At     time.Time
}

// ReadingArrivals claims each relevant arrival once for this Reader.
func (s *Store) ReadingArrivals(ctx context.Context, reader string, books map[int]time.Time) ([]FormatArrival, error) {
	if len(books) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var result []FormatArrival
	for id, since := range books {
		rows, err := tx.QueryContext(ctx, `
			INSERT INTO reader_arrivals
			SELECT ?, book_id, format, owned_at FROM owned_format_changes WHERE book_id = ? AND owned_at > max(0, ?)
			ON CONFLICT(reader, book_id, format) DO UPDATE SET owned_at=excluded.owned_at
			WHERE reader_arrivals.owned_at < excluded.owned_at
			RETURNING format, owned_at
		`, reader, id, since.UnixNano())
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var format string
			var at int64
			if err := rows.Scan(&format, &at); err != nil {
				rows.Close()
				return nil, err
			}
			result = append(result, FormatArrival{id, format, time.Unix(0, at).UTC()})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return result, tx.Commit()
}

// AutoFollowBook follows when the Book is first discovered. An Admin can
// subsequently unfollow without the next refresh reversing that choice.
func (s *Store) AutoFollowBook(ctx context.Context, bookID, seriesID int) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
		INSERT INTO auto_followed_books SELECT ? FROM series_cache WHERE id = ? ON CONFLICT DO NOTHING
	`, bookID, seriesID)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO followed_series SELECT id FROM series_cache WHERE id = ? ON CONFLICT DO NOTHING", seriesID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func recordFormatChanges(ctx context.Context, tx *sql.Tx, source string, now time.Time) error {
	// When a Service first checks a Book, establish a baseline. A new
	// copy of a Format already Owned through another Service is not an arrival.
	if _, err := tx.ExecContext(ctx, `
		WITH owned(book_id, format) AS (
			SELECT book_id, 'ebook' FROM series_matches WHERE ebook = 'owned'
			UNION SELECT book_id, 'audiobook' FROM series_matches WHERE audiobook = 'owned'
		)
		INSERT INTO owned_format_changes
		SELECT owned.book_id, owned.format, CASE WHEN baseline.book_id IS NULL THEN 0 ELSE ? END
		FROM owned LEFT JOIN ownership_baseline AS baseline ON baseline.source = ? AND baseline.book_id = owned.book_id
		WHERE true ON CONFLICT(book_id, format) DO NOTHING
	`, now.UnixNano(), source); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM owned_format_changes AS change WHERE NOT EXISTS (
			SELECT 1 FROM series_matches AS m WHERE m.book_id = change.book_id
			AND ((change.format = 'ebook' AND m.ebook = 'owned') OR (change.format = 'audiobook' AND m.audiobook = 'owned'))
		)
	`); err != nil {
		return err
	}
	return nil
}

func saveOwnershipBaseline(ctx context.Context, tx *sql.Tx, source string, evaluated []int) error {
	ids, err := json.Marshal(append([]int{}, evaluated...))
	if err != nil {
		return err
	}
	const evaluatedBooks = `SELECT value AS book_id FROM json_each(?) UNION SELECT book_id FROM series_matches WHERE source = ?`
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM ownership_baseline WHERE source = ? AND book_id NOT IN (`+evaluatedBooks+`)
	`, source, string(ids), source); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO ownership_baseline
		SELECT ?, book_id FROM (`+evaluatedBooks+`) WHERE true ON CONFLICT DO NOTHING
	`, source, string(ids), source)
	return err
}
