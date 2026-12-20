package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Outbox priorities: lower goes first.
const (
	PrioAccount = 10 // verification, password reset, access decisions
	PrioManager = 20 // correspondence with the manager
	PrioNotice  = 30 // notifications to residents
	PrioDigest  = 40 // bulk summaries
)

// Failure codes of a message to the manager (entries.failure_code).
const (
	FailRecipientMissing = "recipient_missing"
	FailRecipientInvalid = "recipient_invalid"
	FailRejected         = "smtp_rejected"
	FailExhausted        = "retries_exhausted"
	FailUnknown          = "delivery_unknown"
)

// OutMail is a queued outgoing e-mail.
type OutMail struct {
	ID         int64
	TenantID   int64
	To         string
	FromName   string
	ReplyTo    string
	Subject    string
	Body       string
	MessageID  string
	InReplyTo  string
	References string
	Status     string
	Attempts   int
	LastError  string
	CreatedAt  time.Time

	EntryID       int64  // the message to the manager this mail carries, 0 for notices
	Kind          string // manager, system, notice, digest
	Priority      int    // PrioAccount … PrioDigest; 0 means PrioNotice
	ThreadKey     string // mails with the same key keep their order
	DedupeKey     string // a second Enqueue with the same key is ignored
	Private       bool   // about a private issue: hidden from administrators in the mail log
	NextAttemptAt time.Time
	SentAt        time.Time
}

const outCols = `id, COALESCE(tenant_id, 0), to_addr, from_name, reply_to, subject, body, message_id, in_reply_to, references_hdr, status, attempts, last_error, created_at,
	COALESCE(entry_id, 0), kind, priority, thread_key, dedupe_key, next_attempt_at, sent_at`

// outColsO is outCols for queries that alias the outbox as o.
const outColsO = `o.id, COALESCE(o.tenant_id, 0), o.to_addr, o.from_name, o.reply_to, o.subject, o.body, o.message_id, o.in_reply_to, o.references_hdr, o.status, o.attempts, o.last_error, o.created_at,
	COALESCE(o.entry_id, 0), o.kind, o.priority, o.thread_key, o.dedupe_key, o.next_attempt_at, o.sent_at`

