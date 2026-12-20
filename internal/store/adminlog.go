package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Administrative actions written to the change log.
const (
	ActApprove     = "approve"
	ActReject      = "reject"
	ActBlock       = "block"
	ActUnblock     = "unblock"
	ActMakeAdmin   = "make_admin"
	ActRevokeAdmin = "revoke_admin"
	ActChangeMem   = "change_member"
	ActSettings    = "settings"
	ActRetryMail   = "retry_mail"
	ActResolveMail = "resolve_mail"
	ActIgnoreMail  = "ignore_mail"
)

// ActionLabel is the Polish name of a logged action.
func ActionLabel(a string) string {
	switch a {
	case ActApprove:
		return "Zaakceptowanie konta"
	case ActReject:
		return "Odrzucenie zgłoszenia"
	case ActBlock:
		return "Zablokowanie konta"
	case ActUnblock:
		return "Odblokowanie konta"
	case ActMakeAdmin:
		return "Nadanie uprawnień administratora"
	case ActRevokeAdmin:
		return "Odebranie uprawnień administratora"
	case ActChangeMem:
		return "Zmiana lokalu lub roli"
	case ActSettings:
		return "Zmiana ustawień wspólnoty"
	case ActRetryMail:
		return "Ponowienie wysyłki do zarządcy"
	case ActResolveMail:
		return "Przypisanie e-maila od zarządcy"
	case ActIgnoreMail:
		return "Pominięcie e-maila od zarządcy"
	case ActInvite:
		return "Utworzenie zaproszenia"
	case ActInviteRevoke:
		return "Unieważnienie zaproszenia"
	case ActUnitsImport:
		return "Import listy lokali"
	case ActTenantChange:
		return "Zmiana najemcy lokalu"
	}
	return a
}

// AdminLogRow is one line of the change log.
type AdminLogRow struct {
	ID          int64
	At          time.Time
	ActorID     int64
	Actor       string
	Action      string
	ActionLabel string
	TargetID    int64
	Target      string
	Detail      string
}

// ErrLastAdmin is returned when an action would leave the community without an administrator.
var ErrLastAdmin = errors.New("the community would have no administrator")

// logAdmin writes one line of the log; detail must never contain private text.
func (s *Store) logAdmin(ctx context.Context, x execer, tenantID int64, actor User, action string, target User, detail string) error {
	var actorID, targetID any
	if actor.ID > 0 {
		actorID = actor.ID
	}
	if target.ID > 0 {
		targetID = target.ID
	}
	_, err := x.ExecContext(ctx, `INSERT INTO admin_log (tenant_id, actor_id, actor_name, action, target_user_id, target_name, detail, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		tenantID, actorID, actor.FullName(), action, targetID, target.FullName(), detail, s.ts())
	return err
}

// LogAdmin records an administrative action that has no store method of its own (settings, mail).
func (s *Store) LogAdmin(ctx context.Context, tenantID int64, actor User, action string, target User, detail string) error {
	return s.logAdmin(ctx, s.DB, tenantID, actor, action, target, detail)
}

// AdminLogFilter narrows the change log.
type AdminLogFilter struct {
	Action   string
	TargetID int64
	Page     int
	PerPage  int
}

// AdminLogPage is one page of the log, newest first.
type AdminLogPage struct {
	Rows        []AdminLogRow
	Total       int
	Page, Pages int
	PerPage     int
}

// AdminLog lists the change log of a community.
func (s *Store) AdminLog(ctx context.Context, tenantID int64, f AdminLogFilter) (AdminLogPage, error) {
	per := f.PerPage
	if per <= 0 {
		per = 50
	}
	where, args := ` WHERE tenant_id = ?`, []any{tenantID}
	if f.Action != "" {
		where += ` AND action = ?`
		args = append(args, f.Action)
	}
	if f.TargetID > 0 {
		where += ` AND target_user_id = ?`
		args = append(args, f.TargetID)
	}
	out := AdminLogPage{PerPage: per}
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_log`+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	out.Pages = max(1, (out.Total+per-1)/per)
	out.Page = min(max(f.Page, 1), out.Pages)
	rows, err := s.DB.QueryContext(ctx, `SELECT id, created_at, COALESCE(actor_id, 0), actor_name, action, COALESCE(target_user_id, 0), target_name, detail
		FROM admin_log`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, per, (out.Page-1)*per)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r AdminLogRow
		var at string
		if err := rows.Scan(&r.ID, &at, &r.ActorID, &r.Actor, &r.Action, &r.TargetID, &r.Target, &r.Detail); err != nil {
			return out, err
		}
		r.At, r.ActionLabel = ParseTime(at), ActionLabel(r.Action)
		out.Rows = append(out.Rows, r)
	}
	return out, rows.Err()
}

