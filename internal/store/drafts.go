package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Limits of drafts.
const (
	MaxDraftKeys     = 12
	MaxDraftValue    = 12000
	MaxDraftsPerUser = 30
	DraftTTL         = 90 * 24 * time.Hour
	SubmissionTTL    = 7 * 24 * time.Hour
)

// Draft is unfinished text of one person in one community. Scope names the form: "nowa-sprawa" or "sprawa-<n>".
type Draft struct {
	Scope     string
	Version   int
	Data      map[string]string
	UpdatedAt time.Time
}

// DraftConflict is returned when the draft was saved by another tab since the caller read it.
type DraftConflict struct {
	Current Draft
	Gone    bool // the draft no longer exists (sent or deleted elsewhere)
}

func (e *DraftConflict) Error() string { return "the draft was changed elsewhere" }

// ErrDraftInvalid is a refusal of a draft's content; its text is shown to the person.
type ErrDraftInvalid string

func (e ErrDraftInvalid) Error() string { return string(e) }

var draftKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,29}$`)

// ValidDraftScope reports whether a scope name is one of the known forms.
func ValidDraftScope(scope string) bool {
	if scope == "nowa-sprawa" {
		return true
	}
	var n int
	_, err := fmt.Sscanf(scope, "sprawa-%d", &n)
	return err == nil && n > 0 && scope == fmt.Sprintf("sprawa-%d", n)
}

func checkDraftData(data map[string]string) error {
	if len(data) > MaxDraftKeys {
		return ErrDraftInvalid("Za dużo pól w szkicu.")
	}
	for k, v := range data {
		if !draftKey.MatchString(k) {
			return ErrDraftInvalid("Nieprawidłowa nazwa pola szkicu: " + k)
		}
		if len([]rune(v)) > MaxDraftValue {
			return ErrDraftInvalid("Pole szkicu jest za długie.")
		}
	}
	return nil
}

func decodeDraft(scope string, version int, raw, at string) Draft {
	d := Draft{Scope: scope, Version: version, Data: map[string]string{}, UpdatedAt: ParseTime(at)}
	_ = json.Unmarshal([]byte(raw), &d.Data)
	return d
}

// Draft returns a person's draft; ErrNotFound when there is none.
func (s *Store) Draft(ctx context.Context, tenantID, userID int64, scope string) (Draft, error) {
	var raw, at string
	var v int
	err := s.DB.QueryRowContext(ctx, `SELECT data, version, updated_at FROM drafts WHERE tenant_id = ? AND user_id = ? AND scope = ?`, tenantID, userID, scope).Scan(&raw, &v, &at)
	if err != nil {
		return Draft{}, notFound(err)
	}
	return decodeDraft(scope, v, raw, at), nil
}

// Drafts lists a person's drafts in a community, newest first.
func (s *Store) Drafts(ctx context.Context, tenantID, userID int64) ([]Draft, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT scope, data, version, updated_at FROM drafts WHERE tenant_id = ? AND user_id = ? ORDER BY updated_at DESC`, tenantID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Draft
	for rows.Next() {
		var scope, raw, at string
		var v int
		if err := rows.Scan(&scope, &raw, &v, &at); err != nil {
			return nil, err
		}
		out = append(out, decodeDraft(scope, v, raw, at))
	}
	return out, rows.Err()
}