func scanOutMail(rows *sql.Rows) ([]OutMail, error) {
	var out []OutMail
	for rows.Next() {
		var m OutMail
		var created, next string
		var sent sql.NullString
		if err := rows.Scan(&m.ID, &m.TenantID, &m.To, &m.FromName, &m.ReplyTo, &m.Subject, &m.Body, &m.MessageID, &m.InReplyTo, &m.References, &m.Status, &m.Attempts, &m.LastError, &created,
			&m.EntryID, &m.Kind, &m.Priority, &m.ThreadKey, &m.DedupeKey, &next, &sent); err != nil {
			return nil, err
		}
		m.CreatedAt, m.NextAttemptAt, m.SentAt = ParseTime(created), ParseTime(next), nullTime(sent)
		out = append(out, m)
	}
	return out, rows.Err()
}

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// insertOutbox queues m. It returns false when a mail with the same DedupeKey exists already.
func (s *Store) insertOutbox(ctx context.Context, x execer, m OutMail, nextAt string) (bool, int64, error) {
	var tid, eid any
	if m.TenantID > 0 {
		tid = m.TenantID
	}
	if m.EntryID > 0 {
		eid = m.EntryID
	}
	kind, prio := m.Kind, m.Priority
	if kind == "" {
		kind = "notice"
	}
	if prio == 0 {
		prio = PrioNotice
	}
	now := s.ts()
	if nextAt == "" {
		nextAt = now
	}
	res, err := x.ExecContext(ctx, `INSERT INTO outbox (tenant_id, to_addr, from_name, reply_to, subject, body, message_id, in_reply_to, references_hdr, next_attempt_at, created_at, entry_id, kind, priority, thread_key, dedupe_key, private)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		tid, m.To, m.FromName, m.ReplyTo, m.Subject, m.Body, m.MessageID, m.InReplyTo, m.References, nextAt, now, eid, kind, prio, m.ThreadKey, m.DedupeKey, m.Private)
	if err != nil {
		return false, 0, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, 0, nil
	}
	id, _ := res.LastInsertId()
	return true, id, nil
}

// Enqueue stores an e-mail for the sender loop. Mail with a DedupeKey that is already queued is ignored.
func (s *Store) Enqueue(ctx context.Context, m OutMail) error {
	_, err := s.EnqueueNew(ctx, m)
	return err
}

// EnqueueNew is Enqueue that says whether a new row was stored.
func (s *Store) EnqueueNew(ctx context.Context, m OutMail) (bool, error) {
	ok, _, err := s.insertOutbox(ctx, s.DB, m, "")
	return ok, err
}

// DueMail lists pending e-mails whose next attempt is due, without claiming them (for tests and diagnostics).
func (s *Store) DueMail(ctx context.Context, limit int) ([]OutMail, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+outCols+` FROM outbox WHERE status = 'pending' AND next_attempt_at <= ? ORDER BY id LIMIT ?`, s.ts(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOutMail(rows)
}

// ClaimMail takes up to limit due e-mails for sending and marks them 'sending', so two senders never
// pick the same row. Higher priorities go first; within a priority communities take turns, so one busy
// community cannot starve the others; mail of one thread waits for the earlier mails of that thread.
// Messages to the manager whose entry was cancelled in the meantime are never claimed.
func (s *Store) ClaimMail(ctx context.Context, limit int) ([]OutMail, error) {
	if limit <= 0 {
		return nil, nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.ts()
	rows, err := tx.QueryContext(ctx, `SELECT `+outCols+` FROM (
		SELECT o.*, ROW_NUMBER() OVER (PARTITION BY o.priority, COALESCE(o.tenant_id, 0) ORDER BY o.id) AS rn
		FROM outbox o
		WHERE o.status = 'pending' AND o.next_attempt_at <= ?
		  AND NOT EXISTS (SELECT 1 FROM outbox p WHERE o.thread_key != '' AND p.thread_key = o.thread_key AND p.id < o.id AND p.status IN ('pending', 'sending'))
		  AND (o.entry_id IS NULL OR EXISTS (SELECT 1 FROM entries e WHERE e.id = o.entry_id AND e.state IN ('queued', 'retrying')))
	) ORDER BY priority, rn, id LIMIT ?`, now, limit)
	if err != nil {
		return nil, err
	}
	out, err := scanOutMail(rows)
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range out {
		if _, err := tx.ExecContext(ctx, `UPDATE outbox SET status = 'sending', claimed_at = ? WHERE id = ? AND status = 'pending'`, now, out[i].ID); err != nil {
			return nil, err
		}
		out[i].Status = "sending"
	}
	return out, tx.Commit()
}

// SentToday counts e-mails sent in the last 24 hours (for the provider's daily limit).
func (s *Store) SentToday(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox WHERE status IN ('sent', 'unsure') AND COALESCE(sent_at, claimed_at) > ?`, Format(s.Now().Add(-24*time.Hour))).Scan(&n)
	return n, err
}

// DeliveryResult says what a delivery report changed.
type DeliveryResult struct {
	EntryID     int64
	Transitions bool   // the entry changed state in this call (false: a repeated report)
	State       string // state of the entry afterwards, "" for mail without an entry
}

func (s *Store) outEntry(ctx context.Context, tx *sql.Tx, id int64) (int64, string, error) {
	var eid sql.NullInt64
	var status string
	err := tx.QueryRowContext(ctx, `SELECT entry_id, status FROM outbox WHERE id = ?`, id).Scan(&eid, &status)
	return eid.Int64, status, notFound(err)
}

// MarkSent records that the SMTP server accepted the mail and, for a message to the manager, moves the
// entry to sent. Only the first report counts (Transitions), so one success means one notification.
func (s *Store) MarkSent(ctx context.Context, id int64) (DeliveryResult, error) {
	return s.markSent(ctx, id, "sent", "smtp")
}

