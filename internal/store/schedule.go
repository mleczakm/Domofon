package store

import (
	"context"
	"time"
)

// ScheduleMessage queues a message to the manager that goes out at sendAt.
func (s *Store) ScheduleMessage(ctx context.Context, tenantID, issueID, authorID int64, label, body string, sendAt time.Time) (Entry, error) {
	now := s.ts()
	res, err := s.DB.ExecContext(ctx, `INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, send_at, created_at) VALUES (?, ?, 'to_manager', ?, ?, ?, 'scheduled', ?, ?)`,
		tenantID, issueID, authorID, label, body, Format(sendAt), now)
	if err != nil {
		return Entry{}, err
	}
	id, _ := res.LastInsertId()
	if _, err := s.DB.ExecContext(ctx, `UPDATE issues SET last_activity_at = ? WHERE id = ? AND tenant_id = ?`, now, issueID, tenantID); err != nil {
		return Entry{}, err
	}
	return s.entry(ctx, id)
}

// DueMessage is a scheduled message whose time has come.
type DueMessage struct {
	TenantID int64
	IssueID  int64
	EntryID  int64
}

// DueMessages lists scheduled messages to the manager whose send time has passed.
func (s *Store) DueMessages(ctx context.Context) ([]DueMessage, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT tenant_id, issue_id, id FROM entries WHERE state = 'scheduled' AND send_at <= ? ORDER BY send_at, id LIMIT 50`, s.ts())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DueMessage
	for rows.Next() {
		var d DueMessage
		if err := rows.Scan(&d.TenantID, &d.IssueID, &d.EntryID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SendMessage marks a scheduled message as sent and queues its e-mail in one transaction.
// It returns false when the message was already sent or withdrawn (another worker or the author got there first).
func (s *Store) SendMessage(ctx context.Context, tenantID, issueID, entryID int64, m OutMail) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.ts()
	res, err := tx.ExecContext(ctx, `UPDATE entries SET state = 'sent', sent_at = ? WHERE id = ? AND issue_id = ? AND tenant_id = ? AND state = 'scheduled'`, now, entryID, issueID, tenantID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE issues SET status = 'waiting', last_activity_at = ? WHERE id = ? AND tenant_id = ? AND status != 'closed'`, now, issueID, tenantID); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO outbox (tenant_id, to_addr, from_name, reply_to, subject, body, message_id, in_reply_to, references_hdr, next_attempt_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, tenantID, m.To, m.FromName, m.ReplyTo, m.Subject, m.Body, m.MessageID, m.InReplyTo, m.References, now, now); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// SkipMessage marks a scheduled message as sent without e-mail (the community has no manager address).
func (s *Store) SkipMessage(ctx context.Context, tenantID, entryID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE entries SET state = 'sent', sent_at = ? WHERE id = ? AND tenant_id = ? AND state = 'scheduled'`, s.ts(), entryID, tenantID)
	return err
}

// SendNow moves a scheduled message's send time to now.
func (s *Store) SendNow(ctx context.Context, tenantID, entryID int64) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE entries SET send_at = ? WHERE id = ? AND tenant_id = ? AND state = 'scheduled'`, s.ts(), entryID, tenantID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// WithdrawMessage cancels a scheduled message. When it was the issue's only message, the issue is closed.
func (s *Store) WithdrawMessage(ctx context.Context, tenantID, issueID, entryID int64) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE entries SET state = 'cancelled' WHERE id = ? AND issue_id = ? AND tenant_id = ? AND state = 'scheduled'`, entryID, issueID, tenantID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	var sent int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries WHERE issue_id = ? AND kind = 'to_manager' AND state IN ('scheduled', 'sent')`, issueID).Scan(&sent); err != nil {
		return false, err
	}
	if sent == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET status = 'closed', last_activity_at = ? WHERE id = ? AND tenant_id = ?`, s.ts(), issueID, tenantID); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// SetReaction records support or objection to a scheduled message; kind "" removes it.
// Supporting a message also supports (and so follows) its issue.
func (s *Store) SetReaction(ctx context.Context, tenantID, issueID, entryID, userID int64, kind, reason string) error {
	var state string
	err := s.DB.QueryRowContext(ctx, `SELECT state FROM entries WHERE id = ? AND issue_id = ? AND tenant_id = ? AND kind = 'to_manager'`, entryID, issueID, tenantID).Scan(&state)
	if err != nil {
		return notFound(err)
	}
	if state != "scheduled" {
		return ErrNotFound
	}
	if kind == "" {
		_, err = s.DB.ExecContext(ctx, `DELETE FROM reactions WHERE entry_id = ? AND user_id = ?`, entryID, userID)
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO reactions (entry_id, user_id, kind, reason, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (entry_id, user_id) DO UPDATE SET kind = excluded.kind, reason = excluded.reason, created_at = excluded.created_at`,
		entryID, userID, kind, reason, s.ts()); err != nil {
		return err
	}
	if kind == "support" {
		return s.SetSupport(ctx, issueID, userID, true)
	}
	return s.FollowIfUnset(ctx, issueID, userID)
}

func (s *Store) fillReactions(ctx context.Context, tenantID int64, e *Entry, viewer int64) error {
	// flats: the author's flat always supports their own message
	err := s.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(DISTINCT COALESCE(m.unit, x.user_id)) FROM (
			SELECT user_id FROM reactions WHERE entry_id = ? AND kind = 'support'
			UNION SELECT ?) x LEFT JOIN memberships m ON m.user_id = x.user_id AND m.tenant_id = ?),
		(SELECT COUNT(DISTINCT COALESCE(m.unit, r.user_id)) FROM reactions r LEFT JOIN memberships m ON m.user_id = r.user_id AND m.tenant_id = ? WHERE r.entry_id = ? AND r.kind = 'object'),
		COALESCE((SELECT kind FROM reactions WHERE entry_id = ? AND user_id = ?), '')`,
		e.ID, e.AuthorID, tenantID, tenantID, e.ID, e.ID, viewer).Scan(&e.Support, &e.Object, &e.Mine)
	if err != nil {
		return err
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT u.first_name, u.last_name, COALESCE(m.unit, ''), r.reason FROM reactions r
		JOIN users u ON u.id = r.user_id LEFT JOIN memberships m ON m.user_id = r.user_id AND m.tenant_id = ?
		WHERE r.entry_id = ? AND r.kind = 'object' ORDER BY r.created_at`, tenantID, e.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	e.Objections = nil
	for rows.Next() {
		var u User
		var unit string
		var o Objection
		if err := rows.Scan(&u.FirstName, &u.LastName, &unit, &o.Reason); err != nil {
			return err
		}
		o.Label = u.ShortName()
		if unit != "" {
			o.Label += " · lok. " + unit
		}
		e.Objections = append(e.Objections, o)
	}
	return rows.Err()
}

// Reactions returns support and objection counts of one message.
func (s *Store) Reactions(ctx context.Context, tenantID int64, e Entry) (Entry, error) {
	err := s.fillReactions(ctx, tenantID, &e, 0)
	return e, err
}
