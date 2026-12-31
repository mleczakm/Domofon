package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/config"
	"github.com/mleczakm/domofon/internal/mail"
	"github.com/mleczakm/domofon/internal/store"
)

const webhookSecret = "webhook-secret-webhook-secret-webhook"

type env struct {
	t         *testing.T
	srv       *Server
	ts        *httptest.Server
	st        *store.Store
	sender    *mail.Sender
	transport *fakeTransport
}

// fakeTransport stands in for the SMTP server: it records what it accepts and can be told to fail.
type fakeTransport struct {
	mu   sync.Mutex
	sent []string // recipients of accepted mail
	msgs [][]byte
	err  func(to string) error
}

func (f *fakeTransport) Send(_ context.Context, to string, msg []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		if err := f.err(to); err != nil {
			return err
		}
	}
	f.sent = append(f.sent, to)
	f.msgs = append(f.msgs, msg)
	return nil
}

func (f *fakeTransport) accepted(to string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.sent {
		if r == to {
			n++
		}
	}
	return n
}

// threaded counts accepted messages to the manager of a community (their Message-ID starts with its slug).
func (f *fakeTransport) threaded(slug string) int { return f.withHeader("Message-ID: <" + slug + ".") }

func (f *fakeTransport) withHeader(h string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.msgs {
		if strings.Contains(string(m), h) {
			n++
		}
	}
	return n
}

// flush runs the sender once, as the background loop would.
func (e *env) flush() { e.sender.Flush(context.Background()) }

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	base, _ := url.Parse("http://domofon.test")
	cfg := config.Config{BaseURL: base, Secret: []byte("test-secret-test-secret-test-secret"), MailDomain: "domofon.mleczki.pl", MailFromName: "Domofon", WebhookSecret: webhookSecret,
		SMTP: mail.SMTPConfig{From: "sprawy@domofon.mleczki.pl"}, Version: "test-1"}
	srv, err := New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srv.Receiver.DKIM = func([]byte, string) bool { return true }
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	tr := &fakeTransport{}
	sender := &mail.Sender{Store: st, SMTP: cfg.SMTP, Transport: tr, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnResult: srv.OnMailResult, Frame: srv.MailFrame, Backoff: func(int) time.Duration { return time.Minute }}
	return &env{t: t, srv: srv, ts: ts, st: st, sender: sender, transport: tr}
}

type browser struct {
	e   *env
	c   *http.Client
	jar *cookiejar.Jar
}

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e: e, jar: jar, c: &http.Client{Jar: jar}}
}

