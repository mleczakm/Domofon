package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Announcement is a message of the administration to residents. It is not an issue.
type Announcement struct {
	ID          int64
	TenantID    int64
	Title, Body string
	Audience    string // all, owners, residents, units
	UnitsList   string // comma separated flats for audience "units"
	Pinned      bool
	Deliver     string // app, email
	State       string // draft, scheduled, published, archived
	PublishAt   time.Time
	ExpiresAt   time.Time
	CreatedBy   int64
	CreatedAt   time.Time
	PublishedAt time.Time
	EditedAt    time.Time
	ArchivedAt  time.Time
}

// ErrAnnouncementState is returned when an action does not fit the state of the announcement.
var ErrAnnouncementState = errors.New("announcement is in a different state")

const annCols = `id, tenant_id, title, body, audience, units_list, pinned, deliver, state, COALESCE(publish_at, ''), COALESCE(expires_at, ''), COALESCE(created_by, 0), created_at, COALESCE(published_at, ''), COALESCE(edited_at, ''), COALESCE(archived_at, '')`

func scanAnn(r interface{ Scan(...any) error }) (Announcement, error) {
	var a Announcement
	var pub, exp, cre, pbd, edt, arc string
	var pinned int
	err := r.Scan(&a.ID, &a.TenantID, &a.Title, &a.Body, &a.Audience, &a.UnitsList, &pinned, &a.Deliver, &a.State, &pub, &exp, &a.CreatedBy, &cre, &pbd, &edt, &arc)
	a.Pinned = pinned == 1
	opt := func(s string) time.Time {
		if s == "" {
			return time.Time{}
		}
		return ParseTime(s)
	}
	a.PublishAt, a.ExpiresAt, a.CreatedAt, a.PublishedAt, a.EditedAt, a.ArchivedAt = opt(pub), opt(exp), opt(cre), opt(pbd), opt(edt), opt(arc)
	return a, err
}

func optTS(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return Format(t)
}

// Reaches reports whether the announcement is meant for a member.
func (a Announcement) Reaches(m Membership) bool {
	if !m.Approved() {
		return false
	}
	switch a.Audience {
	case "owners":
		return m.Role == "owner" || m.Role == "both"
	case "residents":
		return m.Role == "resident" || m.Role == "both"
	case "units":
		for _, u := range strings.FieldsFunc(a.UnitsList, func(c rune) bool { return c == ',' || c == ';' || c == ' ' }) {
			if strings.EqualFold(u, strings.TrimSpace(m.Unit)) {
				return true
			}
		}
		return false
	}
	return true
}

// CreateAnnouncement saves a draft.
func (s *Store) CreateAnnouncement(ctx context.Context, a Announcement, author User) (Announcement, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO announcements (tenant_id, title, body, audience, units_list, pinned, deliver, publish_at, expires_at, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.TenantID, a.Title, a.Body, a.Audience, a.UnitsList, boolInt(a.Pinned), orDefault(a.Deliver, "app"), optTS(a.PublishAt), optTS(a.ExpiresAt), author.ID, s.ts())
	if err != nil {
		return Announcement{}, err
	}
	id, _ := res.LastInsertId()
	return s.AnnouncementByID(ctx, a.TenantID, id)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// AnnouncementByID loads one announcement of a community.
func (s *Store) AnnouncementByID(ctx context.Context, tenantID, id int64) (Announcement, error) {
	a, err := scanAnn(s.DB.QueryRowContext(ctx, `SELECT `+annCols+` FROM announcements WHERE id = ? AND tenant_id = ?`, id, tenantID))
	return a, notFound(err)
}

// UpdateAnnouncement changes a draft or scheduled announcement fully, a published one only in title, body,
// pin and end date (and marks it as edited).
func (s *Store) UpdateAnnouncement(ctx context.Context, a Announcement) error {
	cur, err := s.AnnouncementByID(ctx, a.TenantID, a.ID)
	if err != nil {
		return err
	}
	switch cur.State {
	case "draft", "scheduled":
		_, err = s.DB.ExecContext(ctx, `UPDATE announcements SET title = ?, body = ?, audience = ?, units_list = ?, pinned = ?, deliver = ?, publish_at = ?, expires_at = ? WHERE id = ? AND tenant_id = ?`,
			a.Title, a.Body, a.Audience, a.UnitsList, boolInt(a.Pinned), orDefault(a.Deliver, "app"), optTS(a.PublishAt), optTS(a.ExpiresAt), a.ID, a.TenantID)
	case "published":
		_, err = s.DB.ExecContext(ctx, `UPDATE announcements SET title = ?, body = ?, pinned = ?, expires_at = ?, edited_at = ? WHERE id = ? AND tenant_id = ?`,
			a.Title, a.Body, boolInt(a.Pinned), optTS(a.ExpiresAt), s.ts(), a.ID, a.TenantID)
	default:
		return ErrAnnouncementState
	}
	return err
}

// SetPinned pins or unpins a published or scheduled announcement.
func (s *Store) SetPinned(ctx context.Context, tenantID, id int64, pinned bool) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE announcements SET pinned = ? WHERE id = ? AND tenant_id = ? AND state != 'archived'`, boolInt(pinned), id, tenantID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAnnouncementState
	}
	return nil
}

// ArchiveAnnouncement moves an announcement to the archive by hand.
func (s *Store) ArchiveAnnouncement(ctx context.Context, tenantID, id int64) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE announcements SET state = 'archived', archived_at = ?, pinned = 0 WHERE id = ? AND tenant_id = ? AND state != 'archived'`, s.ts(), id, tenantID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAnnouncementState
	}
	return nil
}