// MarkSimulated records a delivery that did not leave the server because no SMTP is configured (development).
func (s *Store) MarkSimulated(ctx context.Context, id int64) (DeliveryResult, error) {
	return s.markSent(ctx, id, "simulated", "simulated")
}

func (s *Store) markSent(ctx context.Context, id int64, status, delivery string) (DeliveryResult, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return DeliveryResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	eid, cur, err := s.outEntry(ctx, tx, id)
	if err != nil {
		return DeliveryResult{}, err
	}
	if cur == "sent" || cur == "simulated" || cur == "cancelled" {
		return DeliveryResult{EntryID: eid}, nil
	}
	now := s.ts()
	if _, err := tx.ExecContext(ctx, `UPDATE outbox SET status = ?, sent_at = ?, attempts = attempts + 1, last_error = '', claimed_at = NULL WHERE id = ?`, status, now, id); err != nil {
		return DeliveryResult{}, err
	}
	r := DeliveryResult{EntryID: eid}
	if eid > 0 {
		res, err := tx.ExecContext(ctx, `UPDATE entries SET state = 'sent', sent_at = ?, delivery = ?, failure_code = '' WHERE id = ? AND state IN ('queued', 'retrying', 'failed')`, now, delivery, eid)
		if err != nil {
			return DeliveryResult{}, err
		}
		n, _ := res.RowsAffected()
		r.Transitions, r.State = n == 1, "sent"
	}
	return r, tx.Commit()
}

// Failure kinds of one delivery attempt.
const (
	Transient = iota // try again later
	Permanent        // the server refused the message or address: do not try again
	Ambiguous        // the data may have been accepted: a person must check before anything is re-sent
)

// MarkAttemptFailed records a failed attempt. A transient failure retries after retryIn until maxAttempts
// is used up; a permanent one gives up at once; an ambiguous one stops for verification.
func (s *Store) MarkAttemptFailed(ctx context.Context, id int64, kind int, errText string, retryIn time.Duration, maxAttempts int) (DeliveryResult, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return DeliveryResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	eid, cur, err := s.outEntry(ctx, tx, id)
	if err != nil {
		return DeliveryResult{}, err
	}
	if cur != "sending" && cur != "pending" {
		return DeliveryResult{EntryID: eid}, nil
	}
	var attempts int
	if err := tx.QueryRowContext(ctx, `SELECT attempts FROM outbox WHERE id = ?`, id).Scan(&attempts); err != nil {
		return DeliveryResult{}, err
	}
	status, state, code := "pending", "retrying", ""
	switch {
	case kind == Ambiguous:
		status, state, code = "unsure", "failed", FailUnknown
	case kind == Permanent:
		status, state, code = "failed", "failed", FailRejected
	case attempts+1 >= maxAttempts:
		status, state, code = "failed", "failed", FailExhausted
	}
	if _, err := tx.ExecContext(ctx, `UPDATE outbox SET status = ?, attempts = attempts + 1, last_error = ?, next_attempt_at = ?, claimed_at = NULL WHERE id = ?`,
		status, errText, s.tsIn(retryIn), id); err != nil {
		return DeliveryResult{}, err
	}
	r := DeliveryResult{EntryID: eid}
	if eid > 0 {
		res, err := tx.ExecContext(ctx, `UPDATE entries SET state = ?, failure_code = ? WHERE id = ? AND state IN ('queued', 'retrying')`, state, code, eid)
		if err != nil {
			return DeliveryResult{}, err
		}
		n, _ := res.RowsAffected()
		r.Transitions, r.State = n == 1, state
	}
	return r, tx.Commit()
}

