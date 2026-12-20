package store

import (
	"context"
	"database/sql"
	"errors"
)

// ExtLink returns the external identifier of an issue ("" when it was not sent to the provider).
func (s *Store) ExtLink(ctx context.Context, provider string, issueID int64) (string, error) {
	var id string
	err := s.DB.QueryRowContext(ctx, `SELECT ext_id FROM ext_links WHERE issue_id = ? AND provider = ?`, issueID, provider).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// SaveExtLink remembers the external identifier. A second call for the same issue keeps the first one.
func (s *Store) SaveExtLink(ctx context.Context, provider string, issueID int64, extID string) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO ext_links (issue_id, provider, ext_id, created_at) VALUES (?, ?, ?, ?) ON CONFLICT (issue_id) DO NOTHING`, issueID, provider, extID, s.ts())
	return err
}

// IssueOfExt finds the issue an external identifier belongs to.
func (s *Store) IssueOfExt(ctx context.Context, provider, extID string) (tenantID, issueID int64, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT i.tenant_id, i.id FROM ext_links l JOIN issues i ON i.id = l.issue_id WHERE l.provider = ? AND l.ext_id = ?`, provider, extID).Scan(&tenantID, &issueID)
	return tenantID, issueID, notFound(err)
}

// RecordExtEvent atomically records an event and its reply and notification job, so a retry after
// failure cannot lose the reply or create it twice.
func (s *Store) RecordExtEvent(ctx context.Context, provider, eventID string, tenantID, issueID int64, note string) (bool, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO ext_events (provider, event_id, issue_id, created_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, provider, eventID, issueID, s.ts())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if note != "" {
		entryID, _, err := s.addReply(ctx, tx, tenantID, issueID, "Zarządca (system zewnętrzny)", note)
		if err != nil {
			return false, err
		}
		if err := s.insertJob(ctx, tx, JobReplyNotify, tenantID, entryID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ExtLinkRow is an issue of a community that was sent to a provider.
type ExtLinkRow struct {
	IssueNumber int64
	ExtID       string
}

// ExtLinks lists the issues of a community linked to a provider, oldest first.
func (s *Store) ExtLinks(ctx context.Context, provider string, tenantID int64) ([]ExtLinkRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT i.number, l.ext_id FROM ext_links l JOIN issues i ON i.id = l.issue_id WHERE l.provider = ? AND i.tenant_id = ? ORDER BY i.number`, provider, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExtLinkRow
	for rows.Next() {
		var r ExtLinkRow
		if err := rows.Scan(&r.IssueNumber, &r.ExtID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
