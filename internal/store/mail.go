package store

import (
	"context"
	"database/sql"
	"time"
)

// OutMail is a queued outgoing e-mail.
type OutMail struct {
	ID         int64
	TenantID   int64
	To         string
	FromName   string
	ReplyTo    string
	Subject    string
	Body       string
	MessageID  string
	InReplyTo  string
	References string
	Status     string
	Attempts   int
	LastError  string
	CreatedAt  time.Time
}

// Enqueue stores an e-mail for the sender loop.
func (s *Store) Enqueue(ctx context.Context, m OutMail) error {
	var tid any
	if m.TenantID > 0 {
		tid = m.TenantID
	}
	now := s.ts()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO outbox (tenant_id, to_addr, from_name, reply_to, subject, body, message_id, in_reply_to, references_hdr, next_attempt_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, tid, m.To, m.FromName, m.ReplyTo, m.Subject, m.Body, m.MessageID, m.InReplyTo, m.References, now, now)
	return err
}

// DueMail returns pending e-mails whose next attempt is due.
func (s *Store) DueMail(ctx context.Context, limit int) ([]OutMail, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, COALESCE(tenant_id, 0), to_addr, from_name, reply_to, subject, body, message_id, in_reply_to, references_hdr, status, attempts, last_error, created_at
		FROM outbox WHERE status = 'pending' AND next_attempt_at <= ? ORDER BY id LIMIT ?`, s.ts(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOutMail(rows)
}

func scanOutMail(rows *sql.Rows) ([]OutMail, error) {
	var out []OutMail
	for rows.Next() {
		var m OutMail
		var created string
		if err := rows.Scan(&m.ID, &m.TenantID, &m.To, &m.FromName, &m.ReplyTo, &m.Subject, &m.Body, &m.MessageID, &m.InReplyTo, &m.References, &m.Status, &m.Attempts, &m.LastError, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = ParseTime(created)
		out = append(out, m)
	}
	return out, rows.Err()
}

// SentToday counts e-mails sent in the last 24 hours (for the provider's daily limit).
func (s *Store) SentToday(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox WHERE status = 'sent' AND sent_at > ?`, Format(s.Now().Add(-24*time.Hour))).Scan(&n)
	return n, err
}

// MarkSent records a delivered e-mail.
func (s *Store) MarkSent(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE outbox SET status = 'sent', sent_at = ?, attempts = attempts + 1, last_error = '' WHERE id = ?`, s.ts(), id)
	return err
}

// MarkFailed records a failed attempt; after maxAttempts the e-mail is given up.
func (s *Store) MarkFailed(ctx context.Context, id int64, attempts int, errText string, retryIn time.Duration, maxAttempts int) error {
	status := "pending"
	if attempts+1 >= maxAttempts {
		status = "failed"
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE outbox SET status = ?, attempts = attempts + 1, last_error = ?, next_attempt_at = ? WHERE id = ?`,
		status, errText, s.tsIn(retryIn), id)
	return err
}

// RecentMail lists the latest outgoing e-mails of a community (for the admin log).
func (s *Store) RecentMail(ctx context.Context, tenantID int64) ([]OutMail, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, COALESCE(tenant_id, 0), to_addr, from_name, reply_to, subject, body, message_id, in_reply_to, references_hdr, status, attempts, last_error, created_at
		FROM outbox WHERE tenant_id = ? ORDER BY id DESC LIMIT 50`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOutMail(rows)
}

// InMail is a received e-mail.
type InMail struct {
	ID         int64
	MessageID  string
	EnvelopeTo string
	From       string
	Subject    string
	Body       string
	Raw        []byte
	TenantID   int64
	IssueID    int64
	Status     string
	Note       string
	ReceivedAt time.Time
}

// SaveInbound stores a received e-mail; it returns false when this Message-ID was already stored.
func (s *Store) SaveInbound(ctx context.Context, m InMail) (int64, bool, error) {
	var tid, iid any
	if m.TenantID > 0 {
		tid = m.TenantID
	}
	if m.IssueID > 0 {
		iid = m.IssueID
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO inbound_mail (message_id, envelope_to, from_addr, subject, body, raw, tenant_id, issue_id, status, note, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (message_id) DO NOTHING`,
		m.MessageID, m.EnvelopeTo, m.From, m.Subject, m.Body, m.Raw, tid, iid, m.Status, m.Note, s.ts())
	if err != nil {
		return 0, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return 0, false, nil
	}
	id, err := res.LastInsertId()
	return id, true, err
}

// Unmatched lists received e-mails waiting for an administrator of the community.
func (s *Store) Unmatched(ctx context.Context, tenantID int64) ([]InMail, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, message_id, envelope_to, from_addr, subject, body, COALESCE(tenant_id, 0), COALESCE(issue_id, 0), status, note, received_at
		FROM inbound_mail WHERE status = 'unmatched' AND tenant_id = ? ORDER BY id DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InMail
	for rows.Next() {
		var m InMail
		var received string
		if err := rows.Scan(&m.ID, &m.MessageID, &m.EnvelopeTo, &m.From, &m.Subject, &m.Body, &m.TenantID, &m.IssueID, &m.Status, &m.Note, &received); err != nil {
			return nil, err
		}
		m.ReceivedAt = ParseTime(received)
		out = append(out, m)
	}
	return out, rows.Err()
}

// InboundByID returns one received e-mail of a community.
func (s *Store) InboundByID(ctx context.Context, tenantID, id int64) (InMail, error) {
	var m InMail
	var received string
	err := s.DB.QueryRowContext(ctx, `SELECT id, message_id, envelope_to, from_addr, subject, body, raw, COALESCE(tenant_id, 0), COALESCE(issue_id, 0), status, note, received_at
		FROM inbound_mail WHERE id = ? AND tenant_id = ?`, id, tenantID).
		Scan(&m.ID, &m.MessageID, &m.EnvelopeTo, &m.From, &m.Subject, &m.Body, &m.Raw, &m.TenantID, &m.IssueID, &m.Status, &m.Note, &received)
	m.ReceivedAt = ParseTime(received)
	return m, notFound(err)
}

// ResolveInbound marks a received e-mail as attached to an issue or ignored.
func (s *Store) ResolveInbound(ctx context.Context, tenantID, id int64, status string, issueID int64) error {
	var iid any
	if issueID > 0 {
		iid = issueID
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE inbound_mail SET status = ?, issue_id = ? WHERE id = ? AND tenant_id = ?`, status, iid, id, tenantID)
	return err
}

// LastInboundAt returns when the last e-mail arrived (for /healthz).
func (s *Store) LastInboundAt(ctx context.Context) (time.Time, error) {
	var v sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT MAX(received_at) FROM inbound_mail`).Scan(&v)
	return nullTime(v), err
}

// ThreadRef is one message of an issue's e-mail thread: our entry or the manager's reply.
type ThreadRef struct {
	EntryID   int64  // set for our messages (to_manager entries)
	MessageID string // set for received replies
}

// Thread lists the e-mail thread of an issue, oldest first.
// The entry being sent (exceptEntry) is left out.
func (s *Store) Thread(ctx context.Context, issueID, exceptEntry int64) ([]ThreadRef, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT created_at AS at, id, '' AS msg FROM entries WHERE issue_id = ? AND kind = 'to_manager' AND id != ?
		UNION ALL
		SELECT received_at, 0, message_id FROM inbound_mail WHERE issue_id = ? AND status = 'matched'
		ORDER BY at, id`, issueID, exceptEntry, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ThreadRef
	for rows.Next() {
		var at string
		var r ThreadRef
		if err := rows.Scan(&at, &r.EntryID, &r.MessageID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
