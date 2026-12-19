package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// Categories of issues, in display order.
var Categories = []struct{ Key, Label string }{
	{"usterka", "Usterka"},
	{"czystosc", "Czystość"},
	{"rozliczenia", "Rozliczenia"},
	{"bezpieczenstwo", "Bezpieczeństwo"},
	{"inne", "Inne"},
}

// CategoryLabel returns the Polish label of a category key.
func CategoryLabel(key string) string {
	for _, c := range Categories {
		if c.Key == key {
			return c.Label
		}
	}
	return key
}

// ValidCategory reports whether key is a known category.
func ValidCategory(key string) bool {
	for _, c := range Categories {
		if c.Key == key {
			return true
		}
	}
	return false
}

// Issue is one matter sent to the manager.
type Issue struct {
	ID             int64
	TenantID       int64
	Number         int64
	AuthorID       int64
	Title          string
	Category       string
	Visibility     string
	Status         string
	CreatedAt      time.Time
	LastActivityAt time.Time

	// filled by list queries
	Author       User
	AuthorUnit   string
	AuthorRole   string
	Supporters   int
	Entries      int
	Following    bool
	Supporting   bool
	LastReply    string
	WaitingSince time.Time
	NextSendAt   time.Time // earliest scheduled message to the manager, zero if none
}

// StatusLabel is the Polish label of the status.
func (i Issue) StatusLabel() string {
	switch i.Status {
	case "scheduled":
		return "Zaplanowana"
	case "waiting":
		return "Czeka na odpowiedź"
	case "answered":
		return "Zarządca odpowiedział"
	case "closed":
		return "Zamknięta"
	}
	return i.Status
}

// Entry is one item on an issue's timeline.
type Entry struct {
	ID          int64
	IssueID     int64
	Kind        string
	AuthorID    int64
	AuthorLabel string
	Body        string
	State       string // done; for messages to the manager: scheduled, sent, cancelled
	SendAt      time.Time
	SentAt      time.Time
	CreatedAt   time.Time

	// filled by Entries for messages to the manager
	Support    int // flats supporting (the author's flat included)
	Object     int
	Mine       string // the viewer's reaction: support, object or ""
	Objections []Objection
}

// Objection is a neighbour's objection to a scheduled message.
type Objection struct {
	Label  string
	Reason string
}

const entryCols = `id, issue_id, kind, author_id, author_label, body, state, send_at, sent_at, created_at`

func scanEntry(row interface{ Scan(...any) error }) (Entry, error) {
	var e Entry
	var author sql.NullInt64
	var sendAt, sentAt sql.NullString
	var created string
	err := row.Scan(&e.ID, &e.IssueID, &e.Kind, &author, &e.AuthorLabel, &e.Body, &e.State, &sendAt, &sentAt, &created)
	e.AuthorID, e.SendAt, e.SentAt, e.CreatedAt = author.Int64, nullTime(sendAt), nullTime(sentAt), ParseTime(created)
	return e, notFound(err)
}

// IssueFilter narrows the issue list.
type IssueFilter struct {
	Tab    string // all, scheduled, following, mine, waiting, closed
	Query  string
	Viewer int64
	Admin  bool
}

