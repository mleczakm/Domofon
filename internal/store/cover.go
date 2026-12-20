package store

import "context"

// SetCover stores a new cover photo (two sizes) and its palette in one transaction and returns its version.
func (s *Store) SetCover(ctx context.Context, tenantID int64, large, small []byte, theme string) (int64, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	var version int64
	if err := tx.QueryRowContext(ctx, `UPDATE tenants SET cover_version = cover_version + 1, theme = ? WHERE id = ? RETURNING cover_version`, theme, tenantID).Scan(&version); err != nil {
		return 0, notFound(err)
	}
	for size, data := range map[string][]byte{"large": large, "small": small} {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tenant_covers (tenant_id, size, data) VALUES (?, ?, ?)
			ON CONFLICT (tenant_id, size) DO UPDATE SET data = excluded.data`, tenantID, size, data); err != nil {
			return 0, err
		}
	}
	return version, tx.Commit()
}

// Cover returns one size ("large" or "small") of the current cover photo.
func (s *Store) Cover(ctx context.Context, tenantID int64, size string) ([]byte, error) {
	var data []byte
	err := s.DB.QueryRowContext(ctx, `SELECT data FROM tenant_covers WHERE tenant_id = ? AND size = ?`, tenantID, size).Scan(&data)
	return data, notFound(err)
}

// SetTheme changes only the palette (for example another colour picked from the same photo).
func (s *Store) SetTheme(ctx context.Context, tenantID int64, theme string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE tenants SET theme = ? WHERE id = ?`, theme, tenantID)
	return err
}

// RemoveCover goes back to the default look and deletes the photo.
func (s *Store) RemoveCover(ctx context.Context, tenantID int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM tenant_covers WHERE tenant_id = ?`, tenantID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tenants SET cover_version = 0, theme = '' WHERE id = ?`, tenantID); err != nil {
		return err
	}
	return tx.Commit()
}
