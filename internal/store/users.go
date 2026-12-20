package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// User is one person; the same account can belong to several communities.
type User struct {
	ID              int64
	Email           string
	FirstName       string
	LastName        string
	PasswordHash    string
	EmailVerifiedAt time.Time
	IsSuperadmin    bool
}

// ShortName is "Jan K." as shown to neighbours.
func (u User) ShortName() string {
	r := []rune(strings.TrimSpace(u.LastName))
	if len(r) == 0 {
		return u.FirstName
	}
	return u.FirstName + " " + string(r[0]) + "."
}

// FullName is "Jan Kowalski".
func (u User) FullName() string { return strings.TrimSpace(u.FirstName + " " + u.LastName) }

// Verified reports whether the e-mail address was confirmed.
func (u User) Verified() bool { return !u.EmailVerifiedAt.IsZero() }

const userCols = `id, email, first_name, last_name, password_hash, email_verified_at, is_superadmin`

// userScan collects the columns of userCols; call done after Scan.
type userScan struct {
	u        *User
	verified sql.NullString
}

func newUserScan(u *User) *userScan { return &userScan{u: u} }

func (x *userScan) dest() []any {
	return []any{&x.u.ID, &x.u.Email, &x.u.FirstName, &x.u.LastName, &x.u.PasswordHash, &x.verified, &x.u.IsSuperadmin}
}

func (x *userScan) done() { x.u.EmailVerifiedAt = nullTime(x.verified) }

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	x := newUserScan(&u)
	err := row.Scan(x.dest()...)
	x.done()
	return u, notFound(err)
}

// CreateUser inserts a new, unverified account.
func (s *Store) CreateUser(ctx context.Context, u User) (User, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO users (email, first_name, last_name, password_hash, created_at) VALUES (?, ?, ?, ?, ?)`,
		strings.TrimSpace(u.Email), u.FirstName, u.LastName, u.PasswordHash, s.ts())
	if err != nil {
		return u, err
	}
	u.ID, err = res.LastInsertId()
	return u, err
}

// UserByEmail finds an account by e-mail (case-insensitive).
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE email = ?`, strings.TrimSpace(email)))
}

// UserByID finds an account by ID.
func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

// MarkVerified records that the user confirmed the address.
func (s *Store) MarkVerified(ctx context.Context, userID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET email_verified_at = COALESCE(email_verified_at, ?) WHERE id = ?`, s.ts(), userID)
	return err
}

// SetPassword replaces the password hash and ends all sessions of the user.
func (s *Store) SetPassword(ctx context.Context, userID int64, hash string) error {
	if _, err := s.DB.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, userID); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// SetSuperadmin grants or revokes the right to manage every community.
func (s *Store) SetSuperadmin(ctx context.Context, userID int64, on bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE users SET is_superadmin = ? WHERE id = ?`, on, userID)
	return err
}

// Membership ties a user to a community with a flat number and role.
type Membership struct {
	ID            int64
	TenantID      int64
	UserID        int64
	Unit          string
	Role          string
	Status        string
	IsAdmin       bool
	RejectReason  string
	FollowNew     bool
	FollowManager bool
	EmailManager  bool
	EmailReply    bool
	EmailNew      bool
	EmailComment  bool
	EmailStatus   bool
	// messages to the manager: scheduled (support/object before sending) and sent
	NotifyScheduled bool
	EmailScheduled  bool
	NotifySent      bool
	EmailSent       bool
	// Digest is "off" or "daily": with "daily", e-mails of events go into one message a day sent at DigestHour (Warsaw).
	Digest     string
	DigestHour int
	CreatedAt  time.Time
}

// Approved reports whether the member has full access.
func (m Membership) Approved() bool { return m.Status == "approved" }

// RoleLabel is the Polish label of the role.
func RoleLabel(role string) string {
	switch role {
	case "owner":
		return "właściciel"
	case "resident":
		return "mieszkaniec"
	case "both":
		return "właściciel i mieszkaniec"
	}
	return role
}

const membershipCols = `id, tenant_id, user_id, unit, role, status, is_admin, reject_reason, follow_new, email_reply, email_new, email_comment, email_status, notify_scheduled, email_scheduled, notify_sent, email_sent, digest, digest_hour, created_at, follow_manager, email_manager`

// memberScan collects the columns of membershipCols; call done after Scan.
type memberScan struct {
	m       *Membership
	created string
}

func newMemberScan(m *Membership) *memberScan { return &memberScan{m: m} }

