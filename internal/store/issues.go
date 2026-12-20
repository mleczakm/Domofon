package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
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
	Source         string // resident or manager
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
	Affected     int       // flats saying "it concerns me too" (same as Supporters)
	Pending      int       // messages to the manager not sent yet: scheduled, queued, retrying
	Failed       int       // messages to the manager that could not be sent
	Unread       int       // the viewer's unread notifications in this issue (list pages only)

	DeclaredOn     time.Time // date by which the manager declared to act; zero when none
	ResolutionNote string
	ResolvedAt     time.Time
	ReopenedCount  int
	Location       string

	// filled for issues that wait for the manager (list pages and the issue page)
	WaitingDays  int // working days of silence
	WaitingLevel int // thresholds reached, 0–4: 1 badge, 2 nudge may be proposed, 3 administration, 4 escalation may be proposed
}

// Closed reports whether the issue is closed.
func (i Issue) Closed() bool { return i.Status == "closed" }

// StatusLabel is the Polish label of the status.
func (i Issue) StatusLabel() string {
	if i.Source == "manager" && i.Status == "answered" {
		return "Wiadomość od zarządcy"
	}
	return StatusLabelFor(i.Status)
}

// Entry is one item on an issue's timeline.
type Entry struct {
	ID          int64
	IssueID     int64
	Kind        string
	AuthorID    int64
	AuthorLabel string
	Body        string
	// done; for messages to the manager: scheduled, queued, retrying, sent, failed, cancelled
	State     string
	SendAt    time.Time
	SentAt    time.Time // when the SMTP server accepted the message
	CreatedAt time.Time

	// delivery of a message to the manager
	Delivery      string // "", smtp, unknown, simulated, manual
	FailureCode   string
	ReleasedAt    time.Time
	Attempts      int
	NextAttemptAt time.Time
	InFlight      bool

	// filled by Entries for messages to the manager; flats, see Counts
	Affected   int
	Support    int
	Object     int
	Conflict   int
	Frozen     bool   // the counts were saved when the message went to the queue
	Mine       string // the viewer's reaction: support, object or ""
	Objections []Objection

	Attachments []Attachment // files of the message, filled by Entries
}

// Pending reports whether the message still waits to leave: scheduled, queued or retrying.
func (e Entry) Pending() bool {
	return e.State == "scheduled" || e.State == "queued" || e.State == "retrying"
}

// NeedsVerification reports a message that may or may not have reached the manager.
func (e Entry) NeedsVerification() bool { return e.State == "failed" && e.FailureCode == FailUnknown }

// CanRetry reports a failed message that can be sent again without checking anything first.
func (e Entry) CanRetry() bool { return e.State == "failed" && e.FailureCode != FailUnknown }

// StateLabel is the Polish label of the delivery state.
func (e Entry) StateLabel() string {
	switch e.State {
	case "scheduled":
		return "Zaplanowana"
	case "queued":
		return "W kolejce do wysłania"
	case "retrying":
		return "Ponawiamy wysyłkę"
	case "sent":
		switch e.Delivery {
		case "simulated":
			return "Symulacja: nic nie wysłano"
		case "unknown":
			return "Brak danych o wysyłce"
		}
		return "Przyjęta przez serwer pocztowy"
	case "failed":
		if e.NeedsVerification() {
			return "Do sprawdzenia: nie wiadomo, czy doszła"
		}
		return "Nie wysłana"
	case "cancelled":
		return "Wycofana, nie wysłano"
	}
	return ""
}

// FailureLabel explains a failed delivery without server details.
func (e Entry) FailureLabel() string {
	switch e.FailureCode {
	case FailRecipientMissing:
		return "Wspólnota nie ma adresu zarządcy. Dodaj go w ustawieniach i ponów wysyłkę."
	case FailRecipientInvalid:
		return "Adres zarządcy jest nieprawidłowy. Popraw go w ustawieniach i ponów wysyłkę."
	case FailRejected:
		return "Serwer pocztowy odrzucił wiadomość."
	case FailExhausted:
		return "Nie udało się połączyć z serwerem pocztowym po kilku próbach."
	case FailUnknown:
		return "Połączenie przerwało się w trakcie wysyłki. Sprawdź, czy zarządca dostał wiadomość, zanim wyślesz ją ponownie."
	}
	return ""
}

