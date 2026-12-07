package store

import "context"

// The states of one copy within a share, as share_items keeps them.
const (
	ShareItemPending = "pending"
	ShareItemApplied = "applied"
	ShareItemFailed  = "failed"
	ShareItemRemoved = "removed"
)

// ReaderItem returns the record a Reader opens for a household copy that is
// Shared with them: Grimmory's second record of the file, or the same id
// where the Service keeps one record. It answers ErrNotFound unless a share
// that has not ended holds the copy and the Service has applied it.
func (s *Store) ReaderItem(ctx context.Context, reader, source, item string) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `
		SELECT i.reader_item FROM share_items i JOIN shares s ON s.id = i.share_id
		WHERE s.reader = ? AND s.ended_at = 0 AND i.source = ? AND i.item_id = ? AND i.state = ? AND i.reader_item != ''
		ORDER BY i.share_id LIMIT 1
	`, reader, source, item, ShareItemApplied).Scan(&id)
	return id, err
}
