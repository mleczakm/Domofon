package store

import (
	"context"
	"time"

	"github.com/mleczakm/domofon/internal/workday"
)

// DigestItem is one event waiting for the daily digest of a person.
type DigestItem struct {
	ID        int64
	TenantID  int64
	UserID    int64
	IssueID   int64
	Kind      string
	Text      string
	Key       string
	CreatedAt time.Time
}

// AddDigestItem keeps an event for the digest instead of mailing it at once. The same event (same key) is
// kept once. It reports whether the item is new.
func (s *Store) AddDigestItem(ctx context.Context, tenantID, userID, issueID int64, kind, text, key string) (bool, error) {
	var issue any
	if issueID > 0 {
		issue = issueID
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO digest_items (tenant_id, user_id, issue_id, kind, text, dedupe_key, created_at) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		tenantID, userID, issue, kind, text, key, s.ts())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// DigestTarget is a member who gets a digest and has not got today's yet.
type DigestTarget struct {
	Membership Membership
	User       User
	Tenant     Tenant
	Day        string // date in Warsaw, part of the dedupe key
}

// DigestTargets lists members whose digest hour (Warsaw) has come, who have waiting items. Access is checked
// again when the digest is built; here only approved members are listed.
func (s *Store) DigestTargets(ctx context.Context, now time.Time) ([]DigestTarget, error) {
	local := now.In(workday.Warsaw)
	rows, err := s.DB.QueryContext(ctx, `SELECT `+prefixed("m.", membershipCols)+`, `+prefixed("u.", userCols)+`
		FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.digest = 'daily' AND m.status = 'approved' AND m.digest_hour <= ?
		  AND EXISTS (SELECT 1 FROM digest_items d WHERE d.user_id = m.user_id AND d.tenant_id = m.tenant_id AND d.sent_at IS NULL)
		ORDER BY m.tenant_id, m.user_id`, local.Hour())
	if err != nil {
		return nil, err
	}
	var out []DigestTarget
	for rows.Next() {
		var t DigestTarget
		mx, ux := newMemberScan(&t.Membership), newUserScan(&t.User)
		if err := rows.Scan(append(mx.dest(), ux.dest()...)...); err != nil {
			_ = rows.Close()
			return nil, err
		}
		mx.done()
		ux.done()
		t.Day = local.Format("2006-01-02")
		out = append(out, t)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Tenant, err = s.TenantByID(ctx, out[i].Membership.TenantID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DigestItems lists the unsent items of a person in a community, oldest first.
func (s *Store) DigestItems(ctx context.Context, tenantID, userID int64) ([]DigestItem, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, tenant_id, user_id, COALESCE(issue_id, 0), kind, text, dedupe_key, created_at FROM digest_items
		WHERE tenant_id = ? AND user_id = ? AND sent_at IS NULL ORDER BY id`, tenantID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DigestItem
	for rows.Next() {
		var d DigestItem
		var at string
		if err := rows.Scan(&d.ID, &d.TenantID, &d.UserID, &d.IssueID, &d.Kind, &d.Text, &d.Key, &at); err != nil {
			return nil, err
		}
		d.CreatedAt = ParseTime(at)
		out = append(out, d)
	}
	return out, rows.Err()
}

// FinishDigest marks the given items as sent (or, with drop, deletes them: they may no longer be shown).
func (s *Store) FinishDigest(ctx context.Context, ids []int64, drop bool) error {
	for _, id := range ids {
		var err error
		if drop {
			_, err = s.DB.ExecContext(ctx, `DELETE FROM digest_items WHERE id = ?`, id)
		} else {
			_, err = s.DB.ExecContext(ctx, `UPDATE digest_items SET sent_at = ? WHERE id = ?`, s.ts(), id)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// PurgeDigest removes the waiting items of a person in a community (access was withdrawn).
func (s *Store) PurgeDigest(ctx context.Context, tenantID, userID int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM digest_items WHERE tenant_id = ? AND user_id = ? AND sent_at IS NULL`, tenantID, userID)
	return err
}

// QueueDigest puts the digest into the outbox and marks its items sent in one transaction; items the person
// may not see are deleted. When a digest with the same dedupe key is already queued, nothing is marked: the
// items wait for the next window. It reports whether the mail was queued.
func (s *Store) QueueDigest(ctx context.Context, m OutMail, shown, dropped []int64) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range dropped {
		if _, err := tx.ExecContext(ctx, `DELETE FROM digest_items WHERE id = ?`, id); err != nil {
			return false, err
		}
	}
	added := false
	if len(shown) > 0 {
		if added, _, err = s.insertOutbox(ctx, tx, m, ""); err != nil {
			return false, err
		}
		if added {
			for _, id := range shown {
				if _, err := tx.ExecContext(ctx, `UPDATE digest_items SET sent_at = ? WHERE id = ?`, s.ts(), id); err != nil {
					return false, err
				}
			}
		}
	}
	return added, tx.Commit()
}
