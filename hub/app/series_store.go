package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

type cachedSeries struct {
	adapters.Series
	fetchedAt time.Time
}

func (s *snapshotDB) getSeries(ctx context.Context, id int) (cachedSeries, error) {
	var data cachedSeries
	var payload string
	var seconds int64
	err := s.db.QueryRowContext(ctx, "SELECT payload, fetched_at FROM series_cache WHERE id = ?", id).Scan(&payload, &seconds)
	if err != nil {
		return data, err
	}
	data.fetchedAt = time.Unix(seconds, 0).UTC()
	if err := json.Unmarshal([]byte(payload), &data.Series); err != nil {
		return data, err
	}
	adapters.SortReadingOrder(data.Books)
	return data, nil
}

func (s *snapshotDB) saveSeries(ctx context.Context, result adapters.Series, when time.Time) error {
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

func (s *snapshotDB) followed(ctx context.Context) ([]cachedSeries, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.payload, c.fetched_at FROM followed_series AS f
		JOIN series_cache AS c ON f.id = c.id ORDER BY f.id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []cachedSeries
	for rows.Next() {
		var data cachedSeries
		var payload string
		var seconds int64
		if err := rows.Scan(&payload, &seconds); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &data.Series); err != nil {
			return nil, err
		}
		data.fetchedAt = time.Unix(seconds, 0).UTC()
		adapters.SortReadingOrder(data.Books)
		result = append(result, data)
	}
	return result, rows.Err()
}

func (s *snapshotDB) follows(ctx context.Context, id int) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM followed_series WHERE id = ?)", id).Scan(&found)
	return found, err
}

func (s *snapshotDB) setFollowed(ctx context.Context, id int, follow bool) error {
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

func (s *snapshotDB) expireSeriesPreviews(ctx context.Context, before time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM series_cache WHERE fetched_at < ?
		AND NOT EXISTS (SELECT 1 FROM followed_series WHERE followed_series.id = series_cache.id)
	`, before.Unix())
	return err
}

func (s *snapshotDB) checkMatchSource(ctx context.Context, source, fingerprint string, legacy ...string) error {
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

type matchIssue struct {
	BookID         int
	Source, Reason string
}

func (s *snapshotDB) replaceMatchResults(ctx context.Context, source string, items []bookMatch,
	issues map[matchIssue]bool, arrivals map[string][]journeyLibraryMatch, now time.Time) error {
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
	matched := make(map[int][]bookMatch)
	for _, item := range items {
		matched[item.BookID] = append(matched[item.BookID], item)
		if _, err := stmt.ExecContext(ctx, item.BookID, source, item.ItemID, item.Ebook, item.Audiobook, item.Provenance); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM series_match_issues WHERE source = ?", source); err != nil {
		return err
	}
	for issue := range issues {
		if issue.Reason == "failed" && len(matched[issue.BookID]) != 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO series_match_issues VALUES (?, ?, ?)",
			issue.BookID, source, issue.Reason); err != nil {
			return err
		}
	}
	if source == lazyLibrarianID {
		for id, books := range matched {
			if len(books) > 1 && queueItem(books) == "" && !issues[matchIssue{id, source, "ambiguous"}] {
				if _, err := tx.ExecContext(ctx, "INSERT INTO series_match_issues VALUES (?, ?, 'ambiguous')", id, source); err != nil {
					return err
				}
			}
		}
	}
	if arrivals != nil {
		if err := recordArrivals(ctx, tx, source, arrivals, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *snapshotDB) matchIssues(ctx context.Context) ([]matchIssue, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT book_id, source, reason FROM series_match_issues ORDER BY book_id, source, reason")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var issues []matchIssue
	for rows.Next() {
		var issue matchIssue
		if err := rows.Scan(&issue.BookID, &issue.Source, &issue.Reason); err != nil {
			return nil, err
		}
		issues = append(issues, issue)
	}
	return issues, rows.Err()
}

func (s *snapshotDB) matches(ctx context.Context) (map[int][]bookMatch, error) {
	return readMatches(ctx, s.db)
}

func readMatches(ctx context.Context, db journeyQuery) (map[int][]bookMatch, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT book_id, source, item_id, ebook, audiobook, provenance FROM series_matches
		ORDER BY book_id, source, item_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := make(map[int][]bookMatch)
	for rows.Next() {
		var item bookMatch
		if err := rows.Scan(&item.BookID, &item.Source, &item.ItemID, &item.Ebook, &item.Audiobook, &item.Provenance); err != nil {
			return nil, err
		}
		matches[item.BookID] = append(matches[item.BookID], item)
	}
	return matches, rows.Err()
}

func (s *snapshotDB) recordWanted(ctx context.Context, bookID int, itemID, format string) error {
	query := "UPDATE series_matches SET ebook = 'wanted' WHERE source = ? AND book_id = ? AND item_id = ?"
	if format == "audiobook" {
		query = "UPDATE series_matches SET audiobook = 'wanted' WHERE source = ? AND book_id = ? AND item_id = ?"
	}
	_, err := s.db.ExecContext(ctx, query, lazyLibrarianID, bookID, itemID)
	return err
}

func (s *snapshotDB) manualReads(ctx context.Context, reader string) (map[int]bool, error) {
	if reader == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT book_id FROM series_read WHERE reader = ?", reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int]bool)
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result[id] = true
	}
	return result, rows.Err()
}

func (s *snapshotDB) markRead(ctx context.Context, reader string, seriesID, bookID int) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO series_read
		SELECT ?, ? FROM followed_series WHERE id = ?
		ON CONFLICT DO NOTHING
	`, reader, bookID, seriesID)
	return err
}

func (s *snapshotDB) markUnread(ctx context.Context, reader string, seriesID, bookID int) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM series_read
		WHERE reader = ? AND book_id = ?
		  AND EXISTS (SELECT 1 FROM followed_series WHERE id = ?)
	`, reader, bookID, seriesID)
	return err
}