// CreateIssue adds an issue whose first message to the manager goes out at sendAt; the author follows and supports it.
func (s *Store) CreateIssue(ctx context.Context, tenantID int64, author User, title, category, visibility, body string, sendAt time.Time) (Issue, Entry, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Issue{}, Entry{}, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.ts()
	var number int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM issues WHERE tenant_id = ?`, tenantID).Scan(&number); err != nil {
		return Issue{}, Entry{}, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO issues (tenant_id, number, author_id, title, category, visibility, status, created_at, last_activity_at) VALUES (?, ?, ?, ?, ?, ?, 'scheduled', ?, ?)`,
		tenantID, number, author.ID, title, category, visibility, now, now)
	if err != nil {
		return Issue{}, Entry{}, err
	}
	issueID, _ := res.LastInsertId()
	res, err = tx.ExecContext(ctx, `INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, send_at, created_at) VALUES (?, ?, 'to_manager', ?, ?, ?, 'scheduled', ?, ?)`,
		tenantID, issueID, author.ID, author.ShortName(), body, Format(sendAt), now)
	if err != nil {
		return Issue{}, Entry{}, err
	}
	entryID, _ := res.LastInsertId()
	if _, err := tx.ExecContext(ctx, `INSERT INTO subscriptions (issue_id, user_id, active) VALUES (?, ?, 1)`, issueID, author.ID); err != nil {
		return Issue{}, Entry{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO supporters (issue_id, user_id, created_at) VALUES (?, ?, ?)`, issueID, author.ID, now); err != nil {
		return Issue{}, Entry{}, err
	}
	if err := tx.Commit(); err != nil {
		return Issue{}, Entry{}, err
	}
	is, err := s.Issue(ctx, tenantID, number, author.ID, true)
	if err != nil {
		return Issue{}, Entry{}, err
	}
	en, err := s.entry(ctx, entryID)
	return is, en, err
}

const issueSelect = `SELECT i.id, i.tenant_id, i.number, i.author_id, i.title, i.category, i.visibility, i.status, i.created_at, i.last_activity_at,
	u.id, u.email, u.first_name, u.last_name, COALESCE(m.unit, ''), COALESCE(m.role, ''),
	(SELECT COUNT(DISTINCT COALESCE(mm.unit, sp.user_id)) FROM supporters sp LEFT JOIN memberships mm ON mm.user_id = sp.user_id AND mm.tenant_id = i.tenant_id WHERE sp.issue_id = i.id),
	(SELECT COUNT(*) FROM entries e WHERE e.issue_id = i.id AND e.kind != 'status'),
	EXISTS (SELECT 1 FROM subscriptions sb WHERE sb.issue_id = i.id AND sb.user_id = ? AND sb.active = 1),
	EXISTS (SELECT 1 FROM supporters sp WHERE sp.issue_id = i.id AND sp.user_id = ?),
	COALESCE((SELECT e.body FROM entries e WHERE e.issue_id = i.id AND e.kind = 'manager_reply' ORDER BY e.id DESC LIMIT 1), ''),
	COALESCE((SELECT e.sent_at FROM entries e WHERE e.issue_id = i.id AND e.kind = 'to_manager' AND e.state = 'sent' ORDER BY e.id DESC LIMIT 1), i.created_at),
	COALESCE((SELECT MIN(e.send_at) FROM entries e WHERE e.issue_id = i.id AND e.state = 'scheduled'), '')
	FROM issues i JOIN users u ON u.id = i.author_id
	LEFT JOIN memberships m ON m.user_id = i.author_id AND m.tenant_id = i.tenant_id`

func scanIssue(row interface{ Scan(...any) error }) (Issue, error) {
	var i Issue
	var created, last, waiting, next string
	err := row.Scan(&i.ID, &i.TenantID, &i.Number, &i.AuthorID, &i.Title, &i.Category, &i.Visibility, &i.Status, &created, &last,
		&i.Author.ID, &i.Author.Email, &i.Author.FirstName, &i.Author.LastName, &i.AuthorUnit, &i.AuthorRole,
		&i.Supporters, &i.Entries, &i.Following, &i.Supporting, &i.LastReply, &waiting, &next)
	i.CreatedAt, i.LastActivityAt, i.WaitingSince = ParseTime(created), ParseTime(last), ParseTime(waiting)
	if next != "" {
		i.NextSendAt = ParseTime(next)
	}
	return i, notFound(err)
}

// visible restricts private issues to their author (admins see everything).
const visible = ` AND (i.visibility = 'all' OR i.author_id = ? OR ?)`

// Issue returns one issue by its per-community number, if the viewer may see it.
func (s *Store) Issue(ctx context.Context, tenantID, number, viewerID int64, admin bool) (Issue, error) {
	return scanIssue(s.DB.QueryRowContext(ctx, issueSelect+` WHERE i.tenant_id = ? AND i.number = ?`+visible,
		viewerID, viewerID, tenantID, number, viewerID, admin))
}

// IssueByID returns an issue regardless of visibility (for mail processing).
func (s *Store) IssueByID(ctx context.Context, tenantID, id int64) (Issue, error) {
	return scanIssue(s.DB.QueryRowContext(ctx, issueSelect+` WHERE i.tenant_id = ? AND i.id = ?`, 0, 0, tenantID, id))
}

// IssueByNumber returns an issue regardless of visibility (for mail processing).
func (s *Store) IssueByNumber(ctx context.Context, tenantID, number int64) (Issue, error) {
	return scanIssue(s.DB.QueryRowContext(ctx, issueSelect+` WHERE i.tenant_id = ? AND i.number = ?`, 0, 0, tenantID, number))
}

// Issues lists issues of a community.
func (s *Store) Issues(ctx context.Context, tenantID int64, f IssueFilter) ([]Issue, error) {
	q := issueSelect + ` WHERE i.tenant_id = ?` + visible
	args := []any{f.Viewer, f.Viewer, tenantID, f.Viewer, f.Admin}
	switch f.Tab {
	case "following":
		q += ` AND EXISTS (SELECT 1 FROM subscriptions sb WHERE sb.issue_id = i.id AND sb.user_id = ? AND sb.active = 1)`
		args = append(args, f.Viewer)
	case "mine":
		q += ` AND i.author_id = ?`
		args = append(args, f.Viewer)
	case "scheduled":
		q += ` AND EXISTS (SELECT 1 FROM entries e WHERE e.issue_id = i.id AND e.state = 'scheduled')`
	case "waiting":
		q += ` AND i.status = 'waiting'`
	case "closed":
		q += ` AND i.status = 'closed'`
	default:
		q += ` AND i.status != 'closed'`
	}
	if qs := strings.TrimSpace(f.Query); qs != "" {
		q += ` AND (i.title LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM entries e WHERE e.issue_id = i.id AND e.body LIKE ? ESCAPE '\'))`
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(qs) + "%"
		args = append(args, like, like)
	}
	q += ` ORDER BY i.last_activity_at DESC LIMIT 200`
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Issue
	for rows.Next() {
		i, err := scanIssue(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// IssueCounts returns the number of issues per list tab for the viewer.
func (s *Store) IssueCounts(ctx context.Context, tenantID, viewer int64, admin bool) (map[string]int, error) {
	var all, scheduled, following, mine, waiting int
	err := s.DB.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(i.status != 'closed'), 0),
		COALESCE(SUM(EXISTS (SELECT 1 FROM entries e WHERE e.issue_id = i.id AND e.state = 'scheduled')), 0),
		COALESCE(SUM(EXISTS (SELECT 1 FROM subscriptions sb WHERE sb.issue_id = i.id AND sb.user_id = ? AND sb.active = 1)), 0),
		COALESCE(SUM(i.author_id = ?), 0),
		COALESCE(SUM(i.status = 'waiting'), 0)
		FROM issues i WHERE i.tenant_id = ?`+visible, viewer, viewer, tenantID, viewer, admin).Scan(&all, &scheduled, &following, &mine, &waiting)
	return map[string]int{"all": all, "scheduled": scheduled, "following": following, "mine": mine, "waiting": waiting}, err
}

func (s *Store) entry(ctx context.Context, id int64) (Entry, error) {
	return scanEntry(s.DB.QueryRowContext(ctx, `SELECT `+entryCols+` FROM entries WHERE id = ?`, id))
}

// EntryOf returns an entry of an issue.
func (s *Store) EntryOf(ctx context.Context, tenantID, issueID, entryID int64) (Entry, error) {
	return scanEntry(s.DB.QueryRowContext(ctx, `SELECT `+entryCols+` FROM entries WHERE id = ? AND issue_id = ? AND tenant_id = ?`, entryID, issueID, tenantID))
}

// Entries returns the timeline of an issue with reactions to messages, as seen by viewer.
func (s *Store) Entries(ctx context.Context, tenantID, issueID, viewer int64) ([]Entry, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+entryCols+` FROM entries WHERE tenant_id = ? AND issue_id = ? ORDER BY id`, tenantID, issueID)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, e)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Kind == "to_manager" {
			if err := s.fillReactions(ctx, tenantID, &out[i], viewer); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// AddEntry appends a comment, status note or manager reply to an issue's timeline.
// A manager reply marks the issue answered. Messages to the manager use ScheduleMessage.
func (s *Store) AddEntry(ctx context.Context, tenantID, issueID int64, kind string, authorID int64, label, body string) (Entry, error) {
	if kind == "to_manager" {
		return s.ScheduleMessage(ctx, tenantID, issueID, authorID, label, body, s.Now())
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.ts()
	var author any
	if authorID > 0 {
		author = authorID
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		tenantID, issueID, kind, author, label, body, now)
	if err != nil {
		return Entry{}, err
	}
	id, _ := res.LastInsertId()
	if kind == "manager_reply" {
		_, err = tx.ExecContext(ctx, `UPDATE issues SET status = 'answered', last_activity_at = ? WHERE id = ? AND tenant_id = ?`, now, issueID, tenantID)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE issues SET last_activity_at = ? WHERE id = ? AND tenant_id = ?`, now, issueID, tenantID)
	}
	if err != nil {
		return Entry{}, err
	}
	if err := tx.Commit(); err != nil {
		return Entry{}, err
	}
	return s.entry(ctx, id)
}

// SetIssueStatus changes the status and records it on the timeline.
func (s *Store) SetIssueStatus(ctx context.Context, tenantID, issueID int64, status string, actor User) (Entry, error) {
	if _, err := s.DB.ExecContext(ctx, `UPDATE issues SET status = ?, last_activity_at = ? WHERE id = ? AND tenant_id = ?`, status, s.ts(), issueID, tenantID); err != nil {
		return Entry{}, err
	}
	text := "zamknął(-ęła) sprawę"
	if status != "closed" {
		text = "otworzył(a) sprawę ponownie"
	}
	return s.AddEntry(ctx, tenantID, issueID, "status", actor.ID, actor.ShortName(), text)
}

// SetFollow turns following an issue on or off for a user.
func (s *Store) SetFollow(ctx context.Context, issueID, userID int64, on bool) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO subscriptions (issue_id, user_id, active) VALUES (?, ?, ?) ON CONFLICT (issue_id, user_id) DO UPDATE SET active = excluded.active`, issueID, userID, on)
	return err
}

// FollowIfUnset follows an issue unless the user already decided about it.
func (s *Store) FollowIfUnset(ctx context.Context, issueID, userID int64) error {
	_, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO subscriptions (issue_id, user_id, active) VALUES (?, ?, 1)`, issueID, userID)
	return err
}

