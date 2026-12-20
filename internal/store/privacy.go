package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// RestoreReport is the result of checking a backup copy.
type RestoreReport struct {
	Integrity        string
	ForeignKeyIssues int
	Attachments      int
	AttachmentsRead  int
	Problems         []string
}

// OK reports whether the copy passed every check.
func (r RestoreReport) OK() bool {
	return r.Integrity == "ok" && r.ForeignKeyIssues == 0 && len(r.Problems) == 0
}

// RestoreCheck opens a backup copy read-only (it never migrates or changes it), runs the integrity and
// foreign key checks and reads every stored attachment from <path>.files, comparing size and checksum.
func RestoreCheck(ctx context.Context, path string) (RestoreReport, error) {
	var r RestoreReport
	if _, err := os.Stat(path); err != nil {
		return r, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return r, err
	}
	defer db.Close()
	if err := db.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&r.Integrity); err != nil {
		return r, err
	}
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return r, err
	}
	for rows.Next() {
		r.ForeignKeyIssues++
	}
	_ = rows.Close()
	arows, err := db.QueryContext(ctx, `SELECT storage_key, size, sha256 FROM attachments WHERE storage_key != ''`)
	if err != nil {
		return r, err
	}
	type att struct {
		key, sum string
		size     int64
	}
	var list []att
	for arows.Next() {
		var a att
		if err := arows.Scan(&a.key, &a.size, &a.sum); err != nil {
			_ = arows.Close()
			return r, err
		}
		list = append(list, a)
	}
	_ = arows.Close()
	r.Attachments = len(list)
	dir := path + ".files"
	for _, a := range list {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(a.key)))
		switch {
		case err != nil:
			r.Problems = append(r.Problems, "brak pliku załącznika "+a.key)
		case int64(len(data)) != a.size:
			r.Problems = append(r.Problems, "zły rozmiar załącznika "+a.key)
		case a.sum != "" && sha256Hex(data) != a.sum:
			r.Problems = append(r.Problems, "zła suma kontrolna załącznika "+a.key)
		default:
			r.AttachmentsRead++
		}
	}
	return r, nil
}

