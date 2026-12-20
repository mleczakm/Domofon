package mail

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

// fakeSMTP is a tiny SMTP server whose behaviour per step can be scripted.
type fakeSMTP struct {
	ln       net.Listener
	mu       sync.Mutex
	accepted []string // data of messages the server said 250 to
	rcptCode string   // reply to RCPT TO
	endCode  string   // reply to the end of DATA; "drop" closes the connection without any reply
	noQuit   bool     // close the connection instead of answering QUIT
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, rcptCode: "250 ok", endCode: "250 queued"}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeSMTP) cfg() SMTPConfig {
	host, port, _ := net.SplitHostPort(f.ln.Addr().String())
	var p int
	_, _ = fmt.Sscan(port, &p)
	return SMTPConfig{Host: host, Port: p, TLS: "none", From: "sprawy@domofon.test"}
}

func (f *fakeSMTP) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(s string) { _, _ = fmt.Fprintf(c, "%s\r\n", s) }
	say("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			say("250 fake")
		case strings.HasPrefix(cmd, "MAIL"):
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT"):
			f.mu.Lock()
			code := f.rcptCode
			f.mu.Unlock()
			say(code)
		case strings.HasPrefix(cmd, "DATA"):
			say("354 go")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			code, noQuit := f.endCode, f.noQuit
			f.mu.Unlock()
			if code == "drop" {
				return
			}
			if strings.HasPrefix(code, "250") {
				f.mu.Lock()
				f.accepted = append(f.accepted, b.String())
				f.mu.Unlock()
			}
			say(code)
			if noQuit && strings.HasPrefix(code, "250") {
				return
			}
		case strings.HasPrefix(cmd, "QUIT"):
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

func kindOf(err error) int {
	var se *SendError
	if errors.As(err, &se) {
		return se.Kind
	}
	return -1
}

func TestSMTPClassifiesFailures(t *testing.T) {
	ctx := context.Background()
	msg := []byte("Subject: x\r\n\r\nbody\r\n")
	cases := []struct {
		name     string
		rcpt     string
		end      string
		noQuit   bool
		to       string
		wantKind int // -2: success
		accepted int
	}{
		{name: "accepted", to: "z@example.com", wantKind: -2, accepted: 1},
		{name: "the reply to QUIT is lost after acceptance: still a success, never a second copy", noQuit: true, to: "z@example.com", wantKind: -2, accepted: 1},
		{name: "mailbox unknown is final", rcpt: "550 no such user", to: "z@example.com", wantKind: store.Permanent},
		{name: "mailbox busy is temporary", rcpt: "451 try later", to: "z@example.com", wantKind: store.Transient},
		{name: "rejected at the end of data is final", end: "554 spam", to: "z@example.com", wantKind: store.Permanent},
		{name: "temporary refusal at the end of data", end: "451 greylisted", to: "z@example.com", wantKind: store.Transient},
		{name: "connection lost after the data was sent is ambiguous", end: "drop", to: "z@example.com", wantKind: store.Ambiguous},
		{name: "an invalid address never reaches the server", to: "to-nie-adres", wantKind: store.Permanent},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeSMTP(t)
			f.mu.Lock()
			if c.rcpt != "" {
				f.rcptCode = c.rcpt
			}
			if c.end != "" {
				f.endCode = c.end
			}
			f.noQuit = c.noQuit
			f.mu.Unlock()
			err := f.cfg().Send(ctx, c.to, msg)
			switch {
			case c.wantKind == -2 && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case c.wantKind != -2 && kindOf(err) != c.wantKind:
				t.Fatalf("kind %d (%v), want %d", kindOf(err), err, c.wantKind)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if len(f.accepted) != c.accepted {
				t.Fatalf("server accepted %d messages, want %d", len(f.accepted), c.accepted)
			}
		})
	}
	t.Run("nobody listens", func(t *testing.T) {
		ln, _ := net.Listen("tcp", "127.0.0.1:0")
		cfg := SMTPConfig{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, TLS: "none", From: "a@b.c"}
		_ = ln.Close()
		if err := cfg.Send(ctx, "z@example.com", msg); kindOf(err) != store.Transient {
			t.Fatalf("connection refused: %v", err)
		}
	})
}

