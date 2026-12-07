// Package store owns the Hub SQLite database and its transactions.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	_ "modernc.org/sqlite"
)

const Timeout = 5 * time.Second

var ErrNotFound = sql.ErrNoRows

var migrations = []string{`
	CREATE TABLE adapter_snapshots (
		adapter TEXT PRIMARY KEY,
		source TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		payload TEXT NOT NULL
	);
	-- kind stores the Format (ebook or audiobook). The column name is kept for existing databases.
	CREATE TABLE book_journeys (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL,
		title TEXT NOT NULL,
		stage TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		arrived_at TEXT,
		details TEXT NOT NULL DEFAULT '{}'
	);
	CREATE INDEX book_journeys_arrived ON book_journeys(arrived_at);
`, `
	CREATE TABLE series_cache (
		id INTEGER PRIMARY KEY,
		fetched_at INTEGER NOT NULL,
		payload TEXT NOT NULL
	);
	CREATE TABLE followed_series (
		id INTEGER PRIMARY KEY
	);
	CREATE TABLE series_matches (
		book_id INTEGER NOT NULL,
		source TEXT NOT NULL,
		item_id TEXT NOT NULL,
		ebook TEXT NOT NULL,
		audiobook TEXT NOT NULL,
		provenance TEXT NOT NULL,
		PRIMARY KEY (source, book_id, item_id)
	);
	CREATE TABLE series_match_sources (
		source TEXT PRIMARY KEY,
		fingerprint TEXT NOT NULL
	);
	CREATE TABLE series_read (
		reader TEXT NOT NULL,
		book_id INTEGER NOT NULL,
		PRIMARY KEY (reader, book_id)
	);
`, `
	ALTER TABLE book_journeys ADD COLUMN source TEXT NOT NULL DEFAULT '';
	ALTER TABLE book_journeys ADD COLUMN book_key TEXT NOT NULL DEFAULT '';
	ALTER TABLE book_journeys ADD COLUMN failed INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE book_journeys ADD COLUMN hidden_at TEXT;
	CREATE INDEX book_journeys_book ON book_journeys(source, book_key);
	CREATE TABLE book_journey_stages (
		seq INTEGER PRIMARY KEY,
		journey_id TEXT NOT NULL REFERENCES book_journeys(id) ON DELETE CASCADE,
		stage TEXT NOT NULL,
		observed_at TEXT NOT NULL
	);
	CREATE INDEX book_journey_stages_journey ON book_journey_stages(journey_id);
	CREATE TABLE book_journey_links (
		journey_id TEXT NOT NULL REFERENCES book_journeys(id) ON DELETE CASCADE,
		source TEXT NOT NULL,
		item_id TEXT NOT NULL,
		ebook INTEGER NOT NULL,
		audiobook INTEGER NOT NULL,
		PRIMARY KEY (journey_id, source, item_id)
	);
	CREATE TABLE series_match_issues (
		book_id INTEGER NOT NULL,
		source TEXT NOT NULL,
		reason TEXT NOT NULL,
		PRIMARY KEY (book_id, source, reason)
	);
`, `
	ALTER TABLE series_read ADD COLUMN read_at INTEGER;
	CREATE TABLE confirmed_matches (
		source TEXT NOT NULL,
		item_id TEXT NOT NULL,
		book_id INTEGER NOT NULL,
		reader TEXT NOT NULL,
		answered_at INTEGER NOT NULL,
		copy_title TEXT NOT NULL,
		provenance TEXT NOT NULL,
		PRIMARY KEY (source, item_id)
	);
	CREATE TABLE rejected_pairings (
		source TEXT NOT NULL,
		item_id TEXT NOT NULL,
		book_id INTEGER NOT NULL,
		reader TEXT NOT NULL,
		answered_at INTEGER NOT NULL,
		copy_title TEXT NOT NULL,
		provenance TEXT NOT NULL,
		PRIMARY KEY (source, item_id, book_id)
	);
	CREATE TABLE match_proposals (
		source TEXT NOT NULL,
		item_id TEXT NOT NULL,
		book_id INTEGER NOT NULL,
		title TEXT NOT NULL,
		author TEXT NOT NULL,
		ebook TEXT NOT NULL,
		audiobook TEXT NOT NULL,
		provenance TEXT NOT NULL,
		PRIMARY KEY (source, item_id, book_id)
	);
	CREATE TABLE reading_lookups (
		identity TEXT PRIMARY KEY,
		fetched_at INTEGER NOT NULL,
		payload TEXT NOT NULL
	);
	CREATE TABLE reading_books (
		id INTEGER PRIMARY KEY,
		payload TEXT NOT NULL
	);
	CREATE TABLE bridge_positions (
		source TEXT NOT NULL,
		reader TEXT NOT NULL,
		item_id TEXT NOT NULL,
		fraction REAL NOT NULL,
		changed_at INTEGER NOT NULL,
		started_at INTEGER NOT NULL,
		PRIMARY KEY (source, reader, item_id)
	);
	CREATE TABLE owned_format_changes (
		book_id INTEGER NOT NULL,
		format TEXT NOT NULL,
		owned_at INTEGER NOT NULL,
		PRIMARY KEY (book_id, format)
	);
	INSERT INTO owned_format_changes
		SELECT book_id, 'ebook', 0 FROM series_matches WHERE ebook = 'owned'
		UNION SELECT book_id, 'audiobook', 0 FROM series_matches WHERE audiobook = 'owned';
	CREATE TABLE ownership_baseline (
		source TEXT NOT NULL,
		book_id INTEGER NOT NULL,
		PRIMARY KEY (source, book_id)
	);
	CREATE TABLE auto_followed_books (book_id INTEGER PRIMARY KEY);
	CREATE TABLE reader_arrivals (
		reader TEXT NOT NULL,
		book_id INTEGER NOT NULL,
		format TEXT NOT NULL,
		owned_at INTEGER NOT NULL,
		PRIMARY KEY (reader, book_id, format)
	);
`, `
	ALTER TABLE match_proposals ADD COLUMN model_key TEXT NOT NULL DEFAULT '';
	ALTER TABLE match_proposals ADD COLUMN preferred INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE model_embeddings (
		model TEXT NOT NULL,
		text_hash TEXT NOT NULL,
		vector TEXT NOT NULL,
		PRIMARY KEY (model, text_hash)
	);
	CREATE TABLE model_answers (
		candidate_hash TEXT PRIMARY KEY,
		result TEXT NOT NULL
	);
	CREATE TABLE model_proposals (
		key TEXT PRIMARY KEY,
		source TEXT NOT NULL,
		item_id TEXT NOT NULL,
		model TEXT NOT NULL,
		embed_model TEXT NOT NULL,
		evidence TEXT NOT NULL,
		queued_at INTEGER NOT NULL,
		active INTEGER NOT NULL,
		assessed_at INTEGER,
		result TEXT
	);
	CREATE INDEX model_proposals_queue ON model_proposals (model, embed_model, active, assessed_at, queued_at);
	CREATE INDEX model_proposals_copy ON model_proposals (source, item_id, active);
	CREATE TABLE model_proposal_events (
		id INTEGER PRIMARY KEY,
		proposal_key TEXT NOT NULL REFERENCES model_proposals(key),
		outcome TEXT NOT NULL,
		book_id INTEGER NOT NULL DEFAULT 0,
		reader TEXT NOT NULL DEFAULT '',
		at INTEGER NOT NULL
	);
	CREATE INDEX model_proposal_event_key ON model_proposal_events (proposal_key, outcome, book_id);
	CREATE TABLE model_match_undos (
		source TEXT NOT NULL,
		item_id TEXT NOT NULL,
		book_id INTEGER NOT NULL,
		PRIMARY KEY (source, item_id, book_id)
	);
	CREATE TABLE model_host (
		config_key TEXT PRIMARY KEY,
		unavailable_since INTEGER,
		checked_at INTEGER NOT NULL
	);
`, `
	-- Series cached before 0.14.0 lack the Weave's Series memberships; mark them due for refresh.
	UPDATE series_cache SET fetched_at = 0;
`, `
	-- The Keeper's reason for giving up on a Journey. It outlives the failed flag, which each poll rewrites.
	ALTER TABLE book_journeys ADD COLUMN failed_reason TEXT NOT NULL DEFAULT '';
	-- One row for each action the Keeper decided on for one Format of one Book.
	CREATE TABLE keeper_decisions (
		source TEXT NOT NULL,
		book_id TEXT NOT NULL,
		format TEXT NOT NULL,
		action TEXT NOT NULL,
		title TEXT NOT NULL,
		reason TEXT NOT NULL,
		mode TEXT NOT NULL,
		outcome TEXT NOT NULL,
		detail TEXT NOT NULL DEFAULT '',
		attempts INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (source, book_id, format, action)
	);
`, `
	-- Who asked for the Journey's current acquisition: 'want_this', 'keeper', or empty for LazyLibrarian itself.
	ALTER TABLE book_journeys ADD COLUMN origin TEXT NOT NULL DEFAULT '';
`, `
	-- The spine colours read from a kept cover, by the cover's id. Both are empty for a cover that gave none.
	-- rule names the version of the rule that read them.
	CREATE TABLE cover_jackets (
		id TEXT PRIMARY KEY,
		ground TEXT NOT NULL,
		lettering TEXT NOT NULL,
		rule INTEGER NOT NULL
	);
`, `
	-- What the hub keeps to act as one Reader in one Service. sealed is encrypted with a key from the
	-- stack environment; reader is the lowercased sign-on username and account the Service's own id.
	CREATE TABLE reader_credentials (
		reader TEXT NOT NULL,
		service TEXT NOT NULL,
		account TEXT NOT NULL,
		key_id TEXT NOT NULL DEFAULT '',
		sealed BLOB NOT NULL,
		created_at INTEGER NOT NULL,
		checked_at INTEGER NOT NULL,
		PRIMARY KEY (reader, service)
	);
`}

