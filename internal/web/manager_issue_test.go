package web

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mleczakm/domofon/internal/store"
)

func TestManagerInitiatedIssueAndSubscriptions(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@example.com", "example.com", "admin@dom.example.com")
	ctx := context.Background()
	jan, _ := e.st.UserByEmail(ctx, tw.janEmail)
	marta, _ := e.st.UserByEmail(ctx, tw.email("marta"))
	piotr, _ := e.st.UserByEmail(ctx, tw.email("piotr"))
	// Independent opt-in, plus the existing option to follow every new issue.
	if code, _ := tw.jan.post("/dom/ustawienia", url.Values{"follow_manager": {"1"}, "email_manager": {"1"}, "email_reply": {"1"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if code, _ := tw.marta.post("/dom/ustawienia", url.Values{"follow_new": {"1"}, "email_new": {"1"}, "email_reply": {"1"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if _, page := tw.jan.get("/dom/ustawienia"); !strings.Contains(page, `name="follow_manager" value="1" checked`) || !strings.Contains(page, `name="email_manager" value="1" checked`) {
		t.Fatal("manager preferences are not visible")
	}

	raw := "From: Zarządca <zarzadca@example.com>\r\nSubject: Przegląd instalacji\r\nMessage-ID: <manager-new@example.com>\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nPrzegląd odbędzie się w poniedziałek."
	if code, body := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || !strings.Contains(body, `"status":"manager_issue"`) {
		t.Fatalf("new issue: %d %s", code, body)
	}
	issue := tw.issue(1)
	if issue.Source != "manager" || issue.Visibility != "all" || issue.Status != "answered" || issue.Author.ShortName() != "Zarządca" {
		t.Fatalf("issue: %+v", issue)
	}
	if code, page := tw.piotr.get("/dom/"); code != http.StatusOK || !strings.Contains(page, "Przegląd instalacji") || !strings.Contains(page, "Wiadomość od zarządcy") {
		t.Fatalf("list: %d %s", code, page)
	}
	if code, page := tw.jan.get("/dom/sprawy/1"); code != http.StatusOK || !strings.Contains(page, "Przegląd odbędzie się w poniedziałek") || !strings.Contains(page, "Wiadomość od zarządcy") {
		t.Fatalf("detail: %d %s", code, page)
	}
	for _, tc := range []struct {
		user store.User
		want bool
	}{{jan, true}, {marta, true}, {piotr, false}} {
		var follow int
		_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM subscriptions WHERE issue_id=? AND user_id=? AND active=1`, issue.ID, tc.user.ID).Scan(&follow)
		if (follow == 1) != tc.want {
			t.Fatalf("follow %s = %d", tc.user.Email, follow)
		}
		if got := e.notices(tc.user.Email, "manager_issue"); (got == 1) != tc.want {
			t.Fatalf("notices %s = %d", tc.user.Email, got)
		}
	}
	if _, body := e.webhook("sprawy@domofon.mleczki.pl", raw); !strings.Contains(body, `"duplicate"`) {
		t.Fatalf("duplicate: %s", body)
	}
	if n := e.count(`SELECT COUNT(*) FROM issues WHERE tenant_id=?`, tw.tenant.ID); n != 1 {
		t.Fatalf("duplicate issues: %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM outbox WHERE kind='manager'`); n != 0 {
		t.Fatalf("unexpected mail to manager: %d", n)
	}
	for _, address := range []string{jan.Email, marta.Email} {
		if m := e.lastMailTo(address); !strings.Contains(m.Subject, "Nowa wiadomość od zarządcy") {
			t.Fatalf("mail to %s: %q", address, m.Subject)
		}
	}
	// A subsequent incoming e-mail that references the manager's original Message-ID stays in this issue.
	follow := "From: zarzadca@example.com\r\nSubject: Re: Przegląd instalacji\r\nMessage-ID: <manager-follow@example.com>\r\nIn-Reply-To: <manager-new@example.com>\r\n\r\nTermin potwierdzony."
	if _, body := e.webhook("sprawy@domofon.mleczki.pl", follow); !strings.Contains(body, `"status":"matched"`) {
		t.Fatalf("follow-up: %s", body)
	}
	if n := e.count(`SELECT COUNT(*) FROM issues WHERE tenant_id=?`, tw.tenant.ID); n != 1 {
		t.Fatalf("follow-up created issue: %d", n)
	}
	if _, page := tw.jan.get("/dom/sprawy/1"); !strings.Contains(page, "Termin potwierdzony") {
		t.Fatal("missing follow-up")
	}
	// An individual resident can also subscribe on the issue without enabling the global preference.
	tw.piotr.post("/dom/sprawy/1/obserwuj", url.Values{})
	var active int
	_ = e.st.DB.QueryRow(`SELECT active FROM subscriptions WHERE issue_id=? AND user_id=?`, issue.ID, piotr.ID).Scan(&active)
	if active != 1 {
		t.Fatal("per-issue subscription failed")
	}
	if code, _ := tw.piotr.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"to_manager"}, "body": {"Proszę o informację."}}); code != http.StatusForbidden {
		t.Fatalf("resident sent mail to manager: %d", code)
	}
	if code, _ := tw.admin.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"to_manager"}, "body": {"Dziękujemy za informację."}, "delay": {"now"}}); code != http.StatusOK {
		t.Fatalf("admin reply: %d", code)
	}
	if sent := e.lastMailTo("zarzadca@example.com"); !strings.Contains(sent.InReplyTo, "manager-follow@example.com") || !strings.Contains(sent.References, "manager-new@example.com") {
		t.Fatalf("reply not threaded to manager's messages: %+v", sent)
	}
}

