package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Reasons of a status transition.
const (
	ReasonManual          = "manual"
	ReasonAuthorConfirmed = "author_confirmed"
	ReasonReply           = "reply"
	ReasonReplyAfterRes   = "reply_after_resolved"
	ReasonMessage         = "message"
	ReasonMessageAfterRes = "message_after_resolved"
	ReasonReopened        = "reopened"
	ReasonWithdrawn       = "withdrawn"
)

// Transition is one change of an issue's status.
type Transition struct {
	ID         int64
	At         time.Time
	From, To   string
	ActorID    int64
	Actor      string // empty for a change made by the system
	System     bool
	Reason     string
	Note       string
	DeclaredOn time.Time // zero when none
	EntryID    int64
}

// Errors of status changes.
var (
	ErrBadTransition = errors.New("this change of status is not possible")
	ErrInvalidChange = errors.New("the data of the status change are invalid")
)

// StatusChange asks to move an issue to a new status.
type StatusChange struct {
	To         string // in_progress, resolved, waiting (reopen) or closed
	DeclaredOn string // YYYY-MM-DD, only for in_progress
	Note       string
}

// DateLayout is how declared dates are written.
const DateLayout = "2006-01-02"

// Validate returns field errors (keys declared_on, note); an empty map means the change is acceptable.
func (c StatusChange) Validate(now time.Time) map[string]string {
	errs := map[string]string{}
	n := len([]rune(strings.TrimSpace(c.Note)))
	switch c.To {
	case "in_progress":
		if c.DeclaredOn != "" {
			d, err := time.Parse(DateLayout, c.DeclaredOn)
			today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
			switch {
			case err != nil:
				errs["declared_on"] = "Podaj datę w formacie RRRR-MM-DD."
			case d.Before(today):
				errs["declared_on"] = "Data realizacji nie może być z przeszłości."
			case d.After(today.AddDate(2, 0, 0)):
				errs["declared_on"] = "Data realizacji jest za daleko (najwyżej 2 lata)."
			}
		}
		if n > 1000 {
			errs["note"] = "Notatka może mieć do 1000 znaków."
		}
	case "resolved":
		if n < 3 || n > 2000 {
			errs["note"] = "Opisz rozwiązanie (od 3 do 2000 znaków)."
		}
	case "closed", "waiting":
		if n > 1000 {
			errs["note"] = "Notatka może mieć do 1000 znaków."
		}
	default:
		errs["status"] = "Nieznany status."
	}
	return errs
}

func formatDeclared(d string) string {
	t, err := time.Parse(DateLayout, d)
	if err != nil {
		return d
	}
	return t.Format("02.01.2006")
}

