package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// CoverKey is the storage key of a size ("large" or "small") of a cover photo version.
func CoverKey(tenantID, version int64, size string) string {
	return fmt.Sprintf("covers/t%d-v%d-%s.jpg", tenantID, version, size)
}

// CoverPath is where a cover file is kept.
func (s *Store) CoverPath(tenantID, version int64, size string) (string, error) {
	return s.path(CoverKey(tenantID, version, size))
}

// SetCover stores a new cover photo and its palette and removes the files of the previous one.
func (s *Store) SetCover(ctx context.Context, tenantID int64, large, small []byte, theme string) (int64, error) {
	var old int64
	if err := s.DB.QueryRowContext(ctx, `SELECT cover_version FROM tenants WHERE id = ?`, tenantID).Scan(&old); err != nil {
		return 0, notFound(err)
	}
	version := old + 1
	for size, data := range map[string][]byte{"large": large, "small": small} {
		p, err := s.CoverPath(tenantID, version, size)
		if err != nil {
			return 0, err
		}
		if err := writeFileAtomic(p, data); err != nil {
			return 0, err
		}
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE tenants SET cover_version = ?, theme = ? WHERE id = ?`, version, theme, tenantID); err != nil {
		return 0, err
	}
	s.removeCoverFiles(tenantID, old)
	return version, nil
}

// SetTheme changes only the palette (for example another colour picked from the same photo).
func (s *Store) SetTheme(ctx context.Context, tenantID int64, theme string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE tenants SET theme = ? WHERE id = ?`, theme, tenantID)
	return err
}

// RemoveCover goes back to the default look and deletes the photo files.
func (s *Store) RemoveCover(ctx context.Context, tenantID int64) error {
	var old int64
	if err := s.DB.QueryRowContext(ctx, `SELECT cover_version FROM tenants WHERE id = ?`, tenantID).Scan(&old); err != nil {
		return notFound(err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE tenants SET cover_version = 0, theme = '' WHERE id = ?`, tenantID); err != nil {
		return err
	}
	s.removeCoverFiles(tenantID, old)
	return nil
}

func (s *Store) removeCoverFiles(tenantID, version int64) {
	if version <= 0 {
		return
	}
	for _, size := range []string{"large", "small"} {
		if p, err := s.CoverPath(tenantID, version, size); err == nil {
			_ = os.Remove(p)
		}
	}
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cover-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}