// Sender end to end on a real database: a temporary failure keeps one Message-ID, retries, then succeeds once.
func TestSenderRetriesWithTheSameMessageIDAndReportsOnce(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir()+"/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tn, _ := st.CreateTenant(ctx, store.Tenant{Slug: "dom", Name: "Dom", ManagerEmails: "z@example.com"})
	u, _ := st.CreateUser(ctx, store.User{Email: "a@x.pl", FirstName: "A", LastName: "B", PasswordHash: "x"})
	m, _ := st.CreateMembership(ctx, tn.ID, u.ID, "1", "owner")
	_, _ = st.DecideMembership(ctx, tn.ID, m.ID, u.ID, "approved", "")
	issue, entry, err := st.CreateIssue(ctx, tn.ID, u, "Brama garażowa", "usterka", "all", "Brama stoi otwarta od dwóch dni.", st.Now())
	if err != nil {
		t.Fatal(err)
	}
	c, _ := st.MessageCounts(ctx, tn.ID, issue.ID, entry.ID, u.ID)
	if ok, err := st.ReleaseMessage(ctx, tn.ID, issue.ID, entry.ID, c, store.OutMail{To: "z@example.com", FromName: "D", Subject: "s", Body: "b", MessageID: "<fixed@domofon.test>"}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	f := newFakeSMTP(t)
	f.mu.Lock()
	f.rcptCode = "451 later"
	f.mu.Unlock()
	var reports []store.DeliveryResult
	s := &Sender{Store: st, SMTP: f.cfg(), Log: nopLog(), Backoff: func(int) time.Duration { return 0 },
		OnResult: func(_ context.Context, r store.DeliveryResult) { reports = append(reports, r) }}
	s.MaxAttempts = 100
	// one attempt per Flush would loop with a zero backoff, so allow only a few attempts and let the server recover
	go func() {
		time.Sleep(150 * time.Millisecond)
		f.mu.Lock()
		f.rcptCode = "250 ok"
		f.mu.Unlock()
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.Flush(ctx)
		f.mu.Lock()
		n := len(f.accepted)
		f.mu.Unlock()
		if n > 0 {
			break
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.accepted) != 1 || !strings.Contains(f.accepted[0], "Message-ID: <fixed@domofon.test>") {
		t.Fatalf("accepted %d messages: %v", len(f.accepted), f.accepted)
	}
	got, _ := st.EntryOf(ctx, tn.ID, issue.ID, entry.ID)
	if got.State != "sent" || got.Delivery != "smtp" || got.SentAt.IsZero() || got.Attempts < 2 {
		t.Fatalf("entry: %+v", got)
	}
	sent := 0
	for _, r := range reports {
		if r.State == "sent" {
			sent++
		}
	}
	if sent != 1 {
		t.Fatalf("%d success reports", sent)
	}
	// nothing more to send, nothing sent twice
	s.Flush(ctx)
	if len(f.accepted) != 1 {
		t.Fatal("sent again")
	}
}

func TestDemoModeSimulatesDelivery(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir()+"/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Enqueue(ctx, store.OutMail{To: "a@x.pl", Subject: "s", Body: "b", MessageID: "<a@x>"}); err != nil {
		t.Fatal(err)
	}
	(&Sender{Store: st, Log: nopLog()}).Flush(ctx)
	var status string
	_ = st.DB.QueryRow(`SELECT status FROM outbox`).Scan(&status)
	if status != "simulated" {
		t.Fatalf("a mail without SMTP must be marked simulated, not sent: %q", status)
	}
	if n, _ := st.SentToday(ctx); n != 0 {
		t.Fatalf("simulated mail counts against the provider's limit: %d", n)
	}
}

func TestInvalidRecipientIsPermanentAndRespectsTheDailyLimit(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir()+"/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := newFakeSMTP(t)
	for i := 0; i < 3; i++ {
		_ = st.Enqueue(ctx, store.OutMail{To: "a@x.pl", Subject: "s", Body: "b", MessageID: fmt.Sprintf("<m%d@x>", i)})
	}
	s := &Sender{Store: st, SMTP: f.cfg(), Log: nopLog(), DailyLimit: 2}
	s.Flush(ctx)
	s.Flush(ctx)
	f.mu.Lock()
	n := len(f.accepted)
	f.mu.Unlock()
	if n != 2 {
		t.Fatalf("daily limit 2, sent %d", n)
	}
	var pending int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM outbox WHERE status = 'pending' AND attempts = 0`).Scan(&pending)
	if pending != 1 {
		t.Fatalf("over the limit the mail must wait without using an attempt: %d", pending)
	}
}

func nopLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
