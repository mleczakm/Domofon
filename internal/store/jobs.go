package store

import (
	"context"
	"database/sql"
	"time"
)

// Job is follow-up work stored in the same transaction as the change that needs it.
type Job struct {
	ID       int64
	Kind     string
	TenantID int64
	RefID    int64
	Attempts int
}

func (s *Store) insertJob(ctx context.Context, x execer, kind string, tenantID, ref int64) error {
	var tid any
	if tenantID > 0 {
		tid = tenantID
	}
	now := s.ts()
	_, err := x.ExecContext(ctx, `INSERT INTO jobs (kind, tenant_id, ref_id, run_at, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (kind, ref_id) DO NOTHING`, kind, tid, ref, now, now)
	return err
}

// ClaimJobs returns due jobs and pushes their run time back by lease, so a second runner leaves them alone
// while the first one works. A runner that dies leaves the job to be picked up again after the lease.
func (s *Store) ClaimJobs(ctx context.Context, limit int, lease time.Duration) ([]Job, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, COALESCE(tenant_id, 0), ref_id, attempts FROM jobs WHERE status = 'pending' AND run_at <= ? ORDER BY id LIMIT ?`, s.ts(), limit)
	if err != nil {
		return nil, err
	}
	var out []Job
	for rows.Next() {
		var j Job
		if err := rows.Scan(&j.ID, &j.Kind, &j.TenantID, &j.RefID, &j.Attempts); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, j)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, j := range out {
		if _, err := tx.ExecContext(ctx, `UPDATE jobs SET run_at = ?, attempts = attempts + 1 WHERE id = ?`, s.tsIn(lease), j.ID); err != nil {
			return nil, err
		}
	}
	return out, tx.Commit()
}

// FinishJob marks a job done.
func (s *Store) FinishJob(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE jobs SET status = 'done', done_at = ?, last_error = '' WHERE id = ?`, s.ts(), id)
	return err
}

// FailJob records an error; the job is tried again after retryIn until maxAttempts, then given up.
func (s *Store) FailJob(ctx context.Context, j Job, errText string, retryIn time.Duration, maxAttempts int) error {
	status := "pending"
	if j.Attempts+1 >= maxAttempts {
		status = "failed"
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE jobs SET status = ?, last_error = ?, run_at = ? WHERE id = ?`, status, errText, s.tsIn(retryIn), j.ID)
	return err
}

// PendingJobs counts jobs not done yet (for diagnostics).
func (s *Store) PendingJobs(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE status = 'pending'`).Scan(&n)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return n, err
}
