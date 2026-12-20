package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ScheduleMessage queues a message to the manager that goes out at sendAt.
// It refuses a closed issue.
func (s *Store) ScheduleMessage(ctx context.Context, tenantID, issueID, authorID int64, label, body string, sendAt time.Time) (Entry, error) {
	return s.ScheduleMessageWith(ctx, tenantID, issueID, authorID, label, body, sendAt, nil, "")
}

// ScheduleMessageWith also attaches files the author uploaded earlier, in the same transaction. A non-empty
// token makes the call idempotent: a second call with the same token returns *ErrDuplicate.
func (s *Store) ScheduleMessageWith(ctx context.Context, tenantID, issueID, authorID int64, label, body string, sendAt time.Time, attach []int64, token string) (Entry, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.claimSubmission(ctx, tx, authorID, token, "message", Fingerprint("to_manager", fmt.Sprint(issueID), body, fmt.Sprint(attach))); err != nil {
		return Entry{}, err
	}
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ? AND tenant_id = ?`, issueID, tenantID).Scan(&status); err != nil {
		return Entry{}, notFound(err)
	}
	if status == "closed" {
		return Entry{}, ErrClosed
	}
	now := s.ts()
	res, err := tx.ExecContext(ctx, `INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, send_at, created_at) VALUES (?, ?, 'to_manager', ?, ?, ?, 'scheduled', ?, ?)`,
		tenantID, issueID, authorID, label, body, Format(sendAt), now)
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
	if _, err := tx.ExecContext(ctx, `UPDATE issues SET last_activity_at = ? WHERE id = ? AND tenant_id = ?`, now, issueID, tenantID); err != nil {
		return Entry{}, err
	}
	if err := tx.Commit(); err != nil {
		return Entry{}, err
	}
	return s.entry(ctx, id)
}

// DueMessage is a scheduled message whose time has come.
type DueMessage struct {
	TenantID int64
	IssueID  int64
	EntryID  int64
}

// DueMessages lists scheduled messages to the manager whose send time has passed.
func (s *Store) DueMessages(ctx context.Context) ([]DueMessage, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT tenant_id, issue_id, id FROM entries WHERE state = 'scheduled' AND send_at <= ? ORDER BY send_at, id LIMIT 50`, s.ts())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DueMessage
	for rows.Next() {
		var d DueMessage
		if err := rows.Scan(&d.TenantID, &d.IssueID, &d.EntryID); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Counts are the numbers shown to residents and the manager; every number counts flats, not people.
//
//	Affected  flats saying "it concerns me too" (a property of the issue)
//	Support   flats whose members all support this message (the author's flat included)
//	Object    flats whose members only object to it
//	Conflict  flats with both a supporting and an objecting member: shown as a disagreement, counted nowhere else
type Counts struct{ Affected, Support, Object, Conflict int }

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) counts(ctx context.Context, q queryer, tenantID, issueID, entryID, authorID int64) (Counts, error) {
	var c Counts
	if err := q.QueryRowContext(ctx, `SELECT COUNT(DISTINCT m.unit) FROM supporters sp
		JOIN memberships m ON m.user_id = sp.user_id AND m.tenant_id = ? AND m.status = 'approved' WHERE sp.issue_id = ?`, tenantID, issueID).Scan(&c.Affected); err != nil {
		return c, err
	}
	support, object := map[string]bool{}, map[string]bool{}
	var unit string
	err := q.QueryRowContext(ctx, `SELECT unit FROM memberships WHERE tenant_id = ? AND user_id = ?`, tenantID, authorID).Scan(&unit)
	if err == nil {
		support[unit] = true // the author's flat supports the author's own message
	} else if !errors.Is(err, sql.ErrNoRows) {
		return c, err
	}
	rows, err := q.QueryContext(ctx, `SELECT r.kind, m.unit FROM reactions r
		JOIN memberships m ON m.user_id = r.user_id AND m.tenant_id = ? AND m.status = 'approved' WHERE r.entry_id = ?`, tenantID, entryID)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		if err := rows.Scan(&kind, &unit); err != nil {
			return c, err
		}
		if kind == "support" {
			support[unit] = true
		} else {
			object[unit] = true
		}
	}
	if err := rows.Err(); err != nil {
		return c, err
	}
	for u := range support {
		if object[u] {
			c.Conflict++
		} else {
			c.Support++
		}
	}
	for u := range object {
		if !support[u] {
			c.Object++
		}
	}
	return c, nil
}