// PurgeRawMail empties the raw message of inbound mail older than the given number of days; the text of the
// mail, the sender and the metadata stay. With preview it only counts. days <= 0 does nothing.
func (s *Store) PurgeRawMail(ctx context.Context, days int, preview bool) (int, error) {
	if days <= 0 {
		return 0, nil
	}
	cut := Format(s.Now().Add(-time.Duration(days) * 24 * time.Hour))
	if preview {
		var n int
		err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbound_mail WHERE received_at < ? AND length(raw) > 0`, cut).Scan(&n)
		return n, err
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE inbound_mail SET raw = x'' WHERE received_at < ? AND length(raw) > 0`, cut)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// ExportUser gathers the data a person has in the system: their account, memberships, their own issues and
// entries and their notifications. Other people's private issues are never included.
func (s *Store) ExportUser(ctx context.Context, userID int64) (map[string]any, error) {
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"exported_at": s.ts(), "account": map[string]any{
		"email": u.Email, "first_name": u.FirstName, "last_name": u.LastName, "email_verified": u.Verified()}}
	collect := func(key, query string, cols int, args ...any) error {
		rows, err := s.DB.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		list := []map[string]any{}
		names, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, cols)
			ptrs := make([]any, cols)
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				return err
			}
			row := map[string]any{}
			for i, n := range names {
				if b, ok := vals[i].([]byte); ok {
					vals[i] = string(b)
				}
				row[n] = vals[i]
			}
			list = append(list, row)
		}
		out[key] = list
		return rows.Err()
	}
	steps := []struct {
		key, q string
		cols   int
	}{
		{"memberships", `SELECT t.slug AS community, m.unit, m.role, m.status, m.created_at FROM memberships m JOIN tenants t ON t.id = m.tenant_id WHERE m.user_id = ?`, 5},
		{"issues", `SELECT t.slug AS community, i.number, i.title, i.category, i.visibility, i.status, i.created_at FROM issues i JOIN tenants t ON t.id = i.tenant_id WHERE i.author_id = ?`, 7},
		{"entries", `SELECT t.slug AS community, i.number AS issue, e.kind, e.body, e.state, e.created_at FROM entries e JOIN issues i ON i.id = e.issue_id JOIN tenants t ON t.id = e.tenant_id WHERE e.author_id = ? ORDER BY e.id`, 6},
		{"notifications", `SELECT kind, text, created_at, read_at FROM notifications WHERE user_id = ? ORDER BY id DESC LIMIT 500`, 4},
		{"push_devices", `SELECT user_agent, created_at, last_ok_at FROM push_subscriptions WHERE user_id = ?`, 3},
	}
	for _, st := range steps {
		if err := collect(st.key, st.q, st.cols, userID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AnonymizePlan says what anonymising an account changes: rows per table.
type AnonymizePlan struct {
	Tables map[string]int `json:"would_change"`
}

// ErrLastAdminAnonymize is returned when the person is the only administrator of a community.
var ErrLastAdminAnonymize = errors.New("the person is the only administrator of a community")

const anonName = "Usunięty użytkownik"

// AnonymizeUser removes the personal data of an account: name, e-mail, sessions, devices, drafts and the
// copies of the name kept in history, logs, notifications and mails. Issues and entries stay with the label
// "Usunięty użytkownik". With preview nothing is changed and the plan says what would be.
func (s *Store) AnonymizeUser(ctx context.Context, userID int64, preview bool) (AnonymizePlan, error) {
	plan := AnonymizePlan{Tables: map[string]int{}}
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return plan, err
	}
	if u.IsSuperadmin {
		return plan, errors.New("a superadministrator account is not anonymised here")
	}
	var lastAdmin int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM memberships m WHERE m.user_id = ? AND m.is_admin = 1 AND m.status = 'approved'
		AND NOT EXISTS (SELECT 1 FROM memberships o WHERE o.tenant_id = m.tenant_id AND o.is_admin = 1 AND o.status = 'approved' AND o.user_id != m.user_id)`, userID).Scan(&lastAdmin); err != nil {
		return plan, err
	}
	if lastAdmin > 0 {
		return plan, ErrLastAdminAnonymize
	}
	full, short, email := u.FullName(), u.ShortName(), u.Email
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return plan, err
	}
	defer func() { _ = tx.Rollback() }()
	type op struct {
		table, count, update string
		args                 []any
	}
	like := func(v string) string { return "%" + v + "%" }
	ops := []op{
		{"sessions", `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, `DELETE FROM sessions WHERE user_id = ?`, []any{userID}},
		{"push_subscriptions", `SELECT COUNT(*) FROM push_subscriptions WHERE user_id = ?`, `DELETE FROM push_subscriptions WHERE user_id = ?`, []any{userID}},
		{"notifications", `SELECT COUNT(*) FROM notifications WHERE user_id = ?`, `DELETE FROM notifications WHERE user_id = ?`, []any{userID}},
		{"drafts", `SELECT COUNT(*) FROM drafts WHERE user_id = ?`, `DELETE FROM drafts WHERE user_id = ?`, []any{userID}},
		{"digest_items", `SELECT COUNT(*) FROM digest_items WHERE user_id = ?`, `DELETE FROM digest_items WHERE user_id = ?`, []any{userID}},
		{"email_tokens", `SELECT COUNT(*) FROM email_tokens WHERE user_id = ?`, `DELETE FROM email_tokens WHERE user_id = ?`, []any{userID}},
		{"entries.author_label", `SELECT COUNT(*) FROM entries WHERE author_id = ?`, `UPDATE entries SET author_label = ? WHERE author_id = ?`, []any{anonName, userID}},
		{"issue_transitions", `SELECT COUNT(*) FROM issue_transitions WHERE actor_id = ?`, `UPDATE issue_transitions SET actor_label = ? WHERE actor_id = ?`, []any{anonName, userID}},
		{"admin_log", `SELECT COUNT(*) FROM admin_log WHERE actor_id = ? OR target_user_id = ?`, `UPDATE admin_log SET actor_name = CASE WHEN actor_id = ? THEN ? ELSE actor_name END, target_name = CASE WHEN target_user_id = ? THEN ? ELSE target_name END WHERE actor_id = ? OR target_user_id = ?`,
			[]any{userID, anonName, userID, anonName, userID, userID}},
		{"memberships", `SELECT COUNT(*) FROM memberships WHERE user_id = ? AND status != 'blocked'`, `UPDATE memberships SET status = 'blocked', reject_reason = 'Konto zanonimizowane', digest = 'off' WHERE user_id = ?`, []any{userID}},
	}
	// copies of the name and address in texts
	if full != "" {
		ops = append(ops,
			op{"entries.body", `SELECT COUNT(*) FROM entries WHERE body LIKE ?`, `UPDATE entries SET body = REPLACE(body, ?, ?) WHERE body LIKE ?`, []any{full, anonName, like(full)}},
			op{"notifications.text", `SELECT COUNT(*) FROM notifications WHERE text LIKE ? OR user_id = ?`, `UPDATE notifications SET text = REPLACE(text, ?, ?) WHERE text LIKE ?`, []any{full, anonName, like(full)}},
			op{"outbox", `SELECT COUNT(*) FROM outbox WHERE body LIKE ? OR subject LIKE ? OR to_addr = ?`, `UPDATE outbox SET body = REPLACE(body, ?, ?), subject = REPLACE(subject, ?, ?) WHERE body LIKE ? OR subject LIKE ?`,
				[]any{full, anonName, full, anonName, like(full), like(full)}})
	}
	if short != "" && short != full {
		ops = append(ops, op{"entries.body(short)", `SELECT COUNT(*) FROM entries WHERE body LIKE ?`, `UPDATE entries SET body = REPLACE(body, ?, ?) WHERE body LIKE ?`, []any{short, anonName, like(short)}})
	}
	ops = append(ops, op{"outbox.to_addr", `SELECT COUNT(*) FROM outbox WHERE to_addr = ?`, `UPDATE outbox SET to_addr = ?, body = '' WHERE to_addr = ?`, []any{fmt.Sprintf("usuniety-%d@anonim.invalid", userID), email}})
	for _, o := range ops {
		var n int
		cargs := o.args
		switch o.table {
		case "entries.author_label", "issue_transitions":
			cargs = []any{userID}
		case "admin_log":
			cargs = []any{userID, userID}
		case "entries.body", "entries.body(short)":
			cargs = []any{like(map[bool]string{true: short, false: full}[o.table == "entries.body(short)"])}
		case "notifications.text":
			cargs = []any{like(full), userID}
		case "outbox":
			cargs = []any{like(full), like(full), email}
		case "outbox.to_addr":
			cargs = []any{email}
		}
		if err := tx.QueryRowContext(ctx, o.count, cargs...).Scan(&n); err != nil {
			return plan, fmt.Errorf("%s: %w", o.table, err)
		}
		plan.Tables[o.table] = n
		if !preview {
			if _, err := tx.ExecContext(ctx, o.update, o.args...); err != nil {
				return plan, fmt.Errorf("%s: %w", o.table, err)
			}
		}
	}
	plan.Tables["users"] = 1
	if !preview {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET first_name = 'Usunięty', last_name = 'użytkownik', email = ?, password_hash = '!', email_verified_at = NULL WHERE id = ?`,
			fmt.Sprintf("usuniety-%d@anonim.invalid", userID), userID); err != nil {
			return plan, err
		}
		if err := tx.Commit(); err != nil {
			return plan, err
		}
	}
	return plan, nil
}

func sha256Hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