func (x *memberScan) dest() []any {
	m := x.m
	return []any{&m.ID, &m.TenantID, &m.UserID, &m.Unit, &m.Role, &m.Status, &m.IsAdmin, &m.RejectReason,
		&m.FollowNew, &m.EmailReply, &m.EmailNew, &m.EmailComment, &m.EmailStatus,
		&m.NotifyScheduled, &m.EmailScheduled, &m.NotifySent, &m.EmailSent, &m.Digest, &m.DigestHour, &x.created, &m.FollowManager, &m.EmailManager}
}

func (x *memberScan) done() { x.m.CreatedAt = ParseTime(x.created) }

func scanMembership(row interface{ Scan(...any) error }) (Membership, error) {
	var m Membership
	x := newMemberScan(&m)
	err := row.Scan(x.dest()...)
	x.done()
	return m, notFound(err)
}

// CreateMembership asks to join a community; it starts as pending.
func (s *Store) CreateMembership(ctx context.Context, tenantID, userID int64, unit, role string) (Membership, error) {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO memberships (tenant_id, user_id, unit, role, created_at) VALUES (?, ?, ?, ?, ?)`,
		tenantID, userID, strings.TrimSpace(unit), role, s.ts())
	if err != nil {
		return Membership{}, err
	}
	return s.Membership(ctx, tenantID, userID)
}

// Membership returns the user's membership in a community.
func (s *Store) Membership(ctx context.Context, tenantID, userID int64) (Membership, error) {
	return scanMembership(s.DB.QueryRowContext(ctx, `SELECT `+membershipCols+` FROM memberships WHERE tenant_id = ? AND user_id = ?`, tenantID, userID))
}

// MembershipsOfUser lists a user's communities with their tenants.
func (s *Store) MembershipsOfUser(ctx context.Context, userID int64) ([]Membership, []Tenant, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+prefixed("m.", membershipCols)+`, `+prefixed("t.", tenantCols)+`
		FROM memberships m JOIN tenants t ON t.id = m.tenant_id WHERE m.user_id = ? ORDER BY t.name`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var ms []Membership
	var ts []Tenant
	for rows.Next() {
		var m Membership
		var t Tenant
		x := newMemberScan(&m)
		if err := rows.Scan(append(x.dest(), tenantDest(&t)...)...); err != nil {
			return nil, nil, err
		}
		x.done()
		ms = append(ms, m)
		ts = append(ts, t)
	}
	return ms, ts, rows.Err()
}

// MemberRow is a membership together with its user, for admin lists.
type MemberRow struct {
	Membership
	User      User
	UnitKnown bool
}

// Members lists memberships of a community with the given status; only verified e-mails are listed as pending.
func (s *Store) Members(ctx context.Context, tenantID int64, status string) ([]MemberRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+prefixed("m.", membershipCols)+`, `+prefixed("u.", userCols)+`,
		(NOT EXISTS (SELECT 1 FROM units WHERE tenant_id = m.tenant_id)) OR EXISTS (SELECT 1 FROM units x WHERE x.tenant_id = m.tenant_id AND x.number = m.unit)
		FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.tenant_id = ? AND m.status = ? AND u.email_verified_at IS NOT NULL
		ORDER BY m.created_at`, tenantID, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemberRow
	for rows.Next() {
		var r MemberRow
		mx, ux := newMemberScan(&r.Membership), newUserScan(&r.User)
		if err := rows.Scan(append(append(mx.dest(), ux.dest()...), &r.UnitKnown)...); err != nil {
			return nil, err
		}
		mx.done()
		ux.done()
		out = append(out, r)
	}
	return out, rows.Err()
}

// DecideMembership approves, rejects or blocks a membership within a community.
func (s *Store) DecideMembership(ctx context.Context, tenantID, membershipID, deciderID int64, status, reason string) (Membership, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE memberships SET status = ?, reject_reason = ?, decided_by = ?, decided_at = ? WHERE id = ? AND tenant_id = ?`,
		status, reason, deciderID, s.ts(), membershipID, tenantID)
	if err != nil {
		return Membership{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Membership{}, ErrNotFound
	}
	return scanMembership(s.DB.QueryRowContext(ctx, `SELECT `+membershipCols+` FROM memberships WHERE id = ?`, membershipID))
}

// MembershipByID returns a membership of a community.
func (s *Store) MembershipByID(ctx context.Context, tenantID, id int64) (Membership, error) {
	return scanMembership(s.DB.QueryRowContext(ctx, `SELECT `+membershipCols+` FROM memberships WHERE id = ? AND tenant_id = ?`, id, tenantID))
}