// Objection is a neighbour's objection to a scheduled message.
type Objection struct {
	Label  string
	Reason string
}

// entrySelect reads an entry together with the state of its mail in the outbox.
const entrySelect = `SELECT e.id, e.issue_id, e.kind, e.author_id, e.author_label, e.body, e.state, e.send_at, e.sent_at, e.created_at,
	e.delivery, e.failure_code, e.released_at, e.snap_affected, e.snap_support, e.snap_object, e.snap_conflict,
	COALESCE(o.attempts, 0), o.next_attempt_at, COALESCE(o.status, '')
	FROM entries e LEFT JOIN outbox o ON o.entry_id = e.id`

func scanEntry(row interface{ Scan(...any) error }) (Entry, error) {
	var e Entry
	var author sql.NullInt64
	var sendAt, sentAt, released, next sql.NullString
	var snapA, snapS, snapO, snapC sql.NullInt64
	var created, outStatus string
	err := row.Scan(&e.ID, &e.IssueID, &e.Kind, &author, &e.AuthorLabel, &e.Body, &e.State, &sendAt, &sentAt, &created,
		&e.Delivery, &e.FailureCode, &released, &snapA, &snapS, &snapO, &snapC,
		&e.Attempts, &next, &outStatus)
	e.AuthorID, e.SendAt, e.SentAt, e.CreatedAt = author.Int64, nullTime(sendAt), nullTime(sentAt), ParseTime(created)
	e.ReleasedAt, e.NextAttemptAt = nullTime(released), nullTime(next)
	e.InFlight = outStatus == "sending"
	if e.State != "queued" && e.State != "retrying" {
		e.NextAttemptAt = time.Time{}
	}
	if snapA.Valid {
		e.Frozen = true
		e.Affected, e.Support, e.Object, e.Conflict = int(snapA.Int64), int(snapS.Int64), int(snapO.Int64), int(snapC.Int64)
	}
	return e, notFound(err)
}

// IssueFilter narrows the issue list.
type IssueFilter struct {
	Tab      string // all, scheduled, following, mine, waiting, closed
	Query    string
	Category string // empty: every category
	Sort     string // activity (default), waiting, affected
	Page     int    // from 1
	PerPage  int    // 0: PageSize
	Viewer   int64
	Admin    bool // ignored: administrators do not see private issues of others
}

// PageSize is the number of issues on one page of the list.
const PageSize = 25

// IssuePage is one page of the list with the totals needed to draw the pager.
type IssuePage struct {
	Issues        []Issue
	Total         int
	Page, Pages   int
	PerPage       int
	ClosedMatches int // searching open issues: how many closed ones match too
}

// SortKeys are the accepted values of IssueFilter.Sort.
var SortKeys = []string{"activity", "waiting", "affected"}

// ParseNumberQuery recognises "24" and "#24". hash tells that "#" was used: then only the number matches.
func ParseNumberQuery(q string) (n int64, hash, ok bool) {
	q = strings.TrimSpace(q)
	hash = strings.HasPrefix(q, "#")
	digits := strings.TrimPrefix(q, "#")
	if digits == "" || len(digits) > 9 {
		return 0, false, false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return 0, false, false
		}
	}
	for _, r := range digits {
		n = n*10 + int64(r-'0')
	}
	return n, hash, true
}

// CreateIssue adds an issue whose first message to the manager goes out at sendAt; the author follows and supports it.
func (s *Store) CreateIssue(ctx context.Context, tenantID int64, author User, title, category, visibility, body string, sendAt time.Time) (Issue, Entry, error) {
	return s.CreateIssueWith(ctx, tenantID, author, NewIssue{Title: title, Category: category, Visibility: visibility, Body: body, SendAt: sendAt})
}

// NewIssue is the data of a new issue and its first message to the manager.
type NewIssue struct {
	Title, Category, Visibility, Body string
	Location                          string // optional, up to 100 characters
	SendAt                            time.Time
	Attach                            []int64 // files uploaded earlier by the author
	// Token makes the creation idempotent: the same token again returns *ErrDuplicate.
	Token string
}