// Recipients lists the approved members the announcement is meant for, with their accounts.
func (s *Store) AnnouncementRecipients(ctx context.Context, a Announcement) ([]Membership, map[int64]User, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+membershipCols+` FROM memberships WHERE tenant_id = ? AND status = 'approved' ORDER BY id`, a.TenantID)
	if err != nil {
		return nil, nil, err
	}
	var all []Membership
	for rows.Next() {
		m, err := scanMembership(rows)
		if err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		if a.Reaches(m) {
			all = append(all, m)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	users := map[int64]User{}
	for _, m := range all {
		u, err := s.UserByID(ctx, m.UserID)
		if err != nil {
			return nil, nil, err
		}
		users[m.UserID] = u
	}
	return all, users, nil
}

// MarkPublished moves a draft or scheduled announcement on: to "scheduled" when the date is still ahead,
// otherwise to "published". It reports the new state; ErrAnnouncementState when it was neither draft nor scheduled.
func (s *Store) MarkPublished(ctx context.Context, tenantID, id int64) (string, error) {
	a, err := s.AnnouncementByID(ctx, tenantID, id)
	if err != nil {
		return "", err
	}
	if a.State != "draft" && a.State != "scheduled" {
		return "", ErrAnnouncementState
	}
	if !a.ExpiresAt.IsZero() && !a.ExpiresAt.After(s.Now()) {
		return "", errors.New("announcement already expired")
	}
	if !a.PublishAt.IsZero() && a.PublishAt.After(s.Now()) {
		_, err = s.DB.ExecContext(ctx, `UPDATE announcements SET state = 'scheduled' WHERE id = ? AND tenant_id = ?`, id, tenantID)
		return "scheduled", err
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE announcements SET state = 'published', published_at = ? WHERE id = ? AND tenant_id = ? AND state IN ('draft', 'scheduled')`, s.ts(), id, tenantID)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrAnnouncementState
	}
	return "published", nil
}

// DueAnnouncements returns scheduled announcements whose time has come and published ones that expired.
func (s *Store) DueAnnouncements(ctx context.Context) (publish, expire []Announcement, err error) {
	now := s.ts()
	rows, err := s.DB.QueryContext(ctx, `SELECT `+annCols+` FROM announcements WHERE
		(state = 'scheduled' AND publish_at <= ?) OR (state = 'published' AND expires_at IS NOT NULL AND expires_at <= ?) ORDER BY id`, now, now)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanAnn(rows)
		if err != nil {
			return nil, nil, err
		}
		if a.State == "scheduled" {
			publish = append(publish, a)
		} else {
			expire = append(expire, a)
		}
	}
	return publish, expire, rows.Err()
}

// AnnouncementList is what a member (or an administrator) sees.
type AnnouncementList struct {
	Items     []Announcement
	CanManage bool
}

// Announcements lists announcements for a member: current ones for their group, pinned first. With archive
// the expired and archived ones. An administrator also sees drafts and scheduled ones (in the current tab).
func (s *Store) Announcements(ctx context.Context, tenantID int64, m Membership, admin, archive bool) ([]Announcement, error) {
	state := `state = 'published' AND (expires_at IS NULL OR expires_at > ?)`
	if archive {
		state = `(state = 'archived' OR (state = 'published' AND expires_at IS NOT NULL AND expires_at <= ?))`
	} else if admin {
		state = `(state IN ('draft', 'scheduled') OR (state = 'published' AND (expires_at IS NULL OR expires_at > ?)))`
	}
	rows, err := s.DB.QueryContext(ctx, fmt.Sprintf(`SELECT %s FROM announcements WHERE tenant_id = ? AND %s ORDER BY pinned DESC, COALESCE(published_at, created_at) DESC, id DESC LIMIT 200`, annCols, state), tenantID, s.ts())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Announcement
	for rows.Next() {
		a, err := scanAnn(rows)
		if err != nil {
			return nil, err
		}
		if admin || a.Reaches(m) {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

// ArchiveExpired moves an expired announcement to the archive.
func (s *Store) ArchiveExpired(ctx context.Context, a Announcement) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE announcements SET state = 'archived', archived_at = ?, pinned = 0 WHERE id = ? AND state = 'published'`, s.ts(), a.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