// setStatusTx moves an issue to a status and records the transition. It writes no timeline entry.
// It returns the previous status; a change to the same status is ignored.
func (s *Store) setStatusTx(ctx context.Context, tx *sql.Tx, tenantID, issueID int64, to, reason string, actor User, note, declared string, entryID int64) (string, error) {
	var from string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ? AND tenant_id = ?`, issueID, tenantID).Scan(&from); err != nil {
		return "", notFound(err)
	}
	if from == to {
		if to == "in_progress" && declared != "" { // the date is updated, not a new status
			_, err := tx.ExecContext(ctx, `UPDATE issues SET declared_on = ?, last_activity_at = ? WHERE id = ?`, declared, s.ts(), issueID)
			return from, err
		}
		return from, nil
	}
	now := s.ts()
	set := `status = ?, last_activity_at = ?`
	args := []any{to, now}
	switch to {
	case "in_progress":
		set += `, declared_on = ?`
		args = append(args, declared)
	case "resolved":
		set += `, resolution_note = ?, resolved_at = ?, declared_on = ''`
		args = append(args, strings.TrimSpace(note), now)
	case "waiting", "answered", "scheduled":
		if from == "closed" || from == "resolved" {
			set += `, resolution_note = '', resolved_at = NULL, reopened_count = reopened_count + 1`
		}
		set += `, declared_on = ''`
	case "closed":
		set += `, declared_on = ''`
	}
	args = append(args, issueID, tenantID)
	if _, err := tx.ExecContext(ctx, `UPDATE issues SET `+set+` WHERE id = ? AND tenant_id = ?`, args...); err != nil {
		return from, err
	}
	var actorID any
	if actor.ID > 0 {
		actorID = actor.ID
	}
	var eid any
	if entryID > 0 {
		eid = entryID
	}
	label := ""
	if actor.ID > 0 {
		label = actor.ShortName()
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO issue_transitions (tenant_id, issue_id, from_status, to_status, actor_id, actor_label, reason, note, declared_on, entry_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, tenantID, issueID, from, to, actorID, label, reason, strings.TrimSpace(note), declared, eid, now)
	return from, err
}

// transitionEntry changes the status because a person asked for it and writes it on the timeline too.
func (s *Store) transitionEntry(ctx context.Context, tx *sql.Tx, tenantID, issueID int64, actor User, c StatusChange) (entryID int64, err error) {
	var from string
	var author int64
	if err := tx.QueryRowContext(ctx, `SELECT status, author_id FROM issues WHERE id = ? AND tenant_id = ?`, issueID, tenantID).Scan(&from, &author); err != nil {
		return 0, notFound(err)
	}
	reason := ReasonManual
	var text string
	note := strings.TrimSpace(c.Note)
	switch c.To {
	case "in_progress":
		if from == "closed" {
			return 0, ErrClosed
		}
		text = "oznaczył(a) sprawę jako realizowaną"
		if c.DeclaredOn != "" {
			text += ", termin: " + formatDeclared(c.DeclaredOn)
		}
	case "resolved":
		if from == "closed" {
			return 0, ErrClosed
		}
		text = "oznaczył(a) sprawę jako rozwiązaną"
	case "closed":
		text = "zamknął(-ęła) sprawę"
		if from == "resolved" && actor.ID == author {
			reason, text = ReasonAuthorConfirmed, "potwierdził(a) naprawę i zamknął(-ęła) sprawę"
		}
	case "waiting":
		if from != "closed" && from != "resolved" {
			return 0, ErrBadTransition
		}
		reason, text = ReasonReopened, "otworzył(a) sprawę ponownie"
		if from == "resolved" {
			text = "wznowił(a) sprawę: problem nie został rozwiązany"
		}
	default:
		return 0, ErrBadTransition
	}
	if note != "" {
		text += ": " + note
	}
	// the entry first, so that the transition can point at it
	res, err := tx.ExecContext(ctx, `INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, created_at) VALUES (?, ?, 'status', ?, ?, ?, ?)`,
		tenantID, issueID, actor.ID, actor.ShortName(), text, s.ts())
	if err != nil {
		return 0, err
	}
	entryID, _ = res.LastInsertId()
	if _, err := s.setStatusTx(ctx, tx, tenantID, issueID, c.To, reason, actor, note, c.DeclaredOn, entryID); err != nil {
		return 0, err
	}
	return entryID, nil
}

// ChangeStatus moves an issue to in_progress or resolved, or reopens it (To: waiting). Closing goes through
// CloseIssue, which also deals with messages that wait to go out. The caller validates the data first.
func (s *Store) ChangeStatus(ctx context.Context, tenantID, issueID int64, actor User, c StatusChange) (Entry, error) {
	if errs := c.Validate(s.Now()); len(errs) > 0 {
		return Entry{}, ErrInvalidChange
	}
	if c.To == "closed" {
		return Entry{}, ErrBadTransition
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = tx.Rollback() }()
	id, err := s.transitionEntry(ctx, tx, tenantID, issueID, actor, c)
	if err != nil {
		return Entry{}, err
	}
	if err := tx.Commit(); err != nil {
		return Entry{}, err
	}
	return s.entry(ctx, id)
}

// Transitions lists the history of an issue's status, oldest first.
func (s *Store) Transitions(ctx context.Context, tenantID, issueID int64) ([]Transition, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, created_at, from_status, to_status, COALESCE(actor_id, 0), actor_label, reason, note, declared_on, COALESCE(entry_id, 0)
		FROM issue_transitions WHERE tenant_id = ? AND issue_id = ? ORDER BY id`, tenantID, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Transition
	for rows.Next() {
		var t Transition
		var at, declared string
		if err := rows.Scan(&t.ID, &at, &t.From, &t.To, &t.ActorID, &t.Actor, &t.Reason, &t.Note, &declared, &t.EntryID); err != nil {
			return nil, err
		}
		t.At = ParseTime(at)
		t.System = t.ActorID == 0
		if declared != "" {
			t.DeclaredOn, _ = time.Parse(DateLayout, declared)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// StatusLabelFor is the Polish label of a status.
func StatusLabelFor(status string) string {
	switch status {
	case "scheduled":
		return "Zaplanowana"
	case "waiting":
		return "Czeka na odpowiedź"
	case "answered":
		return "Zarządca odpowiedział"
	case "in_progress":
		return "W realizacji"
	case "resolved":
		return "Rozwiązana"
	case "closed":
		return "Zamknięta"
	}
	return status
}

// markMessageOut moves an issue to waiting when a message to the manager is released, following the rules
// of docs/backend/e3.md: an issue in progress stays in progress, a resolved one comes back.
func (s *Store) markMessageOut(ctx context.Context, tx *sql.Tx, tenantID, issueID int64) error {
	var from string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ? AND tenant_id = ?`, issueID, tenantID).Scan(&from); err != nil {
		return notFound(err)
	}
	switch from {
	case "closed", "in_progress", "waiting":
		_, err := tx.ExecContext(ctx, `UPDATE issues SET last_activity_at = ? WHERE id = ? AND tenant_id = ? AND status != 'closed'`, s.ts(), issueID, tenantID)
		return err
	case "resolved":
		_, err := s.setStatusTx(ctx, tx, tenantID, issueID, "waiting", ReasonMessageAfterRes, User{}, "", "", 0)
		return err
	}
	_, err := s.setStatusTx(ctx, tx, tenantID, issueID, "waiting", ReasonMessage, User{}, "", "", 0)
	return err
}

// markReply moves an issue after the manager's reply: closed stays closed (late reply), in progress stays.
// It reports whether the reply came after the issue was closed.
func (s *Store) markReply(ctx context.Context, tx *sql.Tx, tenantID, issueID int64, from string) (late bool, err error) {
	switch from {
	case "closed":
		_, err = tx.ExecContext(ctx, `UPDATE issues SET last_activity_at = ? WHERE id = ?`, s.ts(), issueID)
		return true, err
	case "in_progress":
		_, err = tx.ExecContext(ctx, `UPDATE issues SET last_activity_at = ? WHERE id = ?`, s.ts(), issueID)
		return false, err
	case "resolved":
		_, err = s.setStatusTx(ctx, tx, tenantID, issueID, "answered", ReasonReplyAfterRes, User{}, "", "", 0)
		return false, err
	}
	_, err = s.setStatusTx(ctx, tx, tenantID, issueID, "answered", ReasonReply, User{}, "", "", 0)
	return false, err
}
