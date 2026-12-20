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
	"regexp"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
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
// foreign key checks and reads every stored attachment (from the copy itself, or for older ones from
// <path>.files), comparing size and checksum.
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
	// files kept in the database (a backup made before they moved there has no such column)
	var hasData int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('attachments') WHERE name = 'data'`).Scan(&hasData)
	if hasData > 0 {
		brows, err := db.QueryContext(ctx, `SELECT id, size, sha256, data FROM attachments WHERE data IS NOT NULL`)
		if err != nil {
			return r, err
		}
		for brows.Next() {
			var id, size int64
			var sum string
			var data []byte
			if err := brows.Scan(&id, &size, &sum, &data); err != nil {
				_ = brows.Close()
				return r, err
			}
			r.Attachments++
			switch {
			case int64(len(data)) != size:
				r.Problems = append(r.Problems, fmt.Sprintf("zły rozmiar załącznika %d", id))
			case sum != "" && sha256Hex(data) != sum:
				r.Problems = append(r.Problems, fmt.Sprintf("zła suma kontrolna załącznika %d", id))
			default:
				r.AttachmentsRead++
			}
		}
		_ = brows.Close()
	}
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
	return s.AnonymizeUserWith(ctx, userID, preview, false)
}

// AnonymizeUserWith is AnonymizeUser with the choice about mentions of the name in other people's texts.
// Without mentions only the person's own texts and mails are rewritten, so nothing written by or about
// somebody else can change; the plan still counts the mentions that could be rewritten ("mentions.<table>").
// With mentions they are rewritten as whole words, and only when no other account has the same name.
func (s *Store) AnonymizeUserWith(ctx context.Context, userID int64, preview, mentions bool) (AnonymizePlan, error) {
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
	ops = append(ops, op{"outbox.to_addr", `SELECT COUNT(*) FROM outbox WHERE to_addr = ?`, `UPDATE outbox SET to_addr = ?, body = '' WHERE to_addr = ?`, []any{fmt.Sprintf("usuniety-%d@anonim.invalid", userID), email}})
	for _, o := range ops {
		var n int
		cargs := o.args
		switch o.table {
		case "entries.author_label", "issue_transitions":
			cargs = []any{userID}
		case "admin_log":
			cargs = []any{userID, userID}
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
	// copies of the name in texts: whole words only, in the person's own texts always and in other people's
	// texts only when nobody else has the same name (otherwise a mention could be about somebody else)
	if err := s.scrubName(ctx, tx, userID, full, short, preview, mentions, plan.Tables); err != nil {
		return plan, err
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

// nameRegexp matches a name as a whole word: not inside a longer word, a declined form or a double name.
func nameRegexp(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}-])` + regexp.QuoteMeta(name) + `($|[^\p{L}\p{N}-])`)
}

func scrub(re *regexp.Regexp, text string) string {
	// two passes: neighbouring matches share a delimiter
	for i := 0; i < 2; i++ {
		text = re.ReplaceAllString(text, "${1}"+anonName+"${2}")
	}
	return text
}

// scrubName replaces the name of an anonymised person in texts, as whole words only. In the person's own
// entries and mail both the full and the short form go. In other people's texts, notifications and mail only
// the full name, only when asked for (mentions) and only when nobody else has the same name. The counts go
// to tables as "texts.<table>" (own) and "mentions.<table>" (others).
func (s *Store) scrubName(ctx context.Context, tx *sql.Tx, userID int64, full, short string, preview, mentions bool, tables map[string]int) error {
	if full == "" || full == anonName {
		return nil
	}
	u, err := s.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	// SQLite's built-in lower() only case-folds ASCII. Compare normalized Unicode names in Go so
	// namesakes with Polish letters or different Unicode compositions do not lose unrelated text.
	same := 0
	rows, err := tx.QueryContext(ctx, `SELECT first_name, last_name FROM users WHERE id != ?`, userID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var first, last string
		if err := rows.Scan(&first, &last); err != nil {
			rows.Close()
			return err
		}
		if strings.EqualFold(norm.NFC.String(first), norm.NFC.String(u.FirstName)) && strings.EqualFold(norm.NFC.String(last), norm.NFC.String(u.LastName)) {
			same++
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	fullRe := nameRegexp(full)
	var shortRe *regexp.Regexp
	if short != "" && short != full {
		shortRe = nameRegexp(short)
	}
	type job struct {
		table string
		cols  []string
		where string
		args  []any
		res   []*regexp.Regexp
		other bool // a mention in somebody else's text
	}
	own := []*regexp.Regexp{fullRe}
	if shortRe != nil {
		own = append(own, shortRe)
	}
	jobs := []job{
		{"entries", []string{"body"}, "author_id = ?", []any{userID}, own, false},
		{"outbox", []string{"subject", "body"}, "(entry_id IN (SELECT id FROM entries WHERE author_id = ?) OR (kind != 'manager' AND (lower(to_addr) = lower(?) OR to_addr = ?))) AND (body LIKE ? OR subject LIKE ?)", []any{userID, u.Email, fmt.Sprintf("usuniety-%d@anonim.invalid", userID), "%" + full + "%", "%" + full + "%"}, own, false},
	}
	if same == 0 {
		like := "%" + full + "%"
		jobs = append(jobs,
			job{"entries", []string{"body"}, "author_id IS NOT ? AND body LIKE ?", []any{userID, like}, []*regexp.Regexp{fullRe}, true},
			job{"notifications", []string{"text"}, "user_id != ? AND text LIKE ?", []any{userID, like}, []*regexp.Regexp{fullRe}, true},
			job{"outbox", []string{"subject", "body"}, "kind = 'manager' AND (body LIKE ? OR subject LIKE ?) AND COALESCE(entry_id, 0) NOT IN (SELECT id FROM entries WHERE author_id = ?)", []any{like, like, userID}, []*regexp.Regexp{fullRe}, true})
	}
	for _, j := range jobs {
		rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT id, %s FROM %s WHERE %s`, strings.Join(j.cols, ", "), j.table, j.where), j.args...)
		if err != nil {
			return err
		}
		type change struct {
			id   int64
			vals []string
		}
		var changes []change
		for rows.Next() {
			var id int64
			vals := make([]string, len(j.cols))
			ptrs := []any{&id}
			for i := range vals {
				ptrs = append(ptrs, &vals[i])
			}
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				return err
			}
			changed := false
			for i, v := range vals {
				nv := v
				for _, re := range j.res {
					nv = scrub(re, nv)
				}
				if nv != v {
					vals[i], changed = nv, true
				}
			}
			if changed {
				changes = append(changes, change{id, vals})
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if j.other {
			tables["mentions."+j.table] += len(changes)
		} else {
			tables["texts."+j.table] += len(changes)
		}
		if preview || j.other && !mentions {
			continue
		}
		for _, c := range changes {
			set := make([]string, len(j.cols))
			vals := make([]any, 0, len(j.cols)+1)
			for i, col := range j.cols {
				set[i] = col + " = ?"
				vals = append(vals, c.vals[i])
			}
			vals = append(vals, c.id)
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET %s WHERE id = ?`, j.table, strings.Join(set, ", ")), vals...); err != nil {
				return err
			}
		}
	}
	return nil
}
