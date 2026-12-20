package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestStartChecklistAndMailTest(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	type start struct {
		Steps []setupStep
		Done  int
		Total int
		Ready bool
	}
	var st start
	if code := tw.admin.getJSON("/dom/admin/start", &st); code != http.StatusOK || st.Ready {
		t.Fatalf("start: %d %+v", code, st)
	}
	done := map[string]bool{}
	for _, s := range st.Steps {
		done[s.Key] = s.Done
	}
	if !done["manager"] || !done["sender_domains"] || done["units"] || done["mail_test"] || !done["invite"] /* three approved members */ {
		t.Fatalf("steps: %v", done)
	}
	if code, _ := tw.jan.post("/dom/admin/test-poczty", url.Values{"to": {"jan@dom.example.com"}}); code == http.StatusOK || code == http.StatusAccepted {
		t.Fatal("a resident started the mail test")
	}
	// the manager's own address is refused, an unconfirmed request only describes the consequences
	if code := tw.admin.postJSON("/dom/admin/test-poczty", url.Values{"to": {"zarzadca@administrator24.pl"}, "confirm": {"1"}}, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("manager address: %d", code)
	}
	if code := tw.admin.postJSON("/dom/admin/test-poczty", url.Values{"to": {"admin@dom.example.com"}}, nil); code != http.StatusConflict {
		t.Fatalf("no confirm: %d", code)
	}
	if code := tw.admin.postJSON("/dom/admin/test-poczty", url.Values{"to": {"admin@dom.example.com"}, "confirm": {"1"}}, nil); code != http.StatusAccepted {
		t.Fatalf("start: %d", code)
	}
	var mt struct{ State, To string }
	tw.admin.getJSON("/dom/admin/test-poczty", &mt)
	if mt.State != "queued" || mt.To != "admin@dom.example.com" {
		t.Fatalf("state: %+v", mt)
	}
	e.flush()
	tw.admin.getJSON("/dom/admin/test-poczty", &mt)
	if mt.State != "sent" {
		t.Fatalf("after sending: %+v", mt)
	}
	// the reply confirms the path and creates neither an issue nor an entry
	var id string
	_ = e.st.DB.QueryRow(`SELECT message_id FROM outbox WHERE to_addr = ? ORDER BY id DESC LIMIT 1`, "admin@dom.example.com").Scan(&id)
	raw := "From: Anna <admin@dom.example.com>\r\nSubject: Re: Test poczty\r\nMessage-ID: <odp1@dom.example.com>\r\nIn-Reply-To: " + id + "\r\n\r\nDziała."
	if code, out := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || !strings.Contains(out, "ignored") {
		t.Fatalf("reply: %d %s", code, out)
	}
	tw.admin.getJSON("/dom/admin/test-poczty", &mt)
	if mt.State != "replied" {
		t.Fatalf("after reply: %+v", mt)
	}
	var n int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM issues`).Scan(&n)
	if n != 0 {
		t.Fatalf("the test reply created an issue: %d", n)
	}
	tw.admin.getJSON("/dom/admin/start", &st)
	for _, s := range st.Steps {
		if s.Key == "mail_test" && !s.Done {
			t.Fatal("mail test not counted")
		}
	}
	_ = ctx
}

func TestDemoIsIsolatedAndResettable(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	real := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	tw := real
	tw.newIssue(tw.jan, "Prawdziwa sprawa", "all", "1h")
	// off by default
	if code, _ := e.browser().post("/demo/start", url.Values{}); code != http.StatusNotFound {
		t.Fatalf("demo while off: %d", code)
	}
	e.flush()
	before := len(e.transport.sent)
	e.srv.Cfg.Demo = true
	b := e.browser()
	if code, body := b.post("/demo/start", url.Values{}); code != http.StatusOK || !strings.Contains(body, "Demo") {
		t.Fatalf("start: %d", code)
	}
	demo, err := e.st.TenantBySlug(ctx, "demo")
	if err != nil || !e.st.IsDemo(ctx, demo.ID) {
		t.Fatalf("demo tenant: %v", err)
	}
	// the visitor writes an issue: its mail is only simulated and nothing reaches the transport
	if code, body := b.post("/demo/sprawy/nowa", url.Values{"title": {"Test demonstracji"}, "category": {"usterka"}, "visibility": {"all"}, "body": {"Treść zgłoszenia w demonstracji, dostatecznie długa, żeby przeszła walidację."}, "delay": {"now"}}); code != http.StatusOK {
		t.Fatalf("demo issue: %d %s", code, regexp.MustCompile(`(?s)<[^>]*>`).ReplaceAllString(body, " ")[:600])
	}
	e.flush()
	if len(e.transport.sent) != before {
		t.Fatalf("demo mail reached the transport: %d", len(e.transport.sent))
	}
	var simulated int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM outbox WHERE tenant_id = ? AND status = 'simulated'`, demo.ID).Scan(&simulated)
	if simulated == 0 {
		t.Fatal("demo mail was not simulated")
	}
	// ordinary sign-up, contact form and the webhook are closed for the demo
	if code, _ := e.browser().post("/demo/rejestracja", url.Values{"email": {"x@example.com"}}); code != http.StatusForbidden {
		t.Fatalf("demo registration: %d", code)
	}
	if code, _ := b.post("/demo/oczekiwanie/kontakt", url.Values{"message": {"cześć"}}); code != http.StatusForbidden {
		t.Fatalf("demo contact: %d", code)
	}
	raw := "From: Zarządca <zarzadca@demo.invalid>\r\nSubject: Re: [Demo #1] x\r\nMessage-ID: <d1@demo.invalid>\r\n\r\nodp"
	if code, out := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || strings.Contains(out, "matched") {
		t.Fatalf("webhook for demo: %d %s", code, out)
	}
	// reset: only demo data goes, the real community stays
	if code := real.admin.postJSON("/superadmin/demo/reset", url.Values{"confirm": {"1"}}, nil); code == http.StatusOK {
		t.Fatal("an administrator reset the demo")
	}
	if err := e.st.ResetDemo(ctx); err != nil {
		t.Fatal(err)
	}
	var visitors, realIssues, demoIssues int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE email LIKE 'demo-%@demo.invalid'`).Scan(&visitors)
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM issues WHERE tenant_id = ?`, real.tenant.ID).Scan(&realIssues)
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM issues i JOIN tenants t ON t.id = i.tenant_id WHERE t.demo = 1`).Scan(&demoIssues)
	if visitors != 0 || realIssues != 1 || demoIssues != 2 {
		t.Fatalf("after reset: visitors=%d real=%d demo=%d", visitors, realIssues, demoIssues)
	}
	if u, err := e.st.UserByEmail(ctx, tw.janEmail); err != nil || u.ID == 0 {
		t.Fatal("a real account was removed")
	}
	// a community named demo that is not the demonstration is never wiped
	_, _ = e.st.DB.Exec(`UPDATE tenants SET demo = 0 WHERE slug = 'demo'`)
	if err := e.st.ResetDemo(ctx); err == nil {
		t.Fatal("reset removed a community that is not the demonstration")
	}
}
