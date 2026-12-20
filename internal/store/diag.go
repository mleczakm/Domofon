package store

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"time"
)

// StaleBackupAfter is how old the last backup may be before the diagnostics call it stale.
const StaleBackupAfter = 36 * time.Hour

// BlockedAfter is how long a message may be overdue before the queue counts as blocked.
const BlockedAfter = 30 * time.Minute

// RecordBackup remembers that a backup was made.
func (s *Store) RecordBackup(ctx context.Context, bytes int64, files int) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO backup_runs (at, bytes, files) VALUES (?, ?, ?)`, s.ts(), bytes, files)
	return err
}

// Diagnostics is the operational state shown to the administrators of one community.
type Diagnostics struct {
	Pending, Retrying, Failed, Unsure int
	OldestOverdueAt                   time.Time
	OldestOverdueMinutes              int
	Blocked                           bool
	SentToday, DailyLimit             int
	DBBytes, FilesBytes               int64
	BackupAt                          time.Time
	BackupState                       string // ok, stale, unknown
	JobsFailed, JobsPending           int
}

// DiagnosticsOf gathers the state for a community. Only counts of this community are included; the mail limit
// and data size are those of the whole installation and carry no other community's data.
func (s *Store) DiagnosticsOf(ctx context.Context, tenantID int64, dailyLimit int) (Diagnostics, error) {
	d := Diagnostics{DailyLimit: dailyLimit, BackupState: "unknown"}
	q := func(dst *int, query string, args ...any) error {
		return s.DB.QueryRowContext(ctx, query, args...).Scan(dst)
	}
	if err := q(&d.Pending, `SELECT COUNT(*) FROM outbox WHERE tenant_id = ? AND status IN ('pending', 'sending') AND attempts = 0`, tenantID); err != nil {
		return d, err
	}
	if err := q(&d.Retrying, `SELECT COUNT(*) FROM outbox WHERE tenant_id = ? AND status = 'pending' AND attempts > 0`, tenantID); err != nil {
		return d, err
	}
	if err := q(&d.Failed, `SELECT COUNT(*) FROM outbox WHERE tenant_id = ? AND status = 'failed'`, tenantID); err != nil {
		return d, err
	}
	if err := q(&d.Unsure, `SELECT COUNT(*) FROM outbox WHERE tenant_id = ? AND status = 'unsure'`, tenantID); err != nil {
		return d, err
	}
	var oldest sql.NullString
	if err := s.DB.QueryRowContext(ctx, `SELECT MIN(next_attempt_at) FROM outbox WHERE tenant_id = ? AND status IN ('pending', 'sending') AND next_attempt_at <= ?`, tenantID, s.ts()).Scan(&oldest); err != nil {
		return d, err
	}
	if oldest.Valid && oldest.String != "" {
		d.OldestOverdueAt = ParseTime(oldest.String)
		d.OldestOverdueMinutes = int(s.Now().Sub(d.OldestOverdueAt).Minutes())
		d.Blocked = s.Now().Sub(d.OldestOverdueAt) > BlockedAfter
	}
	var err error
	if d.SentToday, err = s.SentToday(ctx); err != nil {
		return d, err
	}
	if err := q(&d.JobsFailed, `SELECT COUNT(*) FROM jobs WHERE status = 'failed' AND (tenant_id = ? OR tenant_id IS NULL)`, tenantID); err != nil {
		return d, err
	}
	if err := q(&d.JobsPending, `SELECT COUNT(*) FROM jobs WHERE status = 'pending' AND (tenant_id = ? OR tenant_id IS NULL)`, tenantID); err != nil {
		return d, err
	}
	var pages, size int64
	_ = s.DB.QueryRowContext(ctx, `PRAGMA page_count`).Scan(&pages)
	_ = s.DB.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&size)
	d.DBBytes = pages * size
	_ = filepath.WalkDir(s.FilesDir, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if info, err := e.Info(); err == nil {
				d.FilesBytes += info.Size()
			}
		}
		return nil
	})
	var at sql.NullString
	if err := s.DB.QueryRowContext(ctx, `SELECT MAX(at) FROM backup_runs`).Scan(&at); err == nil && at.Valid && at.String != "" {
		d.BackupAt = ParseTime(at.String)
		d.BackupState = "ok"
		if s.Now().Sub(d.BackupAt) > StaleBackupAfter {
			d.BackupState = "stale"
		}
	}
	return d, nil
}