// SetSupport adds or removes "it concerns me too"; supporting also follows the issue.
func (s *Store) SetSupport(ctx context.Context, issueID, userID int64, on bool) error {
	if !on {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM supporters WHERE issue_id = ? AND user_id = ?`, issueID, userID)
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO supporters (issue_id, user_id, created_at) VALUES (?, ?, ?)`, issueID, userID, s.ts()); err != nil {
		return err
	}
	return s.FollowIfUnset(ctx, issueID, userID)
}

// Follower is a user to notify about an issue, with their preferences.
type Follower struct {
	User       User
	Membership Membership
}

// Followers lists approved members following an issue.
func (s *Store) Followers(ctx context.Context, tenantID, issueID int64) ([]Follower, error) {
	return s.followers(ctx, `SELECT `+prefixed("u.", userCols)+`, `+prefixed("m.", membershipCols)+`
		FROM subscriptions sb JOIN users u ON u.id = sb.user_id
		JOIN memberships m ON m.user_id = u.id AND m.tenant_id = ?
		WHERE sb.issue_id = ? AND sb.active = 1 AND m.status = 'approved'`, tenantID, issueID)
}

// NewIssueFollowers lists approved members who follow every new issue.
func (s *Store) NewIssueFollowers(ctx context.Context, tenantID int64) ([]Follower, error) {
	return s.followers(ctx, `SELECT `+prefixed("u.", userCols)+`, `+prefixed("m.", membershipCols)+`
		FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.tenant_id = ? AND m.status = 'approved' AND m.follow_new = 1`, tenantID)
}