// approvedAdmins counts the administrators who can act now, optionally not counting one user.
func approvedAdmins(ctx context.Context, q queryer, tenantID, exceptUser int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM memberships WHERE tenant_id = ? AND is_admin = 1 AND status = 'approved' AND user_id != ?`, tenantID, exceptUser).Scan(&n)
	return n, err
}

// DecideMember approves, rejects or blocks a membership (or unblocks it: status approved from blocked) and
// writes the log line in the same transaction. A community keeps at least one administrator.
func (s *Store) DecideMember(ctx context.Context, tenantID, membershipID int64, actor User, status, reason string) (Membership, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Membership{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var userID int64
	var old string
	var isAdmin bool
	if err := tx.QueryRowContext(ctx, `SELECT user_id, status, is_admin FROM memberships WHERE id = ? AND tenant_id = ?`, membershipID, tenantID).Scan(&userID, &old, &isAdmin); err != nil {
		return Membership{}, notFound(err)
	}
	if status != "approved" && isAdmin && old == "approved" {
		if n, err := approvedAdmins(ctx, tx, tenantID, userID); err != nil {
			return Membership{}, err
		} else if n == 0 && !actor.IsSuperadmin { // a superadministrator is the replacement
			return Membership{}, ErrLastAdmin
		}
	}
	var by any
	if actor.ID > 0 {
		by = actor.ID
	}
	if _, err := tx.ExecContext(ctx, `UPDATE memberships SET status = ?, reject_reason = ?, decided_by = ?, decided_at = ? WHERE id = ? AND tenant_id = ?`,
		status, reason, by, s.ts(), membershipID, tenantID); err != nil {
		return Membership{}, err
	}
	if status != "approved" { // no more digest for somebody who lost access
		if _, err := tx.ExecContext(ctx, `DELETE FROM digest_items WHERE tenant_id = ? AND user_id = ? AND sent_at IS NULL`, tenantID, userID); err != nil {
			return Membership{}, err
		}
	}
	var target User
	if err := tx.QueryRowContext(ctx, `SELECT id, first_name, last_name FROM users WHERE id = ?`, userID).Scan(&target.ID, &target.FirstName, &target.LastName); err != nil {
		return Membership{}, err
	}
	action := map[string]string{"approved": ActApprove, "rejected": ActReject, "blocked": ActBlock}[status]
	if status == "approved" && old == "blocked" {
		action = ActUnblock
	}
	detail := old + " → " + status
	if status == "rejected" && reason != "" {
		detail += " (podano powód)"
	}
	if err := s.logAdmin(ctx, tx, tenantID, actor, action, target, detail); err != nil {
		return Membership{}, err
	}
	if err := tx.Commit(); err != nil {
		return Membership{}, err
	}
	return s.MembershipByID(ctx, tenantID, membershipID)
}

// ChangeAdmin grants or takes away administration and logs it; the last administrator cannot be removed.
func (s *Store) ChangeAdmin(ctx context.Context, tenantID, userID int64, on bool, actor User) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if !on {
		if n, err := approvedAdmins(ctx, tx, tenantID, userID); err != nil {
			return err
		} else if n == 0 && !actor.IsSuperadmin {
			return ErrLastAdmin
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE memberships SET is_admin = ?, status = CASE WHEN ? THEN 'approved' ELSE status END WHERE tenant_id = ? AND user_id = ?`, on, on, tenantID, userID); err != nil {
		return err
	}
	var target User
	if err := tx.QueryRowContext(ctx, `SELECT id, first_name, last_name FROM users WHERE id = ?`, userID).Scan(&target.ID, &target.FirstName, &target.LastName); err != nil {
		return err
	}
	action := ActMakeAdmin
	if !on {
		action = ActRevokeAdmin
	}
	if err := s.logAdmin(ctx, tx, tenantID, actor, action, target, ""); err != nil {
		return err
	}
	return tx.Commit()
}

// ChangeMember sets the flat and role of a member and logs the change. Sent messages keep the numbers
// frozen when they were queued; unsent ones count the new flat from now on.
func (s *Store) ChangeMember(ctx context.Context, tenantID, membershipID int64, actor User, unit, role string) (old, now Membership, err error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return old, now, err
	}
	defer func() { _ = tx.Rollback() }()
	old, err = scanMembership(tx.QueryRowContext(ctx, `SELECT `+membershipCols+` FROM memberships WHERE id = ? AND tenant_id = ?`, membershipID, tenantID))
	if err != nil {
		return old, now, err
	}
	unit = strings.TrimSpace(unit)
	if _, err := tx.ExecContext(ctx, `UPDATE memberships SET unit = ?, role = ? WHERE id = ? AND tenant_id = ?`, unit, role, membershipID, tenantID); err != nil {
		return old, now, err
	}
	var target User
	if err := tx.QueryRowContext(ctx, `SELECT id, first_name, last_name FROM users WHERE id = ?`, old.UserID).Scan(&target.ID, &target.FirstName, &target.LastName); err != nil {
		return old, now, err
	}
	var parts []string
	if old.Unit != unit {
		parts = append(parts, fmt.Sprintf("lokal %s → %s", old.Unit, unit))
	}
	if old.Role != role {
		parts = append(parts, fmt.Sprintf("rola %s → %s", old.Role, role))
	}
	if err := s.logAdmin(ctx, tx, tenantID, actor, ActChangeMem, target, strings.Join(parts, "; ")); err != nil {
		return old, now, err
	}
	if err := tx.Commit(); err != nil {
		return old, now, err
	}
	now, err = s.MembershipByID(ctx, tenantID, membershipID)
	return old, now, err
}