// RecoverSending is called when a sender starts: a mail still 'sending' belongs to a process that died
// in the middle of an attempt, so it may or may not have reached the server. Such mail is held for
// verification instead of being sent again blindly. It returns how many mails were held.
func (s *Store) RecoverSending(ctx context.Context) (int, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(entry_id, 0) FROM outbox WHERE status = 'sending'`)
	if err != nil {
		return 0, err
	}
	type pair struct{ id, entry int64 }
	var stuck []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.entry); err != nil {
			_ = rows.Close()
			return 0, err
		}
		stuck = append(stuck, p)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, p := range stuck {
		if _, err := tx.ExecContext(ctx, `UPDATE outbox SET status = 'unsure', last_error = 'przerwano w trakcie wysyłki', claimed_at = NULL WHERE id = ?`, p.id); err != nil {
			return 0, err
		}
		if p.entry > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE entries SET state = 'failed', failure_code = ? WHERE id = ? AND state IN ('queued', 'retrying')`, FailUnknown, p.entry); err != nil {
				return 0, err
			}
		}
	}
	return len(stuck), tx.Commit()
}

// RecentMail lists the latest outgoing e-mails of a community (for the admin log). Subject and body of
// messages in private issues are replaced, so an administrator never reads them there.
func (s *Store) RecentMail(ctx context.Context, tenantID int64) ([]OutMail, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+outColsO+`, (o.private = 1 OR COALESCE(i.visibility, 'all') = 'private')
		FROM outbox o LEFT JOIN entries e ON e.id = o.entry_id LEFT JOIN issues i ON i.id = e.issue_id
		WHERE o.tenant_id = ? ORDER BY o.id DESC LIMIT 50`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	privateNumbers, err := s.privateIssueNumbers(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var out []OutMail
	for rows.Next() {
		var m OutMail
		var created, next string
		var private bool
		var sent sql.NullString
		if err := rows.Scan(&m.ID, &m.TenantID, &m.To, &m.FromName, &m.ReplyTo, &m.Subject, &m.Body, &m.MessageID, &m.InReplyTo, &m.References, &m.Status, &m.Attempts, &m.LastError, &created,
			&m.EntryID, &m.Kind, &m.Priority, &m.ThreadKey, &m.DedupeKey, &next, &sent, &private); err != nil {
			return nil, err
		}
		m.CreatedAt, m.NextAttemptAt, m.SentAt = ParseTime(created), ParseTime(next), nullTime(sent)
		// Old rows (before the privacy flag) are judged by what they say: a mail that names the number of a
		// private issue of this community is hidden as well, whether or not it carries the flag.
		if !private && mentionsAny(m.Subject+" "+m.Body, privateNumbers) {
			private = true
		}
		m.Private = private
		if private {
			m.Subject, m.Body = PrivateMailText, ""
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

var issueNumberRef = regexp.MustCompile(`#(\d+)`)

// privateIssueNumbers is the set of numbers of the private issues of a community.
func (s *Store) privateIssueNumbers(ctx context.Context, tenantID int64) (map[string]bool, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT number FROM issues WHERE tenant_id = ? AND visibility = 'private'`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out[strconv.FormatInt(n, 10)] = true
	}
	return out, rows.Err()
}

func mentionsAny(text string, numbers map[string]bool) bool {
	if len(numbers) == 0 {
		return false
	}
	for _, m := range issueNumberRef.FindAllStringSubmatch(text, -1) {
		if numbers[m[1]] {
			return true
		}
	}
	return false
}

// PrivateMailText stands for the subject of a message in a private issue where an administrator looks.
const PrivateMailText = "(prywatna wiadomość do zarządcy)"

// InMail is a received e-mail.
type InMail struct {
	ID         int64
	MessageID  string
	EnvelopeTo string
	From       string
	Subject    string
	Body       string
	Raw        []byte
	TenantID   int64 // 0: fits several communities, only a superadmin sees it
	IssueID    int64
	Status     string // matched, unmatched, ignored
	Note       string
	ReceivedAt time.Time
	// Restricted: the mail refers to a private issue, so administrators do not see its subject and text.
	Restricted bool
	// Candidates lists the community IDs (comma separated) an ambiguous mail could belong to.
	Candidates string
}

// InboundOutcome says what RecordInbound stored.
type InboundOutcome struct {
	Fresh bool // false: this Message-ID was stored before, nothing changed
	ID    int64
	Entry Entry // the manager's reply, when the mail was matched
	Issue Issue // newly created manager issue, when applicable
	Late  bool  // the reply came after the issue was closed; the issue stays closed
}

// Job kinds.
const (
	JobManagerIssue   = "manager_issue"   // ref = first manager message of a new issue
	JobReplyNotify    = "reply_notify"    // ref = entry ID of a manager's reply
	JobUnmatchedAlert = "unmatched_alert" // ref = inbound mail ID, for the community's administrators
	JobAmbiguousAlert = "ambiguous_alert" // ref = inbound mail ID, for superadministrators
)

// RecordInbound stores a received e-mail. When it is matched to an issue, the reply entry, the issue's
// status and the follow-up job that notifies people are written in the same transaction as the
// de-duplication row, so a crash leaves either nothing (the mail is delivered again) or everything.
// label is the author label of the reply.
func (s *Store) RecordInbound(ctx context.Context, m InMail, label string) (InboundOutcome, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return InboundOutcome{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var tid, iid any
	if m.TenantID > 0 {
		tid = m.TenantID
	}
	if m.IssueID > 0 {
		iid = m.IssueID
	}
	storedStatus := m.Status
	if storedStatus == "manager_issue" {
		storedStatus = "unmatched" // changed to matched together with the new issue below
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO inbound_mail (message_id, envelope_to, from_addr, subject, body, raw, tenant_id, issue_id, status, note, received_at, restricted, candidates)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (message_id) DO NOTHING`,
		m.MessageID, m.EnvelopeTo, m.From, m.Subject, m.Body, m.Raw, tid, iid, storedStatus, m.Note, s.ts(), m.Restricted, m.Candidates)
	if err != nil {
		return InboundOutcome{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return InboundOutcome{}, nil
	}
	id, _ := res.LastInsertId()
	out := InboundOutcome{Fresh: true, ID: id}
	switch {
	case m.Status == "manager_issue":
		if m.TenantID <= 0 || m.Restricted {
			return InboundOutcome{}, errors.New("manager message needs an unambiguous community")
		}
		authorID, err := s.managerIssueAuthor(ctx, tx, m.TenantID)
		if err != nil {
			return InboundOutcome{}, err
		}
		var number int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) + 1 FROM issues WHERE tenant_id = ?`, m.TenantID).Scan(&number); err != nil {
			return InboundOutcome{}, err
		}
		title := strings.Join(strings.Fields(m.Subject), " ")
		if title == "" {
			title = "Wiadomość od zarządcy"
		}
		if text := []rune(title); len(text) > 140 {
			title = string(text[:140])
		}
		now := s.ts()
		created, err := tx.ExecContext(ctx, `INSERT INTO issues (tenant_id, number, author_id, title, category, visibility, status, created_at, last_activity_at, source) VALUES (?, ?, ?, ?, 'inne', 'all', 'answered', ?, ?, 'manager')`, m.TenantID, number, authorID, title, now, now)
		if err != nil {
			return InboundOutcome{}, err
		}
		issueID, _ := created.LastInsertId()
		entry, err := tx.ExecContext(ctx, `INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, created_at) VALUES (?, ?, 'manager_reply', NULL, ?, ?, 'done', ?)`, m.TenantID, issueID, label, m.Body, now)
		if err != nil {
			return InboundOutcome{}, err
		}
		entryID, _ := entry.LastInsertId()
		if _, err := tx.ExecContext(ctx, `INSERT INTO issue_transitions (tenant_id, issue_id, from_status, to_status, actor_label, reason, created_at) VALUES (?, ?, '', 'answered', ?, 'manual', ?)`, m.TenantID, issueID, label, now); err != nil {
			return InboundOutcome{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE inbound_mail SET status = 'matched', issue_id = ? WHERE id = ?`, issueID, id); err != nil {
			return InboundOutcome{}, err
		}
		if err := s.insertJob(ctx, tx, JobManagerIssue, m.TenantID, entryID); err != nil {
			return InboundOutcome{}, err
		}
		if err := tx.Commit(); err != nil {
			return InboundOutcome{}, err
		}
		if out.Issue, err = s.IssueByID(ctx, m.TenantID, issueID); err != nil {
			return InboundOutcome{}, err
		}
		out.Entry, err = s.entry(ctx, entryID)
		return out, err
	case m.Status == "matched":
		entryID, late, err := s.addReply(ctx, tx, m.TenantID, m.IssueID, label, m.Body)
		if err != nil {
			return InboundOutcome{}, err
		}
		out.Late = late
		if err := s.insertJob(ctx, tx, JobReplyNotify, m.TenantID, entryID); err != nil {
			return InboundOutcome{}, err
		}
		if err := tx.Commit(); err != nil {
			return InboundOutcome{}, err
		}
		out.Entry, err = s.entry(ctx, entryID)
		return out, err
	case m.Status == "unmatched" && m.TenantID > 0 && !m.Restricted:
		if err := s.insertJob(ctx, tx, JobUnmatchedAlert, m.TenantID, id); err != nil {
			return InboundOutcome{}, err
		}
	case m.Status == "unmatched" && m.TenantID == 0:
		if err := s.insertJob(ctx, tx, JobAmbiguousAlert, 0, id); err != nil {
			return InboundOutcome{}, err
		}
	}
	return out, tx.Commit()
}

// managerIssueAuthor returns a dedicated, unverified system identity without membership or login.
func (s *Store) managerIssueAuthor(ctx context.Context, tx *sql.Tx, tenantID int64) (int64, error) {
	var userID int64
	err := tx.QueryRowContext(ctx, `SELECT user_id FROM manager_issue_authors WHERE tenant_id = ?`, tenantID).Scan(&userID)
	if err == nil {
		return userID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO users (email, first_name, last_name, password_hash, created_at) VALUES ('domofon-system-' || lower(hex(randomblob(16))) || '@example.invalid', 'Zarządca', '', '!', ?)`, s.ts())
	if err != nil {
		return 0, err
	}
	userID, err = result.LastInsertId()
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO manager_issue_authors (tenant_id, user_id) VALUES (?, ?)`, tenantID, userID)
	return userID, err
}

// addReply writes the manager's reply on an issue's timeline. An open issue becomes answered; a closed one
// stays closed and the reply is only added to its history.
func (s *Store) addReply(ctx context.Context, tx *sql.Tx, tenantID, issueID int64, label, body string) (int64, bool, error) {
	now := s.ts()
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM issues WHERE id = ? AND tenant_id = ?`, issueID, tenantID).Scan(&status); err != nil {
		return 0, false, notFound(err)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, created_at) VALUES (?, ?, 'manager_reply', NULL, ?, ?, ?)`,
		tenantID, issueID, label, body, now)
	if err != nil {
		return 0, false, err
	}
	entryID, _ := res.LastInsertId()
	late, err := s.markReply(ctx, tx, tenantID, issueID, status)
	return entryID, late, err
}