func TestManagerInitiatedIssueKeepsAttachments(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@example.com", "example.com", "admin@dom.example.com")
	raw := "From: zarzadca@example.com\r\nSubject: Protokół\r\nMessage-ID: <manager-file@example.com>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n" +
		"--B\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nZałączam protokół.\r\n" +
		"--B\r\nContent-Type: application/pdf; name=\"protokol.pdf\"\r\nContent-Disposition: attachment; filename=\"protokol.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString([]byte(tinyPDF)) + "\r\n--B--\r\n"
	if code, body := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || !strings.Contains(body, `"status":"manager_issue"`) {
		t.Fatalf("webhook: %d %s", code, body)
	}
	entries, err := e.st.Entries(context.Background(), tw.tenant.ID, tw.issue(1).ID, 0)
	if err != nil || len(entries) != 1 || len(entries[0].Attachments) != 1 || entries[0].Attachments[0].State != "attached" {
		t.Fatalf("attachment: %+v, %v", entries, err)
	}
}

func TestManagerIssueRequiresVerifiedSenderAndUnambiguousCommunity(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@example.com", "example.com", "admin@dom.example.com")
	raw := func(from, id string) string {
		return "From: " + from + "\r\nSubject: Ważna informacja\r\nMessage-ID: <" + id + "@example.com>\r\n\r\nTreść."
	}
	if _, body := e.webhook("sprawy@domofon.mleczki.pl", raw("obcy@example.com", "domain-only")); !strings.Contains(body, `"unmatched"`) {
		t.Fatalf("domain-only: %s", body)
	}
	orphan := "From: zarzadca@example.com\r\nSubject: Re: Nieznany wątek\r\nMessage-ID: <orphan@example.com>\r\nIn-Reply-To: <unknown@example.com>\r\n\r\nPrywatna odpowiedź."
	if _, body := e.webhook("sprawy@domofon.mleczki.pl", orphan); !strings.Contains(body, `"unmatched"`) {
		t.Fatalf("unknown thread: %s", body)
	}
	e.srv.Receiver.DKIM = func([]byte, string) bool { return false }
	if _, body := e.webhook("sprawy@domofon.mleczki.pl", raw("zarzadca@example.com", "unsigned")); !strings.Contains(body, `"unmatched"`) {
		t.Fatalf("invalid signature: %s", body)
	}
	e.srv.Receiver.DKIM = func([]byte, string) bool { return true }
	_, err := e.st.CreateTenant(context.Background(), store.Tenant{Slug: "inna", Name: "Inna", ManagerEmails: "zarzadca@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, body := e.webhook("sprawy@domofon.mleczki.pl", raw("zarzadca@example.com", "ambiguous")); !strings.Contains(body, `"unmatched"`) {
		t.Fatalf("ambiguous: %s", body)
	}
	if n := e.count(`SELECT COUNT(*) FROM issues WHERE tenant_id=?`, tw.tenant.ID); n != 0 {
		t.Fatalf("unsafe issues: %d", n)
	}
}
