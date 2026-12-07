package store

import (
	"context"
	"time"
)

// Notice is one thing the hub tells a Reader: a Book is here, something was
// Shared, their library is ready, or, for Admins, a Join request arrived.
// Subject names what the Notice is about, so the same news is told once.
type Notice struct {
	ID                                      int64
	Reader, Kind, Subject, Title, Body, URL string
	CreatedAt, SeenAt                       time.Time
}

// NoticeAdmins is the Reader of a Notice that every Admin shares.
const NoticeAdmins = "*admin"

// AddNotice keeps a Notice. It reports false, and keeps nothing, when the
// Reader already has one of that kind about that subject. A Notice with no
// time is dated now, and one with no address opens the bookcase.
func (s *Store) AddNotice(ctx context.Context, n Notice) (added bool, err error) {
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now().UTC()
	}
	if n.URL == "" {
		n.URL = "/"
	}
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO notices (reader, kind, subject, title, body, url, created_at, seen_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(reader, kind, subject) DO NOTHING
	`, n.Reader, n.Kind, n.Subject, n.Title, n.Body, n.URL, n.CreatedAt.Unix(), timeUnix(n.SeenAt))
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}