// ApprovedMembers lists members of a community to tell about scheduled messages (every approved member; preferences are checked by the caller).
func (s *Store) ApprovedMembers(ctx context.Context, tenantID int64) ([]Follower, error) {
	return s.followers(ctx, `SELECT `+prefixed("u.", userCols)+`, `+prefixed("m.", membershipCols)+`
		FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.tenant_id = ? AND m.status = 'approved'`, tenantID)
}

func (s *Store) followers(ctx context.Context, q string, args ...any) ([]Follower, error) {
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Follower
	for rows.Next() {
		var f Follower
		ux, mx := newUserScan(&f.User), newMemberScan(&f.Membership)
		if err := rows.Scan(append(ux.dest(), mx.dest()...)...); err != nil {
			return nil, err
		}
		ux.done()
		mx.done()
		out = append(out, f)
	}
	return out, rows.Err()
}

func prefixed(p, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = p + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}

// Notification is an in-app notice.
type Notification struct {
	ID        int64
	IssueID   int64
	Number    int64
	Kind      string
	Text      string
	CreatedAt time.Time
	Read      bool
}

// AddNotification stores an in-app notice for a user.
func (s *Store) AddNotification(ctx context.Context, tenantID, userID, issueID int64, kind, text string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO notifications (tenant_id, user_id, issue_id, kind, text, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		tenantID, userID, issueID, kind, text, s.ts())
	return err
}

