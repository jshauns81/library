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

type CachedSeries struct {
	adapters.Series
	FetchedAt time.Time
}

func (s *Store) GetSeries(ctx context.Context, id int) (CachedSeries, error) {
	var data CachedSeries
	var payload string
	var seconds int64
	err := s.db.QueryRowContext(ctx, "SELECT payload, fetched_at FROM series_cache WHERE id = ?", id).Scan(&payload, &seconds)
	if err != nil {
		return data, err
	}
	data.FetchedAt = time.Unix(seconds, 0).UTC()
	if err := json.Unmarshal([]byte(payload), &data.Series); err != nil {
		return data, err
	}
	adapters.SortReadingOrder(data.Books)
	return data, nil
}

func (s *Store) SaveSeries(ctx context.Context, result adapters.Series, when time.Time) error {
	payload, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO series_cache(id, fetched_at, payload) VALUES (?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET fetched_at=excluded.fetched_at, payload=excluded.payload
	`, result.ID, when.Unix(), string(payload))
	return err
}

func (s *Store) Followed(ctx context.Context) ([]CachedSeries, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.payload, c.fetched_at FROM followed_series AS f
		JOIN series_cache AS c ON f.id = c.id ORDER BY f.id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []CachedSeries
	for rows.Next() {
		var data CachedSeries
		var payload string
		var seconds int64
		if err := rows.Scan(&payload, &seconds); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &data.Series); err != nil {
			return nil, err
		}
		data.FetchedAt = time.Unix(seconds, 0).UTC()
		adapters.SortReadingOrder(data.Books)
		result = append(result, data)
	}
	return result, rows.Err()
}

func (s *Store) Follows(ctx context.Context, id int) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM followed_series WHERE id = ?)", id).Scan(&found)
	return found, err
}

func (s *Store) SetFollowed(ctx context.Context, id int, follow bool) error {
	if !follow {
		_, err := s.db.ExecContext(ctx, "DELETE FROM followed_series WHERE id = ?", id)
		return err
	}
	// A preview can expire between a request's cache read and its follow write.
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO followed_series(id) SELECT id FROM series_cache WHERE id = ?
		ON CONFLICT(id) DO UPDATE SET id = excluded.id
	`, id)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err == nil && rows == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s *Store) ExpireSeriesPreviews(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM series_cache WHERE fetched_at < ?
		AND NOT EXISTS (SELECT 1 FROM followed_series WHERE followed_series.id = series_cache.id)
	`, before.Unix())
	return err
}

func (s *Store) CheckMatchSource(ctx context.Context, source, fingerprint string, legacy ...string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRowContext(ctx, "SELECT fingerprint FROM series_match_sources WHERE source = ?", source).Scan(&previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if previous == fingerprint {
		return nil
	}
	if !slices.Contains(legacy, previous) {
		if _, err := tx.ExecContext(ctx, "UPDATE model_proposals SET active = 0 WHERE source = ? AND active = 1", source); err != nil {
			return err
		}
		for _, table := range []string{"match_proposals", "confirmed_matches", "rejected_pairings", "ownership_baseline", "model_match_undos"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE source = ?", source); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM series_match_issues WHERE source = ?", source); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM book_journey_links WHERE source = ?", source); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM series_matches WHERE source = ?", source); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO series_match_sources VALUES (?, ?)
		ON CONFLICT (source) DO UPDATE SET fingerprint = excluded.fingerprint
	`, source, fingerprint); err != nil {
		return err
	}
	return tx.Commit()
}

type MatchIssue struct {
	BookID         int
	Source, Reason string
}

func (s *Store) ReplaceMatchResults(ctx context.Context, source string, items []BookMatch,
	issues map[MatchIssue]bool, arrivals map[string][]Arrival, now time.Time) error {
	return s.SaveMatchResults(ctx, source, MatchResults{Items: items, Issues: issues, Journeys: arrivals}, now)
}

type MatchResults struct {
	Items            []BookMatch
	Issues           map[MatchIssue]bool
	Journeys         map[string][]Arrival
	Proposals        []MatchProposal
	Evaluated        []int
	ModelEnabled     bool
	ModelEvaluations []ModelEvaluation
}