// Impact describes in numbers what an action on a member changes. Nothing in it is private text.
type Impact struct {
	OwnIssues        int // issues the person started
	OwnPrivate       int // of them private
	OwnOpen          int // of them not closed
	ScheduledOwn     int // their messages not released yet
	ReleasedOwn      int // queued or retrying: they leave anyway
	Supports         int // issues they said "it concerns me" about, in open issues
	Reactions        int // their votes on unsent messages
	IsAdmin          bool
	LastAdmin        bool
	UnitMates        int  // other approved members in the same flat
	NewUnitMates     int  // other approved members in the flat they would move to
	NewUnitKnown     bool // the flat is on the community's list (or the list is empty)
	SupportsInNewFlt int  // open issues where the new flat already counts through somebody else
}

// MemberImpact gathers the numbers shown before a risky action. newUnit may be "" when the flat does not change.
func (s *Store) MemberImpact(ctx context.Context, tenantID, membershipID int64, newUnit string) (Impact, Membership, error) {
	var im Impact
	m, err := s.MembershipByID(ctx, tenantID, membershipID)
	if err != nil {
		return im, m, err
	}
	scan := func(q string, args ...any) int {
		var n int
		if err == nil {
			err = s.DB.QueryRowContext(ctx, q, args...).Scan(&n)
		}
		return n
	}
	im.OwnIssues = scan(`SELECT COUNT(*) FROM issues WHERE tenant_id = ? AND author_id = ?`, tenantID, m.UserID)
	im.OwnPrivate = scan(`SELECT COUNT(*) FROM issues WHERE tenant_id = ? AND author_id = ? AND visibility = 'private'`, tenantID, m.UserID)
	im.OwnOpen = scan(`SELECT COUNT(*) FROM issues WHERE tenant_id = ? AND author_id = ? AND status != 'closed'`, tenantID, m.UserID)
	im.ScheduledOwn = scan(`SELECT COUNT(*) FROM entries WHERE tenant_id = ? AND author_id = ? AND kind = 'to_manager' AND state = 'scheduled'`, tenantID, m.UserID)
	im.ReleasedOwn = scan(`SELECT COUNT(*) FROM entries WHERE tenant_id = ? AND author_id = ? AND kind = 'to_manager' AND state IN ('queued', 'retrying')`, tenantID, m.UserID)
	im.Supports = scan(`SELECT COUNT(*) FROM supporters sp JOIN issues i ON i.id = sp.issue_id WHERE i.tenant_id = ? AND sp.user_id = ? AND i.status != 'closed'`, tenantID, m.UserID)
	im.Reactions = scan(`SELECT COUNT(*) FROM reactions r JOIN entries e ON e.id = r.entry_id WHERE e.tenant_id = ? AND r.user_id = ? AND e.state = 'scheduled'`, tenantID, m.UserID)
	im.UnitMates = scan(`SELECT COUNT(*) FROM memberships WHERE tenant_id = ? AND status = 'approved' AND unit = ? AND user_id != ?`, tenantID, m.Unit, m.UserID)
	if newUnit != "" {
		im.NewUnitMates = scan(`SELECT COUNT(*) FROM memberships WHERE tenant_id = ? AND status = 'approved' AND unit = ? AND user_id != ?`, tenantID, newUnit, m.UserID)
		im.NewUnitKnown = scan(`SELECT (NOT EXISTS (SELECT 1 FROM units WHERE tenant_id = ?)) OR EXISTS (SELECT 1 FROM units WHERE tenant_id = ? AND number = ?)`, tenantID, tenantID, newUnit) == 1
		im.SupportsInNewFlt = scan(`SELECT COUNT(DISTINCT sp.issue_id) FROM supporters sp JOIN memberships mm ON mm.user_id = sp.user_id AND mm.tenant_id = ? AND mm.status = 'approved' AND mm.unit = ? AND mm.user_id != ?
			JOIN issues i ON i.id = sp.issue_id WHERE i.tenant_id = ? AND i.status != 'closed'`, tenantID, newUnit, m.UserID, tenantID)
	}
	im.IsAdmin = m.IsAdmin && m.Approved()
	if im.IsAdmin {
		var others int
		others, aerr := approvedAdmins(ctx, s.DB, tenantID, m.UserID)
		if aerr != nil {
			return im, m, aerr
		}
		im.LastAdmin = others == 0
	}
	return im, m, err
}
