package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
)

type ModelProposal struct {
	Key        string          `json:"id"`
	Source     string          `json:"service"`
	ItemID     string          `json:"copy_id"`
	Model      string          `json:"model"`
	EmbedModel string          `json:"embedding_model"`
	Evidence   json.RawMessage `json:"evidence"`
	QueuedAt   time.Time       `json:"queued_at"`
	AssessedAt *time.Time      `json:"assessed_at,omitempty"`
	Result     *ModelResult    `json:"result,omitempty"`
	Events     []ProposalEvent `json:"events"`
}

type ModelResult struct {
	Status     string                 `json:"status"`
	Shortlist  []int                  `json:"shortlist,omitempty"`
	BookID     int                    `json:"book_id,omitempty"`
	Answer     *adapters.OllamaAnswer `json:"answer,omitempty"`
	HardChecks *ModelChecks           `json:"hard_evidence,omitempty"`
}

type ModelChecks struct {
	Author      bool `json:"author_agrees"`
	Position    bool `json:"position_agrees"`
	Length      bool `json:"length_agrees"`
	Identifiers bool `json:"identifiers_compatible"`
}

type ProposalEvent struct {
	Outcome string    `json:"outcome"`
	BookID  int       `json:"book_id,omitempty"`
	Reader  string    `json:"answered_by,omitempty"`
	At      time.Time `json:"at"`
}

type ModelEvaluation struct {
	Proposal ModelProposal
	Outcome  string
	Pending  bool
	BookID   int
}

const modelSelect = `SELECT key, source, item_id, model, embed_model, evidence, queued_at, assessed_at, result FROM model_proposals`

func scanModelProposal(row interface{ Scan(...any) error }) (ModelProposal, error) {
	var p ModelProposal
	var evidence string
	var queued int64
	var assessed sql.NullInt64
	var result sql.NullString
	if err := row.Scan(&p.Key, &p.Source, &p.ItemID, &p.Model, &p.EmbedModel, &evidence, &queued, &assessed, &result); err != nil {
		return p, err
	}
	p.QueuedAt = time.Unix(queued, 0).UTC()
	p.Evidence = json.RawMessage(evidence)
	p.Events = []ProposalEvent{}
	if assessed.Valid {
		at := time.Unix(assessed.Int64, 0).UTC()
		p.AssessedAt = &at
	}
	if result.Valid {
		return p, json.Unmarshal([]byte(result.String), &p.Result)
	}
	return p, nil
}

func (s *Store) ModelProposal(ctx context.Context, key string) (ModelProposal, error) {
	return scanModelProposal(s.db.QueryRowContext(ctx, modelSelect+" WHERE key = ?", key))
}

func (s *Store) NextModelProposal(ctx context.Context, model, embedModel string) (ModelProposal, error) {
	return scanModelProposal(s.db.QueryRowContext(ctx, modelSelect+`
		WHERE active = 1 AND assessed_at IS NULL AND model = ? AND embed_model = ?
		ORDER BY queued_at, key LIMIT 1`, model, embedModel))
}

func (s *Store) CompleteModelProposal(ctx context.Context, key string, result ModelResult, now time.Time) error {
	payload, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE model_proposals SET result = ?, assessed_at = ?
		WHERE key = ? AND assessed_at IS NULL`, string(payload), now.Unix(), key)
	return err
}

func (s *Store) ReleaseUnavailableProposals(ctx context.Context, model, embedModel string, now time.Time) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE model_proposals
		SET result = '{"status":"unavailable"}', assessed_at = ?
		WHERE active = 1 AND assessed_at IS NULL AND model = ? AND embed_model = ?`, now.Unix(), model, embedModel)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

type ModelHealth struct {
	CheckedAt, UnavailableSince time.Time
}

func (s *Store) ModelHealth(ctx context.Context, key string) (ModelHealth, error) {
	var checked int64
	var since sql.NullInt64
	err := s.db.QueryRowContext(ctx, "SELECT checked_at, unavailable_since FROM model_host WHERE config_key = ?", key).Scan(&checked, &since)
	if errors.Is(err, ErrNotFound) {
		return ModelHealth{}, nil
	}
	if err != nil {
		return ModelHealth{}, err
	}
	h := ModelHealth{CheckedAt: time.Unix(checked, 0).UTC()}
	if since.Valid {
		h.UnavailableSince = time.Unix(since.Int64, 0).UTC()
	}
	return h, nil
}