// MessageCounts returns the current counts of a message to the manager.
func (s *Store) MessageCounts(ctx context.Context, tenantID, issueID, entryID, authorID int64) (Counts, error) {
	return s.counts(ctx, s.DB, tenantID, issueID, entryID, authorID)
}

// ErrCountsChanged is returned by ReleaseMessage when a reaction arrived after the e-mail text was
// prepared: prepare it again with the new counts.
var ErrCountsChanged = errors.New("counts changed while the message was prepared")

// ReleaseMessage moves a scheduled message to the queue: it becomes 'queued' and its mail is stored in the
// outbox in one transaction, with the counts frozen. The counts the e-mail text was built from must still
// be true inside the transaction (ErrCountsChanged otherwise), so a reaction and the release can never
// disagree. It returns false when the message was already released or withdrawn, or the issue is closed.
func (s *Store) ReleaseMessage(ctx context.Context, tenantID, issueID, entryID int64, want Counts, m OutMail) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var state string
	var author sql.NullInt64
	var status, visibility string
	err = tx.QueryRowContext(ctx, `SELECT e.state, e.author_id, i.status, i.visibility FROM entries e JOIN issues i ON i.id = e.issue_id
		WHERE e.id = ? AND e.issue_id = ? AND e.tenant_id = ?`, entryID, issueID, tenantID).Scan(&state, &author, &status, &visibility)
	if err != nil {
		return false, notFound(err)
	}
	if state != "scheduled" || status == "closed" {
		return false, nil
	}
	c, err := s.counts(ctx, tx, tenantID, issueID, entryID, author.Int64)
	if err != nil {
		return false, err
	}
	if c != want {
		return false, ErrCountsChanged
	}
	now := s.ts()
	if _, err := tx.ExecContext(ctx, `UPDATE entries SET state = 'queued', released_at = ?, failure_code = '',
		snap_affected = ?, snap_support = ?, snap_object = ?, snap_conflict = ? WHERE id = ?`, now, c.Affected, c.Support, c.Object, c.Conflict, entryID); err != nil {
		return false, err
	}
	if err := s.markMessageOut(ctx, tx, tenantID, issueID); err != nil {
		return false, err
	}
	m.TenantID, m.EntryID, m.Kind, m.Priority = tenantID, entryID, "manager", PrioManager
	m.ThreadKey = threadKey(tenantID, issueID)
	m.DedupeKey = "entry:" + itoa(entryID)
	m.Private = visibility == "private"
	if _, _, err := s.insertOutbox(ctx, tx, m, now); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func threadKey(tenantID, issueID int64) string { return "t" + itoa(tenantID) + ":i" + itoa(issueID) }

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// FailRelease records that a scheduled message cannot go out at all (no or invalid address of the manager).
// The text is kept; once the address is fixed RetryMessage sends it. It reports whether the state changed.
func (s *Store) FailRelease(ctx context.Context, tenantID, entryID int64, code string) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE entries SET state = 'failed', failure_code = ?, released_at = ? WHERE id = ? AND tenant_id = ? AND state = 'scheduled'`,
		code, s.ts(), entryID, tenantID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// SendNow moves a scheduled message's send time to now.
func (s *Store) SendNow(ctx context.Context, tenantID, entryID int64) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE entries SET send_at = ? WHERE id = ? AND tenant_id = ? AND state = 'scheduled'`, s.ts(), entryID, tenantID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// WithdrawResult says what withdrawing a message did.
type WithdrawResult int

// Outcomes of WithdrawMessage.
const (
	Withdrawn WithdrawResult = iota
	WithdrawGone
	WithdrawInFlight
)

