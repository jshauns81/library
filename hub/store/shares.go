package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// What Sharing keeps: where each Service holds each copy, the Share
// libraries the hub made in Grimmory, what is Shared with whom, what each
// Reader asked for and which Series each Reader follows.

// The kinds of a share, and why it was given.
const (
	ShareBook         = "book"
	ShareSeries       = "series"
	ShareWholeLibrary = "library"
	ShareAll          = "all"

	ShareByAdmin = "admin"
	ShareAsked   = "asked"
)

// LibraryCopy is one copy as its Service files it: the library it is in,
// the folder that holds it and, for an ebook, its file. Tags are the ones
// Audiobookshelf keeps on it.
type LibraryCopy struct {
	Source, ItemID, Library, Folder, File string
	Tags                                  []string
	// Title and Author are what the Service calls the copy.
	Title, Author string
	// Explicit is Audiobookshelf's mark on an audiobook. Such a copy is
	// never here for a young Reader.
	Explicit bool
	// FirstSeen is when the hub first listed the copy. The zero time is a
	// copy the hub knew before it kept the time, or one in the first
	// listing its Service ever gave: the household held it before any ask.
	// The store sets it; a caller's value is not kept.
	FirstSeen time.Time
}

// ReplaceLibraryCopies keeps what one Service lists now, in place of what
// it listed before. When each copy was first listed is kept apart and never
// forgotten: a copy that drops out of one listing is not new in the next.
func (s *Store) ReplaceLibraryCopies(ctx context.Context, source string, copies []LibraryCopy, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Everything in the first listing a Service ever gives was the
	// household's before the hub looked.
	first := timeUnix(at)
	var listed int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM library_sources WHERE source = ?", source).Scan(&listed); err != nil {
		return err
	}
	if listed == 0 {
		first = 0
		if _, err := tx.ExecContext(ctx, "INSERT INTO library_sources (source, listed_at) VALUES (?, ?)", source, timeUnix(at)); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM library_copies WHERE source = ?", source); err != nil {
		return err
	}
	for _, copy := range copies {
		tags := copy.Tags
		if tags == nil {
			tags = []string{}
		}
		packed, err := json.Marshal(tags)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO library_copies (source, item_id, library, folder, file, tags, seen_at, title, author, explicit) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(source, item_id) DO NOTHING
		`, source, copy.ItemID, copy.Library, copy.Folder, copy.File, string(packed), timeUnix(at), copy.Title, copy.Author, copy.Explicit); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO library_copies_seen (source, item_id, first_seen) VALUES (?, ?, ?) ON CONFLICT DO NOTHING",
			source, copy.ItemID, first); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LibraryCopies returns every copy the Services listed at the last sharing pass.
func (s *Store) LibraryCopies(ctx context.Context) ([]LibraryCopy, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.source, c.item_id, c.library, c.folder, c.file, c.tags, c.title, c.author, c.explicit, coalesce(n.first_seen, 0)
		FROM library_copies c LEFT JOIN library_copies_seen n ON n.source = c.source AND n.item_id = c.item_id ORDER BY c.source, c.item_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var copies []LibraryCopy
	for rows.Next() {
		var copy LibraryCopy
		var tags string
		var first int64
		if err := rows.Scan(&copy.Source, &copy.ItemID, &copy.Library, &copy.Folder, &copy.File, &tags, &copy.Title, &copy.Author, &copy.Explicit, &first); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(tags), &copy.Tags); err != nil {
			return nil, err
		}
		copy.FirstSeen = unixTime(first)
		copies = append(copies, copy)
	}
	return copies, rows.Err()
}

// HouseholdLibraries returns the libraries an Admin marked as the
// household's, by Service and library id.
func (s *Store) HouseholdLibraries(ctx context.Context) (map[[2]string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT source, library FROM household_libraries")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	marked := make(map[[2]string]bool)
	for rows.Next() {
		var key [2]string
		if err := rows.Scan(&key[0], &key[1]); err != nil {
			return nil, err
		}
		marked[key] = true
	}
	return marked, rows.Err()
}

// MarkHousehold marks a library as the household's, or takes the mark away.
func (s *Store) MarkHousehold(ctx context.Context, source, library string, household bool, by string, at time.Time) error {
	if !household {
		_, err := s.db.ExecContext(ctx, "DELETE FROM household_libraries WHERE source = ? AND library = ?", source, library)
		return err
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO household_libraries (source, library, marked_by, marked_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING",
		source, library, by, timeUnix(at))
	return err
}

// AssignedLibraries returns the libraries of one Service the hub itself
// assigned to each Reader.
func (s *Store) AssignedLibraries(ctx context.Context, source string) (map[string]map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT reader, library FROM assigned_libraries WHERE source = ?", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	assigned := make(map[string]map[string]bool)
	for rows.Next() {
		var reader, library string
		if err := rows.Scan(&reader, &library); err != nil {
			return nil, err
		}
		if assigned[reader] == nil {
			assigned[reader] = make(map[string]bool)
		}
		assigned[reader][library] = true
	}
	return assigned, rows.Err()
}

// SetAssignedLibraries keeps the libraries of one Service the hub assigned
// to a Reader, in place of the ones it kept before.
func (s *Store) SetAssignedLibraries(ctx context.Context, reader, source string, libraries []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM assigned_libraries WHERE reader = ? AND source = ?", reader, source); err != nil {
		return err
	}
	for _, library := range libraries {
		if _, err := tx.ExecContext(ctx, "INSERT INTO assigned_libraries (reader, source, library) VALUES (?, ?, ?) ON CONFLICT DO NOTHING", reader, source, library); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ShareLibrary is a Grimmory library the hub made of one Book's or one
// Series' folder inside the household library named by Parent (ADR 0023).
// The hub never deletes one.
type ShareLibrary struct {
	ID                            int64
	Library, Parent, Folder, Kind string
	SeriesID                      int
	CreatedAt, ScannedAt          time.Time
}

// ShareLibraries returns every Share library the hub knows.
func (s *Store) ShareLibraries(ctx context.Context) ([]ShareLibrary, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, library, parent, folder, kind, series_id, created_at, scanned_at FROM share_libraries ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var libraries []ShareLibrary
	for rows.Next() {
		var l ShareLibrary
		var created, scanned int64
		if err := rows.Scan(&l.ID, &l.Library, &l.Parent, &l.Folder, &l.Kind, &l.SeriesID, &created, &scanned); err != nil {
			return nil, err
		}
		l.CreatedAt, l.ScannedAt = unixTime(created), unixTime(scanned)
		libraries = append(libraries, l)
	}
	return libraries, rows.Err()
}

// SaveShareLibrary keeps a Share library. A folder has one Share library:
// keeping another for the same folder changes nothing.
func (s *Store) SaveShareLibrary(ctx context.Context, l ShareLibrary) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO share_libraries (library, parent, folder, kind, series_id, created_at, scanned_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING
	`, l.Library, l.Parent, l.Folder, l.Kind, l.SeriesID, timeUnix(l.CreatedAt), timeUnix(l.ScannedAt))
	return err
}