func (s *Store) SaveMatchResults(ctx context.Context, source string, result MatchResults, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM series_matches WHERE source = ?", source); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO series_matches VALUES (?, ?, ?, ?, ?, ?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	matched := make(map[int][]BookMatch)
	for _, item := range result.Items {
		matched[item.BookID] = append(matched[item.BookID], item)
		if _, err := stmt.ExecContext(ctx, item.BookID, source, item.ItemID, item.Ebook, item.Audiobook, item.Provenance); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM series_match_issues WHERE source = ?", source); err != nil {
		return err
	}
	for issue := range result.Issues {
		if issue.Reason == "failed" && len(matched[issue.BookID]) != 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO series_match_issues VALUES (?, ?, ?)",
			issue.BookID, source, issue.Reason); err != nil {
			return err
		}
	}
	if source == LazyLibrarianID {
		for id, books := range matched {
			if len(books) > 1 && WantedItem(books) == "" && !result.Issues[MatchIssue{id, source, "ambiguous"}] {
				if _, err := tx.ExecContext(ctx, "INSERT INTO series_match_issues VALUES (?, ?, 'ambiguous')", id, source); err != nil {
					return err
				}
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM match_proposals WHERE source = ?", source); err != nil {
		return err
	}
	for _, proposal := range result.Proposals {
		if _, err := tx.ExecContext(ctx, "INSERT INTO match_proposals VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			source, proposal.ItemID, proposal.BookID, proposal.Title, proposal.Author, proposal.Ebook, proposal.Audiobook,
			proposal.Provenance, proposal.ModelKey, proposal.Preferred); err != nil {
			return err
		}
	}
	if result.ModelEnabled {
		if err := saveModelEvaluations(ctx, tx, source, result.ModelEvaluations, now); err != nil {
			return err
		}
	}
	if source != LazyLibrarianID {
		if err := recordFormatChanges(ctx, tx, source, now); err != nil {
			return err
		}
		if err := saveOwnershipBaseline(ctx, tx, source, result.Evaluated); err != nil {
			return err
		}
	}
	if result.Journeys != nil {
		if err := recordArrivals(ctx, tx, source, result.Journeys, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) MatchIssues(ctx context.Context) ([]MatchIssue, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT book_id, source, reason FROM series_match_issues ORDER BY book_id, source, reason")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var issues []MatchIssue
	for rows.Next() {
		var issue MatchIssue
		if err := rows.Scan(&issue.BookID, &issue.Source, &issue.Reason); err != nil {
			return nil, err
		}
		issues = append(issues, issue)
	}
	return issues, rows.Err()
}

func (s *Store) Matches(ctx context.Context) (map[int][]BookMatch, error) {
	return readMatches(ctx, s.db)
}

func readMatches(ctx context.Context, db journeyQuery) (map[int][]BookMatch, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT book_id, source, item_id, ebook, audiobook, provenance FROM series_matches
		ORDER BY book_id, source, item_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := make(map[int][]BookMatch)
	for rows.Next() {
		var item BookMatch
		if err := rows.Scan(&item.BookID, &item.Source, &item.ItemID, &item.Ebook, &item.Audiobook, &item.Provenance); err != nil {
			return nil, err
		}
		matches[item.BookID] = append(matches[item.BookID], item)
	}
	return matches, rows.Err()
}

// RecordWanted starts the Journey of a Format the hub just queued. The origin
// says who asked: WantedByAdmin or WantedByKeeper.
func (s *Store) RecordWanted(ctx context.Context, source string, want adapters.WantedBook, origin string, now time.Time) error {
	query := "UPDATE series_matches SET ebook = 'wanted' WHERE source = ? AND book_id = ? AND item_id = ?"
	switch want.Format {
	case "ebook":
	case "audiobook":
		query = "UPDATE series_matches SET audiobook = 'wanted' WHERE source = ? AND book_id = ? AND item_id = ?"
	default:
		return errors.New("invalid format")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, query, LazyLibrarianID, want.Book.HardcoverID, want.Book.ID); err != nil {
		return err
	}
	bookKey := JourneyBookKey(source, want.Book.ID)
	journeys, err := readJourneys(ctx, tx, source, bookKey)
	if err != nil {
		return err
	}
	for _, j := range journeys {
		if j.Format != want.Format {
			continue
		}
		if j.Stage == StageWanted && !j.Hidden && !j.Failed {
			return tx.Commit()
		}
		if j.Stage == StageLibrary || (j.Hidden && (j.Stage == StageSyncing || j.Stage == StageBookdrop)) {
			if _, err := tx.ExecContext(ctx, "DELETE FROM book_journey_stages WHERE journey_id = ?", j.ID); err != nil {
				return err
			}
		}
		break
	}
	id := bookKey + ":" + want.Format
	if err := insertJourneyStep(ctx, tx, id, StageWanted, now.UTC().Format(time.RFC3339), want, source); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE book_journeys SET origin = ? WHERE id = ?", origin, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ManualReads(ctx context.Context, reader string) (map[int]time.Time, error) {
	if reader == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT book_id, read_at FROM series_read WHERE reader = ?", reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int]time.Time)
	for rows.Next() {
		var id int
		var at sql.NullInt64
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		var readAt time.Time
		if at.Valid {
			readAt = time.Unix(0, at.Int64).UTC()
		}
		result[id] = readAt
	}
	return result, rows.Err()
}

func (s *Store) MarkRead(ctx context.Context, reader string, seriesID, bookID int, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO series_read (reader, book_id, read_at)
		SELECT ?, ?, ? FROM followed_series WHERE id = ?
		ON CONFLICT DO NOTHING
	`, reader, bookID, now.UnixNano(), seriesID)
	return err
}

func (s *Store) MarkUnread(ctx context.Context, reader string, seriesID, bookID int) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM series_read
		WHERE reader = ? AND book_id = ?
		  AND EXISTS (SELECT 1 FROM followed_series WHERE id = ?)
	`, reader, bookID, seriesID)
	return err
}
