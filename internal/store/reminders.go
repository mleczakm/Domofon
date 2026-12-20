package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/workday"
)

// DefaultReminderDays are the starting thresholds, in working days of silence from the manager.
const DefaultReminderDays = "3,7,14,30"

// Positions of the thresholds.
const (
	LevelBadge      = 0 // a mark on the issue
	LevelNudge      = 1 // propose a nudge to the manager
	LevelAdmin      = 2 // signal to the administration
	LevelEscalation = 3 // propose an escalation
)

func orDefault(v, d string) string {
	if strings.TrimSpace(v) == "" {
		return d
	}
	return v
}

// ParseReminderDays reads four increasing thresholds ("3,7,14,30"), each 1–120 working days.
func ParseReminderDays(v string) ([4]int, error) {
	var out [4]int
	parts := strings.Split(orDefault(v, DefaultReminderDays), ",")
	if len(parts) != 4 {
		return out, errors.New("Podaj cztery progi oddzielone przecinkami, np. 3, 7, 14, 30.")
	}
	for i, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 1 || n > 120 {
			return out, errors.New("Każdy próg to liczba dni roboczych od 1 do 120.")
		}
		if i > 0 && n <= out[i-1] {
			return out, errors.New("Progi muszą rosnąć, np. 3, 7, 14, 30.")
		}
		out[i] = n
	}
	return out, nil
}

// Thresholds of the community; a stored value that cannot be read falls back to the defaults.
func (t Tenant) Thresholds() [4]int {
	d, err := ParseReminderDays(t.ReminderDays)
	if err != nil {
		d, _ = ParseReminderDays(DefaultReminderDays)
	}
	return d
}

// Level is how many thresholds the days of silence have reached (0–4).
func (t Tenant) Level(days int) int {
	n := 0
	for _, th := range t.Thresholds() {
		if days >= th {
			n++
		}
	}
	return n
}

// Waiting describes an issue that waits for the manager.
type Waiting struct {
	Issue Issue
	Since time.Time // start of the waiting period: the last message that reached the manager, or the reopening
	Days  int       // working days of silence
}

// waitingSince is the start of the current waiting period of issues: the later of the last message whose
// delivery to the manager is confirmed (not simulated, not of unknown outcome) and the last move to
// "waiting" (reopening starts a new period). It is NULL while no delivery is confirmed: silence is not
// counted from a message that may never have left the server.
const waitingSince = `(SELECT CASE WHEN c.at IS NULL THEN NULL ELSE MAX(c.at, COALESCE((SELECT MAX(x.created_at) FROM issue_transitions x WHERE x.issue_id = i.id AND x.to_status = 'waiting'), c.at)) END
	FROM (SELECT (SELECT e.sent_at FROM entries e WHERE e.issue_id = i.id AND e.kind = 'to_manager' AND e.state = 'sent' AND e.delivery IN ('smtp', 'manual') AND e.sent_at IS NOT NULL ORDER BY e.sent_at DESC, e.id DESC LIMIT 1) AS at) c)`

// WaitingIssues lists the issues of a community that wait for the manager, with their working days of silence.
func (s *Store) WaitingIssues(ctx context.Context, tenantID int64, now time.Time) ([]Waiting, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.id, `+waitingSince+` FROM issues i WHERE i.tenant_id = ? AND i.status = 'waiting' ORDER BY i.number`, tenantID)
	if err != nil {
		return nil, err
	}
	type row struct {
		id    int64
		since time.Time
	}
	var list []row
	for rows.Next() {
		var r row
		var at sql.NullString
		if err := rows.Scan(&r.id, &at); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if !at.Valid {
			continue // no confirmed delivery: nothing to wait for yet
		}
		r.since = ParseTime(at.String)
		list = append(list, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Waiting, 0, len(list))
	for _, r := range list {
		i, err := s.IssueByID(ctx, tenantID, r.id)
		if err != nil {
			return nil, err
		}
		out = append(out, Waiting{Issue: i, Since: r.since, Days: workday.Elapsed(r.since, now)})
	}
	return out, nil
}

// WaitingOf is the waiting period of one issue; ok is false when it is not waiting.
func (s *Store) WaitingOf(ctx context.Context, tenantID int64, issue Issue, now time.Time) (Waiting, bool, error) {
	if issue.Status != "waiting" {
		return Waiting{}, false, nil
	}
	var at sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT `+waitingSince+` FROM issues i WHERE i.id = ? AND i.tenant_id = ?`, issue.ID, tenantID).Scan(&at)
	if err != nil {
		return Waiting{}, false, notFound(err)
	}
	if !at.Valid {
		return Waiting{}, false, nil
	}
	since := ParseTime(at.String)
	return Waiting{Issue: issue, Since: since, Days: workday.Elapsed(since, now)}, true, nil
}

// Reminder is the event of one threshold in one waiting period.
type Reminder struct {
	ID        int64
	TenantID  int64
	IssueID   int64
	Anchor    int64 // start of the waiting period, Unix seconds
	Threshold int   // the number of working days
	Level     int   // position of the threshold, LevelBadge…
	Outcome   string
	CreatedAt time.Time
}

// Outcomes of a reminder.
const (
	RemindDue         = "due"          // recorded, its action is not done yet
	RemindDone        = "done"         // the action was done
	RemindSuperseded  = "superseded"   // a higher threshold was reached at the same time (after downtime)
	RemindNoRecipient = "no_recipient" // nobody to tell
	RemindPrivate     = "private"      // administrators have no access to a private issue
)