// MarkShareLibraryScanned records when the hub last asked Grimmory to scan a Share library.
func (s *Store) MarkShareLibraryScanned(ctx context.Context, library string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE share_libraries SET scanned_at = ? WHERE library = ?", timeUnix(at), library)
	return err
}

// Share is one thing Shared with one Reader: a Book or a Series in one
// Format, a whole library of one Service, or everything.
type Share struct {
	ID                               int64
	Reader, Kind, Format             string
	BookID, SeriesID                 int
	Source, Library, GivenBy, Reason string
	// ItemID names the household's copy when a Book the hub has not tied to
	// a Hardcover Book is Shared; Source then names its Service.
	ItemID             string
	CreatedAt, EndedAt time.Time
}

const shareColumns = "id, reader, kind, format, book_id, series_id, source, library, given_by, reason, created_at, ended_at, item_id"

func scanShare(row interface{ Scan(...any) error }) (Share, error) {
	var share Share
	var created, ended int64
	err := row.Scan(&share.ID, &share.Reader, &share.Kind, &share.Format, &share.BookID, &share.SeriesID, &share.Source,
		&share.Library, &share.GivenBy, &share.Reason, &created, &ended, &share.ItemID)
	share.CreatedAt, share.EndedAt = unixTime(created), unixTime(ended)
	return share, err
}

