package store

import (
	"context"
	"time"
)

// ReaderCredential is what the hub keeps so it can act as one Reader in one
// Service. Sealed is opaque here: the app seals and opens it.
type ReaderCredential struct {
	Reader, Service, Account, KeyID string
	Sealed                          []byte
	CreatedAt, CheckedAt            time.Time
}

const credentialColumns = "reader, service, account, key_id, sealed, created_at, checked_at"

func scanCredential(row interface{ Scan(...any) error }) (ReaderCredential, error) {
	var c ReaderCredential
	var created, checked int64
	if err := row.Scan(&c.Reader, &c.Service, &c.Account, &c.KeyID, &c.Sealed, &created, &checked); err != nil {
		return ReaderCredential{}, err
	}
	c.CreatedAt, c.CheckedAt = time.Unix(created, 0).UTC(), time.Unix(checked, 0).UTC()
	return c, nil
}

// ReaderCredential returns one Reader's credential for a Service, or ErrNotFound.
func (s *Store) ReaderCredential(ctx context.Context, reader, service string) (ReaderCredential, error) {
	return scanCredential(s.db.QueryRowContext(ctx,
		"SELECT "+credentialColumns+" FROM reader_credentials WHERE reader = ? AND service = ?", reader, service))
}

// SaveReaderCredential keeps a credential, replacing the Reader's earlier one for the Service.
func (s *Store) SaveReaderCredential(ctx context.Context, c ReaderCredential) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO reader_credentials (`+credentialColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(reader, service) DO UPDATE SET
			account = excluded.account, key_id = excluded.key_id, sealed = excluded.sealed,
			created_at = excluded.created_at, checked_at = excluded.checked_at
	`, c.Reader, c.Service, c.Account, c.KeyID, c.Sealed, c.CreatedAt.Unix(), c.CheckedAt.Unix())
	return err
}

func (s *Store) DeleteReaderCredential(ctx context.Context, reader, service string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM reader_credentials WHERE reader = ? AND service = ?", reader, service)
	return err
}

// ReaderCredentials returns every Reader's credential for a Service, by Reader.
func (s *Store) ReaderCredentials(ctx context.Context, service string) ([]ReaderCredential, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+credentialColumns+" FROM reader_credentials WHERE service = ? ORDER BY reader", service)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []ReaderCredential
	for rows.Next() {
		c, err := scanCredential(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, c)
	}
	return all, rows.Err()
}
