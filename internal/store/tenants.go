package store

import (
	"context"
	"database/sql"
	"strings"
)

// Tenant is one community (wspólnota) living under domofon.mleczki.pl/<slug>.
type Tenant struct {
	ID                   int64
	Slug                 string
	Name                 string
	Address              string
	ManagerEmails        string
	AllowedSenderDomains string
	SendDelay            string // now, 1h, 3h, 12h, 24h, workday
	// ReminderDays are four thresholds of working days of silence: badge, nudge, administration, escalation.
	ReminderDays string
	// EscalationEmail is where an approved escalation goes; empty means escalation cannot be sent.
	EscalationEmail string
	// CoverVersion names the current cover photo files; 0 means no photo.
	CoverVersion int64
	// Theme is the palette of the community as JSON (see package theme); empty means the default look.
	Theme string
}

// Managers returns the manager addresses; the first one is the To: address.
func (t Tenant) Managers() []string { return SplitList(t.ManagerEmails) }

// AcceptsSender reports whether a reply from addr may be attached to this community's issues.
func (t Tenant) AcceptsSender(addr string) bool {
	addr = strings.ToLower(strings.TrimSpace(addr))
	for _, m := range t.Managers() {
		if m == addr {
			return true
		}
	}
	at := strings.LastIndexByte(addr, '@')
	if at < 0 {
		return false
	}
	domain := addr[at+1:]
	for _, d := range SplitList(t.AllowedSenderDomains) {
		if d == domain {
			return true
		}
	}
	return false
}

const tenantCols = `id, slug, name, address, manager_emails, allowed_sender_domains, send_delay, reminder_days, escalation_email, cover_version, theme`

func tenantDest(t *Tenant) []any {
	return []any{&t.ID, &t.Slug, &t.Name, &t.Address, &t.ManagerEmails, &t.AllowedSenderDomains, &t.SendDelay, &t.ReminderDays, &t.EscalationEmail, &t.CoverVersion, &t.Theme}
}

func scanTenant(row interface{ Scan(...any) error }) (Tenant, error) {
	var t Tenant
	err := row.Scan(tenantDest(&t)...)
	return t, notFound(err)
}

// CreateTenant adds a community.
func (s *Store) CreateTenant(ctx context.Context, t Tenant) (Tenant, error) {
	if t.SendDelay == "" {
		t.SendDelay = "now"
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO tenants (slug, name, address, manager_emails, allowed_sender_domains, send_delay, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.Slug, t.Name, t.Address, t.ManagerEmails, t.AllowedSenderDomains, t.SendDelay, s.ts())
	if err != nil {
		return t, err
	}
	t.ID, err = res.LastInsertId()
	return t, err
}

// TenantBySlug finds a community by its path prefix.
func (s *Store) TenantBySlug(ctx context.Context, slug string) (Tenant, error) {
	return scanTenant(s.DB.QueryRowContext(ctx, `SELECT `+tenantCols+` FROM tenants WHERE slug = ?`, slug))
}

// TenantByID finds a community by ID.
func (s *Store) TenantByID(ctx context.Context, id int64) (Tenant, error) {
	return scanTenant(s.DB.QueryRowContext(ctx, `SELECT `+tenantCols+` FROM tenants WHERE id = ?`, id))
}

// Tenants lists all communities.
func (s *Store) Tenants(ctx context.Context) ([]Tenant, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+tenantCols+` FROM tenants ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tenant
	for rows.Next() {
		t, err := scanTenant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateTenantSettings changes the name, where issues go, whose replies are accepted and the default send delay.
func (s *Store) UpdateTenantSettings(ctx context.Context, t Tenant) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE tenants SET name = ?, address = ?, manager_emails = ?, allowed_sender_domains = ?, send_delay = ?, reminder_days = ?, escalation_email = ? WHERE id = ?`,
		t.Name, t.Address, t.ManagerEmails, t.AllowedSenderDomains, t.SendDelay, orDefault(t.ReminderDays, DefaultReminderDays), t.EscalationEmail, t.ID)
	return err
}

// SetUnits replaces the list of known flat numbers of a community. Flats that stay keep their description.
func (s *Store) SetUnits(ctx context.Context, tenantID int64, numbers []string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	keep := map[string]bool{}
	for _, n := range numbers {
		if n = strings.TrimSpace(n); n != "" {
			keep[strings.ToLower(n)] = true
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT number FROM units WHERE tenant_id = ?`, tenantID)
	if err != nil {
		return err
	}
	var drop []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			_ = rows.Close()
			return err
		}
		if !keep[strings.ToLower(n)] {
			drop = append(drop, n)
		}
	}
	_ = rows.Close()
	for _, n := range drop {
		if _, err := tx.ExecContext(ctx, `DELETE FROM units WHERE tenant_id = ? AND number = ?`, tenantID, n); err != nil {
			return err
		}
	}
	for _, n := range numbers {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO units (tenant_id, number) VALUES (?, ?)`, tenantID, n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Units lists the known flat numbers of a community.
func (s *Store) Units(ctx context.Context, tenantID int64) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT number FROM units WHERE tenant_id = ? ORDER BY CAST(number AS INTEGER), number`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// UnitKnown reports whether the number is on the community's list. An empty list accepts every number.
func (s *Store) UnitKnown(ctx context.Context, tenantID int64, number string) (bool, error) {
	var total, match int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(number = ?), 0) FROM units WHERE tenant_id = ?`, strings.TrimSpace(number), tenantID).Scan(&total, &match)
	if err != nil && err != sql.ErrNoRows {
		return false, err
	}
	return total == 0 || match > 0, nil
}