// CreateIssueWith adds an issue with its first message; the author follows and supports it.
func (s *Store) CreateIssueWith(ctx context.Context, tenantID int64, author User, n NewIssue) (Issue, Entry, error) {
	title, category, visibility, body, sendAt := n.Title, n.Category, n.Visibility, n.Body, n.SendAt
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Issue{}, Entry{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.claimSubmission(ctx, tx, author.ID, n.Token, "issue", Fingerprint(strconv.FormatInt(tenantID, 10), title, category, visibility, body, n.Location, fmt.Sprint(n.Attach))); err != nil {
		return Issue{}, Entry{}, err
	}
	now := s.ts()
	var number int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM issues WHERE tenant_id = ?`, tenantID).Scan(&number); err != nil {
		return Issue{}, Entry{}, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO issues (tenant_id, number, author_id, title, category, visibility, status, created_at, last_activity_at, location) VALUES (?, ?, ?, ?, ?, ?, 'scheduled', ?, ?, ?)`,
		tenantID, number, author.ID, title, category, visibility, now, now, strings.TrimSpace(n.Location))
	if err != nil {
		return Issue{}, Entry{}, err
	}
	issueID, _ := res.LastInsertId()
	if _, err := tx.ExecContext(ctx, `INSERT INTO issue_transitions (tenant_id, issue_id, from_status, to_status, actor_id, actor_label, reason, created_at) VALUES (?, ?, '', 'scheduled', ?, ?, 'manual', ?)`,
		tenantID, issueID, author.ID, author.ShortName(), now); err != nil {
		return Issue{}, Entry{}, err
	}
	res, err = tx.ExecContext(ctx, `INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, send_at, created_at) VALUES (?, ?, 'to_manager', ?, ?, ?, 'scheduled', ?, ?)`,
		tenantID, issueID, author.ID, author.ShortName(), body, Format(sendAt), now)
	if err != nil {
		return Issue{}, Entry{}, err
	}
	entryID, _ := res.LastInsertId()
	if err := s.attachTx(ctx, tx, tenantID, issueID, entryID, author.ID, n.Attach); err != nil {
		return Issue{}, Entry{}, err
	}
	if err := s.finishSubmission(ctx, tx, author.ID, n.Token, issueID, entryID); err != nil {
		return Issue{}, Entry{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO subscriptions (issue_id, user_id, active) VALUES (?, ?, 1)`, issueID, author.ID); err != nil {
		return Issue{}, Entry{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO supporters (issue_id, user_id, created_at) VALUES (?, ?, ?)`, issueID, author.ID, now); err != nil {
		return Issue{}, Entry{}, err
	}
	if err := tx.Commit(); err != nil {
		return Issue{}, Entry{}, err
	}
	is, err := s.IssueByID(ctx, tenantID, issueID)
	if err != nil {
		return Issue{}, Entry{}, err
	}
	en, err := s.entry(ctx, entryID)
	return is, en, err
}

const issueSelect = `SELECT i.id, i.tenant_id, i.number, i.author_id, i.title, i.category, i.visibility, i.status, i.created_at, i.last_activity_at,
	u.id, u.email, u.first_name, u.last_name, COALESCE(m.unit, ''), COALESCE(m.role, ''),
	(SELECT COUNT(DISTINCT mm.unit) FROM supporters sp JOIN memberships mm ON mm.user_id = sp.user_id AND mm.tenant_id = i.tenant_id AND mm.status = 'approved' WHERE sp.issue_id = i.id),
	(SELECT COUNT(*) FROM entries e WHERE e.issue_id = i.id AND e.kind != 'status'),
	EXISTS (SELECT 1 FROM subscriptions sb WHERE sb.issue_id = i.id AND sb.user_id = ? AND sb.active = 1),
	EXISTS (SELECT 1 FROM supporters sp WHERE sp.issue_id = i.id AND sp.user_id = ?),
	COALESCE((SELECT e.body FROM entries e WHERE e.issue_id = i.id AND e.kind = 'manager_reply' ORDER BY e.id DESC LIMIT 1), ''),
	COALESCE((SELECT e.sent_at FROM entries e WHERE e.issue_id = i.id AND e.kind = 'to_manager' AND e.state = 'sent' ORDER BY e.id DESC LIMIT 1), i.created_at),
	COALESCE((SELECT MIN(e.send_at) FROM entries e WHERE e.issue_id = i.id AND e.state = 'scheduled'), ''),
	(SELECT COUNT(*) FROM entries e WHERE e.issue_id = i.id AND e.kind = 'to_manager' AND e.state IN ('scheduled', 'queued', 'retrying')),
	(SELECT COUNT(*) FROM entries e WHERE e.issue_id = i.id AND e.kind = 'to_manager' AND e.state = 'failed'),
	i.declared_on, i.resolution_note, COALESCE(i.resolved_at, ''), i.reopened_count, i.location, i.source
	FROM issues i JOIN users u ON u.id = i.author_id
	LEFT JOIN memberships m ON m.user_id = i.author_id AND m.tenant_id = i.tenant_id`

func scanIssue(row interface{ Scan(...any) error }) (Issue, error) {
	var i Issue
	var created, last, waiting, next, declared, resolved string
	err := row.Scan(&i.ID, &i.TenantID, &i.Number, &i.AuthorID, &i.Title, &i.Category, &i.Visibility, &i.Status, &created, &last,
		&i.Author.ID, &i.Author.Email, &i.Author.FirstName, &i.Author.LastName, &i.AuthorUnit, &i.AuthorRole,
		&i.Supporters, &i.Entries, &i.Following, &i.Supporting, &i.LastReply, &waiting, &next, &i.Pending, &i.Failed,
		&declared, &i.ResolutionNote, &resolved, &i.ReopenedCount, &i.Location, &i.Source)
	if declared != "" {
		i.DeclaredOn, _ = time.Parse(DateLayout, declared)
	}
	if resolved != "" {
		i.ResolvedAt = ParseTime(resolved)
	}
	i.Affected = i.Supporters
	i.CreatedAt, i.LastActivityAt, i.WaitingSince = ParseTime(created), ParseTime(last), ParseTime(waiting)
	if next != "" {
		i.NextSendAt = ParseTime(next)
	}
	return i, notFound(err)
}

// visible is the one rule of who sees an issue: everything public, and private issues only for their
// author. Administrators and superadministrators get no automatic access to private issues.
// Callers have already checked that the viewer is an approved member of the community.
const visible = ` AND (i.visibility = 'all' OR i.author_id = ?)`

// Issue returns one issue by its per-community number, if the viewer may see it.
func (s *Store) Issue(ctx context.Context, tenantID, number, viewerID int64) (Issue, error) {
	i, err := scanIssue(s.DB.QueryRowContext(ctx, issueSelect+` WHERE i.tenant_id = ? AND i.number = ?`+visible,
		viewerID, viewerID, tenantID, number, viewerID))
	if err != nil {
		return i, err
	}
	list := []Issue{i}
	err = s.fillWaiting(ctx, tenantID, list)
	return list[0], err
}

// IssueByID returns an issue regardless of visibility (for mail processing).
func (s *Store) IssueByID(ctx context.Context, tenantID, id int64) (Issue, error) {
	return scanIssue(s.DB.QueryRowContext(ctx, issueSelect+` WHERE i.tenant_id = ? AND i.id = ?`, 0, 0, tenantID, id))
}

// IssueByNumber returns an issue regardless of visibility (for mail processing).
func (s *Store) IssueByNumber(ctx context.Context, tenantID, number int64) (Issue, error) {
	return scanIssue(s.DB.QueryRowContext(ctx, issueSelect+` WHERE i.tenant_id = ? AND i.number = ?`, 0, 0, tenantID, number))
}

// Issues lists issues of a community (first page of the default list, for the admin panel and mail matching).
func (s *Store) Issues(ctx context.Context, tenantID int64, f IssueFilter) ([]Issue, error) {
	f.Page, f.PerPage = 1, 200
	p, err := s.IssuePage(ctx, tenantID, f)
	return p.Issues, err
}

const affectedExpr = `(SELECT COUNT(DISTINCT mm.unit) FROM supporters sp JOIN memberships mm ON mm.user_id = sp.user_id AND mm.tenant_id = i.tenant_id AND mm.status = 'approved' WHERE sp.issue_id = i.id)`

// issueWhere builds the filter shared by the page and its count. withTab is false to count matches in other tabs.
func issueWhere(tenantID int64, f IssueFilter, tab string) (string, []any) {
	q := ` WHERE i.tenant_id = ?` + visible
	args := []any{tenantID, f.Viewer}
	switch tab {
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
	if ValidCategory(f.Category) {
		q += ` AND i.category = ?`
		args = append(args, f.Category)
	}
	if qs := strings.TrimSpace(f.Query); qs != "" {
		text := ` (i.title LIKE ? ESCAPE '\' OR EXISTS (SELECT 1 FROM entries e WHERE e.issue_id = i.id AND e.body LIKE ? ESCAPE '\'))`
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(qs) + "%"
		if n, hash, ok := ParseNumberQuery(qs); ok {
			if hash {
				q += ` AND i.number = ?`
				args = append(args, n)
			} else {
				q += ` AND (i.number = ? OR` + text + `)`
				args = append(args, n, like, like)
			}
		} else {
			q += ` AND` + text
			args = append(args, like, like)
		}
	}
	return q, args
}

// IssuePage lists one page of issues in a stable order: the sort key, then the newest number first.
// Searching by number puts that issue first.
func (s *Store) IssuePage(ctx context.Context, tenantID int64, f IssueFilter) (IssuePage, error) {
	per := f.PerPage
	if per <= 0 {
		per = PageSize
	}
	where, wargs := issueWhere(tenantID, f, f.Tab)
	out := IssuePage{PerPage: per}
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM issues i`+where, wargs...).Scan(&out.Total); err != nil {
		return out, err
	}
	out.Pages = (out.Total + per - 1) / per
	if out.Pages < 1 {
		out.Pages = 1
	}
	out.Page = f.Page
	if out.Page < 1 {
		out.Page = 1
	}
	if out.Page > out.Pages {
		out.Page = out.Pages
	}
	if strings.TrimSpace(f.Query) != "" && (f.Tab == "" || f.Tab == "all") {
		w2, a2 := issueWhere(tenantID, f, "closed")
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM issues i`+w2, a2...).Scan(&out.ClosedMatches); err != nil {
			return out, err
		}
	}

	order := ` ORDER BY `
	var oargs []any
	if n, _, ok := ParseNumberQuery(f.Query); ok {
		order += `(i.number = ?) DESC, `
		oargs = append(oargs, n)
	}
	switch f.Sort {
	case "waiting":
		order += `(i.status = 'waiting') DESC, CASE WHEN i.status = 'waiting' THEN COALESCE((SELECT e.sent_at FROM entries e WHERE e.issue_id = i.id AND e.kind = 'to_manager' AND e.state = 'sent' ORDER BY e.id DESC LIMIT 1), i.created_at) END ASC, i.last_activity_at DESC, `
	case "affected":
		order += affectedExpr + ` DESC, i.last_activity_at DESC, `
	default:
		order += `i.last_activity_at DESC, `
	}
	order += `i.number DESC LIMIT ? OFFSET ?`

	// issueSelect has two leading placeholders (following, supporting) for the viewer.
	args := append([]any{f.Viewer, f.Viewer}, wargs...)
	args = append(args, oargs...)
	args = append(args, per, (out.Page-1)*per)
	rows, err := s.DB.QueryContext(ctx, issueSelect+where+order, args...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		i, err := scanIssue(rows)
		if err != nil {
			return out, err
		}
		out.Issues = append(out.Issues, i)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	if err := s.fillWaiting(ctx, tenantID, out.Issues); err != nil {
		return out, err
	}
	return out, s.fillUnread(ctx, tenantID, f.Viewer, out.Issues)
}

// notifVisible hides notifications about issues the recipient may no longer see (an old notification about a
// private issue of somebody else, for instance one written before the visibility rule was tightened).
const notifVisible = `(n.issue_id IS NULL OR i.visibility = 'all' OR i.author_id = n.user_id)`

// fillUnread sets Issue.Unread from the viewer's unread notifications.
func (s *Store) fillUnread(ctx context.Context, tenantID, viewer int64, list []Issue) error {
	if len(list) == 0 || viewer == 0 {
		return nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT n.issue_id, COUNT(*) FROM notifications n JOIN issues i ON i.id = n.issue_id
		WHERE n.tenant_id = ? AND n.user_id = ? AND n.read_at IS NULL AND `+notifVisible+` GROUP BY n.issue_id`, tenantID, viewer)
	if err != nil {
		return err
	}
	defer rows.Close()
	unread := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		unread[id] = n
	}
	for i := range list {
		list[i].Unread = unread[list[i].ID]
	}
	return rows.Err()
}

// IssueCounts returns the number of issues per list tab for the viewer.
func (s *Store) IssueCounts(ctx context.Context, tenantID, viewer int64) (map[string]int, error) {
	var all, scheduled, following, mine, waiting int
	err := s.DB.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(i.status != 'closed'), 0),
		COALESCE(SUM(EXISTS (SELECT 1 FROM entries e WHERE e.issue_id = i.id AND e.state = 'scheduled')), 0),
		COALESCE(SUM(EXISTS (SELECT 1 FROM subscriptions sb WHERE sb.issue_id = i.id AND sb.user_id = ? AND sb.active = 1)), 0),
		COALESCE(SUM(i.author_id = ?), 0),
		COALESCE(SUM(i.status = 'waiting'), 0)
		FROM issues i WHERE i.tenant_id = ?`+visible, viewer, viewer, tenantID, viewer).Scan(&all, &scheduled, &following, &mine, &waiting)
	return map[string]int{"all": all, "scheduled": scheduled, "following": following, "mine": mine, "waiting": waiting}, err
}

func (s *Store) entry(ctx context.Context, id int64) (Entry, error) {
	return scanEntry(s.DB.QueryRowContext(ctx, entrySelect+` WHERE e.id = ?`, id))
}

// EntryRef returns the community and issue an entry belongs to.
func (s *Store) EntryRef(ctx context.Context, entryID int64) (tenantID, issueID int64, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT tenant_id, issue_id FROM entries WHERE id = ?`, entryID).Scan(&tenantID, &issueID)
	return tenantID, issueID, notFound(err)
}

// EntryOf returns an entry of an issue.
func (s *Store) EntryOf(ctx context.Context, tenantID, issueID, entryID int64) (Entry, error) {
	return scanEntry(s.DB.QueryRowContext(ctx, entrySelect+` WHERE e.id = ? AND e.issue_id = ? AND e.tenant_id = ?`, entryID, issueID, tenantID))
}

// Entries returns the timeline of an issue with reactions to messages, as seen by viewer.
func (s *Store) Entries(ctx context.Context, tenantID, issueID, viewer int64) ([]Entry, error) {
	rows, err := s.DB.QueryContext(ctx, entrySelect+` WHERE e.tenant_id = ? AND e.issue_id = ? ORDER BY e.id`, tenantID, issueID)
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
	files, err := s.issueAttachments(ctx, tenantID, issueID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Attachments = files[out[i].ID]
	}
	// one set of queries for the whole thread, not five per message
	if err := s.fillReactionsBatch(ctx, tenantID, issueID, viewer, out); err != nil {
		return nil, err
	}
	return out, nil
}

// AddEntry appends a comment, status note or manager reply to an issue's timeline.
// A manager reply marks the issue answered. Messages to the manager use ScheduleMessage.
func (s *Store) AddEntry(ctx context.Context, tenantID, issueID int64, kind string, authorID int64, label, body string) (Entry, error) {
	return s.AddEntryWith(ctx, tenantID, issueID, kind, authorID, label, body, nil, "")
}

// AddEntryWith is AddEntry with files the author uploaded earlier (their ids) and an optional submission
// token: a second call with the same token returns *ErrDuplicate instead of adding another entry.
func (s *Store) AddEntryWith(ctx context.Context, tenantID, issueID int64, kind string, authorID int64, label, body string, attach []int64, token string) (Entry, error) {
	if kind == "to_manager" {
		return s.ScheduleMessageWith(ctx, tenantID, issueID, authorID, label, body, s.Now(), attach, token)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.claimSubmission(ctx, tx, authorID, token, "entry", Fingerprint(kind, fmt.Sprint(issueID), body, fmt.Sprint(attach))); err != nil {
		return Entry{}, err
	}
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
	if err := s.attachTx(ctx, tx, tenantID, issueID, id, authorID, attach); err != nil {
		return Entry{}, err
	}
	if err := s.finishSubmission(ctx, tx, authorID, token, issueID, id); err != nil {
		return Entry{}, err
	}
	if kind == "manager_reply" {
		var from string
		if err = tx.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ? AND tenant_id = ?`, issueID, tenantID).Scan(&from); err == nil {
			_, err = s.markReply(ctx, tx, tenantID, issueID, from)
		}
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

// ErrClosed is returned when something cannot be done in a closed issue.
var ErrClosed = errors.New("issue is closed")

// PendingError says that closing an issue would cancel messages that wait to go out.
type PendingError struct{ Pending, InFlight int }

func (e *PendingError) Error() string {
	return fmt.Sprintf("%d messages to the manager are waiting to be sent", e.Pending)
}

// CloseResult says what closing an issue did.
type CloseResult struct {
	Entry     Entry
	Cancelled int // messages withdrawn from the queue
	InFlight  int // messages already being handed to the mail server; they are not withdrawn
}

// CloseIssue closes an issue in one transaction. Messages to the manager that still wait (scheduled,
// queued, retrying) are withdrawn only when cancelPending is set; otherwise nothing changes and a
// *PendingError is returned. A message that is being handed to the mail server right now cannot be
// taken back: it finishes as sent or failed and is recorded in the history.
func (s *Store) CloseIssue(ctx context.Context, tenantID, issueID int64, actor User, cancelPending bool) (CloseResult, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return CloseResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT e.id, e.state, COALESCE(o.status, '') FROM entries e LEFT JOIN outbox o ON o.entry_id = e.id
		WHERE e.issue_id = ? AND e.tenant_id = ? AND e.kind = 'to_manager' AND e.state IN ('scheduled', 'queued', 'retrying')`, issueID, tenantID)
	if err != nil {
		return CloseResult{}, err
	}
	var waiting, inFlight []int64
	for rows.Next() {
		var id int64
		var state, out string
		if err := rows.Scan(&id, &state, &out); err != nil {
			_ = rows.Close()
			return CloseResult{}, err
		}
		if out == "sending" {
			inFlight = append(inFlight, id)
		} else {
			waiting = append(waiting, id)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return CloseResult{}, err
	}
	if len(waiting)+len(inFlight) > 0 && !cancelPending {
		return CloseResult{}, &PendingError{Pending: len(waiting) + len(inFlight), InFlight: len(inFlight)}
	}
	for _, id := range waiting {
		if _, err := tx.ExecContext(ctx, `UPDATE entries SET state = 'cancelled' WHERE id = ?`, id); err != nil {
			return CloseResult{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE outbox SET status = 'cancelled', claimed_at = NULL WHERE entry_id = ? AND status IN ('pending', 'unsure')`, id); err != nil {
			return CloseResult{}, err
		}
	}
	id, err := s.transitionEntry(ctx, tx, tenantID, issueID, actor, StatusChange{To: "closed"})
	if err != nil {
		return CloseResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return CloseResult{}, err
	}
	e, err := s.entry(ctx, id)
	return CloseResult{Entry: e, Cancelled: len(waiting), InFlight: len(inFlight)}, err
}

