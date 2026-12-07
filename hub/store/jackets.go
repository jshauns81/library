package store

import "context"

// Jacket is the pair of colours a spine wears, read from the Book's cover.
// Both are empty when the cover gave none.
type Jacket struct{ Ground, Lettering string }

// SaveJacket keeps what one cover gave under the rule that read it.
func (s *Store) SaveJacket(ctx context.Context, id string, jacket Jacket, rule int) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO cover_jackets (id, ground, lettering, rule) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET ground = excluded.ground, lettering = excluded.lettering, rule = excluded.rule
	`, id, jacket.Ground, jacket.Lettering, rule)
	return err
}

// Jackets returns every cover read under the rule, by the cover's id. A cover
// that gave no colours is present with an empty Jacket.
func (s *Store) Jackets(ctx context.Context, rule int) (map[string]Jacket, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, ground, lettering FROM cover_jackets WHERE rule = ?", rule)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jackets := make(map[string]Jacket)
	for rows.Next() {
		var id string
		var jacket Jacket
		if err := rows.Scan(&id, &jacket.Ground, &jacket.Lettering); err != nil {
			return nil, err
		}
		jackets[id] = jacket
	}
	return jackets, rows.Err()
}