// SaveDraft stores a draft if the caller has seen its latest version (0 means "there is none yet"). Two tabs
// that both edit the same draft cannot silently overwrite each other: the later one gets a *DraftConflict
// with the current content and decides.
func (s *Store) SaveDraft(ctx context.Context, tenantID, userID int64, scope string, version int, data map[string]string) (Draft, error) {
	if !ValidDraftScope(scope) {
		return Draft{}, ErrDraftInvalid("Nieznany formularz.")
	}
	if err := checkDraftData(data); err != nil {
		return Draft{}, err
	}
	raw, _ := json.Marshal(data)
	if len(raw) > 40<<10 {
		return Draft{}, ErrDraftInvalid("Szkic jest za duży.")
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Draft{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var cur int
	var curRaw, curAt string
	err = tx.QueryRowContext(ctx, `SELECT version, data, updated_at FROM drafts WHERE tenant_id = ? AND user_id = ? AND scope = ?`, tenantID, userID, scope).Scan(&cur, &curRaw, &curAt)
	now := s.ts()
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if version != 0 {
			return Draft{}, &DraftConflict{Gone: true}
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM drafts WHERE tenant_id = ? AND user_id = ?`, tenantID, userID).Scan(&n); err != nil {
			return Draft{}, err
		}
		if n >= MaxDraftsPerUser {
			return Draft{}, ErrDraftInvalid("Za dużo zapisanych szkiców. Usuń niepotrzebne.")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO drafts (tenant_id, user_id, scope, data, version, updated_at) VALUES (?, ?, ?, ?, 1, ?)`, tenantID, userID, scope, string(raw), now); err != nil {
			return Draft{}, err
		}
		cur = 0
	case err != nil:
		return Draft{}, err
	case cur != version:
		return Draft{}, &DraftConflict{Current: decodeDraft(scope, cur, curRaw, curAt)}
	default:
		if _, err := tx.ExecContext(ctx, `UPDATE drafts SET data = ?, version = version + 1, updated_at = ? WHERE tenant_id = ? AND user_id = ? AND scope = ?`, string(raw), now, tenantID, userID, scope); err != nil {
			return Draft{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Draft{}, err
	}
	return Draft{Scope: scope, Version: cur + 1, Data: data, UpdatedAt: ParseTime(now)}, nil
}

// DeleteDraft removes a draft; a missing one is not an error.
func (s *Store) DeleteDraft(ctx context.Context, tenantID, userID int64, scope string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM drafts WHERE tenant_id = ? AND user_id = ? AND scope = ?`, tenantID, userID, scope)
	return err
}

// --- idempotent submissions ---------------------------------------------------------------------

var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// ValidToken reports whether a submission token has the expected form.
func ValidToken(t string) bool { return tokenRe.MatchString(t) }

// ErrDuplicate says the same form was already submitted (a double click, a repeated POST). The caller shows
// the result of the first submission instead of creating a second one.
type ErrDuplicate struct{ IssueID, EntryID int64 }

func (e *ErrDuplicate) Error() string { return "this form was already submitted" }

// ErrTokenReused says a submission token came back with different content: the first one is not repeated.
var ErrTokenReused = errors.New("the submission token was used for different content")

// Fingerprint identifies the content of a submission.
func Fingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s|", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// claimSubmission records a token inside the transaction that creates the thing. When the token is known, it
// returns *ErrDuplicate (or ErrTokenReused when the content differs) and the caller rolls back.
func (s *Store) claimSubmission(ctx context.Context, tx *sql.Tx, userID int64, token, kind, fingerprint string) error {
	if token == "" {
		return nil
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO submissions (user_id, token, kind, fingerprint, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		userID, token, kind, fingerprint, s.ts())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	var fp string
	var issue, entry sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT fingerprint, issue_id, entry_id FROM submissions WHERE user_id = ? AND token = ?`, userID, token).Scan(&fp, &issue, &entry); err != nil {
		return err
	}
	if fp != fingerprint {
		return ErrTokenReused
	}
	return &ErrDuplicate{IssueID: issue.Int64, EntryID: entry.Int64}
}

func (s *Store) finishSubmission(ctx context.Context, tx *sql.Tx, userID int64, token string, issueID, entryID int64) error {
	if token == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `UPDATE submissions SET issue_id = ?, entry_id = ? WHERE user_id = ? AND token = ?`, issueID, entryID, userID, token)
	return err
}

// cleanupDrafts removes old drafts and submission tokens.
func (s *Store) cleanupDrafts(ctx context.Context) error {
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM drafts WHERE updated_at < ?`, Format(s.Now().Add(-DraftTTL))); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM submissions WHERE created_at < ?`, Format(s.Now().Add(-SubmissionTTL))); err != nil {
		return err
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM digest_items WHERE sent_at IS NOT NULL AND sent_at < ?`, Format(s.Now().Add(-30*24*time.Hour)))
	return err
}