// ReopenIssue opens a closed issue again.
func (s *Store) ReopenIssue(ctx context.Context, tenantID, issueID int64, actor User) (Entry, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = tx.Rollback() }()
	id, err := s.transitionEntry(ctx, tx, tenantID, issueID, actor, StatusChange{To: "waiting"})
	if err != nil {
		return Entry{}, err
	}
	if err := tx.Commit(); err != nil {
		return Entry{}, err
	}
	return s.entry(ctx, id)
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

// ManagerIssueFollowers receives new manager messages, including members following all new issues.
func (s *Store) ManagerIssueFollowers(ctx context.Context, tenantID int64) ([]Follower, error) {
	return s.followers(ctx, `SELECT `+prefixed("u.", userCols)+`, `+prefixed("m.", membershipCols)+`
		FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.tenant_id = ? AND m.status = 'approved' AND (m.follow_new = 1 OR m.follow_manager = 1)`, tenantID)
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

// Path is where a notification leads: its issue, or the announcements for an announcement.
func (n Notification) Path(slug string) string {
	switch {
	case n.Number > 0:
		return fmt.Sprintf("/%s/sprawy/%d", slug, n.Number)
	case n.Kind == "announcement":
		return "/" + slug + "/ogloszenia"
	}
	return "/" + slug + "/"
}

// AddNotification stores an in-app notice for a user.
func (s *Store) AddNotification(ctx context.Context, tenantID, userID, issueID int64, kind, text string) error {
	_, err := s.AddNotificationOnce(ctx, tenantID, userID, issueID, kind, text, "")
	return err
}

// AddNotificationOnce stores a notice unless the user already has one with the same dedupe key
// (an empty key never matches). It reports whether a new notice was stored.
func (s *Store) AddNotificationOnce(ctx context.Context, tenantID, userID, issueID int64, kind, text, dedupeKey string) (bool, error) {
	_, fresh, err := s.AddNotificationOnceID(ctx, tenantID, userID, issueID, kind, text, dedupeKey)
	return fresh, err
}

// AddNotificationOnceID is AddNotificationOnce that also returns the id of the new notification (0 when the
// same one already existed). An issue id of 0 means a notification that is about no issue (an announcement).
func (s *Store) AddNotificationOnceID(ctx context.Context, tenantID, userID, issueID int64, kind, text, dedupeKey string) (id int64, fresh bool, err error) {
	var issue any
	if issueID > 0 {
		issue = issueID
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO notifications (tenant_id, user_id, issue_id, kind, text, created_at, dedupe_key) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		tenantID, userID, issue, kind, text, s.ts(), dedupeKey)
	if err != nil {
		return 0, false, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return 0, false, nil
	}
	id, _ = res.LastInsertId()
	return id, true, nil
}

// NotificationRef is what a push message needs to know about a notification.
type NotificationRef struct {
	ID, TenantID, UserID, IssueID int64
	Kind, Text                    string
}

// NotificationByID loads a notification.
func (s *Store) NotificationByID(ctx context.Context, id int64) (NotificationRef, error) {
	var n NotificationRef
	err := s.DB.QueryRowContext(ctx, `SELECT id, tenant_id, user_id, COALESCE(issue_id, 0), kind, text FROM notifications WHERE id = ?`, id).Scan(&n.ID, &n.TenantID, &n.UserID, &n.IssueID, &n.Kind, &n.Text)
	return n, notFound(err)
}

// UnreadCount returns the number of unread notices.
func (s *Store) UnreadCount(ctx context.Context, tenantID, userID int64) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications n LEFT JOIN issues i ON i.id = n.issue_id
		WHERE n.tenant_id = ? AND n.user_id = ? AND n.read_at IS NULL AND `+notifVisible, tenantID, userID).Scan(&n)
	return n, err
}

// Notifications lists the latest notices of a user in a community.
func (s *Store) Notifications(ctx context.Context, tenantID, userID int64) ([]Notification, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT n.id, COALESCE(n.issue_id, 0), COALESCE(i.number, 0), n.kind, n.text, n.created_at, n.read_at IS NOT NULL
		FROM notifications n LEFT JOIN issues i ON i.id = n.issue_id
		WHERE n.tenant_id = ? AND n.user_id = ? AND `+notifVisible+` ORDER BY n.id DESC LIMIT 50`, tenantID, userID)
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

// NextIssueNumber is the number the next issue of the community will get (for the preview only).
func (s *Store) NextIssueNumber(ctx context.Context, tenantID int64) (int64, error) {
	var n int64
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM issues WHERE tenant_id = ?`, tenantID).Scan(&n)
	return n, err
}