// ErrAlreadyHandled is returned when another administrator got to an unassigned e-mail first.
var ErrAlreadyHandled = errors.New("e-mail already handled")

// AssignInbound attaches an unmatched e-mail to an issue of the same community, with the same
// transactional operation as automatic matching. Of two administrators clicking at once, only one wins.
func (s *Store) AssignInbound(ctx context.Context, tenantID, inboundID, issueID int64, label string) (InboundOutcome, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return InboundOutcome{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var body string
	err = tx.QueryRowContext(ctx, `SELECT body FROM inbound_mail WHERE id = ? AND tenant_id = ? AND status = 'unmatched' AND restricted = 0`, inboundID, tenantID).Scan(&body)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return InboundOutcome{}, ErrAlreadyHandled
		}
		return InboundOutcome{}, err
	}
	var vis string
	if err := tx.QueryRowContext(ctx, `SELECT visibility FROM issues WHERE id = ? AND tenant_id = ?`, issueID, tenantID).Scan(&vis); err != nil {
		return InboundOutcome{}, notFound(err)
	}
	if vis == "private" {
		return InboundOutcome{}, ErrNotFound
	}
	res, err := tx.ExecContext(ctx, `UPDATE inbound_mail SET status = 'matched', issue_id = ? WHERE id = ? AND status = 'unmatched'`, issueID, inboundID)
	if err != nil {
		return InboundOutcome{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return InboundOutcome{}, ErrAlreadyHandled
	}
	entryID, late, err := s.addReply(ctx, tx, tenantID, issueID, label, body)
	if err != nil {
		return InboundOutcome{}, err
	}
	if err := s.insertJob(ctx, tx, JobReplyNotify, tenantID, entryID); err != nil {
		return InboundOutcome{}, err
	}
	if err := tx.Commit(); err != nil {
		return InboundOutcome{}, err
	}
	e, err := s.entry(ctx, entryID)
	return InboundOutcome{Fresh: true, ID: inboundID, Entry: e, Late: late}, err
}

