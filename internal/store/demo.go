package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// DemoSlug is the address of the demonstration community.
const DemoSlug = "demo"

// DemoEmailSuffix marks accounts created for visitors of the demonstration.
const DemoEmailSuffix = "@demo.invalid"

// EnsureDemo creates the demonstration community with sample data when it is not there yet. It never touches
// another community. It returns the community.
func (s *Store) EnsureDemo(ctx context.Context) (Tenant, error) {
	if t, err := s.TenantBySlug(ctx, DemoSlug); err == nil {
		if !s.IsDemo(ctx, t.ID) {
			return Tenant{}, errors.New("a community named demo exists and is not the demonstration")
		}
		return t, nil
	}
	t, err := s.CreateTenant(ctx, Tenant{Slug: DemoSlug, Name: "Wspólnota Demo", Address: "ul. Przykładowa 1", ManagerEmails: "zarzadca@demo.invalid", SendDelay: "now"})
	if err != nil {
		return t, err
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE tenants SET demo = 1 WHERE id = ?`, t.ID); err != nil {
		return t, err
	}
	var units []string
	for i := 1; i <= 12; i++ {
		units = append(units, fmt.Sprint(i))
	}
	if err := s.SetUnits(ctx, t.ID, units); err != nil {
		return t, err
	}
	// a sample neighbour whose issues the visitor sees
	neighbour, err := s.CreateUser(ctx, User{Email: "sasiad" + DemoEmailSuffix, FirstName: "Zofia", LastName: "Sąsiadka", PasswordHash: "!"})
	if err != nil {
		return t, err
	}
	if err := s.MarkVerified(ctx, neighbour.ID); err != nil {
		return t, err
	}
	m, err := s.CreateMembership(ctx, t.ID, neighbour.ID, "7", "both")
	if err != nil {
		return t, err
	}
	if _, err := s.DecideMember(ctx, t.ID, m.ID, User{FirstName: "Demo"}, "approved", ""); err != nil {
		return t, err
	}
	for _, in := range []NewIssue{
		{Title: "Nie świeci lampa na klatce schodowej", Category: "usterka", Visibility: "all", Body: "Od tygodnia nie świeci lampa na drugim piętrze.", SendAt: s.Now()},
		{Title: "Brama wjazdowa zacina się", Category: "usterka", Visibility: "all", Body: "Brama zatrzymuje się w połowie otwierania.", SendAt: s.Now().Add(time.Hour)},
	} {
		if _, _, err := s.CreateIssueWith(ctx, t.ID, neighbour, in); err != nil {
			return t, err
		}
	}
	return t, nil
}

// ResetDemo removes everything that belongs to the demonstration community and the visitors' accounts, then
// recreates the sample data. Other communities are not touched.
func (s *Store) ResetDemo(ctx context.Context) error {
	t, err := s.TenantBySlug(ctx, DemoSlug)
	if err == nil {
		if !s.IsDemo(ctx, t.ID) {
			return errors.New("the community named demo is not the demonstration: nothing was removed")
		}
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		for _, q := range []string{
			`DELETE FROM outbox WHERE tenant_id = ?`,
			`DELETE FROM inbound_mail WHERE tenant_id = ?`,
			`DELETE FROM tenants WHERE id = ? AND demo = 1`,
		} {
			if _, err := tx.ExecContext(ctx, q, t.ID); err != nil {
				return err
			}
		}
		// the accounts made for the demonstration; they exist only for it
		if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE email LIKE ? ESCAPE '\' AND is_superadmin = 0
			AND NOT EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = users.id)`, `%`+DemoEmailSuffix); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	_, err = s.EnsureDemo(ctx)
	return err
}

// CreateDemoVisitor makes a one-off account of the demonstration community, already approved.
func (s *Store) CreateDemoVisitor(ctx context.Context, token string) (User, error) {
	t, err := s.EnsureDemo(ctx)
	if err != nil {
		return User{}, err
	}
	u, err := s.CreateUser(ctx, User{Email: "demo-" + token + DemoEmailSuffix, FirstName: "Gość", LastName: "Demo", PasswordHash: "!"})
	if err != nil {
		return u, err
	}
	if err := s.MarkVerified(ctx, u.ID); err != nil {
		return u, err
	}
	m, err := s.CreateMembership(ctx, t.ID, u.ID, "3", "both")
	if err != nil {
		return u, err
	}
	_, err = s.DecideMember(ctx, t.ID, m.ID, User{FirstName: "Demo"}, "approved", "")
	return u, err
}
