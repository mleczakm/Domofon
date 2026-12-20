package extsys

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

func setup(t *testing.T) (*store.Store, store.Tenant, store.Issue, store.User) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ten, _ := st.CreateTenant(ctx, store.Tenant{Slug: "dom", Name: "Dom", ManagerEmails: "z@example.com"})
	u, _ := st.CreateUser(ctx, store.User{Email: "a@example.com", FirstName: "A", LastName: "B", PasswordHash: "x"})
	m, _ := st.CreateMembership(ctx, ten.ID, u.ID, "1", "both")
	_, _ = st.DecideMember(ctx, ten.ID, m.ID, store.User{}, "approved", "")
	i, _, err := st.CreateIssue(ctx, ten.ID, u, "Winda", "usterka", "all", "Winda nie działa od tygodnia.", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return st, ten, i, u
}

func TestPushRetriesWithoutCreatingDuplicates(t *testing.T) {
	st, ten, issue, _ := setup(t)
	ctx := context.Background()
	sim := &Simulator{FailCreate: []error{ErrTemporary, ErrTemporary}}
	a := &Adapter{Store: st, Provider: sim}
	for i := 0; i < 2; i++ {
		if _, err := a.Push(ctx, ten.ID, issue.ID); Classify(err) != "retry" {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// the provider created the case but the answer was lost: the retry must find the same case
	sim.LoseAnswer = true
	if _, err := a.Push(ctx, ten.ID, issue.ID); Classify(err) != "retry" {
		t.Fatal(err)
	}
	id, err := a.Push(ctx, ten.ID, issue.ID)
	if err != nil || id != fmt.Sprintf("SIM-domofon-%d-%d", ten.ID, issue.ID) {
		t.Fatalf("push: %q %v", id, err)
	}
	if again, _ := a.Push(ctx, ten.ID, issue.ID); again != id || sim.Created != 1 {
		t.Fatalf("duplicate: %q created=%d", again, sim.Created)
	}
}

func TestErrorClassesAndPrivateIssues(t *testing.T) {
	st, ten, issue, u := setup(t)
	ctx := context.Background()
	for err, want := range map[error]string{ErrTemporary: "retry", ErrPermanent: "fail", ErrConflict: "decide", errors.New("inne"): "fail", nil: "ok"} {
		if got := Classify(err); got != want {
			t.Errorf("%v: %s", err, got)
		}
	}
	a := &Adapter{Store: st, Provider: &Simulator{FailCreate: []error{ErrPermanent}}}
	if _, err := a.Push(ctx, ten.ID, issue.ID); Classify(err) != "fail" {
		t.Fatalf("permanent: %v", err)
	}
	priv, _, _ := st.CreateIssue(ctx, ten.ID, u, "Prywatna", "inne", "private", "Prywatna treść zgłoszenia.", time.Now().Add(time.Hour))
	sim := &Simulator{}
	if _, err := (&Adapter{Store: st, Provider: sim}).Push(ctx, ten.ID, priv.ID); !errors.Is(err, ErrPermanent) || sim.Created != 0 {
		t.Fatalf("a private issue left the system: %v created=%d", err, sim.Created)
	}
}

func TestImportIsIdempotent(t *testing.T) {
	st, ten, issue, _ := setup(t)
	ctx := context.Background()
	sim := &Simulator{}
	a := &Adapter{Store: st, Provider: sim}
	extID, _ := a.Push(ctx, ten.ID, issue.ID)
	sim.Answer("e1", extID, "Serwis przyjedzie w piątek.")
	sim.Answer("e2", "SIM-9999", "To nie nasza sprawa.")
	sim.Answer("e3", extID, "") // a status change without text
	for i := 0; i < 3; i++ {
		n, err := a.Import(ctx, "")
		want := 0
		if i == 0 {
			want = 1
		}
		if err != nil || n != want {
			t.Fatalf("import %d: %d %v", i, n, err)
		}
	}
	es, _ := st.Entries(ctx, ten.ID, issue.ID, 0)
	replies := 0
	for _, e := range es {
		if e.Kind == "manager_reply" {
			replies++
		}
	}
	if replies != 1 {
		t.Fatalf("replies: %d", replies)
	}
	_ = fmt.Sprint
}

func TestImportRetriesAfterFailedEntryAndSimulatorRestart(t *testing.T) {
	st, ten, issue, _ := setup(t)
	ctx := context.Background()
	sim := &Simulator{}
	a := &Adapter{Store: st, Provider: sim}
	extID, err := a.Push(ctx, ten.ID, issue.ID)
	if err != nil {
		t.Fatal(err)
	}
	sim.Answer("e-retry", extID, "Naprawa w piątek.")
	if _, err := st.DB.Exec(`CREATE TRIGGER reject_test_reply BEFORE INSERT ON entries WHEN NEW.kind='manager_reply' BEGIN SELECT RAISE(ABORT, 'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportForTenant(ctx, "", ten.ID); err == nil {
		t.Fatal("expected failure")
	}
	var n int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM ext_events WHERE event_id='e-retry'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("event committed on failure: %d %v", n, err)
	}
	if _, err := st.DB.Exec(`DROP TRIGGER reject_test_reply`); err != nil {
		t.Fatal(err)
	}
	if n, err := a.ImportForTenant(ctx, "", ten.ID); err != nil || n != 1 {
		t.Fatalf("retry: %d %v", n, err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind='reply_notify'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("notification job: %d %v", n, err)
	}
	other, _, err := st.CreateIssue(ctx, ten.ID, issue.Author, "Inna sprawa", "inne", "all", "Treść innej sprawy.", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	a.Provider = &Simulator{}
	otherID, err := a.Push(ctx, ten.ID, other.ID)
	if err != nil || otherID == extID {
		t.Fatalf("restart caused duplicate ID: %q, %v", otherID, err)
	}
}
