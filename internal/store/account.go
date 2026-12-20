package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Throttle counts an event of the given kind for key, unless max events already happened within window.
// When it refuses, wait is how long until the oldest counted event leaves the window.
func (s *Store) Throttle(ctx context.Context, kind, key string, max int, window time.Duration) (allowed bool, wait time.Duration, err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.Now()
	since := Format(now.Add(-window))
	var n int
	var oldest sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), MIN(at) FROM throttle WHERE kind = ? AND key = ? AND at > ?`, kind, key, since).Scan(&n, &oldest); err != nil {
		return false, 0, err
	}
	if n >= max {
		wait = ParseTime(oldest.String).Add(window).Sub(now)
		if wait < time.Second {
			wait = time.Second
		}
		return false, wait, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO throttle (kind, key, at) VALUES (?, ?, ?)`, kind, key, s.ts()); err != nil {
		return false, 0, err
	}
	// old rows are of no use to any window we use
	if _, err := tx.ExecContext(ctx, `DELETE FROM throttle WHERE at < ?`, Format(now.Add(-72*time.Hour))); err != nil {
		return false, 0, err
	}
	return true, 0, tx.Commit()
}

// Registration is everything a new account needs, saved together.
type Registration struct {
	User      User
	TenantID  int64
	Unit      string
	Role      string
	InviteID  int64  // the invitation used to register, 0 for none
	TokenHash string // of the e-mail verification link
	TokenTTL  time.Duration
	Mail      OutMail // the verification mail (To, Subject and Body filled in by the caller)
}

// ErrEmailTaken is returned by RegisterAccount when the address already has an account.
var ErrEmailTaken = errors.New("e-mail already has an account")

// RegisterAccount creates the account, its membership, the verification token and the verification mail in
// one transaction: it either all happens or nothing does, so no account is left without a way to confirm it.
func (s *Store) RegisterAccount(ctx context.Context, r Registration) (User, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer func() { _ = tx.Rollback() }()
	u := r.User
	res, err := tx.ExecContext(ctx, `INSERT INTO users (email, first_name, last_name, password_hash, created_at) VALUES (?, ?, ?, ?, ?)`,
		strings.TrimSpace(u.Email), u.FirstName, u.LastName, u.PasswordHash, s.ts())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return User{}, ErrEmailTaken
		}
		return User{}, err
	}
	if u.ID, err = res.LastInsertId(); err != nil {
		return User{}, err
	}
	var invite any
	if r.InviteID > 0 {
		if err := s.useInvitation(ctx, tx, r.TenantID, r.InviteID); err != nil {
			return User{}, err
		}
		invite = r.InviteID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO memberships (tenant_id, user_id, unit, role, invitation_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		r.TenantID, u.ID, strings.TrimSpace(r.Unit), r.Role, invite, s.ts()); err != nil {
		return User{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_tokens (token_hash, user_id, purpose, tenant_id, expires_at) VALUES (?, ?, 'verify', ?, ?)`,
		r.TokenHash, u.ID, r.TenantID, s.tsIn(r.TokenTTL)); err != nil {
		return User{}, err
	}
	if _, _, err := s.insertOutbox(ctx, tx, r.Mail, ""); err != nil {
		return User{}, err
	}
	return u, tx.Commit()
}

// ErrBlocked is returned when a blocked member tries to change their own membership.
var ErrBlocked = errors.New("membership is blocked")

// ResubmitMembership lets a waiting or rejected member correct the flat and role. The request goes back to
// 'pending' for the administrators. A blocked member cannot do it, and an approved one changes data through an
// administrator.
func (s *Store) ResubmitMembership(ctx context.Context, tenantID, userID int64, unit, role string) (Membership, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Membership{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM memberships WHERE tenant_id = ? AND user_id = ?`, tenantID, userID).Scan(&status); err != nil {
		return Membership{}, notFound(err)
	}
	switch status {
	case "blocked":
		return Membership{}, ErrBlocked
	case "approved":
		return Membership{}, ErrAlreadyApproved
	}
	if _, err := tx.ExecContext(ctx, `UPDATE memberships SET unit = ?, role = ?, status = 'pending', reject_reason = '', decided_by = NULL, decided_at = NULL, resubmitted_at = ?
		WHERE tenant_id = ? AND user_id = ? AND status IN ('pending', 'rejected')`, strings.TrimSpace(unit), role, s.ts(), tenantID, userID); err != nil {
		return Membership{}, err
	}
	if err := tx.Commit(); err != nil {
		return Membership{}, err
	}
	return s.Membership(ctx, tenantID, userID)
}

// ErrAlreadyApproved is returned by ResubmitMembership for a member who already has access.
var ErrAlreadyApproved = errors.New("membership is already approved")

// UnverifiedMembership returns the community of the newest membership of an unverified user, for the
// verification mail ("" tenant slug → pick the newest).
func (s *Store) UnverifiedMembership(ctx context.Context, userID int64, tenantSlug string) (Tenant, error) {
	q := `SELECT ` + prefixed("t.", tenantCols) + ` FROM memberships m JOIN tenants t ON t.id = m.tenant_id
		JOIN users u ON u.id = m.user_id WHERE m.user_id = ? AND u.email_verified_at IS NULL`
	args := []any{userID}
	if tenantSlug != "" {
		q += ` AND t.slug = ?`
		args = append(args, tenantSlug)
	}
	q += ` ORDER BY m.id DESC LIMIT 1`
	var t Tenant
	err := s.DB.QueryRowContext(ctx, q, args...).Scan(tenantDest(&t)...)
	return t, notFound(err)
}

// ThrottleState counts the events of a kind for a key within a window without adding one; oldest is the
// time of the oldest of them (zero when there are none).
func (s *Store) ThrottleState(ctx context.Context, kind, key string, window time.Duration) (n int, oldest time.Time, err error) {
	var o sql.NullString
	err = s.DB.QueryRowContext(ctx, `SELECT COUNT(*), MIN(at) FROM throttle WHERE kind = ? AND key = ? AND at > ?`,
		kind, key, Format(s.Now().Add(-window))).Scan(&n, &o)
	if o.Valid {
		oldest = ParseTime(o.String)
	}
	return n, oldest, err
}