// WithdrawMessage cancels a message that has not gone out: scheduled, queued, retrying or failed.
// Its mail is taken out of the queue in the same transaction. When it was the issue's only message
// the issue is closed. A message already being handed to the mail server cannot be taken back.
func (s *Store) WithdrawMessage(ctx context.Context, tenantID, issueID, entryID int64) (WithdrawResult, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return WithdrawGone, err
	}
	defer func() { _ = tx.Rollback() }()
	var state, out string
	err = tx.QueryRowContext(ctx, `SELECT e.state, COALESCE(o.status, '') FROM entries e LEFT JOIN outbox o ON o.entry_id = e.id
		WHERE e.id = ? AND e.issue_id = ? AND e.tenant_id = ? AND e.kind = 'to_manager'`, entryID, issueID, tenantID).Scan(&state, &out)
	if err != nil {
		return WithdrawGone, notFound(err)
	}
	switch state {
	case "scheduled", "queued", "retrying", "failed":
	default:
		return WithdrawGone, nil
	}
	if out == "sending" {
		return WithdrawInFlight, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entries SET state = 'cancelled' WHERE id = ?`, entryID); err != nil {
		return WithdrawGone, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE outbox SET status = 'cancelled', claimed_at = NULL WHERE entry_id = ? AND status IN ('pending', 'unsure', 'failed')`, entryID); err != nil {
		return WithdrawGone, err
	}
	var left int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries WHERE issue_id = ? AND kind = 'to_manager' AND state IN ('scheduled', 'queued', 'retrying', 'sent', 'failed')`, issueID).Scan(&left); err != nil {
		return WithdrawGone, err
	}
	if left == 0 {
		if _, err := s.setStatusTx(ctx, tx, tenantID, issueID, "closed", ReasonWithdrawn, User{}, "", "", 0); err != nil {
			return WithdrawGone, err
		}
	}
	return Withdrawn, tx.Commit()
}

// Errors of RetryMessage.
var (
	ErrNotFailed    = errors.New("message did not fail")
	ErrNeedsConfirm = errors.New("delivery is uncertain: confirm before sending again")
)

// RetryMessage sends a failed message again. to is the manager's current address (empty keeps the stored one).
// A message whose delivery is uncertain (the connection broke after the data was handed over) needs
// allowUnsure: the person has checked that the manager did not get it. The Message-ID stays the same.
// A message that failed before it reached the outbox goes back to 'scheduled' for the dispatcher.
func (s *Store) RetryMessage(ctx context.Context, tenantID, issueID, entryID int64, to string, allowUnsure bool) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var state, code, issue string
	var outID sql.NullInt64
	var out sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT e.state, e.failure_code, i.status, o.id, o.status FROM entries e JOIN issues i ON i.id = e.issue_id
		LEFT JOIN outbox o ON o.entry_id = e.id WHERE e.id = ? AND e.issue_id = ? AND e.tenant_id = ? AND e.kind = 'to_manager'`, entryID, issueID, tenantID).
		Scan(&state, &code, &issue, &outID, &out)
	if err != nil {
		return notFound(err)
	}
	if state != "failed" {
		return ErrNotFailed
	}
	if issue == "closed" {
		return ErrClosed
	}
	if code == FailUnknown && !allowUnsure {
		return ErrNeedsConfirm
	}
	now := s.ts()
	if outID.Valid {
		if _, err := tx.ExecContext(ctx, `UPDATE outbox SET status = 'pending', attempts = 0, next_attempt_at = ?, last_error = '', claimed_at = NULL,
			to_addr = CASE WHEN ? != '' THEN ? ELSE to_addr END WHERE id = ?`, now, to, to, outID.Int64); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE entries SET state = 'queued', failure_code = '' WHERE id = ?`, entryID)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE entries SET state = 'scheduled', send_at = ?, failure_code = '' WHERE id = ?`, now, entryID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// MarkDelivered records that a person verified that an uncertain message reached the manager.
func (s *Store) MarkDelivered(ctx context.Context, tenantID, issueID, entryID int64) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.ts()
	res, err := tx.ExecContext(ctx, `UPDATE entries SET state = 'sent', sent_at = ?, delivery = 'manual', failure_code = ''
		WHERE id = ? AND issue_id = ? AND tenant_id = ? AND state = 'failed' AND failure_code = ?`, now, entryID, issueID, tenantID, FailUnknown)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE outbox SET status = 'sent', sent_at = ? WHERE entry_id = ? AND status = 'unsure'`, now, entryID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// MarkSimulatedEntry records a message that was only simulated (development seed data): nothing is sent.
func (s *Store) MarkSimulatedEntry(ctx context.Context, tenantID, entryID int64) error {
	now := s.ts()
	if _, err := s.DB.ExecContext(ctx, `UPDATE entries SET state = 'sent', sent_at = ?, released_at = ?, delivery = 'simulated' WHERE id = ? AND tenant_id = ? AND state = 'scheduled'`, now, now, entryID, tenantID); err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var issueID int64
	if err := tx.QueryRowContext(ctx, `SELECT issue_id FROM entries WHERE id = ?`, entryID).Scan(&issueID); err != nil {
		return err
	}
	if err := s.markMessageOut(ctx, tx, tenantID, issueID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetReaction records support or objection to a scheduled message; kind "" removes the vote.
// The check that the message is still scheduled and the write happen in one transaction, so a vote is
// either counted in the numbers frozen at release or rejected (ErrNotFound), never lost in between.
// A vote concerns this message only: it does not touch "it concerns me too". Voting follows the issue
// unless the user switched following off.
func (s *Store) SetReaction(ctx context.Context, tenantID, issueID, entryID, userID int64, kind, reason string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var state, visibility string
	err = tx.QueryRowContext(ctx, `SELECT e.state, i.visibility FROM entries e JOIN issues i ON i.id = e.issue_id
		WHERE e.id = ? AND e.issue_id = ? AND e.tenant_id = ? AND e.kind = 'to_manager'`, entryID, issueID, tenantID).Scan(&state, &visibility)
	if err != nil {
		return notFound(err)
	}
	if state != "scheduled" || visibility == "private" {
		return ErrNotFound
	}
	if kind == "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM reactions WHERE entry_id = ? AND user_id = ?`, entryID, userID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO reactions (entry_id, user_id, kind, reason, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (entry_id, user_id) DO UPDATE SET kind = excluded.kind, reason = excluded.reason, created_at = excluded.created_at`,
		entryID, userID, kind, reason, s.ts()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO subscriptions (issue_id, user_id, active) VALUES (?, ?, 1)`, issueID, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// ReactionOf returns a user's reaction to a message ("support", "object" or "").
func (s *Store) ReactionOf(ctx context.Context, entryID, userID int64) (string, error) {
	var kind string
	err := s.DB.QueryRowContext(ctx, `SELECT kind FROM reactions WHERE entry_id = ? AND user_id = ?`, entryID, userID).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return kind, err
}

// fillReactions sets the counts of a message (live while it is scheduled, the frozen ones afterwards),
// the viewer's own vote and the objections.
func (s *Store) fillReactions(ctx context.Context, tenantID int64, e *Entry, viewer int64) error {
	if !e.Frozen {
		c, err := s.counts(ctx, s.DB, tenantID, e.IssueID, e.ID, e.AuthorID)
		if err != nil {
			return err
		}
		e.Affected, e.Support, e.Object, e.Conflict = c.Affected, c.Support, c.Object, c.Conflict
	}
	e.Mine = ""
	if viewer > 0 {
		kind, err := s.ReactionOf(ctx, e.ID, viewer)
		if err != nil {
			return err
		}
		e.Mine = kind
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT u.first_name, u.last_name, COALESCE(m.unit, ''), r.reason FROM reactions r
		JOIN users u ON u.id = r.user_id LEFT JOIN memberships m ON m.user_id = r.user_id AND m.tenant_id = ?
		WHERE r.entry_id = ? AND r.kind = 'object' ORDER BY r.created_at`, tenantID, e.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	e.Objections = nil
	for rows.Next() {
		var u User
		var unit string
		var o Objection
		if err := rows.Scan(&u.FirstName, &u.LastName, &unit, &o.Reason); err != nil {
			return err
		}
		o.Label = u.ShortName()
		if unit != "" {
			o.Label += " · lok. " + unit
		}
		e.Objections = append(e.Objections, o)
	}
	return rows.Err()
}

// Reactions returns a message with its counts, as seen by nobody in particular.
func (s *Store) Reactions(ctx context.Context, tenantID int64, e Entry) (Entry, error) {
	err := s.fillReactions(ctx, tenantID, &e, 0)
	return e, err
}

// fillReactionsBatch does for every message to the manager of an issue what fillReactions does for one, with
// a fixed number of queries: the live counts (for messages not yet released), the viewer's votes and the
// objections come from four queries whatever the length of the thread.
func (s *Store) fillReactionsBatch(ctx context.Context, tenantID, issueID, viewer int64, es []Entry) error {
	var idx []int
	for i := range es {
		if es[i].Kind == "to_manager" {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return nil
	}
	pos := map[int64]int{}
	for _, i := range idx {
		pos[es[i].ID] = i
	}
	var affected int
	live := false
	for _, i := range idx {
		if !es[i].Frozen {
			live = true
		}
	}
	type votes struct{ support, object map[string]bool }
	byEntry := map[int64]*votes{}
	authorUnit := map[int64]string{}
	if live {
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(DISTINCT m.unit) FROM supporters sp
			JOIN memberships m ON m.user_id = sp.user_id AND m.tenant_id = ? AND m.status = 'approved' WHERE sp.issue_id = ?`, tenantID, issueID).Scan(&affected); err != nil {
			return err
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT r.entry_id, r.kind, m.unit FROM reactions r
			JOIN entries e ON e.id = r.entry_id
			JOIN memberships m ON m.user_id = r.user_id AND m.tenant_id = ? AND m.status = 'approved' WHERE e.issue_id = ?`, tenantID, issueID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var kind, unit string
			if err := rows.Scan(&id, &kind, &unit); err != nil {
				_ = rows.Close()
				return err
			}
			v := byEntry[id]
			if v == nil {
				v = &votes{map[string]bool{}, map[string]bool{}}
				byEntry[id] = v
			}
			if kind == "support" {
				v.support[unit] = true
			} else {
				v.object[unit] = true
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		urows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT m.user_id, m.unit FROM memberships m JOIN entries e ON e.author_id = m.user_id
			WHERE m.tenant_id = ? AND e.issue_id = ? AND e.kind = 'to_manager'`, tenantID, issueID)
		if err != nil {
			return err
		}
		for urows.Next() {
			var uid int64
			var unit string
			if err := urows.Scan(&uid, &unit); err != nil {
				_ = urows.Close()
				return err
			}
			authorUnit[uid] = unit
		}
		_ = urows.Close()
		if err := urows.Err(); err != nil {
			return err
		}
	}
	mine := map[int64]string{}
	if viewer > 0 {
		rows, err := s.DB.QueryContext(ctx, `SELECT r.entry_id, r.kind FROM reactions r JOIN entries e ON e.id = r.entry_id WHERE e.issue_id = ? AND r.user_id = ?`, issueID, viewer)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var kind string
			if err := rows.Scan(&id, &kind); err != nil {
				_ = rows.Close()
				return err
			}
			mine[id] = kind
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	orows, err := s.DB.QueryContext(ctx, `SELECT r.entry_id, u.first_name, u.last_name, COALESCE(m.unit, ''), r.reason FROM reactions r
		JOIN entries e ON e.id = r.entry_id JOIN users u ON u.id = r.user_id LEFT JOIN memberships m ON m.user_id = r.user_id AND m.tenant_id = ?
		WHERE e.issue_id = ? AND r.kind = 'object' ORDER BY r.created_at`, tenantID, issueID)
	if err != nil {
		return err
	}
	objections := map[int64][]Objection{}
	for orows.Next() {
		var id int64
		var u User
		var unit string
		var o Objection
		if err := orows.Scan(&id, &u.FirstName, &u.LastName, &unit, &o.Reason); err != nil {
			_ = orows.Close()
			return err
		}
		o.Label = u.ShortName()
		if unit != "" {
			o.Label += " · lok. " + unit
		}
		objections[id] = append(objections[id], o)
	}
	_ = orows.Close()
	if err := orows.Err(); err != nil {
		return err
	}
	for _, i := range idx {
		e := &es[i]
		if !e.Frozen {
			support, object := map[string]bool{}, map[string]bool{}
			if u, ok := authorUnit[e.AuthorID]; ok {
				support[u] = true // the author's flat supports the author's own message
			}
			if v := byEntry[e.ID]; v != nil {
				for u := range v.support {
					support[u] = true
				}
				for u := range v.object {
					object[u] = true
				}
			}
			c := Counts{Affected: affected}
			for u := range support {
				if object[u] {
					c.Conflict++
				} else {
					c.Support++
				}
			}
			for u := range object {
				if !support[u] {
					c.Object++
				}
			}
			e.Affected, e.Support, e.Object, e.Conflict = c.Affected, c.Support, c.Object, c.Conflict
		}
		e.Mine = mine[e.ID]
		e.Objections = objections[e.ID]
	}
	return nil
}