func (s *Store) RecordModelHealth(ctx context.Context, key string, now time.Time, available bool) (ModelHealth, error) {
	var since any
	if !available {
		since = now.Unix()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO model_host (config_key, checked_at, unavailable_since) VALUES (?, ?, ?)
		ON CONFLICT(config_key) DO UPDATE SET checked_at = excluded.checked_at,
			unavailable_since = CASE WHEN excluded.unavailable_since IS NULL THEN NULL
				ELSE COALESCE(model_host.unavailable_since, excluded.unavailable_since) END`, key, now.Unix(), since)
	if err != nil {
		return ModelHealth{}, err
	}
	return s.ModelHealth(ctx, key)
}

func (s *Store) Embedding(ctx context.Context, model, hash string) ([]float64, error) {
	var payload string
	if err := s.db.QueryRowContext(ctx, "SELECT vector FROM model_embeddings WHERE model = ? AND text_hash = ?", model, hash).Scan(&payload); err != nil {
		return nil, err
	}
	var vector []float64
	return vector, json.Unmarshal([]byte(payload), &vector)
}

func (s *Store) SaveEmbeddings(ctx context.Context, model string, vectors map[string][]float64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for hash, vector := range vectors {
		payload, err := json.Marshal(vector)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO model_embeddings VALUES (?, ?, ?)
			ON CONFLICT(model, text_hash) DO UPDATE SET vector = excluded.vector`, model, hash, string(payload)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// A null answer is a cached malformed response, distinct from a missed key.
func (s *Store) CachedModelAnswer(ctx context.Context, hash string) (*adapters.OllamaAnswer, error) {
	var payload string
	if err := s.db.QueryRowContext(ctx, "SELECT result FROM model_answers WHERE candidate_hash = ?", hash).Scan(&payload); err != nil {
		return nil, err
	}
	var answer *adapters.OllamaAnswer
	return answer, json.Unmarshal([]byte(payload), &answer)
}

func (s *Store) SaveModelAnswer(ctx context.Context, hash string, answer *adapters.OllamaAnswer) error {
	payload, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT OR IGNORE INTO model_answers VALUES (?, ?)", hash, string(payload))
	return err
}

func saveModelEvaluations(ctx context.Context, tx *sql.Tx, source string, evaluations []ModelEvaluation, now time.Time) error {
	if _, err := tx.ExecContext(ctx, "UPDATE model_proposals SET active = 0 WHERE source = ? AND active = 1", source); err != nil {
		return err
	}
	for _, entry := range evaluations {
		p := entry.Proposal
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_proposals
			(key, source, item_id, model, embed_model, evidence, queued_at, active)
			VALUES (?, ?, ?, ?, ?, ?, ?, 1) ON CONFLICT(key) DO UPDATE SET active = 1`,
			p.Key, source, p.ItemID, p.Model, p.EmbedModel, string(p.Evidence), now.Unix()); err != nil {
			return err
		}
		if entry.Outcome == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO model_proposal_events (proposal_key, outcome, book_id, at)
			SELECT ?, ?, ?, ? WHERE NOT EXISTS (
				SELECT 1 FROM model_proposal_events WHERE proposal_key = ? AND outcome = ? AND book_id = ?
			)`, p.Key, entry.Outcome, entry.BookID, now.Unix(), p.Key, entry.Outcome, entry.BookID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ModelUndos(ctx context.Context, source string) (map[string]map[int]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT item_id, book_id FROM model_match_undos WHERE source = ?`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]map[int]bool)
	for rows.Next() {
		var item string
		var bookID int
		if err := rows.Scan(&item, &bookID); err != nil {
			return nil, err
		}
		if result[item] == nil {
			result[item] = make(map[int]bool)
		}
		result[item][bookID] = true
	}
	return result, rows.Err()
}

func (s *Store) UndoModelMatch(ctx context.Context, source, item string, bookID int, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM series_matches
		WHERE source = ? AND item_id = ? AND book_id = ? AND provenance = ?`, source, item, bookID, match.ModelAccepted)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO model_match_undos VALUES (?, ?, ?)", source, item, bookID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO model_proposal_events (proposal_key, outcome, book_id, at)
		SELECT e.proposal_key, 'undone', e.book_id, ? FROM model_proposal_events e
		JOIN model_proposals p ON p.key = e.proposal_key
		WHERE p.source = ? AND p.item_id = ? AND e.book_id = ? AND e.outcome = 'auto_accepted'
		ORDER BY e.id DESC LIMIT 1`, now.Unix(), source, item, bookID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ModelProposalLog(ctx context.Context) ([]ModelProposal, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, modelSelect+" ORDER BY queued_at, key")
	if err != nil {
		return nil, err
	}
	result := []ModelProposal{}
	byKey := make(map[string]int)
	for rows.Next() {
		p, err := scanModelProposal(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		byKey[p.Key] = len(result)
		result = append(result, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	events, err := tx.QueryContext(ctx, `SELECT proposal_key, outcome, book_id, reader, at
		FROM model_proposal_events ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer events.Close()
	for events.Next() {
		var key string
		var at int64
		var event ProposalEvent
		if err := events.Scan(&key, &event.Outcome, &event.BookID, &event.Reader, &at); err != nil {
			return nil, err
		}
		event.At = time.Unix(at, 0).UTC()
		i := byKey[key]
		result[i].Events = append(result[i].Events, event)
	}
	return result, events.Err()
}
