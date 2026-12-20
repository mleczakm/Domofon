package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// MaxImportRows bounds one import.
const MaxImportRows = 2000

// ImportError is a line of the list that cannot be used.
type ImportError struct {
	Line   int    `json:"line"`
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

// UnitLine is a flat from the list, with its optional description.
type UnitLine struct {
	Unit  string `json:"unit"`
	Label string `json:"label,omitempty"`
}

// UnitRemoval is a flat that the import would take off the list, with the people living there on record.
type UnitRemoval struct {
	Unit    string `json:"unit"`
	Members int    `json:"members"`
}

// ImportPreview is what an import would do; nothing is changed by building it.
type ImportPreview struct {
	Mode      string        `json:"mode"`
	Valid     []UnitLine    `json:"valid"`
	Errors    []ImportError `json:"errors"`
	Add       []UnitLine    `json:"add"`
	Remove    []UnitRemoval `json:"remove"`
	Unchanged int           `json:"unchanged"`
	CanApply  bool          `json:"can_apply"` // no errors and nothing removed together with its members
}

// ParseUnits reads lines "number" or "number;description". Blank lines are skipped.
func ParseUnits(list string) (valid []UnitLine, errs []ImportError) {
	seen := map[string]int{}
	rows := 0
	for i, raw := range strings.Split(strings.ReplaceAll(list, "\r", ""), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		rows++
		fail := func(reason string) {
			errs = append(errs, ImportError{Line: i + 1, Text: truncate(line, 60), Reason: reason})
		}
		if rows > MaxImportRows {
			fail(fmt.Sprintf("Za dużo wierszy (najwięcej %d).", MaxImportRows))
			break
		}
		num, label, _ := strings.Cut(line, ";")
		num, label = strings.TrimSpace(num), strings.TrimSpace(label)
		switch {
		case num == "":
			fail("Brak numeru lokalu.")
			continue
		case len([]rune(num)) > 20:
			fail("Numer lokalu ma najwyżej 20 znaków.")
			continue
		case strings.IndexFunc(num, func(r rune) bool { return unicode.IsControl(r) || r == ',' }) >= 0:
			fail("Numer lokalu zawiera niedozwolony znak.")
			continue
		case len([]rune(label)) > 100:
			fail("Opis ma najwyżej 100 znaków.")
			continue
		}
		key := strings.ToLower(num)
		if first, dup := seen[key]; dup {
			fail(fmt.Sprintf("Powtórzony lokal (pierwszy raz w wierszu %d).", first))
			continue
		}
		seen[key] = i + 1
		valid = append(valid, UnitLine{Unit: num, Label: label})
	}
	return valid, errs
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// PreviewUnits shows what importing the list in the given mode (add or replace) would do.
func (s *Store) PreviewUnits(ctx context.Context, tenantID int64, list, mode string) (ImportPreview, error) {
	p := ImportPreview{Mode: mode, Add: []UnitLine{}, Remove: []UnitRemoval{}}
	p.Valid, p.Errors = ParseUnits(list)
	if p.Valid == nil {
		p.Valid = []UnitLine{}
	}
	if p.Errors == nil {
		p.Errors = []ImportError{}
	}
	existing, err := s.Units(ctx, tenantID)
	if err != nil {
		return p, err
	}
	have := map[string]bool{}
	for _, u := range existing {
		have[strings.ToLower(u)] = true
	}
	listed := map[string]bool{}
	for _, l := range p.Valid {
		listed[strings.ToLower(l.Unit)] = true
		if have[strings.ToLower(l.Unit)] {
			p.Unchanged++
		} else {
			p.Add = append(p.Add, l)
		}
	}
	if mode == "replace" {
		for _, u := range existing {
			if listed[strings.ToLower(u)] {
				continue
			}
			var n int
			if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM memberships WHERE tenant_id = ? AND unit = ? COLLATE NOCASE AND status IN ('pending', 'approved')`, tenantID, u).Scan(&n); err != nil {
				return p, err
			}
			p.Remove = append(p.Remove, UnitRemoval{Unit: u, Members: n})
		}
		sort.SliceStable(p.Remove, func(a, b int) bool { return p.Remove[a].Unit < p.Remove[b].Unit })
	}
	p.CanApply = len(p.Errors) == 0
	return p, nil
}

// WithMembers counts the removals that would leave people without a flat on the list.
func (p ImportPreview) WithMembers() int {
	n := 0
	for _, r := range p.Remove {
		if r.Members > 0 {
			n++
		}
	}
	return n
}

// ApplyUnits performs an import that was previewed. It never removes a flat with people on record unless
// removeWithMembers is set; the caller decides about skipping lines with errors.
func (s *Store) ApplyUnits(ctx context.Context, tenantID int64, p ImportPreview, removeWithMembers bool, actor User) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, l := range p.Valid {
		if _, err := tx.ExecContext(ctx, `INSERT INTO units (tenant_id, number, label) VALUES (?, ?, ?) ON CONFLICT (tenant_id, number) DO UPDATE SET label = CASE WHEN excluded.label != '' THEN excluded.label ELSE units.label END`,
			tenantID, l.Unit, l.Label); err != nil {
			return err
		}
	}
	removed := 0
	for _, r := range p.Remove {
		if r.Members > 0 && !removeWithMembers {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM units WHERE tenant_id = ? AND number = ?`, tenantID, r.Unit); err != nil {
			return err
		}
		removed++
	}
	detail := fmt.Sprintf("import (%s): dodano %d, bez zmian %d, usunięto %d, pominięto błędnych wierszy %d", p.Mode, len(p.Add), p.Unchanged, removed, len(p.Errors))
	if err := s.logAdmin(ctx, tx, tenantID, actor, ActUnitsImport, User{}, detail); err != nil {
		return err
	}
	return tx.Commit()
}

// TenantChangeImpact lists the people a change of the tenant of a flat would remove and those who stay.
type TenantChangeImpact struct {
	Unit    string
	Leaving []Membership // residents (role "resident") with pending or approved access
	Staying []Membership // owners stay
	Users   map[int64]User
}

// PreviewTenantChange lists who is affected by a change of tenant in a flat.
func (s *Store) PreviewTenantChange(ctx context.Context, tenantID int64, unit string) (TenantChangeImpact, error) {
	im := TenantChangeImpact{Unit: unit, Users: map[int64]User{}}
	rows, err := s.DB.QueryContext(ctx, `SELECT `+membershipCols+` FROM memberships WHERE tenant_id = ? AND unit = ? COLLATE NOCASE AND status IN ('pending', 'approved') ORDER BY id`, tenantID, unit)
	if err != nil {
		return im, err
	}
	var all []Membership
	for rows.Next() {
		m, err := scanMembership(rows)
		if err != nil {
			_ = rows.Close()
			return im, err
		}
		all = append(all, m)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return im, err
	}
	for _, m := range all {
		u, err := s.UserByID(ctx, m.UserID)
		if err != nil {
			return im, err
		}
		im.Users[m.UserID] = u
		if m.Role == "resident" {
			im.Leaving = append(im.Leaving, m)
		} else {
			im.Staying = append(im.Staying, m)
		}
	}
	return im, nil
}

// ApplyTenantChange rejects the resident memberships of a flat (owners stay). Every decision goes through the
// normal membership decision, so it is logged and the person's waiting digest and sessions of the community end.
func (s *Store) ApplyTenantChange(ctx context.Context, tenantID int64, im TenantChangeImpact, actor User) error {
	for _, m := range im.Leaving {
		if _, err := s.DecideMember(ctx, tenantID, m.ID, actor, "rejected", ReasonTenantChanged); err != nil {
			return err
		}
	}
	return s.LogAdmin(ctx, tenantID, actor, ActTenantChange, User{}, fmt.Sprintf("lokal %s: odrzucono %d, zostaje %d", im.Unit, len(im.Leaving), len(im.Staying)))
}

// UnitInfo is a flat on the list with the number of people on record there.
type UnitInfo struct {
	Unit     string `json:"unit"`
	Label    string `json:"label,omitempty"`
	Members  int    `json:"members"`
	Pending  int    `json:"pending"`
	Approved int    `json:"approved"`
}

// UnitsDetailed lists the flats with their descriptions and member counts.
func (s *Store) UnitsDetailed(ctx context.Context, tenantID int64) ([]UnitInfo, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT u.number, u.label,
		COALESCE(SUM(m.status = 'approved'), 0), COALESCE(SUM(m.status = 'pending'), 0)
		FROM units u LEFT JOIN memberships m ON m.tenant_id = u.tenant_id AND m.unit = u.number COLLATE NOCASE
		WHERE u.tenant_id = ? GROUP BY u.number, u.label ORDER BY CAST(u.number AS INTEGER), u.number`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UnitInfo{}
	for rows.Next() {
		var i UnitInfo
		if err := rows.Scan(&i.Unit, &i.Label, &i.Approved, &i.Pending); err != nil {
			return nil, err
		}
		i.Members = i.Approved + i.Pending
		out = append(out, i)
	}
	return out, rows.Err()
}
