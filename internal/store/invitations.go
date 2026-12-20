package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/auth"
)

// Invitation limits.
const (
	InviteDefaultDays   = 14
	InviteMaxDays       = 90
	InviteMaxUses       = 500
	InviteGenericUses   = 100
	inviteCodeLen       = 20
	inviteAlphabet      = "abcdefghjkmnpqrstuvwxyz23456789" // no look-alike characters
	ActInvite           = "invite"
	ActInviteRevoke     = "invite_revoke"
	ActUnitsImport      = "units_import"
	ActTenantChange     = "tenant_change"
	InviteStateActive   = "active"
	InviteStateExpired  = "expired"
	InviteStateRevoked  = "revoked"
	InviteStateUsed     = "used"
	ReasonTenantChanged = "Zmiana najemcy lokalu"
)

// ErrInviteInvalid is returned for a code that is unknown, expired, revoked or used up.
var ErrInviteInvalid = errors.New("invitation is not valid")

// Invitation lets a person join a community. The code itself is never stored.
type Invitation struct {
	ID        int64
	TenantID  int64
	Email     string // empty: a general invitation (a code on a poster)
	Unit      string
	Note      string
	MaxUses   int
	Uses      int
	CreatedBy int64
	CreatedAt time.Time
	ExpiresAt time.Time
	RevokedAt time.Time
}

// Targeted reports whether the invitation is meant for one address.
func (i Invitation) Targeted() bool { return i.Email != "" }

// State is active, expired, revoked or used (all uses taken).
func (i Invitation) State(now time.Time) string {
	switch {
	case !i.RevokedAt.IsZero():
		return InviteStateRevoked
	case !now.Before(i.ExpiresAt):
		return InviteStateExpired
	case i.Uses >= i.MaxUses:
		return InviteStateUsed
	}
	return InviteStateActive
}

// NewInviteCode makes a random code of 20 characters.
func NewInviteCode() string {
	b := make([]byte, inviteCodeLen)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = inviteAlphabet[int(b[i])%len(inviteAlphabet)]
	}
	return string(b)
}

// NormalizeInviteCode lowercases and trims a code typed or pasted by a person.
func NormalizeInviteCode(c string) string { return strings.ToLower(strings.TrimSpace(c)) }

const invCols = `id, tenant_id, email, unit, note, max_uses, uses, COALESCE(created_by, 0), created_at, expires_at, COALESCE(revoked_at, '')`

func scanInvite(r interface{ Scan(...any) error }) (Invitation, error) {
	var i Invitation
	var created, expires, revoked string
	err := r.Scan(&i.ID, &i.TenantID, &i.Email, &i.Unit, &i.Note, &i.MaxUses, &i.Uses, &i.CreatedBy, &created, &expires, &revoked)
	i.CreatedAt, i.ExpiresAt = ParseTime(created), ParseTime(expires)
	if revoked != "" {
		i.RevokedAt = ParseTime(revoked)
	}
	return i, err
}