// UnreadCount returns the number of unread notices.
func (s *Store) UnreadCount(ctx context.Context, tenantID, userID int64) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE tenant_id = ? AND user_id = ? AND read_at IS NULL`, tenantID, userID).Scan(&n)
	return n, err
}

// Notifications lists the latest notices of a user in a community.
func (s *Store) Notifications(ctx context.Context, tenantID, userID int64) ([]Notification, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT n.id, COALESCE(n.issue_id, 0), COALESCE(i.number, 0), n.kind, n.text, n.created_at, n.read_at IS NOT NULL
		FROM notifications n LEFT JOIN issues i ON i.id = n.issue_id
		WHERE n.tenant_id = ? AND n.user_id = ? ORDER BY n.id DESC LIMIT 50`, tenantID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Notification
	for rows.Next() {
		var n Notification
		var created string
		if err := rows.Scan(&n.ID, &n.IssueID, &n.Number, &n.Kind, &n.Text, &created, &n.Read); err != nil {
			return nil, err
		}
		n.CreatedAt = ParseTime(created)
		out = append(out, n)
	}
	return out, rows.Err()
}

// MarkRead marks notices as read; issueID 0 marks all.
func (s *Store) MarkRead(ctx context.Context, tenantID, userID, issueID int64) error {
	q := `UPDATE notifications SET read_at = ? WHERE tenant_id = ? AND user_id = ? AND read_at IS NULL`
	args := []any{s.ts(), tenantID, userID}
	if issueID > 0 {
		q += ` AND issue_id = ?`
		args = append(args, issueID)
	}
	_, err := s.DB.ExecContext(ctx, q, args...)
	return err
}
