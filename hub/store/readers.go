package store

import (
	"context"
	"time"
)

// ReaderRecord is what the hub keeps about one Reader it sets up: who asked
// to join, how far Approve has come and which accounts and Personal libraries
// are theirs. Reader is the lowercased sign-on username.
type ReaderRecord struct {
	Reader, Name, Email, SSOID, State string
	Young                             bool
	ABSAccount, GrimmoryAccount       string
	// ABSLibrary and GrimmoryLibrary are the Reader's Personal library in each Service.
	ABSLibrary, GrimmoryLibrary string
	AskedAt, DecidedAt          time.Time
	DecidedBy                   string
}

// The states of a Reader record.
const (
	ReaderAsked     = "asked"
	ReaderApproving = "approving"
	ReaderReady     = "ready"
	ReaderDeclined  = "declined"
)

const readerColumns = "reader, name, email, sso_id, state, young, abs_account, grimmory_account, abs_library, grimmory_library, asked_at, decided_at, decided_by"

// unixTime reads a time kept in seconds, where 0 is never.
func unixTime(seconds int64) time.Time {
	if seconds == 0 {
		return time.Time{}
	}
	return time.Unix(seconds, 0).UTC()
}

// timeUnix writes a time in seconds, with 0 for the zero time.
func timeUnix(at time.Time) int64 {
	if at.IsZero() {
		return 0
	}
	return at.Unix()
}

func scanReaderRecord(row interface{ Scan(...any) error }) (ReaderRecord, error) {
	var r ReaderRecord
	var asked, decided int64
	if err := row.Scan(&r.Reader, &r.Name, &r.Email, &r.SSOID, &r.State, &r.Young, &r.ABSAccount, &r.GrimmoryAccount,
		&r.ABSLibrary, &r.GrimmoryLibrary, &asked, &decided, &r.DecidedBy); err != nil {
		return ReaderRecord{}, err
	}
	r.AskedAt, r.DecidedAt = unixTime(asked), unixTime(decided)
	return r, nil
}

// ReaderRecord returns one Reader's record, or ErrNotFound.
func (s *Store) ReaderRecord(ctx context.Context, reader string) (ReaderRecord, error) {
	return scanReaderRecord(s.db.QueryRowContext(ctx, "SELECT "+readerColumns+" FROM readers WHERE reader = ?", reader))
}

// ReaderRecords returns every Reader's record, the earliest request first.
func (s *Store) ReaderRecords(ctx context.Context) ([]ReaderRecord, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+readerColumns+" FROM readers ORDER BY asked_at, reader")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []ReaderRecord
	for rows.Next() {
		r, err := scanReaderRecord(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, r)
	}
	return all, rows.Err()
}

// SaveReaderRecord keeps a Reader's record, replacing the one held for the same Reader.
func (s *Store) SaveReaderRecord(ctx context.Context, r ReaderRecord) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO readers (`+readerColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(reader) DO UPDATE SET
			name = excluded.name, email = excluded.email, sso_id = excluded.sso_id, state = excluded.state,
			young = excluded.young, abs_account = excluded.abs_account, grimmory_account = excluded.grimmory_account,
			abs_library = excluded.abs_library, grimmory_library = excluded.grimmory_library,
			asked_at = excluded.asked_at, decided_at = excluded.decided_at, decided_by = excluded.decided_by
	`, r.Reader, r.Name, r.Email, r.SSOID, r.State, r.Young, r.ABSAccount, r.GrimmoryAccount,
		r.ABSLibrary, r.GrimmoryLibrary, timeUnix(r.AskedAt), timeUnix(r.DecidedAt), r.DecidedBy)
	return err
}