// ClaimReminders records the thresholds that waiting issues have reached and returns the events whose
// action is still to do. There is one event per threshold and waiting period: asking again returns only what
// is not done. Reminders are due on working days from 8:00 Warsaw time. After a longer downtime only the
// highest threshold reached is acted on; the lower ones are recorded as superseded.
func (s *Store) ClaimReminders(ctx context.Context, now time.Time) ([]Reminder, error) {
	local := now.In(workday.Warsaw)
	if !workday.IsWorkday(local) || local.Hour() < 8 {
		return s.dueReminders(ctx)
	}
	tenants, err := s.Tenants(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range tenants {
		waiting, err := s.WaitingIssues(ctx, t.ID, now)
		if err != nil {
			return nil, err
		}
		th := t.Thresholds()
		for _, w := range waiting {
			level := t.Level(w.Days)
			if level == 0 {
				continue
			}
			if err := s.recordReminders(ctx, t.ID, w, th, level); err != nil {
				return nil, err
			}
		}
	}
	return s.dueReminders(ctx)
}

func (s *Store) recordReminders(ctx context.Context, tenantID int64, w Waiting, th [4]int, level int) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	anchor := w.Since.Unix()
	// the highest threshold reached that was not recorded yet is the event to act on; the unrecorded lower ones are history
	fresh := []int{}
	for l := 0; l < level; l++ {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM reminders WHERE issue_id = ? AND anchor_id = ? AND threshold = ?`, w.Issue.ID, anchor, th[l]).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			fresh = append(fresh, l)
		}
	}
	for i, l := range fresh {
		outcome := RemindSuperseded
		if i == len(fresh)-1 {
			outcome = RemindDue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO reminders (tenant_id, issue_id, anchor_id, threshold, outcome, created_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			tenantID, w.Issue.ID, anchor, th[l], outcome, s.ts()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) dueReminders(ctx context.Context) ([]Reminder, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.id, r.tenant_id, r.issue_id, r.anchor_id, r.threshold, r.outcome, r.created_at, t.reminder_days
		FROM reminders r JOIN tenants t ON t.id = r.tenant_id JOIN issues i ON i.id = r.issue_id
		WHERE r.outcome = ? AND i.status = 'waiting' ORDER BY r.id`, RemindDue)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reminder
	for rows.Next() {
		var r Reminder
		var at, days string
		if err := rows.Scan(&r.ID, &r.TenantID, &r.IssueID, &r.Anchor, &r.Threshold, &r.Outcome, &at, &days); err != nil {
			return nil, err
		}
		r.CreatedAt = ParseTime(at)
		r.Level = Tenant{ReminderDays: days}.levelOf(r.Threshold)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (t Tenant) levelOf(threshold int) int {
	for i, v := range t.Thresholds() {
		if v == threshold {
			return i
		}
	}
	return 0
}

// FinishReminder records what was done for an event.
func (s *Store) FinishReminder(ctx context.Context, id int64, outcome string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE reminders SET outcome = ? WHERE id = ?`, outcome, id)
	return err
}

// IssueReminders lists the events of an issue, oldest first.
func (s *Store) IssueReminders(ctx context.Context, tenantID, issueID int64) ([]Reminder, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, tenant_id, issue_id, anchor_id, threshold, outcome, created_at FROM reminders WHERE tenant_id = ? AND issue_id = ? ORDER BY id`, tenantID, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reminder
	for rows.Next() {
		var r Reminder
		var at string
		if err := rows.Scan(&r.ID, &r.TenantID, &r.IssueID, &r.Anchor, &r.Threshold, &r.Outcome, &at); err != nil {
			return nil, err
		}
		r.CreatedAt = ParseTime(at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecentMessage reports whether somebody wrote to the manager in this issue within the last d.
func (s *Store) RecentMessage(ctx context.Context, issueID int64, d time.Duration) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries WHERE issue_id = ? AND kind = 'to_manager' AND state != 'cancelled' AND created_at > ?`,
		issueID, Format(s.Now().Add(-d))).Scan(&n)
	return n > 0, err
}

// SentMessages returns the messages of an issue that reached the manager, oldest first (for an escalation).
func (s *Store) SentMessages(ctx context.Context, issueID int64, limit int) ([]Entry, error) {
	rows, err := s.DB.QueryContext(ctx, entrySelect+` WHERE e.issue_id = ? AND e.kind = 'to_manager' AND e.state = 'sent' ORDER BY e.id LIMIT ?`, issueID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// fillWaiting sets the working days of silence and the reached level on the issues that wait for the manager.
func (s *Store) fillWaiting(ctx context.Context, tenantID int64, list []Issue) error {
	var t Tenant
	loaded := false
	now := s.Now()
	for i := range list {
		if list[i].Status != "waiting" {
			continue
		}
		if !loaded {
			var err error
			if t, err = s.TenantByID(ctx, tenantID); err != nil {
				return err
			}
			loaded = true
		}
		w, ok, err := s.WaitingOf(ctx, tenantID, list[i], now)
		if err != nil {
			return err
		}
		if ok {
			list[i].WaitingDays, list[i].WaitingLevel = w.Days, t.Level(w.Days)
		}
	}
	return nil
}