// AddShare keeps a share and returns its id. The same thing is Shared with
// a Reader once: asking again returns the share that stands and reports
// false.
func (s *Store) AddShare(ctx context.Context, share Share) (id int64, added bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM shares WHERE reader = ? AND kind = ? AND format = ? AND book_id = ? AND series_id = ? AND source = ? AND library = ? AND item_id = ? AND ended_at = 0
	`, share.Reader, share.Kind, share.Format, share.BookID, share.SeriesID, share.Source, share.Library, share.ItemID).Scan(&id)
	if err == nil {
		return id, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO shares (reader, kind, format, book_id, series_id, source, library, given_by, reason, created_at, item_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, share.Reader, share.Kind, share.Format, share.BookID, share.SeriesID, share.Source, share.Library, share.GivenBy, share.Reason, timeUnix(share.CreatedAt), share.ItemID)
	if err != nil {
		return 0, false, err
	}
	if id, err = result.LastInsertId(); err != nil {
		return 0, false, err
	}
	return id, true, tx.Commit()
}

// GetShare returns one share, or ErrNotFound.
func (s *Store) GetShare(ctx context.Context, id int64) (Share, error) {
	return scanShare(s.db.QueryRowContext(ctx, "SELECT "+shareColumns+" FROM shares WHERE id = ?", id))
}

// Shares returns every share that stands, and every ended one the Services
// have not been told about yet.
func (s *Store) Shares(ctx context.Context) ([]Share, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+shareColumns+` FROM shares WHERE ended_at = 0
		OR EXISTS (SELECT 1 FROM share_items i WHERE i.share_id = shares.id AND i.state != ?) ORDER BY id`, ShareItemRemoved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var shares []Share
	for rows.Next() {
		share, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		shares = append(shares, share)
	}
	return shares, rows.Err()
}

// EndShare stops a share. It reports false when the share had ended already or is not there.
func (s *Store) EndShare(ctx context.Context, id int64, at time.Time) (bool, error) {
	result, err := s.db.ExecContext(ctx, "UPDATE shares SET ended_at = ? WHERE id = ? AND ended_at = 0", max(timeUnix(at), 1), id)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

// ShareItem is one household copy within a share, and the record the Reader
// opens for it once the Service has applied the share.
type ShareItem struct {
	ShareID                                   int64
	Source, ItemID, ReaderItem, State, Detail string
	UpdatedAt                                 time.Time
}

// ShareItems returns the copies of every share Shares returns.
func (s *Store) ShareItems(ctx context.Context) ([]ShareItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT i.share_id, i.source, i.item_id, i.reader_item, i.state, i.detail, i.updated_at FROM share_items i JOIN shares s ON s.id = i.share_id
		WHERE s.ended_at = 0 OR i.state != ? ORDER BY i.share_id, i.source, i.item_id
	`, ShareItemRemoved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []ShareItem
	for rows.Next() {
		var item ShareItem
		var updated int64
		if err := rows.Scan(&item.ShareID, &item.Source, &item.ItemID, &item.ReaderItem, &item.State, &item.Detail, &updated); err != nil {
			return nil, err
		}
		item.UpdatedAt = unixTime(updated)
		items = append(items, item)
	}
	return items, rows.Err()
}

// SaveShareItem keeps the state of one copy within a share.
func (s *Store) SaveShareItem(ctx context.Context, item ShareItem) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO share_items (share_id, source, item_id, reader_item, state, detail, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(share_id, source, item_id) DO UPDATE SET
			reader_item = excluded.reader_item, state = excluded.state, detail = excluded.detail, updated_at = excluded.updated_at
	`, item.ShareID, item.Source, item.ItemID, item.ReaderItem, item.State, item.Detail, timeUnix(item.UpdatedAt))
	return err
}

// ReaderCopies returns the copies that are here for one Reader, by Service
// and id: every copy in their Personal library in each Service, and every
// household copy of a share that stands and that its Service has applied,
// with the record the Reader opens for it.
func (s *Store) ReaderCopies(ctx context.Context, reader, absLibrary, grimmoryLibrary string) (map[[2]string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT source, item_id FROM library_copies WHERE (source = 'abs' AND library = ? AND library != '') OR (source = 'grimmory' AND library = ? AND library != '')
		UNION
		SELECT i.source, i.item_id FROM share_items i JOIN shares s ON s.id = i.share_id WHERE s.reader = ? AND s.ended_at = 0 AND i.state = ?
		UNION
		SELECT i.source, i.reader_item FROM share_items i JOIN shares s ON s.id = i.share_id WHERE s.reader = ? AND s.ended_at = 0 AND i.state = ? AND i.reader_item != ''
	`, absLibrary, grimmoryLibrary, reader, ShareItemApplied, reader, ShareItemApplied)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	here := make(map[[2]string]bool)
	for rows.Next() {
		var key [2]string
		if err := rows.Scan(&key[0], &key[1]); err != nil {
			return nil, err
		}
		here[key] = true
	}
	return here, rows.Err()
}

// StandingCopy is a copy that stands on a Reader's bookcase whether or not
// they have opened it. ReaderItem is the record the Reader opens: Grimmory's
// second record of a Shared ebook, or the copy itself.
type StandingCopy struct {
	LibraryCopy
	ReaderItem string
}