// Unmatched lists received e-mails waiting for an administrator of the community. The subject and text
// of restricted mail (about a private issue) are left out.
func (s *Store) Unmatched(ctx context.Context, tenantID int64) ([]InMail, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, message_id, envelope_to, from_addr,
		CASE WHEN restricted THEN '' ELSE subject END, CASE WHEN restricted THEN '' ELSE body END,
		COALESCE(tenant_id, 0), COALESCE(issue_id, 0), status, note, received_at, restricted, candidates
		FROM inbound_mail WHERE status = 'unmatched' AND tenant_id = ? ORDER BY id DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanInMail(rows)
}

// AmbiguousInbound lists e-mails that fit several communities (for a superadmin).
func (s *Store) AmbiguousInbound(ctx context.Context) ([]InMail, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, message_id, envelope_to, from_addr, subject, body, 0, 0, status, note, received_at, restricted, candidates
		FROM inbound_mail WHERE status = 'unmatched' AND tenant_id IS NULL ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanInMail(rows)
}

func scanInMail(rows *sql.Rows) ([]InMail, error) {
	var out []InMail
	for rows.Next() {
		var m InMail
		var received string
		if err := rows.Scan(&m.ID, &m.MessageID, &m.EnvelopeTo, &m.From, &m.Subject, &m.Body, &m.TenantID, &m.IssueID, &m.Status, &m.Note, &received, &m.Restricted, &m.Candidates); err != nil {
			return nil, err
		}
		m.ReceivedAt = ParseTime(received)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ManagerIssueByMessageID resolves an existing manager-originated conversation without relying on its subject.
func (s *Store) ManagerIssueByMessageID(ctx context.Context, messageID string) (Issue, error) {
	var tenantID, issueID int64
	err := s.DB.QueryRowContext(ctx, `SELECT i.tenant_id, i.id FROM inbound_mail m JOIN issues i ON i.id = m.issue_id AND i.tenant_id = m.tenant_id WHERE m.message_id = ? AND m.status = 'matched' AND i.source = 'manager'`, strings.Trim(messageID, "<> ")).Scan(&tenantID, &issueID)
	if err != nil {
		return Issue{}, notFound(err)
	}
	return s.IssueByID(ctx, tenantID, issueID)
}

// InboundByID returns one received e-mail of a community.
func (s *Store) InboundByID(ctx context.Context, tenantID, id int64) (InMail, error) {
	var m InMail
	var received string
	err := s.DB.QueryRowContext(ctx, `SELECT id, message_id, envelope_to, from_addr, subject, body, raw, COALESCE(tenant_id, 0), COALESCE(issue_id, 0), status, note, received_at, restricted, candidates
		FROM inbound_mail WHERE id = ? AND tenant_id = ?`, id, tenantID).
		Scan(&m.ID, &m.MessageID, &m.EnvelopeTo, &m.From, &m.Subject, &m.Body, &m.Raw, &m.TenantID, &m.IssueID, &m.Status, &m.Note, &received, &m.Restricted, &m.Candidates)
	m.ReceivedAt = ParseTime(received)
	return m, notFound(err)
}

// AmbiguousByID returns one e-mail of the superadmin queue.
func (s *Store) AmbiguousByID(ctx context.Context, id int64) (InMail, error) {
	var m InMail
	var received string
	err := s.DB.QueryRowContext(ctx, `SELECT id, message_id, envelope_to, from_addr, subject, body, raw, 0, 0, status, note, received_at, restricted, candidates
		FROM inbound_mail WHERE id = ? AND tenant_id IS NULL AND status = 'unmatched'`, id).
		Scan(&m.ID, &m.MessageID, &m.EnvelopeTo, &m.From, &m.Subject, &m.Body, &m.Raw, &m.TenantID, &m.IssueID, &m.Status, &m.Note, &received, &m.Restricted, &m.Candidates)
	m.ReceivedAt = ParseTime(received)
	return m, notFound(err)
}

// ResolveInbound marks an unmatched e-mail as ignored; it reports false when it was handled already.
func (s *Store) ResolveInbound(ctx context.Context, tenantID, id int64, status string, issueID int64) error {
	var iid any
	if issueID > 0 {
		iid = issueID
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE inbound_mail SET status = ?, issue_id = ? WHERE id = ? AND tenant_id = ? AND status = 'unmatched'`, status, iid, id, tenantID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAlreadyHandled
	}
	return nil
}

// IgnoreAmbiguous drops an e-mail of the superadmin queue.
func (s *Store) IgnoreAmbiguous(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE inbound_mail SET status = 'ignored' WHERE id = ? AND tenant_id IS NULL AND status = 'unmatched'`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrAlreadyHandled
	}
	return nil
}

// AssignAmbiguous moves an e-mail of the superadmin queue into one community and attaches it to an issue.
func (s *Store) AssignAmbiguous(ctx context.Context, id, tenantID, issueID int64, label string) (InboundOutcome, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE inbound_mail SET tenant_id = ? WHERE id = ? AND tenant_id IS NULL AND status = 'unmatched'`, tenantID, id)
	if err != nil {
		return InboundOutcome{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return InboundOutcome{}, ErrAlreadyHandled
	}
	out, err := s.AssignInbound(ctx, tenantID, id, issueID, label)
	if err != nil {
		// give the mail back to the queue so it is not lost in a community that cannot take it
		_, _ = s.DB.ExecContext(ctx, `UPDATE inbound_mail SET tenant_id = NULL WHERE id = ? AND status = 'unmatched'`, id)
	}
	return out, err
}

// LastInboundAt returns when the last e-mail arrived (for /healthz).
func (s *Store) LastInboundAt(ctx context.Context) (time.Time, error) {
	var v sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT MAX(received_at) FROM inbound_mail`).Scan(&v)
	return nullTime(v), err
}

// ThreadRef is one message of an issue's e-mail thread: our entry or the manager's reply.
type ThreadRef struct {
	EntryID   int64  // set for our messages (to_manager entries)
	MessageID string // set for received replies
}

// Thread lists the e-mail thread of an issue, oldest first.
// The entry being sent (exceptEntry) is left out.
func (s *Store) Thread(ctx context.Context, issueID, exceptEntry int64) ([]ThreadRef, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT created_at AS at, id, '' AS msg FROM entries WHERE issue_id = ? AND kind = 'to_manager' AND id != ?
		UNION ALL
		SELECT received_at, 0, message_id FROM inbound_mail WHERE issue_id = ? AND status = 'matched'
		ORDER BY at, id`, issueID, exceptEntry, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ThreadRef
	for rows.Next() {
		var at string
		var r ThreadRef
		if err := rows.Scan(&at, &r.EntryID, &r.MessageID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
