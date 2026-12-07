package store

import (
	"context"
	"strings"
	"time"
)

// What Notices need beyond AddNotice: the list a Reader sees, what they have
// seen, what has been sent to a device, and the devices that asked to be told.
// Every time here is kept in seconds, with 0 for never.

const noticeColumns = "id, reader, kind, subject, title, body, url, created_at, seen_at"

func scanNotices(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]Notice, error) {
	var all []Notice
	for rows.Next() {
		var n Notice
		var created, seen int64
		if err := rows.Scan(&n.ID, &n.Reader, &n.Kind, &n.Subject, &n.Title, &n.Body, &n.URL, &created, &seen); err != nil {
			return nil, err
		}
		n.CreatedAt, n.SeenAt = unixTime(created), unixTime(seen)
		all = append(all, n)
	}
	return all, rows.Err()
}

// noticeReaders names whose Notices a Reader sees: their own, and the ones
// every Admin shares when they are an Admin.
func noticeReaders(reader string, admin bool) (string, string) {
	if admin {
		return reader, NoticeAdmins
	}
	return reader, reader
}

// Notices returns the newest Notices a Reader sees, the newest first.
func (s *Store) Notices(ctx context.Context, reader string, admin bool, limit int) ([]Notice, error) {
	own, shared := noticeReaders(reader, admin)
	rows, err := s.db.QueryContext(ctx, "SELECT "+noticeColumns+
		" FROM notices WHERE reader IN (?, ?) ORDER BY created_at DESC, id DESC LIMIT ?", own, shared, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotices(rows)
}

// UnseenNotices counts the Notices a Reader has not seen.
func (s *Store) UnseenNotices(ctx context.Context, reader string, admin bool) (int, error) {
	own, shared := noticeReaders(reader, admin)
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM notices WHERE reader IN (?, ?) AND seen_at = 0", own, shared).Scan(&count)
	return count, err
}

// SeeNotices marks Notices as seen by a Reader: the ones named, or every one
// when all is set. It touches only Notices that Reader sees, so a Notice the
// Admins share is seen for all of them once one has seen it.
func (s *Store) SeeNotices(ctx context.Context, reader string, admin bool, ids []int64, all bool, at time.Time) error {
	own, shared := noticeReaders(reader, admin)
	query, args := "UPDATE notices SET seen_at = ? WHERE seen_at = 0 AND reader IN (?, ?)", []any{timeUnix(at), own, shared}
	if !all {
		if len(ids) == 0 {
			return nil
		}
		query += " AND id IN (?" + strings.Repeat(", ?", len(ids)-1) + ")"
		for _, id := range ids {
			args = append(args, id)
		}
	}
	_, err := s.db.ExecContext(ctx, query, args...)
	return err
}

// NoticeRetention is how long a Notice a Reader has seen is kept.
const NoticeRetention = 90 * 24 * time.Hour

// ExpireNotices deletes the Notices that were seen longer ago than
// NoticeRetention. A Notice nobody has seen is kept however old it is.
func (s *Store) ExpireNotices(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM notices WHERE seen_at != 0 AND seen_at <= ?", timeUnix(now.Add(-NoticeRetention)))
	return err
}

// RenewNotice tells a Reader again of news they have already seen: the
// Notice of that kind about that subject becomes new, with the words and the
// time now given, and is sent to their devices again. It reports false, and
// changes nothing, when there is no such Notice or the Reader has not seen
// it yet: news that is still unread is told once.
func (s *Store) RenewNotice(ctx context.Context, n Notice) (renewed bool, err error) {
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now().UTC()
	}
	if n.URL == "" {
		n.URL = "/"
	}
	result, err := s.db.ExecContext(ctx, `
		UPDATE notices SET title = ?, body = ?, url = ?, created_at = ?, seen_at = 0, pushed_at = 0
		WHERE reader = ? AND kind = ? AND subject = ? AND seen_at != 0
	`, n.Title, n.Body, n.URL, n.CreatedAt.Unix(), n.Reader, n.Kind, n.Subject)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

// NoticesToSend returns the Notices not yet sent to a device that are unseen
// and no older than since, the oldest first.
func (s *Store) NoticesToSend(ctx context.Context, since time.Time, limit int) ([]Notice, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+noticeColumns+
		" FROM notices WHERE pushed_at = 0 AND seen_at = 0 AND created_at >= ? ORDER BY created_at, id LIMIT ?", timeUnix(since), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanNotices(rows)
}

// MarkNoticeSent records that a Notice went to the devices that asked for it.
func (s *Store) MarkNoticeSent(ctx context.Context, id int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE notices SET pushed_at = ? WHERE id = ?", timeUnix(at), id)
	return err
}

// PushSubscription is one device that asked to be told of a Reader's
// Notices: the address its push service gave it and the two public values a
// message to it is encrypted with. Admin says the Reader was an Admin when
// the hub last heard from them, so the device is told the Admins' Notices.
type PushSubscription struct {
	ID                     int64
	Reader                 string
	Admin                  bool
	Endpoint, P256DH, Auth string
	CreatedAt, LastOK      time.Time
	Failures               int
}

// mostPushSubscriptions is how many devices one Reader may have told. An
// older one makes room for the next.
const mostPushSubscriptions = 8

// SavePushSubscription keeps a device for a Reader. A device is known by its
// address, and belongs to the Reader who asked last: one that was another
// Reader's becomes this Reader's, as on a phone two people sign in on, and
// the earlier Reader's Notices stop going to it. What was kept of the device
// under the earlier Reader, when it was made and when it last took a
// message, does not carry over.
func (s *Store) SavePushSubscription(ctx context.Context, p PushSubscription) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO push_subscriptions (reader, admin, endpoint, p256dh, auth, created_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(endpoint) DO UPDATE SET
			created_at = CASE WHEN reader = excluded.reader THEN created_at ELSE excluded.created_at END,
			last_ok = CASE WHEN reader = excluded.reader THEN last_ok ELSE 0 END,
			reader = excluded.reader, admin = excluded.admin, p256dh = excluded.p256dh, auth = excluded.auth, failures = 0
	`, p.Reader, p.Admin, p.Endpoint, p.P256DH, p.Auth, timeUnix(p.CreatedAt)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM push_subscriptions WHERE reader = ? AND id NOT IN (
			SELECT id FROM push_subscriptions WHERE reader = ? ORDER BY id DESC LIMIT ?)
	`, p.Reader, p.Reader, mostPushSubscriptions); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteReaderPushSubscription forgets one of a Reader's devices.
func (s *Store) DeleteReaderPushSubscription(ctx context.Context, reader, endpoint string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM push_subscriptions WHERE reader = ? AND endpoint = ?", reader, endpoint)
	return err
}

// DeletePushSubscription forgets a device its push service no longer knows.
func (s *Store) DeletePushSubscription(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM push_subscriptions WHERE id = ?", id)
	return err
}

// PushSubscriptions returns the devices to tell of a Notice for reader: that
// Reader's own, or every Admin's device when reader is NoticeAdmins.
func (s *Store) PushSubscriptions(ctx context.Context, reader string) ([]PushSubscription, error) {
	query, args := "reader = ?", []any{reader}
	if reader == NoticeAdmins {
		query, args = "admin = 1", nil
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, reader, admin, endpoint, p256dh, auth, created_at, last_ok, failures FROM push_subscriptions WHERE "+query+" ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []PushSubscription
	for rows.Next() {
		var p PushSubscription
		var created, ok int64
		if err := rows.Scan(&p.ID, &p.Reader, &p.Admin, &p.Endpoint, &p.P256DH, &p.Auth, &created, &ok, &p.Failures); err != nil {
			return nil, err
		}
		p.CreatedAt, p.LastOK = unixTime(created), unixTime(ok)
		all = append(all, p)
	}
	return all, rows.Err()
}

// SetPushAdmin records whether a Reader's devices are told the Admins' Notices.
func (s *Store) SetPushAdmin(ctx context.Context, reader string, admin bool) error {
	_, err := s.db.ExecContext(ctx, "UPDATE push_subscriptions SET admin = ? WHERE reader = ? AND admin <> ?", admin, reader, admin)
	return err
}

// PushSent records that a device's push service took a message.
func (s *Store) PushSent(ctx context.Context, id int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE push_subscriptions SET last_ok = ?, failures = 0 WHERE id = ?", timeUnix(at), id)
	return err
}

// PushRefused counts a message a device's push service refused, and reports
// how many it has refused in a row.
func (s *Store) PushRefused(ctx context.Context, id int64) (int, error) {
	var failures int
	err := s.db.QueryRowContext(ctx, "UPDATE push_subscriptions SET failures = failures + 1 WHERE id = ? RETURNING failures", id).Scan(&failures)
	return failures, err
}