// SetMemberAdmin makes a member an administrator of the community (and approves them).
func (s *Store) SetMemberAdmin(ctx context.Context, tenantID, userID int64, on bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE memberships SET is_admin = ?, status = CASE WHEN ? THEN 'approved' ELSE status END WHERE tenant_id = ? AND user_id = ?`, on, on, tenantID, userID)
	return err
}

// UpdatePrefs stores notification preferences of a membership.
func (s *Store) UpdatePrefs(ctx context.Context, m Membership) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE memberships SET follow_new = ?, email_reply = ?, email_new = ?, email_comment = ?, email_status = ?,
		notify_scheduled = ?, email_scheduled = ?, notify_sent = ?, email_sent = ?, digest = ?, digest_hour = ?, follow_manager = ?, email_manager = ? WHERE id = ? AND tenant_id = ?`,
		m.FollowNew, m.EmailReply, m.EmailNew, m.EmailComment, m.EmailStatus,
		m.NotifyScheduled, m.EmailScheduled, m.NotifySent, m.EmailSent, orDefault(m.Digest, "off"), clampHour(m.DigestHour), m.FollowManager, m.EmailManager, m.ID, m.TenantID)
	return err
}

// AdminsOf lists approved administrators of a community (for "new account to approve" mails).
func (s *Store) AdminsOf(ctx context.Context, tenantID int64) ([]User, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+prefixed("u.", userCols)+`
		FROM users u JOIN memberships m ON m.user_id = u.id WHERE m.tenant_id = ? AND m.is_admin = 1 AND m.status = 'approved'`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CreateToken stores a one-time e-mail token (only its hash).
func (s *Store) CreateToken(ctx context.Context, hash string, userID int64, purpose string, tenantID int64, ttl time.Duration) error {
	var tid any
	if tenantID > 0 {
		tid = tenantID
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO email_tokens (token_hash, user_id, purpose, tenant_id, expires_at) VALUES (?, ?, ?, ?, ?)`,
		hash, userID, purpose, tid, s.tsIn(ttl))
	return err
}

// UseToken consumes a valid token and returns its user and community (0 if none).
func (s *Store) UseToken(ctx context.Context, hash, purpose string) (userID, tenantID int64, err error) {
	var tid sql.NullInt64
	var expires string
	err = s.DB.QueryRowContext(ctx, `SELECT user_id, tenant_id, expires_at FROM email_tokens WHERE token_hash = ? AND purpose = ? AND used_at IS NULL`, hash, purpose).Scan(&userID, &tid, &expires)
	if err != nil {
		return 0, 0, notFound(err)
	}
	if s.Now().After(ParseTime(expires)) {
		return 0, 0, ErrNotFound
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE email_tokens SET used_at = ? WHERE token_hash = ? AND used_at IS NULL`, s.ts(), hash)
	if err != nil {
		return 0, 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, 0, ErrNotFound
	}
	return userID, tid.Int64, nil
}

// CreateSession stores a login session (only the hash of its ID).
func (s *Store) CreateSession(ctx context.Context, hash string, userID int64, ttl time.Duration) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO sessions (id_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)`, hash, userID, s.ts(), s.tsIn(ttl))
	return err
}

// SessionUser returns the user of a live session.
func (s *Store) SessionUser(ctx context.Context, hash string) (User, error) {
	return scanUser(s.DB.QueryRowContext(ctx, `SELECT `+prefixed("u.", userCols)+`
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id_hash = ? AND s.expires_at > ?`, hash, s.ts()))
}

// DeleteSession logs a session out.
func (s *Store) DeleteSession(ctx context.Context, hash string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, hash)
	return err
}

// Cleanup removes expired sessions and tokens.
func (s *Store) Cleanup(ctx context.Context) error {
	now := s.ts()
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at < ?`, now); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM email_tokens WHERE expires_at < ?`, Format(s.Now().Add(-7*24*time.Hour))); err != nil {
		return err
	}
	if err := s.cleanupDrafts(ctx); err != nil {
		return err
	}
	_, err := s.CleanupAttachments(ctx)
	return err
}

// Superadmins lists users who manage every community.
func (s *Store) Superadmins(ctx context.Context) ([]User, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+userCols+` FROM users WHERE is_superadmin = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func clampHour(h int) int {
	if h < 6 || h > 20 {
		return 8
	}
	return h
}
