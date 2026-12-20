package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

type fixture struct {
	st     *Store
	tenant Tenant
	users  map[string]User
}

// community makes a community with approved members; the flat is the key's part before "@".
func community(t *testing.T, st *Store, slug string, members map[string]string) fixture {
	t.Helper()
	ctx := context.Background()
	tn, err := st.CreateTenant(ctx, Tenant{Slug: slug, Name: slug, ManagerEmails: "zarzadca@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	f := fixture{st: st, tenant: tn, users: map[string]User{}}
	for name, unit := range members {
		u, err := st.CreateUser(ctx, User{Email: name + "-" + slug + "@example.com", FirstName: name, LastName: "Test", PasswordHash: "x"})
		if err != nil {
			t.Fatal(err)
		}
		m, err := st.CreateMembership(ctx, tn.ID, u.ID, unit, "resident")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DecideMembership(ctx, tn.ID, m.ID, u.ID, "approved", ""); err != nil {
			t.Fatal(err)
		}
		f.users[name] = u
	}
	return f
}

func (f fixture) issue(t *testing.T, author, visibility string, sendAt time.Time) (Issue, Entry) {
	t.Helper()
	i, e, err := f.st.CreateIssue(context.Background(), f.tenant.ID, f.users[author], "Brama garażowa nie działa", "usterka", visibility, "Brama stoi otwarta od dwóch dni.", sendAt)
	if err != nil {
		t.Fatal(err)
	}
	return i, e
}

func (f fixture) release(t *testing.T, i Issue, e Entry) bool {
	t.Helper()
	ctx := context.Background()
	c, err := f.st.MessageCounts(ctx, f.tenant.ID, i.ID, e.ID, e.AuthorID)
	if err != nil {
		t.Fatal(err)
	}
	ok, err := f.st.ReleaseMessage(ctx, f.tenant.ID, i.ID, e.ID, c, OutMail{To: "zarzadca@example.com", FromName: "Domofon", Subject: "s", Body: "b", MessageID: "<m" + itoa(e.ID) + "@x>"})
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func entryOf(t *testing.T, f fixture, i Issue, e Entry) Entry {
	t.Helper()
	got, err := f.st.EntryOf(context.Background(), f.tenant.ID, i.ID, e.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The 001 schema is applied by hand, filled with the three kinds of historic sent messages, and then
// the real migration runs: nothing is lost, nothing is sent again, and the mapping says what we know.
func TestMigrationKeepsHistoryAndMapsDelivery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := migrations.ReadFile("migrations/001_init.sql")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%v: %s", err, q)
		}
	}
	exec(string(body))
	exec(`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`)
	exec(`INSERT INTO schema_migrations VALUES ('migrations/001_init.sql', '2026-01-01T00:00:00.000000Z')`)
	exec(`INSERT INTO tenants (id, slug, name, created_at) VALUES (1, 'dom', 'Dom', '2026-01-01T00:00:00.000000Z')`)
	exec(`INSERT INTO users (id, email, first_name, last_name, password_hash, created_at) VALUES (1, 'a@x.pl', 'A', 'B', 'x', '2026-01-01T00:00:00.000000Z'), (2, 'b@x.pl', 'C', 'D', 'x', '2026-01-01T00:00:00.000000Z')`)
	exec(`INSERT INTO issues (id, tenant_id, number, author_id, title, category, status, created_at, last_activity_at) VALUES (1, 1, 1, 1, 'Pierwsza', 'inne', 'waiting', '2026-01-01T00:00:00.000000Z', '2026-01-01T00:00:00.000000Z')`)
	const ts = "2026-01-02T10:00:00.000000Z"
	// 11: confirmed by the outbox; 12: still pending in the outbox; 13: given up; 14: no trace at all; 15: not sent yet; 16: comment
	for _, id := range []int{11, 12, 13, 14} {
		exec(`INSERT INTO entries (id, tenant_id, issue_id, kind, author_id, body, state, send_at, sent_at, created_at) VALUES (?, 1, 1, 'to_manager', 1, 'treść', 'sent', ?, ?, ?)`, id, ts, ts, ts)
	}
	exec(`INSERT INTO entries (id, tenant_id, issue_id, kind, author_id, body, state, send_at, created_at) VALUES (15, 1, 1, 'to_manager', 1, 'później', 'scheduled', '2099-01-01T00:00:00.000000Z', ?)`, ts)
	exec(`INSERT INTO entries (id, tenant_id, issue_id, kind, author_id, body, created_at) VALUES (16, 1, 1, 'comment', 2, 'komentarz', ?)`, ts)
	exec(`INSERT INTO reactions (entry_id, user_id, kind, created_at) VALUES (15, 2, 'support', ?)`, ts)
	mk := func(id int, entry int, status string, attempts int) {
		exec(`INSERT INTO outbox (id, tenant_id, to_addr, from_name, subject, body, message_id, status, attempts, next_attempt_at, created_at, sent_at)
			VALUES (?, 1, 'z@x.pl', 'n', 's', 'b', ?, ?, ?, ?, ?, NULL)`, id, "<dom.1.m"+itoa(int64(entry))+".abcdefghij@domofon.test>", status, attempts, ts, ts)
	}
	mk(1, 11, "sent", 1)
	mk(2, 12, "pending", 2)
	mk(3, 13, "failed", 8)
	exec(`INSERT INTO outbox (id, tenant_id, to_addr, from_name, subject, body, message_id, status, next_attempt_at, created_at) VALUES (4, 1, 'u@x.pl', 'n', 's', 'b', '<n.xyz@domofon.test>', 'pending', ?, ?)`, ts, ts)
	_ = db.Close()

	st, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	defer st.Close()
	want := map[int64][3]string{ // state, delivery, failure code
		11: {"sent", "smtp", ""},
		12: {"retrying", "", ""},
		13: {"failed", "", FailExhausted},
		14: {"sent", "unknown", ""},
		15: {"scheduled", "", ""},
		16: {"done", "", ""},
	}
	for id, w := range want {
		e, err := st.entry(ctx, id)
		if err != nil {
			t.Fatalf("entry %d: %v", id, err)
		}
		if e.State != w[0] || e.Delivery != w[1] || e.FailureCode != w[2] {
			t.Errorf("entry %d: state %q delivery %q code %q, want %v", id, e.State, e.Delivery, e.FailureCode, w)
		}
	}
	if e, _ := st.entry(ctx, 12); !e.SentAt.IsZero() || e.Attempts != 2 {
		t.Errorf("a queued historic message must not look sent: %+v", e)
	}
	// reactions survived the table rebuild (foreign keys were off during it)
	var n int
	if err := st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM reactions`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("reactions after migration: %d %v", n, err)
	}
	// the pending mail of the historic message is still deliverable once, in order; the notice keeps its default priority
	claimed, err := st.ClaimMail(ctx, 10)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("claim after migration: %d %v", len(claimed), err)
	}
	if claimed[0].EntryID != 12 || claimed[0].Priority != PrioManager || claimed[1].Kind != "notice" {
		t.Errorf("claimed: %+v", claimed)
	}
	// foreign keys are back on for the new connections
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO reactions (entry_id, user_id, kind, created_at) VALUES (9999, 1, 'support', 'x')`); err == nil {
		t.Error("foreign keys are off after the migration")
	}
	// E3: the issues table was rebuilt without losing a row, and every issue starts its history
	var issues, hist int
	_ = st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM issues`).Scan(&issues)
	_ = st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM issue_transitions`).Scan(&hist)
	if issues != 1 || hist != 1 {
		t.Errorf("issues %d, transitions %d", issues, hist)
	}
	if _, err := st.DB.ExecContext(ctx, `UPDATE issues SET status = 'in_progress', declared_on = '2027-01-01' WHERE id = 1`); err != nil {
		t.Errorf("new statuses are not accepted: %v", err)
	}
	// opening again is a no-op
	st2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	st2.Close()
}