const LazyLibrarianID = "lazylibrarian"

type Store struct{ db *sql.DB }

func Open(ctx context.Context, path string) (*Store, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Create the database with private permissions before SQLite creates its sidecars.
	f, err := os.OpenFile(absolute, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		if err := f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}

	pragmas := url.Values{"_pragma": {"busy_timeout(4000)", "journal_mode(WAL)", "foreign_keys(ON)"}}
	dsn := url.URL{Scheme: "file", Path: absolute, RawQuery: pragmas.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

func migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(migrations) {
		return errors.New("snapshot database schema is newer than this hub")
	}
	for i := version; i < len(migrations); i++ {
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) SaveSnapshot(ctx context.Context, id, source string, data adapters.Data, at time.Time) error {
	return saveSnapshot(ctx, s.db, id, source, data, at)
}

func saveSnapshot(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id, source string, data adapters.Data, at time.Time) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO adapter_snapshots(adapter, source, updated_at, payload) VALUES (?, ?, ?, ?)
		ON CONFLICT(adapter) DO UPDATE SET
			source=excluded.source, updated_at=excluded.updated_at, payload=excluded.payload
	`, id, source, at.Format(time.RFC3339Nano), string(payload))
	return err
}

func (s *Store) LoadSnapshot(ctx context.Context, id, source string) (adapters.Data, time.Time, error) {
	var updatedAt, payload string
	err := s.db.QueryRowContext(ctx, `
		SELECT updated_at, payload FROM adapter_snapshots WHERE adapter = ? AND source = ?
	`, id, source).Scan(&updatedAt, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return adapters.Data{}, time.Time{}, nil
	}
	if err != nil {
		return adapters.Data{}, time.Time{}, err
	}
	var data adapters.Data
	if err := json.Unmarshal([]byte(payload), &data); err != nil {
		return adapters.Data{}, time.Time{}, err
	}
	when, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return adapters.Data{}, time.Time{}, err
	}
	return data, when, nil
}
