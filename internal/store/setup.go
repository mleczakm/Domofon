package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// IsDemo reports whether the community is the isolated demonstration one.
func (s *Store) IsDemo(ctx context.Context, tenantID int64) bool {
	var n int
	_ = s.DB.QueryRowContext(ctx, `SELECT demo FROM tenants WHERE id = ?`, tenantID).Scan(&n)
	return n == 1
}

// SimulateOnly says that a mail must never leave the server: it belongs to the demonstration community or
// is addressed to a reserved .invalid address.
func (s *Store) SimulateOnly(ctx context.Context, m OutMail) bool {
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(m.To)), ".invalid") {
		return true
	}
	return m.TenantID > 0 && s.IsDemo(ctx, m.TenantID)
}

// MailTest is the state of the mail test of a community.
type MailTest struct {
	State     string // none, queued, sent, simulated, failed, replied
	To        string
	SentAt    time.Time
	RepliedAt time.Time
	Error     string
}

// StartMailTest queues the test mail and remembers its Message-ID, replacing an earlier test.
func (s *Store) StartMailTest(ctx context.Context, tenantID int64, m OutMail) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM mail_tests WHERE tenant_id = ?`, tenantID); err != nil {
		return err
	}
	if _, _, err := s.insertOutbox(ctx, tx, m, ""); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO mail_tests (tenant_id, to_addr, message_id, requested_at) VALUES (?, ?, ?, ?)`, tenantID, m.To, m.MessageID, s.ts()); err != nil {
		return err
	}
	return tx.Commit()
}

// MailTestOf returns the state of the community's mail test.
func (s *Store) MailTestOf(ctx context.Context, tenantID int64) (MailTest, error) {
	var t MailTest
	var replied, status, lastErr, sent sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT mt.to_addr, mt.replied_at, o.status, o.last_error, o.sent_at FROM mail_tests mt
		LEFT JOIN outbox o ON o.message_id = mt.message_id WHERE mt.tenant_id = ?`, tenantID).Scan(&t.To, &replied, &status, &lastErr, &sent)
	if errors.Is(err, sql.ErrNoRows) {
		return MailTest{State: "none"}, nil
	}
	if err != nil {
		return t, err
	}
	if sent.Valid && sent.String != "" {
		t.SentAt = ParseTime(sent.String)
	}
	t.Error = lastErr.String
	switch {
	case replied.Valid && replied.String != "":
		t.State, t.RepliedAt = "replied", ParseTime(replied.String)
	case status.String == "sent":
		t.State = "sent"
	case status.String == "simulated":
		t.State = "simulated"
	case status.String == "failed" || status.String == "unsure":
		t.State = "failed"
	default:
		t.State = "queued"
	}
	return t, nil
}

// MarkMailTestReplied records a reply to a test mail (by the Message-ID it answers). It reports whether the
// Message-ID belonged to a test.
func (s *Store) MarkMailTestReplied(ctx context.Context, messageIDs []string) (bool, error) {
	for _, id := range messageIDs {
		bare := strings.Trim(strings.TrimSpace(id), "<>")
		if bare == "" {
			continue
		}
		res, err := s.DB.ExecContext(ctx, `UPDATE mail_tests SET replied_at = COALESCE(replied_at, ?) WHERE message_id IN (?, ?)`, s.ts(), bare, "<"+bare+">")
		if err != nil {
			return false, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return true, nil
		}
	}
	return false, nil
}

// SetupFacts are the counts the start checklist is built from.
type SetupFacts struct {
	Units, Invitations, ApprovedOthers int
	MailTest                           MailTest
}

// SetupFactsOf gathers the facts about a community.
func (s *Store) SetupFactsOf(ctx context.Context, tenantID int64) (SetupFacts, error) {
	var f SetupFacts
	q := func(dst *int, query string) error { return s.DB.QueryRowContext(ctx, query, tenantID).Scan(dst) }
	if err := q(&f.Units, `SELECT COUNT(*) FROM units WHERE tenant_id = ?`); err != nil {
		return f, err
	}
	if err := q(&f.Invitations, `SELECT COUNT(*) FROM invitations WHERE tenant_id = ?`); err != nil {
		return f, err
	}
	if err := q(&f.ApprovedOthers, `SELECT COUNT(*) FROM memberships WHERE tenant_id = ? AND status = 'approved' AND is_admin = 0`); err != nil {
		return f, err
	}
	var err error
	f.MailTest, err = s.MailTestOf(ctx, tenantID)
	return f, err
}