// ReaderStanding returns the copies that are a Reader's by name: the ones in
// their Personal library, and each Book or Series Shared with them. A whole
// library or everything Shared with them is not listed, as the bookcase
// never lists a whole library.
func (s *Store) ReaderStanding(ctx context.Context, reader, absLibrary, grimmoryLibrary string) ([]StandingCopy, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT c.source, c.item_id, c.library, c.title, c.author, c.item_id FROM library_copies c
		WHERE (c.source = 'abs' AND c.library = ? AND c.library != '') OR (c.source = 'grimmory' AND c.library = ? AND c.library != '')
		UNION
		SELECT c.source, c.item_id, c.library, c.title, c.author, CASE WHEN i.reader_item != '' THEN i.reader_item ELSE c.item_id END
		FROM share_items i JOIN shares s ON s.id = i.share_id JOIN library_copies c ON c.source = i.source AND c.item_id = i.item_id
		WHERE s.reader = ? AND s.ended_at = 0 AND i.state = ? AND s.kind IN (?, ?)
		ORDER BY 4, 1, 2
	`, absLibrary, grimmoryLibrary, reader, ShareItemApplied, ShareBook, ShareSeries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var copies []StandingCopy
	seen := make(map[[2]string]bool)
	for rows.Next() {
		var copy StandingCopy
		if err := rows.Scan(&copy.Source, &copy.ItemID, &copy.Library, &copy.Title, &copy.Author, &copy.ReaderItem); err != nil {
			return nil, err
		}
		if key := [2]string{copy.Source, copy.ItemID}; !seen[key] {
			seen[key] = true
			copies = append(copies, copy)
		}
	}
	return copies, rows.Err()
}

// BookAsk is a Book a Reader asked for. EbookAt and AudioAt say when each
// Format was Shared with them; the zero time means not yet.
type BookAsk struct {
	ID                        int64
	Reader                    string
	BookID, SeriesID          int
	AskedAt, EbookAt, AudioAt time.Time
}

// AddBookAsk records that a Reader asked for a Book. Asking twice is one record.
func (s *Store) AddBookAsk(ctx context.Context, ask BookAsk) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO book_asks (reader, book_id, series_id, asked_at) VALUES (?, ?, ?, ?) ON CONFLICT(reader, book_id) DO NOTHING
	`, ask.Reader, ask.BookID, ask.SeriesID, timeUnix(ask.AskedAt))
	return err
}

func (s *Store) bookAsks(ctx context.Context, where string, args ...any) ([]BookAsk, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, reader, book_id, series_id, asked_at, ebook_at, audio_at FROM book_asks WHERE "+where+" ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var asks []BookAsk
	for rows.Next() {
		var ask BookAsk
		var asked, ebook, audio int64
		if err := rows.Scan(&ask.ID, &ask.Reader, &ask.BookID, &ask.SeriesID, &asked, &ebook, &audio); err != nil {
			return nil, err
		}
		ask.AskedAt, ask.EbookAt, ask.AudioAt = unixTime(asked), unixTime(ebook), unixTime(audio)
		asks = append(asks, ask)
	}
	return asks, rows.Err()
}

// OpenBookAsks returns the Books asked for that still lack a Format.
func (s *Store) OpenBookAsks(ctx context.Context) ([]BookAsk, error) {
	return s.bookAsks(ctx, "ebook_at = 0 OR audio_at = 0")
}

// BookAsksBy returns the Books one Reader asked for.
func (s *Store) BookAsksBy(ctx context.Context, reader string) ([]BookAsk, error) {
	return s.bookAsks(ctx, "reader = ?", reader)
}

// CountBookAsks counts the Books one Reader asked for that still lack a
// Format, and the ones they asked for since a time.
func (s *Store) CountBookAsks(ctx context.Context, reader string, since time.Time) (open, recent int, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT coalesce(sum(ebook_at = 0 OR audio_at = 0), 0), coalesce(sum(asked_at >= ?), 0) FROM book_asks WHERE reader = ?
	`, timeUnix(since), reader).Scan(&open, &recent)
	return open, recent, err
}

// StampBookAsk records that a Format of an asked Book was Shared with its Reader.
func (s *Store) StampBookAsk(ctx context.Context, id int64, format string, at time.Time) error {
	column := "ebook_at"
	if format == "audiobook" {
		column = "audio_at"
	}
	_, err := s.db.ExecContext(ctx, "UPDATE book_asks SET "+column+" = ? WHERE id = ? AND "+column+" = 0", max(timeUnix(at), 1), id)
	return err
}

// FollowAsReader records that a Reader follows a Series on their own
// bookcase. The household's Followed series stay the set the hub matches.
func (s *Store) FollowAsReader(ctx context.Context, reader string, seriesID int, at time.Time) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO reader_follows (reader, series_id, at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING", reader, seriesID, timeUnix(at))
	return err
}

// ReaderFollows returns the Series one Reader follows.
func (s *Store) ReaderFollows(ctx context.Context, reader string) (map[int]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT series_id FROM reader_follows WHERE reader = ?", reader)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	follows := make(map[int]bool)
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		follows[id] = true
	}
	return follows, rows.Err()
}