func (b *browser) get(path string) (int, string) {
	b.e.t.Helper()
	resp, err := b.c.Get(b.e.ts.URL + path)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func (b *browser) csrf() string {
	u, _ := url.Parse(b.e.ts.URL)
	for _, c := range b.jar.Cookies(u) {
		if c.Name == csrfCookie {
			return c.Value
		}
	}
	b.get("/") // obtain the cookie
	return b.csrf()
}

func (b *browser) post(path string, form url.Values) (int, string) {
	b.e.t.Helper()
	form.Set("_csrf", b.csrf())
	resp, err := b.c.PostForm(b.e.ts.URL+path, form)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func (e *env) outbox() []store.OutMail {
	e.t.Helper()
	ms, err := e.st.DueMail(context.Background(), 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	return ms
}

func (e *env) lastMailTo(to string) store.OutMail {
	e.t.Helper()
	ms := e.outbox()
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].To == to {
			return ms[i]
		}
	}
	e.t.Fatalf("no mail to %s", to)
	return store.OutMail{}
}

var linkRe = regexp.MustCompile(`http://domofon\.test(/potwierdz/[A-Za-z0-9_-]+)`)

// registerAndVerify goes through the public sign-up of a community.
func (e *env) registerAndVerify(slug, email, first, last, unit string) *browser {
	e.t.Helper()
	b := e.browser()
	code, body := b.post("/"+slug+"/rejestracja", url.Values{
		"email": {email}, "first_name": {first}, "last_name": {last}, "unit": {unit}, "role": {"both"},
		"password": {"bardzo-dlugie-haslo"}, "consent": {"1"},
	})
	if code != http.StatusOK || !strings.Contains(body, "Sprawdź skrzynkę") {
		e.t.Fatalf("register: %d %s", code, body)
	}
	m := linkRe.FindStringSubmatch(e.lastMailTo(email).Body)
	if m == nil {
		e.t.Fatal("no verification link")
	}
	if code, body := b.get(m[1]); code != http.StatusOK || !strings.Contains(body, "czeka na akceptację") {
		e.t.Fatalf("verify: %d %s", code, body)
	}
	return b
}

func (e *env) makeAdmin(slug, email string) *browser {
	e.t.Helper()
	ctx := context.Background()
	t, _ := e.st.TenantBySlug(ctx, slug)
	hash, _ := auth.HashPassword("haslo-administratora")
	u, err := e.st.CreateUser(ctx, store.User{Email: email, FirstName: "Anna", LastName: "Admin", PasswordHash: hash})
	if err != nil {
		e.t.Fatal(err)
	}
	_ = e.st.MarkVerified(ctx, u.ID)
	if _, err := e.st.CreateMembership(ctx, t.ID, u.ID, "1", "owner"); err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetMemberAdmin(ctx, t.ID, u.ID, true); err != nil {
		e.t.Fatal(err)
	}
	b := e.browser()
	if code, _ := b.post("/logowanie", url.Values{"email": {email}, "password": {"haslo-administratora"}}); code != http.StatusOK {
		e.t.Fatalf("admin login: %d", code)
	}
	return b
}

func (e *env) approve(admin *browser, slug, email string) {
	e.t.Helper()
	ctx := context.Background()
	t, _ := e.st.TenantBySlug(ctx, slug)
	u, _ := e.st.UserByEmail(ctx, email)
	m, err := e.st.Membership(ctx, t.ID, u.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	if code, body := admin.post(fmt.Sprintf("/%s/admin/czlonkowie/%d", slug, m.ID), url.Values{"decision": {"approve"}}); code != http.StatusOK || !strings.Contains(body, "ma teraz dostęp") {
		e.t.Fatalf("approve: %d %s", code, body)
	}
}

func (e *env) webhook(envelopeTo, raw string) (int, string) {
	e.t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/hooks/email", strings.NewReader(raw))
	req.Header.Set("X-Domofon-Timestamp", ts)
	req.Header.Set("X-Domofon-Signature", Sign(webhookSecret, ts, []byte(raw)))
	req.Header.Set("X-Envelope-To", envelopeTo)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestFullFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.st.CreateTenant(ctx, store.Tenant{Slug: "slowackiego2", Name: "Słowackiego 2", ManagerEmails: "r.gibala@administrator24.pl", AllowedSenderDomains: "administrator24.pl"}); err != nil {
		t.Fatal(err)
	}

	if code, body := e.browser().get("/"); code != http.StatusOK || !strings.Contains(body, "Porozmawiajmy") {
		t.Fatalf("landing: %d", code)
	}
	if code, _ := e.browser().get("/nie-ma-takiej"); code != http.StatusNotFound {
		t.Fatalf("unknown community: %d", code)
	}

	admin := e.makeAdmin("slowackiego2", "admin@example.com")
	jan := e.registerAndVerify("slowackiego2", "jan@example.com", "Jan", "Kowalski", "12")

	// pending members cannot see issues
	if _, body := jan.get("/slowackiego2/sprawy/nowa"); !strings.Contains(body, "czeka na akceptację") {
		t.Fatal("pending member got past the gate")
	}
	if !strings.Contains(e.lastMailTo("admin@example.com").Subject, "Nowe konto do akceptacji") {
		t.Fatal("admin not told about the new account")
	}
	e.approve(admin, "slowackiego2", "jan@example.com")

	marta := e.registerAndVerify("slowackiego2", "marta@example.com", "Marta", "Lis", "15")
	e.approve(admin, "slowackiego2", "marta@example.com")

	// Jan opens an issue: it goes to the manager
	code, body := jan.post("/slowackiego2/sprawy/nowa", url.Values{"title": {"Cieknący dach nad klatką B"}, "category": {"usterka"}, "visibility": {"all"}, "body": {"Po opadach kapie woda na 4. piętrze."}})
	if code != http.StatusOK || !strings.Contains(body, "#1 Cieknący dach") {
		t.Fatalf("create issue: %d", code)
	}
	toManager := e.lastMailTo("r.gibala@administrator24.pl")
	if !strings.HasPrefix(toManager.Subject, "[Słowackiego 2 #1]") || toManager.ReplyTo != "sprawy@domofon.mleczki.pl" {
		t.Fatalf("manager mail: %+v", toManager)
	}
	if !strings.Contains(toManager.Body, "Jan Kowalski, właściciel i mieszkaniec lokalu 12") {
		t.Fatalf("signature missing: %s", toManager.Body)
	}

	// Marta supports and therefore follows
	if code, _ := marta.post("/slowackiego2/sprawy/1/popieram", url.Values{}); code != http.StatusOK {
		t.Fatalf("support: %d", code)
	}

	// the manager replies by e-mail through the Worker webhook
	raw := "From: Robert Gibala <r.gibala@administrator24.pl>\r\nTo: " + toManager.ReplyTo + "\r\n" +
		"Subject: Re: " + toManager.Subject + "\r\nMessage-ID: <odp-1@administrator24.pl>\r\nIn-Reply-To: " + toManager.MessageID + "\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\nDekarz będzie w poniedziałek.\r\n\r\n> Po opadach kapie woda\r\n"
	if code, body := e.webhook(toManager.ReplyTo, raw); code != http.StatusOK || !strings.Contains(body, `"matched"`) {
		t.Fatalf("webhook: %d %s", code, body)
	}
	if code, body := e.webhook(toManager.ReplyTo, raw); code != http.StatusOK || !strings.Contains(body, `"duplicate"`) {
		t.Fatalf("webhook replay: %d %s", code, body)
	}
	_, body = jan.get("/slowackiego2/sprawy/1")
	if !strings.Contains(body, "Dekarz będzie w poniedziałek.") || strings.Contains(body, "&gt; Po opadach") {
		t.Fatal("reply not on the timeline")
	}
	if !strings.Contains(body, "Zarządca odpowiedział") {
		t.Fatal("status not answered")
	}
	// both the author and the supporter got e-mails about the reply
	for _, to := range []string{"jan@example.com", "marta@example.com"} {
		if m := e.lastMailTo(to); !strings.Contains(m.Subject, "Zarządca odpowiedział") {
			t.Fatalf("no reply notice for %s: %q", to, m.Subject)
		}
	}

	// a follow-up from Jan is threaded to the manager's reply
	if code, _ := jan.post("/slowackiego2/sprawy/1/wpisy", url.Values{"kind": {"to_manager"}, "body": {"Dziękuję, klucz będzie u gospodarza."}}); code != http.StatusOK {
		t.Fatalf("follow-up: %d", code)
	}
	follow := e.lastMailTo("r.gibala@administrator24.pl")
	if follow.InReplyTo != "<odp-1@administrator24.pl>" || !strings.Contains(follow.References, toManager.MessageID) || !strings.Contains(follow.Body, "Problem dotyczy 2 lokali") {
		t.Fatalf("thread headers: %+v", follow)
	}

	// Marta is not the author: she cannot write to the manager
	if code, _ := marta.post("/slowackiego2/sprawy/1/wpisy", url.Values{"kind": {"to_manager"}, "body": {"Ja też!"}}); code != http.StatusForbidden {
		t.Fatalf("non-author wrote to manager: %d", code)
	}

	// an unknown sender is ignored; a reference to a nonexistent issue requires review
	if _, body := e.webhook("sprawy@domofon.mleczki.pl", "From: spam@example.com\r\nSubject: hi\r\nMessage-ID: <s1@example.com>\r\n\r\nbuy"); !strings.Contains(body, `"ignored"`) {
		t.Fatalf("spam: %s", body)
	}
	if _, body := e.webhook("sprawy@domofon.mleczki.pl", "From: r.gibala@administrator24.pl\r\nSubject: [Słowackiego 2 #999] Brama\r\nMessage-ID: <s2@administrator24.pl>\r\n\r\nSerwis w środę."); !strings.Contains(body, `"unmatched"`) {
		t.Fatalf("unmatched: %s", body)
	}
	if _, body := admin.get("/slowackiego2/admin"); !strings.Contains(body, "Serwis w środę.") {
		t.Fatal("unmatched mail not in the admin panel")
	}
}

func TestScheduledMessage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.st.CreateTenant(ctx, store.Tenant{Slug: "slowackiego2", Name: "Słowackiego 2", ManagerEmails: "r.gibala@administrator24.pl"}); err != nil {
		t.Fatal(err)
	}
	admin := e.makeAdmin("slowackiego2", "admin@example.com")
	jan := e.registerAndVerify("slowackiego2", "jan@example.com", "Jan", "Kowalski", "12")
	e.approve(admin, "slowackiego2", "jan@example.com")
	marta := e.registerAndVerify("slowackiego2", "marta@example.com", "Marta", "Lis", "15")
	e.approve(admin, "slowackiego2", "marta@example.com")
	piotr := e.registerAndVerify("slowackiego2", "piotr@example.com", "Piotr", "Sowa", "27")
	e.approve(admin, "slowackiego2", "piotr@example.com")
	managerMails := func() int {
		n := 0
		for _, m := range e.outbox() {
			if m.To == "r.gibala@administrator24.pl" {
				n++
			}
		}
		return n
	}

	// Piotr turns off notices about scheduled messages
	if code, _ := piotr.post("/slowackiego2/ustawienia", url.Values{"notify_sent": {"1"}, "email_reply": {"1"}}); code != http.StatusOK {
		t.Fatalf("settings: %d", code)
	}

	code, body := jan.post("/slowackiego2/sprawy/nowa", url.Values{"title": {"Stojaki rowerowe przed klatką A"}, "category": {"inne"}, "visibility": {"all"}, "body": {"Proszę o montaż sześciu stojaków."}, "delay": {"workday"}})
	if code != http.StatusOK || !strings.Contains(body, "Zaplanowana · wyjdzie ") || !strings.Contains(body, " o 08:00") {
		t.Fatalf("schedule: %d", code)
	}
	if managerMails() != 0 {
		t.Fatal("scheduled message went out at once")
	}
	notices := func(b *browser) string { _, body := b.get("/slowackiego2/powiadomienia"); return body }
	if !strings.Contains(notices(marta), "Możesz ją poprzeć albo zgłosić sprzeciw") {
		t.Fatal("Marta not told about the scheduled message")
	}
	if strings.Contains(notices(piotr), "Możesz ją poprzeć") {
		t.Fatal("Piotr told although he turned it off")
	}

	issue, _ := e.st.IssueByNumber(ctx, 1, 1)
	entries, _ := e.st.Entries(ctx, 1, issue.ID, 0)
	msg := entries[0]
	react := func(b *browser, form url.Values) {
		t.Helper()
		if code, _ := b.post(fmt.Sprintf("/slowackiego2/sprawy/1/wiadomosci/%d/reakcja", msg.ID), form); code != http.StatusOK {
			t.Fatalf("react: %d", code)
		}
	}
	react(marta, url.Values{"kind": {"support"}})
	react(piotr, url.Values{"kind": {"object"}, "reason": {"Najpierw zebranie wspólnoty."}})
	if !strings.Contains(notices(jan), "Piotr S. (lok. 27) zgłasza sprzeciw") {
		t.Fatal("author not told about the objection")
	}
	_, body = jan.get("/slowackiego2/sprawy/1")
	if !strings.Contains(body, "Popiera 2 lokale · sprzeciw: 1 lokal") || !strings.Contains(body, "Najpierw zebranie wspólnoty.") {
		t.Fatal("reactions not shown")
	}
	// only the author or an admin may send now
	if code, _ := marta.post(fmt.Sprintf("/slowackiego2/sprawy/1/wiadomosci/%d/wyslij", msg.ID), url.Values{}); code != http.StatusForbidden {
		t.Fatalf("neighbour sent the message: %d", code)
	}

	// after the next working morning the dispatcher sends it, counting the supporters
	e.st.Now = func() time.Time { return time.Now().UTC().Add(6 * 24 * time.Hour) }
	e.srv.DispatchDue(ctx)
	if managerMails() != 1 {
		t.Fatalf("manager mails: %d", managerMails())
	}
	m := e.lastMailTo("r.gibala@administrator24.pl")
	if !strings.Contains(m.Body, "Tę wiadomość popiera 2 lokale") || strings.Contains(m.Body, "sprzeciw") || strings.Contains(m.Body, "Problem dotyczy") {
		t.Fatalf("manager mail body: %s", m.Body)
	}
	// the message is only queued: nobody hears "sent" before the mail server accepted it
	if strings.Contains(notices(marta), "Wysłano do zarządcy wiadomość w sprawie #1") {
		t.Fatal("told that the message was sent before the mail server accepted it")
	}
	e.flush()
	if !strings.Contains(notices(marta), "Wysłano do zarządcy wiadomość w sprawie #1") {
		t.Fatal("follower not told the message was sent")
	}
	e.srv.DispatchDue(ctx)
	e.flush()
	if managerMails() != 0 || e.transport.accepted("r.gibala@administrator24.pl") != 1 {
		t.Fatalf("message sent twice: pending %d, accepted %d", managerMails(), e.transport.accepted("r.gibala@administrator24.pl"))
	}

	// reactions are closed once sent; a withdrawn follow-up never goes out
	if code, body := marta.post(fmt.Sprintf("/slowackiego2/sprawy/1/wiadomosci/%d/reakcja", msg.ID), url.Values{"kind": {"object"}}); code != http.StatusOK || !strings.Contains(body, "już wysłana") {
		t.Fatalf("react after send: %d", code)
	}
	if code, _ := jan.post("/slowackiego2/sprawy/1/wpisy", url.Values{"kind": {"to_manager"}, "body": {"Czy jest decyzja?"}, "delay": {"3h"}}); code != http.StatusOK {
		t.Fatalf("follow-up: %d", code)
	}
	entries, _ = e.st.Entries(ctx, 1, issue.ID, 0)
	follow := entries[len(entries)-1]
	if code, _ := jan.post(fmt.Sprintf("/slowackiego2/sprawy/1/wiadomosci/%d/wycofaj", follow.ID), url.Values{}); code != http.StatusOK {
		t.Fatalf("withdraw: %d", code)
	}
	e.st.Now = func() time.Time { return time.Now().UTC().Add(7 * 24 * time.Hour) }
	e.srv.DispatchDue(ctx)
	e.flush()
	if managerMails() != 0 || e.transport.accepted("r.gibala@administrator24.pl") != 1 {
		t.Fatal("withdrawn message was sent")
	}
}

func TestSuperadminFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	countTo := func(to string) int {
		n := 0
		for _, m := range e.outbox() {
			if m.To == to {
				n++
			}
		}
		return n
	}

	// first start creates the account and mails a link; later starts do nothing
	if err := e.srv.EnsureSuperadmin(ctx, "boss@example.com", "Michał Mleczko"); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.EnsureSuperadmin(ctx, "boss@example.com", "Michał Mleczko"); err != nil {
		t.Fatal(err)
	}
	if countTo("boss@example.com") != 1 {
		t.Fatalf("setup mails: %d", countTo("boss@example.com"))
	}
	link := regexp.MustCompile(`http://domofon\.test(/haslo/[A-Za-z0-9_-]+)`).FindStringSubmatch(e.lastMailTo("boss@example.com").Body)
	if link == nil {
		t.Fatal("no setup link")
	}
	boss := e.browser()
	if code, body := boss.post(link[1], url.Values{"password": {"haslo-superadmina-123"}}); code != http.StatusOK || !strings.Contains(body, "Nowa wspólnota") {
		t.Fatalf("set password: %d", code)
	}

	// community from the form
	if code, body := boss.post("/konto/wspolnoty", url.Values{"slug": {"admin"}, "name": {"X"}, "manager": {"nie-mail"}}); code != http.StatusUnprocessableEntity || !strings.Contains(body, "Podaj adres e-mail zarządcy") {
		t.Fatalf("invalid community accepted: %d", code)
	}
	code, body := boss.post("/konto/wspolnoty", url.Values{"slug": {"slowackiego2"}, "name": {"Słowackiego 2"}, "manager": {"r.gibala@administrator24.pl"}, "domain": {"@administrator24.pl"}})
	if code != http.StatusOK || !strings.Contains(body, "Panel administratora") || !strings.Contains(body, "działa pod adresem") {
		t.Fatalf("create community: %d", code)
	}
	tenant, err := e.st.TenantBySlug(ctx, "slowackiego2")
	if err != nil || tenant.AllowedSenderDomains != "administrator24.pl" || tenant.SendDelay != "now" {
		t.Fatalf("tenant: %+v %v", tenant, err)
	}
	if code, _ := boss.post("/konto/wspolnoty", url.Values{"slug": {"slowackiego2"}, "name": {"Inna"}, "manager": {"a@b.pl"}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate slug accepted: %d", code)
	}

	// the superadmin does not live here, but can open the announcements
	if code, body := boss.get("/slowackiego2/ogloszenia"); code != http.StatusOK || !strings.Contains(body, "data-ann-form") {
		t.Fatalf("superadmin on the announcements page: %d", code)
	}

	// the first resident: approved by the superadmin, then made an admin
	jan := e.registerAndVerify("slowackiego2", "jan@example.com", "Jan", "Kowalski", "12")
	if !strings.Contains(e.lastMailTo("boss@example.com").Subject, "Nowe konto do akceptacji") {
		t.Fatal("superadmin not told about the first resident")
	}
	if code, _ := jan.post("/konto/wspolnoty", url.Values{"slug": {"x2"}, "name": {"X2"}, "manager": {"a@b.pl"}}); code != http.StatusForbidden {
		t.Fatalf("resident created a community: %d", code)
	}
	e.approve(boss, "slowackiego2", "jan@example.com")
	ju, _ := e.st.UserByEmail(ctx, "jan@example.com")
	m, _ := e.st.Membership(ctx, tenant.ID, ju.ID)
	adminURL := fmt.Sprintf("/slowackiego2/admin/czlonkowie/%d", m.ID)
	if code, body := boss.post(adminURL, url.Values{"decision": {"make_admin"}}); code != http.StatusOK || !strings.Contains(body, "administruje teraz") {
		t.Fatalf("make admin: %d", code)
	}
	if !strings.Contains(e.lastMailTo("jan@example.com").Subject, "Jesteś administratorem") {
		t.Fatal("new admin not told")
	}
	if code, _ := jan.get("/slowackiego2/admin"); code != http.StatusOK {
		t.Fatalf("new admin cannot open the panel: %d", code)
	}
	if _, body := jan.post(adminURL, url.Values{"decision": {"revoke_admin"}}); !strings.Contains(body, "samemu sobie") {
		t.Fatal("admin revoked themself")
	}
	if code, _ := boss.post(adminURL, url.Values{"decision": {"revoke_admin"}, "confirm": {"1"}}); code != http.StatusOK {
		t.Fatalf("revoke: %d", code)
	}
	if code, _ := jan.get("/slowackiego2/admin"); code != http.StatusForbidden {
		t.Fatalf("revoked admin still in the panel: %d", code)
	}

	// password change
	if code, body := jan.post("/konto/haslo", url.Values{"current": {"zle-haslo"}, "password": {"nowe-dlugie-haslo"}, "password2": {"nowe-dlugie-haslo"}}); code != http.StatusUnprocessableEntity || !strings.Contains(body, "Obecne hasło jest nieprawidłowe") {
		t.Fatalf("wrong current password accepted: %d", code)
	}
	if code, body := jan.post("/konto/haslo", url.Values{"current": {"bardzo-dlugie-haslo"}, "password": {"nowe-dlugie-haslo"}, "password2": {"nowe-dlugie-haslo"}}); code != http.StatusOK || !strings.Contains(body, "Hasło zmienione") {
		t.Fatalf("change password: %d", code)
	}
	if code, _ := jan.get("/slowackiego2/"); code != http.StatusOK {
		t.Fatal("logged out after changing the password")
	}
	again := e.browser()
	if code, _ := again.post("/logowanie", url.Values{"email": {"jan@example.com"}, "password": {"nowe-dlugie-haslo"}}); code != http.StatusOK {
		t.Fatalf("login with the new password: %d", code)
	}
}

func TestWebhookRejectsBadSignature(t *testing.T) {
	e := newEnv(t)
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/hooks/email", strings.NewReader("From: a@b.c\r\n\r\nx"))
	req.Header.Set("X-Domofon-Timestamp", strconv.FormatInt(time.Now().Unix(), 10))
	req.Header.Set("X-Domofon-Signature", "00")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestCommunitiesAreIsolated(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, slug := range []string{"slowackiego2", "mickiewicza5"} {
		if _, err := e.st.CreateTenant(ctx, store.Tenant{Slug: slug, Name: slug, ManagerEmails: "z@" + slug + ".pl"}); err != nil {
			t.Fatal(err)
		}
	}
	adminA := e.makeAdmin("slowackiego2", "a@example.com")
	adminB := e.makeAdmin("mickiewicza5", "b@example.com")
	if code, _ := adminA.post("/slowackiego2/sprawy/nowa", url.Values{"title": {"Sprawa wspólnoty A"}, "category": {"inne"}, "visibility": {"all"}, "body": {"Treść tylko dla A."}}); code != http.StatusOK {
		t.Fatalf("create: %d", code)
	}
	if _, body := adminB.get("/slowackiego2/sprawy/1"); strings.Contains(body, "Treść tylko dla A") {
		t.Fatal("admin of B read an issue of A")
	}
	if _, body := adminB.get("/slowackiego2/admin"); strings.Contains(body, "Konta do akceptacji") {
		t.Fatal("admin of B opened the panel of A")
	}
	if _, body := adminB.get("/mickiewicza5/"); strings.Contains(body, "Sprawa wspólnoty A") {
		t.Fatal("issue of A listed in B")
	}
}

func TestCSRFRequired(t *testing.T) {
	e := newEnv(t)
	resp, err := http.PostForm(e.ts.URL+"/logowanie", url.Values{"email": {"x@example.com"}, "password": {"y"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestValidSlug(t *testing.T) {
	for slug, ok := range map[string]bool{"slowackiego2": true, "a-b": true, "admin": false, "static": false, "-x": false, "Duże": false, "x": false} {
		if ValidSlug(slug) != ok {
			t.Errorf("ValidSlug(%q) != %v", slug, ok)
		}
	}
}
