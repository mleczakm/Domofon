package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	sqlite "modernc.org/sqlite"
)

// queries counts the statements that reached the database through the counting driver.
var queries atomic.Int64

type countDriver struct{ inner driver.Driver }

func (d countDriver) Open(name string) (driver.Conn, error) {
	c, err := d.inner.Open(name)
	if err != nil {
		return nil, err
	}
	return &countConn{c}, nil
}

type countConn struct{ driver.Conn }

func (c *countConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	queries.Add(1)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}
func (c *countConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}
func (c *countConn) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	return c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, q)
}
func (c *countConn) BeginTx(ctx context.Context, o driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, o)
}
func (c *countConn) Ping(ctx context.Context) error { return c.Conn.(driver.Pinger).Ping(ctx) }

func openCounting(t *testing.T) *Store {
	t.Helper()
	sql.Register("sqlite-counting-"+t.Name(), countDriver{&sqlite.Driver{}})
	old := driverName
	driverName = "sqlite-counting-" + t.Name()
	defer func() { driverName = old }()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// issueWith builds an issue of the given number of messages to the manager, each with reactions.
func issueWith(t *testing.T, st *Store, messages int) (tenantID, issueID, viewer int64) {
	t.Helper()
	ctx := context.Background()
	ten, err := st.CreateTenant(ctx, Tenant{Slug: fmt.Sprintf("t%d", messages), Name: "T", ManagerEmails: "z@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	var users []User
	for i := 0; i < 4; i++ {
		u, err := st.CreateUser(ctx, User{Email: fmt.Sprintf("u%d-%d@example.com", messages, i), FirstName: "U", LastName: fmt.Sprint(i), PasswordHash: "x"})
		if err != nil {
			t.Fatal(err)
		}
		m, _ := st.CreateMembership(ctx, ten.ID, u.ID, fmt.Sprint(10+i), "both")
		if _, err := st.DecideMember(ctx, ten.ID, m.ID, User{}, "approved", ""); err != nil {
			t.Fatal(err)
		}
		users = append(users, u)
	}
	issue, first, err := st.CreateIssue(ctx, ten.ID, users[0], "Sprawa", "inne", "all", "Treść pierwszej wiadomości", st.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{first.ID}
	for i := 1; i < messages; i++ {
		e, err := st.ScheduleMessage(ctx, ten.ID, issue.ID, users[0].ID, "U", fmt.Sprintf("Kolejna wiadomość numer %d do zarządcy", i), st.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	for _, id := range ids {
		for j, u := range users[1:] {
			kind := "support"
			if j == 2 {
				kind = "object"
			}
			if _, err := st.DB.Exec(`INSERT INTO reactions (entry_id, user_id, kind, reason, created_at) VALUES (?, ?, ?, 'powód', ?)`, id, u.ID, kind, st.ts()); err != nil {
				t.Fatal(err)
			}
		}
	}
	return ten.ID, issue.ID, users[1].ID
}

func TestEntriesQueriesDoNotGrowWithMessages(t *testing.T) {
	st := openCounting(t)
	ctx := context.Background()
	var counts []int64
	for _, n := range []int{1, 5, 25} {
		tid, iid, viewer := issueWith(t, st, n)
		queries.Store(0)
		es, err := st.Entries(ctx, tid, iid, viewer)
		if err != nil || len(es) != n {
			t.Fatalf("entries: %d %v", len(es), err)
		}
		counts = append(counts, queries.Load())
		t.Logf("%d messages: %d queries", n, queries.Load())
		for _, e := range es {
			if e.Support+e.Object+e.Conflict == 0 || e.Mine == "" && viewer == 0 {
				t.Fatalf("reactions not filled: %+v", e)
			}
		}
	}
	if counts[2] != counts[0] {
		t.Fatalf("queries grow with the number of messages: %v", counts)
	}
}

func TestIssueListQueriesDoNotGrowWithIssues(t *testing.T) {
	st := openCounting(t)
	ctx := context.Background()
	ten, _ := st.CreateTenant(ctx, Tenant{Slug: "lista", Name: "L", ManagerEmails: "z@example.com"})
	u, _ := st.CreateUser(ctx, User{Email: "l@example.com", FirstName: "L", LastName: "K", PasswordHash: "x"})
	m, _ := st.CreateMembership(ctx, ten.ID, u.ID, "1", "both")
	_, _ = st.DecideMember(ctx, ten.ID, m.ID, User{}, "approved", "")
	var counts []int64
	made := 0
	for _, n := range []int{1, 10, 60} {
		for ; made < n; made++ {
			if _, _, err := st.CreateIssue(ctx, ten.ID, u, fmt.Sprintf("Sprawa %d", made), "inne", "all", "Treść sprawy do listy", st.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		queries.Store(0)
		list, err := st.Issues(ctx, ten.ID, IssueFilter{Viewer: u.ID})
		if err != nil || len(list) != n {
			t.Fatalf("list: %d %v", len(list), err)
		}
		counts = append(counts, queries.Load())
		t.Logf("%d issues: %d queries", n, queries.Load())
	}
	if counts[2] != counts[0] {
		t.Fatalf("queries grow with the number of issues: %v", counts)
	}
}

// TestSearchTimingReport logs how long the search takes on a large community; it only reports (no assertion on
// time) so that the numbers can go into docs/backend/wydajnosc.md.
func TestSearchTimingReport(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	st := openCounting(t)
	ctx := context.Background()
	ten, _ := st.CreateTenant(ctx, Tenant{Slug: "duza", Name: "D", ManagerEmails: "z@example.com"})
	u, _ := st.CreateUser(ctx, User{Email: "d@example.com", FirstName: "D", LastName: "K", PasswordHash: "x"})
	m, _ := st.CreateMembership(ctx, ten.ID, u.ID, "1", "both")
	_, _ = st.DecideMember(ctx, ten.ID, m.ID, User{}, "approved", "")
	tx, _ := st.DB.Begin()
	for i := 0; i < 5000; i++ {
		res, err := tx.Exec(`INSERT INTO issues (tenant_id, number, author_id, title, category, visibility, status, created_at, last_activity_at) VALUES (?, ?, ?, ?, 'inne', 'all', 'waiting', ?, ?)`,
			ten.ID, i+1, u.ID, fmt.Sprintf("Awaria windy numer %d na klatce", i), st.ts(), st.ts())
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		_, _ = tx.Exec(`INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, created_at) VALUES (?, ?, 'to_manager', ?, 'D', ?, ?)`, ten.ID, id, u.ID, fmt.Sprintf("Treść zgłoszenia %d: winda stoi, proszę o naprawę", i), st.ts())
	}
	_ = tx.Commit()
	for _, q := range []string{"", "winda", "nieistniejacasprawa"} {
		start := time.Now()
		list, err := st.Issues(ctx, ten.ID, IssueFilter{Viewer: u.ID, Query: q})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("5000 issues, query %q: %d results in %s", q, len(list), time.Since(start))
	}
	rows, _ := st.DB.Query(`EXPLAIN QUERY PLAN SELECT id FROM issues WHERE tenant_id = ? AND visibility = 'all' ORDER BY last_activity_at DESC LIMIT 25`, ten.ID)
	for rows.Next() {
		var a, b, c int
		var d string
		_ = rows.Scan(&a, &b, &c, &d)
		t.Logf("plan: %s", d)
	}
	_ = rows.Close()
}