// CreateInvitation saves an invitation and writes the change log line in one transaction. Only the hash of
// the code is saved: the caller shows the code once.
func (s *Store) CreateInvitation(ctx context.Context, in Invitation, code string, actor User) (Invitation, error) {
	if in.MaxUses < 1 || in.MaxUses > InviteMaxUses {
		return Invitation{}, errors.New("invalid number of uses")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Invitation{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var by any
	if actor.ID > 0 {
		by = actor.ID
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO invitations (tenant_id, code_hash, email, unit, note, max_uses, created_by, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.TenantID, auth.HashToken(NormalizeInviteCode(code)), strings.TrimSpace(in.Email), strings.TrimSpace(in.Unit), in.Note, in.MaxUses, by, s.ts(), Format(in.ExpiresAt))
	if err != nil {
		return Invitation{}, err
	}
	id, _ := res.LastInsertId()
	detail := "zaproszenie ogólne"
	if in.Email != "" {
		detail = "zaproszenie adresowane"
	}
	if in.Unit != "" {
		detail += ", lokal " + in.Unit
	}
	if err := s.logAdmin(ctx, tx, in.TenantID, actor, ActInvite, User{}, detail); err != nil {
		return Invitation{}, err
	}
	if err := tx.Commit(); err != nil {
		return Invitation{}, err
	}
	return s.InvitationByID(ctx, in.TenantID, id)
}

// InvitationByID loads an invitation of a community.
func (s *Store) InvitationByID(ctx context.Context, tenantID, id int64) (Invitation, error) {
	i, err := scanInvite(s.DB.QueryRowContext(ctx, `SELECT `+invCols+` FROM invitations WHERE id = ? AND tenant_id = ?`, id, tenantID))
	return i, notFound(err)
}

// InvitationByCode finds the invitation a code belongs to in a community; ErrInviteInvalid when there is none
// or it can no longer be used. A code of another community never matches.
func (s *Store) InvitationByCode(ctx context.Context, tenantID int64, code string) (Invitation, error) {
	code = NormalizeInviteCode(code)
	if len(code) != inviteCodeLen {
		return Invitation{}, ErrInviteInvalid
	}
	i, err := scanInvite(s.DB.QueryRowContext(ctx, `SELECT `+invCols+` FROM invitations WHERE code_hash = ? AND tenant_id = ?`, auth.HashToken(code), tenantID))
	if errors.Is(err, sql.ErrNoRows) {
		return Invitation{}, ErrInviteInvalid
	}
	if err != nil {
		return Invitation{}, err
	}
	if i.State(s.Now()) != InviteStateActive {
		return Invitation{}, ErrInviteInvalid
	}
	return i, nil
}

// Invitations lists the invitations of a community, newest first.
func (s *Store) Invitations(ctx context.Context, tenantID int64) ([]Invitation, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+invCols+` FROM invitations WHERE tenant_id = ? ORDER BY id DESC LIMIT 500`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invitation
	for rows.Next() {
		i, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// RevokeInvitation stops further use of an invitation. Memberships already granted stay as they are.
func (s *Store) RevokeInvitation(ctx context.Context, tenantID, id int64, actor User) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE invitations SET revoked_at = ? WHERE id = ? AND tenant_id = ? AND revoked_at IS NULL`, s.ts(), id, tenantID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := s.logAdmin(ctx, tx, tenantID, actor, ActInviteRevoke, User{}, "unieważnione zaproszenie"); err != nil {
		return err
	}
	return tx.Commit()
}

// useInvitation takes one use of the invitation. It fails when the invitation is not usable at this moment.
func (s *Store) useInvitation(ctx context.Context, x execer, tenantID, id int64) error {
	res, err := x.ExecContext(ctx, `UPDATE invitations SET uses = uses + 1 WHERE id = ? AND tenant_id = ? AND revoked_at IS NULL AND uses < max_uses AND expires_at > ?`,
		id, tenantID, s.ts())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInviteInvalid
	}
	return nil
}

// JoinWithInvitation creates the pending membership of an existing account and takes one use of the invitation.
func (s *Store) JoinWithInvitation(ctx context.Context, tenantID, userID int64, unit, role string, inviteID int64) (Membership, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Membership{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.useInvitation(ctx, tx, tenantID, inviteID); err != nil {
		return Membership{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO memberships (tenant_id, user_id, unit, role, invitation_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		tenantID, userID, strings.TrimSpace(unit), role, inviteID, s.ts()); err != nil {
		return Membership{}, err
	}
	if err := tx.Commit(); err != nil {
		return Membership{}, err
	}
	return s.Membership(ctx, tenantID, userID)
}

// ApproveInvited approves a pending member who came with an invitation addressed to them. It happens only for
// a verified e-mail address equal to the one in the invitation and, when the invitation names a flat, the
// same flat. A general code never approves anybody. It reports whether the membership was approved.
func (s *Store) ApproveInvited(ctx context.Context, tenantID int64, user User) (bool, error) {
	if !user.Verified() {
		return false, nil
	}
	var inv Invitation
	var memID int64
	var unit string
	err := s.DB.QueryRowContext(ctx, `SELECT m.id, m.unit, i.email, i.unit FROM memberships m JOIN invitations i ON i.id = m.invitation_id
		WHERE m.tenant_id = ? AND m.user_id = ? AND m.status = 'pending' AND i.email != ''`, tenantID, user.ID).Scan(&memID, &unit, &inv.Email, &inv.Unit)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !strings.EqualFold(strings.TrimSpace(inv.Email), strings.TrimSpace(user.Email)) {
		return false, nil
	}
	if inv.Unit != "" && !strings.EqualFold(inv.Unit, strings.TrimSpace(unit)) {
		return false, nil
	}
	if _, err := s.DecideMember(ctx, tenantID, memID, User{FirstName: "Zaproszenie adresowane"}, "approved", ""); err != nil {
		return false, err
	}
	return true, nil
}