func TestEmptyDatabaseMigrates(t *testing.T) {
	st := open(t)
	var n int
	files, _ := migrations.ReadDir("migrations")
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil || n != len(files) {
		t.Fatalf("migrations applied: %d of %d, %v", n, len(files), err)
	}
	if rows, err := st.DB.Query(`PRAGMA foreign_key_check`); err != nil {
		t.Fatal(err)
	} else {
		defer rows.Close()
		if rows.Next() {
			t.Fatal("foreign key violations on a new database")
		}
	}
}

func TestClaimOrdersByPriorityFairnessAndThread(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	for _, slug := range []string{"k1", "k2", "k3"} {
		if _, err := st.CreateTenant(ctx, Tenant{Slug: slug, Name: slug}); err != nil {
			t.Fatal(err)
		}
	}
	enq := func(tenant int64, prio int, key, thread string) {
		t.Helper()
		if _, err := st.EnqueueNew(ctx, OutMail{TenantID: tenant, To: "a@x.pl", Subject: key, Body: "b", MessageID: "<" + key + "@x>", Priority: prio, ThreadKey: thread, DedupeKey: key}); err != nil {
			t.Fatal(err)
		}
	}
	// community 1 floods the queue with notices, community 2 has one; an account mail comes last
	for i := 0; i < 4; i++ {
		enq(1, PrioNotice, "a"+itoa(int64(i)), "")
	}
	enq(2, PrioNotice, "b0", "")
	enq(3, PrioAccount, "verify", "")
	got, err := st.ClaimMail(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, m := range got {
		order = append(order, m.Subject)
	}
	want := []string{"verify", "a0", "b0", "a1", "a2", "a3"}
	if len(order) != len(want) {
		t.Fatalf("claimed %v", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order %v, want %v", order, want)
		}
	}
	if again, _ := st.ClaimMail(ctx, 10); len(again) != 0 {
		t.Fatalf("claimed rows came back: %d", len(again))
	}
}

func TestThreadKeepsOrderWhileEarlierMailRetries(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, e1 := f.issue(t, "Jan", "all", st.Now())
	f.release(t, i, e1)
	e2, err := st.ScheduleMessage(ctx, f.tenant.ID, i.ID, f.users["Jan"].ID, "Jan", "druga", st.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.release(t, i, e2)
	first, _ := st.ClaimMail(ctx, 10)
	if len(first) != 1 || first[0].EntryID != e1.ID {
		t.Fatalf("only the first message of a thread may go first: %+v", first)
	}
	// the first one fails and waits for its retry: the second must not overtake it
	if _, err := st.MarkAttemptFailed(ctx, first[0].ID, Transient, "boom", time.Hour, 8); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.ClaimMail(ctx, 10); len(got) != 0 {
		t.Fatalf("a later message overtook the retrying one: %+v", got)
	}
	// once it is given up the thread moves on
	if _, err := st.MarkAttemptFailed(ctx, first[0].ID, Permanent, "no", time.Hour, 8); err == nil {
		got, _ := st.ClaimMail(ctx, 10)
		if len(got) != 1 || got[0].EntryID != e2.ID {
			t.Fatalf("thread did not continue: %+v", got)
		}
	}
}

func TestConcurrentClaimsNeverShareAMail(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	for i := 0; i < 30; i++ {
		if _, err := st.EnqueueNew(ctx, OutMail{To: "a@x.pl", Subject: "s", Body: "b", MessageID: "<" + itoa(int64(i)) + "@x>"}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	seen := map[int64]int{}
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				got, err := st.ClaimMail(ctx, 5)
				if err != nil {
					t.Error(err)
					return
				}
				if len(got) == 0 {
					return
				}
				mu.Lock()
				for _, m := range got {
					seen[m.ID]++
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(seen) != 30 {
		t.Fatalf("claimed %d of 30", len(seen))
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("mail %d claimed %d times", id, n)
		}
	}
}

func TestDeliveryStatesAndSingleTransition(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, e := f.issue(t, "Jan", "all", st.Now())
	if !f.release(t, i, e) {
		t.Fatal("release")
	}
	if f.release(t, i, e) {
		t.Fatal("a message was released twice")
	}
	if got := entryOf(t, f, i, e); got.State != "queued" || !got.SentAt.IsZero() || got.Attempts != 0 {
		t.Fatalf("after release: %+v", got)
	}
	m, _ := st.ClaimMail(ctx, 1)
	if got := entryOf(t, f, i, e); !got.InFlight {
		t.Fatal("claimed message is not in flight")
	}
	r, err := st.MarkAttemptFailed(ctx, m[0].ID, Transient, "timeout", time.Minute, 3)
	if err != nil || !r.Transitions || r.State != "retrying" {
		t.Fatalf("transient: %+v %v", r, err)
	}
	if got := entryOf(t, f, i, e); got.State != "retrying" || got.Attempts != 1 || got.NextAttemptAt.IsZero() || got.InFlight {
		t.Fatalf("retrying: %+v", got)
	}
	st.Now = func() time.Time { return time.Now().UTC().Add(2 * time.Minute) }
	m, _ = st.ClaimMail(ctx, 1)
	r, err = st.MarkSent(ctx, m[0].ID)
	if err != nil || !r.Transitions || r.State != "sent" {
		t.Fatalf("sent: %+v %v", r, err)
	}
	r, _ = st.MarkSent(ctx, m[0].ID)
	if r.Transitions {
		t.Fatal("a repeated success report counted twice")
	}
	got := entryOf(t, f, i, e)
	if got.State != "sent" || got.SentAt.IsZero() || got.Delivery != "smtp" || got.Attempts != 2 {
		t.Fatalf("sent: %+v", got)
	}
}

func TestRetriesExhaustedPermanentAndAmbiguous(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	var offset time.Duration
	st.Now = func() time.Time { return time.Now().UTC().Add(offset) }
	run := func(kind, max int) Entry {
		i, e := f.issue(t, "Jan", "all", st.Now())
		f.release(t, i, e)
		for n := 0; n < max; n++ {
			offset += 24 * time.Hour
			m, _ := st.ClaimMail(ctx, 5)
			for _, x := range m {
				if x.EntryID == e.ID {
					if _, err := st.MarkAttemptFailed(ctx, x.ID, kind, "err", time.Minute, max); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		return entryOf(t, f, i, e)
	}
	if e := run(Transient, 3); e.State != "failed" || e.FailureCode != FailExhausted || e.Attempts != 3 {
		t.Fatalf("exhausted: %+v", e)
	}
	if e := run(Permanent, 1); e.State != "failed" || e.FailureCode != FailRejected || !e.CanRetry() {
		t.Fatalf("permanent: %+v", e)
	}
	e := run(Ambiguous, 1)
	if e.State != "failed" || !e.NeedsVerification() || e.CanRetry() {
		t.Fatalf("ambiguous: %+v", e)
	}
	// an uncertain message is not re-sent without a decision, and keeps its Message-ID when it is
	i, _ := st.IssueByID(ctx, f.tenant.ID, e.IssueID)
	if err := st.RetryMessage(ctx, f.tenant.ID, i.ID, e.ID, "", false); !errors.Is(err, ErrNeedsConfirm) {
		t.Fatalf("retry without confirmation: %v", err)
	}
	var before string
	_ = st.DB.QueryRow(`SELECT message_id FROM outbox WHERE entry_id = ?`, e.ID).Scan(&before)
	if err := st.RetryMessage(ctx, f.tenant.ID, i.ID, e.ID, "", true); err != nil {
		t.Fatal(err)
	}
	var after string
	_ = st.DB.QueryRow(`SELECT message_id FROM outbox WHERE entry_id = ?`, e.ID).Scan(&after)
	if before == "" || before != after {
		t.Fatalf("Message-ID changed on retry: %q -> %q", before, after)
	}
	if got, _ := st.EntryOf(ctx, f.tenant.ID, i.ID, e.ID); got.State != "queued" {
		t.Fatalf("after retry: %+v", got)
	}
}

func TestRestartHoldsInterruptedMail(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, e := f.issue(t, "Jan", "all", st.Now())
	f.release(t, i, e)
	if m, _ := st.ClaimMail(ctx, 1); len(m) != 1 {
		t.Fatal("claim")
	}
	// the process dies here: the next start must neither send it again nor forget it
	n, err := st.RecoverSending(ctx)
	if err != nil || n != 1 {
		t.Fatalf("recover: %d %v", n, err)
	}
	got := entryOf(t, f, i, e)
	if !got.NeedsVerification() {
		t.Fatalf("interrupted message: %+v", got)
	}
	if again, _ := st.ClaimMail(ctx, 5); len(again) != 0 {
		t.Fatal("interrupted mail was claimed again")
	}
	if ok, err := st.MarkDelivered(ctx, f.tenant.ID, i.ID, e.ID); err != nil || !ok {
		t.Fatalf("mark delivered: %v %v", ok, err)
	}
	if got := entryOf(t, f, i, e); got.State != "sent" || got.Delivery != "manual" {
		t.Fatalf("after verification: %+v", got)
	}
}

func TestReactionCountsPerFlat(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "12", "Anna": "12", "Piotr": "27", "Marta": "15", "Ola": "30"})
	i, e := f.issue(t, "Jan", "all", st.Now().Add(time.Hour))
	react := func(who, kind string) {
		t.Helper()
		if err := st.SetReaction(ctx, f.tenant.ID, i.ID, e.ID, f.users[who].ID, kind, ""); err != nil {
			t.Fatal(err)
		}
	}
	counts := func() Counts {
		c, err := st.MessageCounts(ctx, f.tenant.ID, i.ID, e.ID, e.AuthorID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := counts(); c != (Counts{Affected: 1, Support: 1}) {
		t.Fatalf("author only: %+v", c)
	}
	react("Piotr", "support")
	react("Marta", "support")
	react("Ola", "object")
	if c := counts(); c != (Counts{Affected: 1, Support: 3, Object: 1}) {
		t.Fatalf("votes: %+v", c)
	}
	// Anna lives in the author's flat and objects: that flat disagrees with itself, so it is not "support" any more
	react("Anna", "object")
	if c := counts(); c != (Counts{Affected: 1, Support: 2, Object: 1, Conflict: 1}) {
		t.Fatalf("conflict in one flat: %+v", c)
	}
	// withdrawing a vote removes it; "it concerns me too" is independent of the votes
	react("Piotr", "")
	if c := counts(); c.Support != 1 || c.Affected != 1 {
		t.Fatalf("after withdrawing support: %+v", c)
	}
	if err := st.SetSupport(ctx, i.ID, f.users["Ola"].ID, true); err != nil {
		t.Fatal(err)
	}
	react("Ola", "")
	if c := counts(); c.Affected != 2 {
		t.Fatalf("withdrawing a vote must not remove 'it concerns me': %+v", c)
	}
	// numbers are frozen when the message is queued, whatever happens to memberships later
	f.release(t, i, e)
	if _, err := st.DB.ExecContext(ctx, `UPDATE memberships SET status = 'blocked' WHERE user_id = ?`, f.users["Marta"].ID); err != nil {
		t.Fatal(err)
	}
	got := entryOf(t, f, i, e)
	if got.Frozen {
		got, _ = st.Reactions(ctx, f.tenant.ID, got)
	}
	if !got.Frozen || got.Support != 1 || got.Affected != 2 || got.Conflict != 1 {
		t.Fatalf("frozen counts: %+v", got)
	}
	// votes after the release are rejected, not lost silently
	if err := st.SetReaction(ctx, f.tenant.ID, i.ID, e.ID, f.users["Ola"].ID, "object", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("vote after release: %v", err)
	}
}

func TestReleaseAgainstConcurrentVotes(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	members := map[string]string{"Jan": "1"}
	names := []string{"A", "B", "C", "D", "E", "F"}
	for n, name := range names {
		members[name] = itoa(int64(10 + n))
	}
	f := community(t, st, "dom", members)
	i, e := f.issue(t, "Jan", "all", st.Now())
	var wg sync.WaitGroup
	for _, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = st.SetReaction(ctx, f.tenant.ID, i.ID, e.ID, f.users[name].ID, "support", "")
		}()
	}
	released := make(chan Counts, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 20 {
			c, _ := st.MessageCounts(ctx, f.tenant.ID, i.ID, e.ID, e.AuthorID)
			ok, err := st.ReleaseMessage(ctx, f.tenant.ID, i.ID, e.ID, c, OutMail{To: "z@x.pl", Subject: "s", Body: "b", MessageID: "<r@x>"})
			if ok {
				released <- c
				return
			}
			if err != nil && !errors.Is(err, ErrCountsChanged) {
				t.Error(err)
				return
			}
		}
	}()
	wg.Wait()
	select {
	case c := <-released:
		// what the e-mail was built from is exactly what history keeps
		got := entryOf(t, f, i, e)
		if got.Support != c.Support || got.Affected != c.Affected {
			t.Fatalf("frozen %+v differs from the counts of the e-mail %+v", got, c)
		}
		var voted int
		_ = st.DB.QueryRow(`SELECT COUNT(*) FROM reactions WHERE entry_id = ?`, e.ID).Scan(&voted)
		if c.Support != voted+1 {
			t.Fatalf("a stored vote is missing from the frozen counts: %d votes, %+v", voted, c)
		}
	default:
		t.Fatal("message was never released")
	}
}

func TestCloseNeedsConfirmationAndCancelsAtomically(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, e1 := f.issue(t, "Jan", "all", st.Now())
	f.release(t, i, e1)
	e2, _ := st.ScheduleMessage(ctx, f.tenant.ID, i.ID, f.users["Jan"].ID, "Jan", "później", st.Now().Add(time.Hour))
	_, err := st.CloseIssue(ctx, f.tenant.ID, i.ID, f.users["Jan"], false)
	var pe *PendingError
	if !errors.As(err, &pe) || pe.Pending != 2 {
		t.Fatalf("close without confirmation: %v", err)
	}
	if cur, _ := st.IssueByID(ctx, f.tenant.ID, i.ID); cur.Closed() {
		t.Fatal("the issue closed although nothing was confirmed")
	}
	if got := entryOf(t, f, i, e1); got.State != "queued" {
		t.Fatalf("an unconfirmed close touched a message: %+v", got)
	}
	res, err := st.CloseIssue(ctx, f.tenant.ID, i.ID, f.users["Jan"], true)
	if err != nil || res.Cancelled != 2 {
		t.Fatalf("close: %+v %v", res, err)
	}
	for _, e := range []Entry{e1, e2} {
		if got := entryOf(t, f, i, e); got.State != "cancelled" {
			t.Fatalf("entry %d: %+v", e.ID, got)
		}
	}
	// a restart must not bring the mail back, and a closed issue accepts no new message
	if _, err := st.RecoverSending(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.ClaimMail(ctx, 5); len(got) != 0 {
		t.Fatalf("cancelled mail was claimed: %+v", got)
	}
	if _, err := st.ScheduleMessage(ctx, f.tenant.ID, i.ID, f.users["Jan"].ID, "Jan", "x", st.Now()); !errors.Is(err, ErrClosed) {
		t.Fatalf("message in a closed issue: %v", err)
	}
	if ok := f.release(t, i, e2); ok {
		t.Fatal("a cancelled message was released")
	}
}

func TestCloseDoesNotWithdrawAMessageInFlight(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, e := f.issue(t, "Jan", "all", st.Now())
	f.release(t, i, e)
	m, _ := st.ClaimMail(ctx, 1) // handed to the server right now
	res, err := st.CloseIssue(ctx, f.tenant.ID, i.ID, f.users["Jan"], true)
	if err != nil || res.InFlight != 1 || res.Cancelled != 0 {
		t.Fatalf("close: %+v %v", res, err)
	}
	if w, _ := st.WithdrawMessage(ctx, f.tenant.ID, i.ID, e.ID); w != WithdrawInFlight {
		t.Fatalf("withdraw in flight: %v", w)
	}
	// the server accepts it after all: it goes into the history as sent
	if r, _ := st.MarkSent(ctx, m[0].ID); !r.Transitions {
		t.Fatal("late success not recorded")
	}
	if got := entryOf(t, f, i, e); got.State != "sent" {
		t.Fatalf("%+v", got)
	}
}

func TestPrivateIssuesAreVisibleToTheirAuthorOnly(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1", "Anna": "2"})
	if _, err := st.DB.ExecContext(ctx, `UPDATE memberships SET is_admin = 1 WHERE user_id = ?`, f.users["Anna"].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, `UPDATE users SET is_superadmin = 1 WHERE id = ?`, f.users["Anna"].ID); err != nil {
		t.Fatal(err)
	}
	pub, _ := f.issue(t, "Jan", "all", st.Now())
	priv, _ := f.issue(t, "Jan", "private", st.Now())
	anna, jan := f.users["Anna"].ID, f.users["Jan"].ID
	if _, err := st.Issue(ctx, f.tenant.ID, priv.Number, anna); !errors.Is(err, ErrNotFound) {
		t.Fatalf("admin/superadmin read a private issue: %v", err)
	}
	if _, err := st.Issue(ctx, f.tenant.ID, priv.Number, jan); err != nil {
		t.Fatalf("author lost access: %v", err)
	}
	list, _ := st.Issues(ctx, f.tenant.ID, IssueFilter{Viewer: anna, Admin: true, Query: "Brama"})
	if len(list) != 1 || list[0].ID != pub.ID {
		t.Fatalf("admin list: %+v", list)
	}
	counts, _ := st.IssueCounts(ctx, f.tenant.ID, anna)
	if counts["all"] != 1 {
		t.Fatalf("counts leak a private issue: %+v", counts)
	}
	if counts, _ := st.IssueCounts(ctx, f.tenant.ID, jan); counts["all"] != 2 || counts["mine"] != 2 {
		t.Fatalf("author counts: %+v", counts)
	}
}

func TestInboundIsOneTransactionAndIdempotent(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, e := f.issue(t, "Jan", "all", st.Now())
	f.release(t, i, e)
	in := InMail{MessageID: "<odp@x>", From: "zarzadca@example.com", Subject: "Re", Body: "Będzie w środę.", Raw: []byte("raw"), TenantID: f.tenant.ID, IssueID: i.ID, Status: "matched"}
	out, err := st.RecordInbound(ctx, in, "Zarząd (zarządca)")
	if err != nil || !out.Fresh || out.Entry.ID == 0 {
		t.Fatalf("first delivery: %+v %v", out, err)
	}
	again, err := st.RecordInbound(ctx, in, "Zarząd (zarządca)")
	if err != nil || again.Fresh {
		t.Fatalf("redelivery: %+v %v", again, err)
	}
	var replies, jobs int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM entries WHERE kind = 'manager_reply'`).Scan(&replies)
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = ?`, JobReplyNotify).Scan(&jobs)
	if replies != 1 || jobs != 1 {
		t.Fatalf("replies %d, jobs %d", replies, jobs)
	}
	if cur, _ := st.IssueByID(ctx, f.tenant.ID, i.ID); cur.Status != "answered" {
		t.Fatalf("status %s", cur.Status)
	}
}

func TestLateReplyStaysInTheHistoryOfAClosedIssue(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, e := f.issue(t, "Jan", "all", st.Now())
	f.release(t, i, e)
	if _, err := st.CloseIssue(ctx, f.tenant.ID, i.ID, f.users["Jan"], true); err != nil {
		t.Fatal(err)
	}
	out, err := st.RecordInbound(ctx, InMail{MessageID: "<late@x>", From: "z@example.com", Body: "Naprawione.", Raw: []byte("r"), TenantID: f.tenant.ID, IssueID: i.ID, Status: "matched"}, "Z (zarządca)")
	if err != nil || !out.Late {
		t.Fatalf("late reply: %+v %v", out, err)
	}
	if cur, _ := st.IssueByID(ctx, f.tenant.ID, i.ID); !cur.Closed() {
		t.Fatal("a late reply reopened the issue")
	}
}

func TestTwoAdminsAssigningTheSameMailGetOneEntry(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, e := f.issue(t, "Jan", "all", st.Now())
	f.release(t, i, e)
	out, err := st.RecordInbound(ctx, InMail{MessageID: "<u@x>", From: "z@example.com", Body: "Treść", Raw: []byte("r"), TenantID: f.tenant.ID, Status: "unmatched", Note: "brak numeru"}, "Z")
	if err != nil || !out.Fresh {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := st.AssignInbound(ctx, f.tenant.ID, out.ID, i.ID, "Z (zarządca)")
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	var ok, handled int
	for err := range results {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrAlreadyHandled):
			handled++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || handled != 1 {
		t.Fatalf("assign results: ok %d, already handled %d", ok, handled)
	}
	var replies int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM entries WHERE kind = 'manager_reply'`).Scan(&replies)
	if replies != 1 {
		t.Fatalf("%d reply entries", replies)
	}
}

func TestNotificationDedupe(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, _ := f.issue(t, "Jan", "all", st.Now())
	a, err := st.AddNotificationOnce(ctx, f.tenant.ID, f.users["Jan"].ID, i.ID, "sent", "x", "sent:1")
	b, _ := st.AddNotificationOnce(ctx, f.tenant.ID, f.users["Jan"].ID, i.ID, "sent", "x", "sent:1")
	c, _ := st.AddNotificationOnce(ctx, f.tenant.ID, f.users["Jan"].ID, i.ID, "sent", "x", "")
	d, _ := st.AddNotificationOnce(ctx, f.tenant.ID, f.users["Jan"].ID, i.ID, "sent", "x", "")
	if err != nil || !a || b || !c || !d {
		t.Fatalf("dedupe: %v %v %v %v %v", a, b, c, d, err)
	}
}

func TestMailLogHidesPrivateMessages(t *testing.T) {
	ctx := context.Background()
	st := open(t)
	f := community(t, st, "dom", map[string]string{"Jan": "1"})
	i, e := f.issue(t, "Jan", "private", st.Now())
	f.release(t, i, e)
	log, err := st.RecentMail(ctx, f.tenant.ID)
	if err != nil || len(log) != 1 {
		t.Fatal(err)
	}
	if log[0].Subject != PrivateMailText || log[0].Body != "" || !log[0].Private || log[0].To == "" {
		t.Fatalf("log entry: %+v", log[0])
	}
}
