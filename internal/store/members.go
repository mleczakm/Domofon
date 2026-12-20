package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// MemberFilter narrows the member list of the administrator panel.
type MemberFilter struct {
	Status    string // pending, approved, rejected, blocked; empty: all
	Query     string // name, e-mail or flat
	Role      string // owner, resident, both; empty: all
	AdminOnly bool
	Sort      string // name (default), unit, date
	Page      int
	PerPage   int
}

// MemberPage is one page of members.
type MemberPage struct {
	Rows        []MemberRow
	Total       int
	Page, Pages int
	PerPage     int
}

// SearchMembers lists members of a community with their e-mail confirmation state.
func (s *Store) SearchMembers(ctx context.Context, tenantID int64, f MemberFilter) (MemberPage, error) {
	per := f.PerPage
	if per <= 0 {
		per = 25
	}
	where, args := ` WHERE m.tenant_id = ?`, []any{tenantID}
	switch f.Status {
	case "pending", "approved", "rejected", "blocked":
		where += ` AND m.status = ?`
		args = append(args, f.Status)
	}
	switch f.Role {
	case "owner", "resident", "both":
		where += ` AND m.role = ?`
		args = append(args, f.Role)
	}
	if f.AdminOnly {
		where += ` AND m.is_admin = 1`
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
		where += ` AND (u.first_name LIKE ? ESCAPE '\' OR u.last_name LIKE ? ESCAPE '\' OR (u.first_name || ' ' || u.last_name) LIKE ? ESCAPE '\' OR u.email LIKE ? ESCAPE '\' OR m.unit LIKE ? ESCAPE '\')`
		args = append(args, like, like, like, like, like)
	}
	out := MemberPage{PerPage: per}
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM memberships m JOIN users u ON u.id = m.user_id`+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	out.Pages = max(1, (out.Total+per-1)/per)
	out.Page = min(max(f.Page, 1), out.Pages)
	order := `u.last_name COLLATE NOCASE, u.first_name COLLATE NOCASE, m.id`
	switch f.Sort {
	case "unit":
		order = `CAST(m.unit AS INTEGER), m.unit, u.last_name COLLATE NOCASE, m.id`
	case "date":
		order = `m.created_at DESC, m.id DESC`
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+prefixed("m.", membershipCols)+`, `+prefixed("u.", userCols)+`,
		(NOT EXISTS (SELECT 1 FROM units WHERE tenant_id = m.tenant_id)) OR EXISTS (SELECT 1 FROM units x WHERE x.tenant_id = m.tenant_id AND x.number = m.unit)
		FROM memberships m JOIN users u ON u.id = m.user_id`+where+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, per, (out.Page-1)*per)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var r MemberRow
		mx, ux := newMemberScan(&r.Membership), newUserScan(&r.User)
		if err := rows.Scan(append(append(mx.dest(), ux.dest()...), &r.UnitKnown)...); err != nil {
			return out, err
		}
		mx.done()
		ux.done()
		out.Rows = append(out.Rows, r)
	}
	return out, rows.Err()
}

// QueueItem is one message to the manager that is not simply sent.
type QueueItem struct {
	EntryID       int64
	IssueNumber   int64
	Title         string // masked for a private issue
	Private       bool
	State         string
	FailureCode   string
	Attempts      int
	NextAttemptAt time.Time
	ReleasedAt    time.Time
	Entry         Entry
}

// MailQueue is the state of the messages to the manager of one community.
type MailQueue struct {
	Scheduled, Queued, Retrying, Failed, Unsure int
	OldestPendingAt                             time.Time
	Items                                       []QueueItem // queued, retrying and failed, oldest first
	// Hidden counts the items left out because they belong to somebody else's private issue; only the author
	// can see and handle those. The number says nothing about which issue they are.
	Hidden int
}

// Queue summarises the delivery of messages to the manager for a viewer. The counters cover every message;
// the list leaves out messages of private issues of other people (Hidden says how many).
func (s *Store) Queue(ctx context.Context, tenantID, viewer int64) (MailQueue, error) {
	var q MailQueue
	rows, err := s.DB.QueryContext(ctx, `SELECT state, COUNT(*) FROM entries WHERE tenant_id = ? AND kind = 'to_manager' AND state IN ('scheduled', 'queued', 'retrying', 'failed') GROUP BY state`, tenantID)
	if err != nil {
		return q, err
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			rows.Close()
			return q, err
		}
		switch st {
		case "scheduled":
			q.Scheduled = n
		case "queued":
			q.Queued = n
		case "retrying":
			q.Retrying = n
		case "failed":
			q.Failed = n
		}
	}
	rows.Close()
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM outbox WHERE tenant_id = ? AND status = 'unsure'`, tenantID).Scan(&q.Unsure); err != nil {
		return q, err
	}
	var oldest sql.NullString
	if err := s.DB.QueryRowContext(ctx, `SELECT MIN(released_at) FROM entries WHERE tenant_id = ? AND kind = 'to_manager' AND state IN ('queued', 'retrying')`, tenantID).Scan(&oldest); err != nil {
		return q, err
	}
	q.OldestPendingAt = nullTime(oldest)
	items, err := s.DB.QueryContext(ctx, `SELECT e.id, i.number, i.title, i.visibility, i.author_id FROM entries e JOIN issues i ON i.id = e.issue_id
		WHERE e.tenant_id = ? AND e.kind = 'to_manager' AND e.state IN ('queued', 'retrying', 'failed') ORDER BY COALESCE(e.released_at, e.created_at), e.id LIMIT 100`, tenantID)
	if err != nil {
		return q, err
	}
	type ref struct {
		id, number, author int64
		title, vis         string
	}
	var refs []ref
	for items.Next() {
		var r ref
		if err := items.Scan(&r.id, &r.number, &r.title, &r.vis, &r.author); err != nil {
			items.Close()
			return q, err
		}
		refs = append(refs, r)
	}
	items.Close()
	for _, r := range refs {
		if r.vis == "private" && r.author != viewer {
			q.Hidden++
			continue
		}
		en, err := s.entry(ctx, r.id)
		if err != nil {
			return q, err
		}
		it := QueueItem{EntryID: r.id, IssueNumber: r.number, Title: r.title, Private: r.vis == "private", State: en.State, FailureCode: en.FailureCode,
			Attempts: en.Attempts, NextAttemptAt: en.NextAttemptAt, ReleasedAt: en.ReleasedAt, Entry: en}
		if it.Private {
			it.Title = "(prywatna sprawa)"
		}
		q.Items = append(q.Items, it)
	}
	return q, nil
}

// SendStats describes how mail left the system lately, for the readiness check.
type SendStats struct {
	LastSentAt time.Time
	Failed24h  int
	Sent24h    int
}

// SendStatistics reads the last successful send and the failures of the last day.
func (s *Store) SendStatistics(ctx context.Context) (SendStats, error) {
	var st SendStats
	var last sql.NullString
	if err := s.DB.QueryRowContext(ctx, `SELECT MAX(sent_at) FROM outbox WHERE status = 'sent'`).Scan(&last); err != nil {
		return st, err
	}
	st.LastSentAt = nullTime(last)
	since := Format(s.Now().Add(-24 * time.Hour))
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(status = 'failed'), 0), COALESCE(SUM(status = 'sent'), 0) FROM outbox WHERE COALESCE(sent_at, claimed_at, created_at) > ?`, since).Scan(&st.Failed24h, &st.Sent24h)
	return st, err
}
