package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/mail"
	"github.com/mleczakm/domofon/internal/store"
)

// town is a community with an administrator and three residents, all approved.
type town struct {
	e                  *env
	slug               string
	tenant             store.Tenant
	admin              *browser
	jan, marta, piotr  *browser
	adminEmail         string
	janEmail, janLabel string
}

func (e *env) town(slug, managers, domains, adminEmail string) town {
	e.t.Helper()
	ctx := context.Background()
	t, err := e.st.CreateTenant(ctx, store.Tenant{Slug: slug, Name: strings.ToUpper(slug[:1]) + slug[1:], ManagerEmails: managers, AllowedSenderDomains: domains})
	if err != nil {
		e.t.Fatal(err)
	}
	tw := town{e: e, slug: slug, tenant: t, adminEmail: adminEmail}
	tw.admin = e.makeAdmin(slug, adminEmail)
	mk := func(name, unit string) *browser {
		email := name + "@" + slug + ".example.com"
		e.srv.limiter = newLimiter() // several communities register from one test address
		b := e.registerAndVerify(slug, email, strings.ToUpper(name[:1])+name[1:], "Test", unit)
		e.approve(tw.admin, slug, email)
		return b
	}
	tw.jan, tw.marta, tw.piotr = mk("jan", "12"), mk("marta", "15"), mk("piotr", "27")
	tw.janEmail = "jan@" + slug + ".example.com"
	return tw
}

func (tw town) email(name string) string { return name + "@" + tw.slug + ".example.com" }

func (tw town) newIssue(b *browser, title, visibility, delay string) {
	tw.e.t.Helper()
	code, body := b.post("/"+tw.slug+"/sprawy/nowa", url.Values{"title": {title}, "category": {"usterka"}, "visibility": {visibility}, "body": {"Treść zgłoszenia: " + title}, "delay": {delay}})
	if code != http.StatusOK {
		tw.e.t.Fatalf("new issue: %d %s", code, body)
	}
}

func (tw town) issue(number int64) store.Issue {
	tw.e.t.Helper()
	i, err := tw.e.st.IssueByNumber(context.Background(), tw.tenant.ID, number)
	if err != nil {
		tw.e.t.Fatal(err)
	}
	return i
}

// message returns the n-th message to the manager of an issue (0 = the first).
func (tw town) message(issueNumber int64, n int) store.Entry {
	tw.e.t.Helper()
	i := tw.issue(issueNumber)
	es, err := tw.e.st.Entries(context.Background(), tw.tenant.ID, i.ID, 0)
	if err != nil {
		tw.e.t.Fatal(err)
	}
	for _, e := range es {
		if e.Kind == "to_manager" {
			if n == 0 {
				return e
			}
			n--
		}
	}
	tw.e.t.Fatalf("no message %d in #%d", n, issueNumber)
	return store.Entry{}
}

func (tw town) retryURL(issueNumber int64, entry int64) string {
	return fmt.Sprintf("/%s/sprawy/%d/wiadomosci/%d/ponow", tw.slug, issueNumber, entry)
}

func (e *env) notices(email, kind string) int {
	e.t.Helper()
	u, err := e.st.UserByEmail(context.Background(), email)
	if err != nil {
		e.t.Fatal(err)
	}
	var n int
	if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM notifications WHERE user_id = ? AND kind = ?`, u.ID, kind).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) advance(d time.Duration) {
	e.st.Now = func() time.Time { return time.Now().UTC().Add(d) }
}

func sendErr(kind int, msg string) error { return &mail.SendError{Kind: kind, Err: errors.New(msg)} }

// --- B01 ------------------------------------------------------------------------------------------

func TestEmptyManagerAddressFailsVisiblyAndKeepsTheText(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Cieknący dach nad klatką B", "all", "now")
	e.flush()

	msg := tw.message(1, 0)
	if msg.State != "failed" || msg.FailureCode != store.FailRecipientMissing || !msg.SentAt.IsZero() {
		t.Fatalf("no address must not look like success: %+v", msg)
	}
	if !strings.Contains(msg.Body, "Cieknący dach") || !msg.CanRetry() {
		t.Fatalf("text lost or no way to repair: %+v", msg)
	}
	if e.transport.threaded("dom") != 0 {
		t.Fatal("something was sent without an address")
	}
	if e.notices(tw.janEmail, "sent") != 0 {
		t.Fatal("author was told the message was sent")
	}
	if e.notices(tw.janEmail, "delivery_failed") != 1 {
		t.Fatal("author was not told the delivery failed")
	}
	// the repair path: an address in the settings, then retry
	if code, _ := tw.admin.post("/dom/admin/ustawienia", url.Values{"name": {"Dom"}, "managers": {"zarzadca@administrator24.pl"}, "delay": {"now"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if code, _ := tw.marta.post(tw.retryURL(1, msg.ID), url.Values{}); code != http.StatusForbidden {
		t.Fatalf("a neighbour retried somebody's message: %d", code)
	}
	if code, _ := tw.jan.post(tw.retryURL(1, msg.ID), url.Values{}); code != http.StatusOK {
		t.Fatal(code)
	}
	e.flush()
	e.flush()
	if got := tw.message(1, 0); got.State != "sent" || got.Delivery != "smtp" || got.SentAt.IsZero() {
		t.Fatalf("after the repair: %+v", got)
	}
	if e.transport.accepted("zarzadca@administrator24.pl") != 1 {
		t.Fatalf("accepted %d", e.transport.accepted("zarzadca@administrator24.pl"))
	}
	if e.notices(tw.janEmail, "sent") != 1 {
		t.Fatalf("%d 'sent' notices", e.notices(tw.janEmail, "sent"))
	}
}

func TestInvalidManagerAddressIsRejectedWhenSaved(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	code, body := tw.admin.post("/dom/admin/ustawienia", url.Values{"name": {"Nowa nazwa"}, "managers": {"zarzadca@administrator24.pl, to-nie-adres"}})
	if code != http.StatusOK {
		t.Fatal(code)
	}
	_ = body
	got, _ := e.st.TenantByID(context.Background(), tw.tenant.ID)
	if got.Name != "Dom" || got.ManagerEmails != "zarzadca@administrator24.pl" {
		t.Fatalf("an invalid address was saved: %+v", got)
	}
	// an address already broken in the database is caught again when the message goes out
	if _, err := e.st.DB.Exec(`UPDATE tenants SET manager_emails = 'zepsuty adres' WHERE id = ?`, tw.tenant.ID); err != nil {
		t.Fatal(err)
	}
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	if msg := tw.message(1, 0); msg.State != "failed" || msg.FailureCode != store.FailRecipientInvalid {
		t.Fatalf("%+v", msg)
	}
}

func TestSMTPOutageRetriesAndAnnouncesOnce(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	e.transport.err = func(string) error { return sendErr(store.Transient, "451 try later") }
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	msg := tw.message(1, 0)
	if msg.State != "retrying" || msg.Attempts != 1 || msg.NextAttemptAt.IsZero() || !msg.SentAt.IsZero() {
		t.Fatalf("after an outage: %+v", msg)
	}
	var messageID string
	_ = e.st.DB.QueryRow(`SELECT message_id FROM outbox WHERE entry_id = ?`, msg.ID).Scan(&messageID)
	e.flush() // not due yet
	if tw.message(1, 0).Attempts != 1 {
		t.Fatal("retried before the backoff passed")
	}
	e.transport.err = nil
	e.advance(5 * time.Minute)
	e.flush()
	e.flush()
	got := tw.message(1, 0)
	if got.State != "sent" || got.Attempts != 2 {
		t.Fatalf("after the retry: %+v", got)
	}
	if n := e.transport.threaded("dom"); n != 1 || e.transport.withHeader("Message-ID: "+messageID) != 1 {
		t.Fatalf("accepted %d, message id %s", n, messageID)
	}
	if e.notices(tw.janEmail, "sent") != 1 {
		t.Fatalf("%d 'sent' notices", e.notices(tw.janEmail, "sent"))
	}
	var entries int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM entries WHERE kind = 'to_manager'`).Scan(&entries)
	if entries != 1 {
		t.Fatalf("%d entries", entries)
	}
}

func TestPermanentRefusalAllowsRetry(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	e.transport.err = func(string) error { return sendErr(store.Permanent, "550 no such user") }
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	msg := tw.message(1, 0)
	if msg.State != "failed" || msg.FailureCode != store.FailRejected || !msg.CanRetry() {
		t.Fatalf("%+v", msg)
	}
	e.flush()
	if msg := tw.message(1, 0); msg.Attempts != 1 {
		t.Fatalf("a refused message was tried again by itself: %+v", msg)
	}
	e.transport.err = nil
	if code, _ := tw.jan.post(tw.retryURL(1, msg.ID), url.Values{}); code != http.StatusOK {
		t.Fatal(code)
	}
	e.flush()
	if got := tw.message(1, 0); got.State != "sent" {
		t.Fatalf("%+v", got)
	}
}

func TestAmbiguousDeliveryIsNotResentWithoutAConfirmation(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	e.transport.err = func(string) error { return sendErr(store.Ambiguous, "connection reset after DATA") }
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	msg := tw.message(1, 0)
	if !msg.NeedsVerification() || msg.CanRetry() {
		t.Fatalf("%+v", msg)
	}
	e.transport.err = nil
	e.flush()
	if e.transport.threaded("dom") != 0 {
		t.Fatal("an uncertain message was sent again by itself")
	}
	tw.jan.post(tw.retryURL(1, msg.ID), url.Values{})
	if got := tw.message(1, 0); !got.NeedsVerification() {
		t.Fatalf("resent without confirmation: %+v", got)
	}
	// the person checked the manager's mailbox: it did arrive
	tw.jan.post(tw.retryURL(1, msg.ID), url.Values{"action": {"mark_sent"}, "confirm": {"1"}})
	if got := tw.message(1, 0); got.State != "sent" || got.Delivery != "manual" {
		t.Fatalf("%+v", got)
	}
	e.flush()
	if e.transport.threaded("dom") != 0 {
		t.Fatal("a verified message was sent again")
	}

	// the other answer: it did not arrive, send it
	tw.newIssue(tw.jan, "Druga sprawa", "all", "now")
	e.transport.err = func(string) error { return sendErr(store.Ambiguous, "reset") }
	e.flush()
	second := tw.message(2, 0)
	e.transport.err = nil
	tw.jan.post(tw.retryURL(2, second.ID), url.Values{"confirm": {"1"}})
	e.flush()
	if got := tw.message(2, 0); got.State != "sent" || got.Delivery != "smtp" {
		t.Fatalf("%+v", got)
	}
}

func TestWithoutSMTPDeliveryIsOnlySimulated(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	e.sender.Transport = nil // the development setup: no SMTP_HOST
	e.sender.SMTP.Host = ""
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	msg := tw.message(1, 0)
	if msg.State != "sent" || msg.Delivery != "simulated" || msg.StateLabel() == "Przyjęta przez serwer pocztowy" {
		t.Fatalf("a simulated delivery must say so: %+v / %s", msg, msg.StateLabel())
	}
}

func TestParallelDispatchersAndSendersDeliverOnce(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "1h")
	e.advance(2 * time.Hour)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); e.srv.DispatchDue(context.Background()) }()
	}
	wg.Wait()
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); e.flush() }()
	}
	wg.Wait()
	if n := e.transport.threaded("dom"); n != 1 {
		t.Fatalf("accepted %d copies", n)
	}
	var rows int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM outbox WHERE kind = 'manager'`).Scan(&rows)
	if rows != 1 || e.notices(tw.janEmail, "sent") != 1 {
		t.Fatalf("outbox rows %d, notices %d", rows, e.notices(tw.janEmail, "sent"))
	}
}

// --- B02 ------------------------------------------------------------------------------------------

func TestPrivateIssueIsInvisibleToEveryoneButItsAuthor(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	other := e.town("inny", "x@administrator24.pl", "", "admin@inny.example.com")
	// a superadministrator who belongs to no community
	hash := "x"
	su, err := e.st.CreateUser(ctx, store.User{Email: "super@example.com", FirstName: "Su", LastName: "Per", PasswordHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	_ = e.st.SetSuperadmin(ctx, su.ID, true)
	_ = e.st.MarkVerified(ctx, su.ID)

	tw.newIssue(tw.jan, "Prywatna sprawa płatnicza", "private", "now")
	tw.newIssue(tw.jan, "Publiczna brama garażowa", "all", "now")
	secret := "Prywatna sprawa płatnicza"
	for name, b := range map[string]*browser{"neighbour": tw.marta, "admin": tw.admin, "other building": other.jan} {
		if _, body := b.get("/dom/sprawy/1"); strings.Contains(body, secret) || strings.Contains(body, "#1 ") {
			t.Errorf("%s reads the private issue", name)
		}
		if code, _ := tw.marta.get("/dom/sprawy/1"); code != http.StatusNotFound {
			t.Errorf("%s: status %d", name, code)
		}
		if name == "other building" {
			continue
		}
		for _, path := range []string{"/dom/", "/dom/?q=Prywatna", "/dom/?q=Treść+zgłoszenia", "/dom/?widok=all"} {
			if _, body := b.get(path); strings.Contains(body, secret) {
				t.Errorf("%s sees the private issue on %s", name, path)
			}
		}
	}
	if _, body := tw.marta.get("/dom/"); !strings.Contains(body, "Publiczna brama") {
		t.Fatal("the public issue disappeared")
	}
	// the author sees it, searches for it and counts it
	if _, body := tw.jan.get("/dom/?q=Prywatna"); !strings.Contains(body, secret) {
		t.Fatal("author lost the private issue")
	}
	if c, _ := e.st.IssueCounts(ctx, tw.tenant.ID, tw.jan.userID(e)); c["all"] != 2 {
		t.Fatalf("author counts %v", c)
	}
	adminID := userID(e, "admin@dom.example.com")
	if c, _ := e.st.IssueCounts(ctx, tw.tenant.ID, adminID); c["all"] != 1 {
		t.Fatalf("admin counts leak the private issue: %v", c)
	}
	// no neighbour action, no notification about it
	for _, path := range []string{"/dom/sprawy/1/popieram", "/dom/sprawy/1/obserwuj"} {
		if code, _ := tw.marta.post(path, url.Values{}); code != http.StatusNotFound {
			t.Errorf("POST %s: %d", path, code)
		}
	}
	first := tw.message(1, 0)
	if code, _ := tw.marta.post(fmt.Sprintf("/dom/sprawy/1/wiadomosci/%d/reakcja", first.ID), url.Values{"kind": {"object"}}); code != http.StatusNotFound {
		t.Errorf("reaction to a private message: %d", code)
	}
	for _, who := range []string{tw.email("marta"), tw.email("piotr"), "admin@dom.example.com"} {
		u, _ := e.st.UserByEmail(ctx, who)
		var n int
		_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM notifications WHERE user_id = ? AND text LIKE ?`, u.ID, "%"+secret+"%").Scan(&n)
		if n != 0 {
			t.Errorf("%s got %d notifications about the private issue", who, n)
		}
	}
	// the administrator's mail log shows that something went out, not what
	e.flush()
	_, body := tw.admin.get("/dom/admin/poczta")
	if strings.Contains(body, secret) || strings.Contains(body, "Treść zgłoszenia: Prywatna") || !strings.Contains(body, "prywatna wiadomość do zarządcy") {
		t.Fatalf("mail log: %s", body)
	}
	for _, m := range e.outboxAll() {
		if m.To != "zarzadca@administrator24.pl" && m.To != tw.janEmail && strings.Contains(m.Subject+m.Body, secret) {
			t.Errorf("mail to %s mentions the private issue", m.To)
		}
	}

	// live events: the number of a private issue reaches nobody but its author
	jan, marta, adm := e.srv.Hub.add(tw.tenant.ID, userID(e, tw.janEmail)), e.srv.Hub.add(tw.tenant.ID, userID(e, tw.email("marta"))), e.srv.Hub.add(tw.tenant.ID, adminID)
	e.srv.Hub.Issue(tw.tenant.ID, tw.issue(1))
	if len(jan.ch) != 1 || len(marta.ch) != 0 || len(adm.ch) != 0 {
		t.Fatalf("live events: author %d, neighbour %d, admin %d", len(jan.ch), len(marta.ch), len(adm.ch))
	}
	e.srv.Hub.Issue(tw.tenant.ID, tw.issue(2))
	if len(marta.ch) != 1 {
		t.Fatal("a public issue is announced to everybody")
	}

	// the manager replies: only the author hears it
	mid := string(e.outboxMessageID(first.ID))
	raw := "From: Robert <zarzadca@administrator24.pl>\r\nSubject: Re: [Dom #1] Prywatna\r\nMessage-ID: <odp-p@administrator24.pl>\r\nIn-Reply-To: " + mid + "\r\n\r\nPrzelew poszedł."
	if code, out := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || !strings.Contains(out, "matched") {
		t.Fatalf("%d %s", code, out)
	}
	if e.notices(tw.janEmail, "manager_reply") != 1 || e.notices(tw.email("marta"), "manager_reply") != 0 || e.notices("admin@dom.example.com", "manager_reply") != 0 {
		t.Fatal("reply notifications reached the wrong people")
	}
	if _, body := tw.jan.get("/dom/sprawy/1"); !strings.Contains(body, "Przelew poszedł.") {
		t.Fatal("author does not see the reply")
	}

	// a reply that fails the sender check, about a private issue: the administrators see only that it exists
	e.srv.Receiver.DKIM = func([]byte, string) bool { return false }
	raw2 := "From: Robert <zarzadca@administrator24.pl>\r\nSubject: Re: [Dom #1] Prywatna\r\nMessage-ID: <odp-p2@administrator24.pl>\r\nIn-Reply-To: " + mid + "\r\n\r\nTAJNA treść odpowiedzi."
	if _, out := e.webhook("sprawy@domofon.mleczki.pl", raw2); !strings.Contains(out, "unmatched") {
		t.Fatalf("%s", out)
	}
	_, panel := tw.admin.get("/dom/admin")
	if strings.Contains(panel, "TAJNA") || strings.Contains(panel, secret) {
		t.Fatal("the text of a private reply is shown in the admin panel")
	}
	in := e.latestInbound()
	if !in.Restricted {
		t.Fatalf("not restricted: %+v", in)
	}
	if _, body := tw.admin.post(fmt.Sprintf("/dom/admin/poczta/%d", in.ID), url.Values{"issue": {"1"}}); strings.Contains(body, "TAJNA") {
		t.Fatal(body)
	}
	if got, _ := e.st.InboundByID(ctx, tw.tenant.ID, in.ID); got.Status != "unmatched" {
		t.Fatalf("a private reply was attached by an administrator: %+v", got)
	}
}

func userID(e *env, email string) int64 {
	u, err := e.st.UserByEmail(context.Background(), email)
	if err != nil {
		e.t.Fatal(err)
	}
	return u.ID
}

// jan's browser does not know its own user; tests look it up by the address the helper registered.
func (b *browser) userID(e *env) int64 { return userID(e, "jan@dom.example.com") }

func (e *env) outboxAll() []store.OutMail {
	rows, err := e.st.DB.Query(`SELECT to_addr, subject, body FROM outbox`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []store.OutMail
	for rows.Next() {
		var m store.OutMail
		_ = rows.Scan(&m.To, &m.Subject, &m.Body)
		out = append(out, m)
	}
	return out
}

func (e *env) outboxMessageID(entry int64) string {
	var id string
	if err := e.st.DB.QueryRow(`SELECT message_id FROM outbox WHERE entry_id = ?`, entry).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) latestInbound() store.InMail {
	var id int64
	if err := e.st.DB.QueryRow(`SELECT MAX(id) FROM inbound_mail`).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	var m store.InMail
	var tenant any
	err := e.st.DB.QueryRow(`SELECT id, status, restricted, tenant_id FROM inbound_mail WHERE id = ?`, id).Scan(&m.ID, &m.Status, &m.Restricted, &tenant)
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

func TestRevokedAccessEndsTheOpenStream(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	req, _ := http.NewRequest(http.MethodGet, e.ts.URL+"/dom/zdarzenia", nil)
	resp, err := tw.marta.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	closed := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, resp.Body); close(closed) }()
	select {
	case <-closed:
		t.Fatal("the stream ended by itself")
	case <-time.After(300 * time.Millisecond):
	}
	ctx := context.Background()
	m, _ := e.st.Membership(ctx, tw.tenant.ID, userID(e, tw.email("marta")))
	if code, _ := tw.admin.post(fmt.Sprintf("/dom/admin/czlonkowie/%d", m.ID), url.Values{"decision": {"block"}, "confirm": {"1"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("the stream of a blocked member stayed open")
	}
}

func TestLiveRefreshOfTheTimelineDoesNotMarkNoticesRead(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	if code, _ := tw.piotr.post("/dom/sprawy/1/wpisy", url.Values{"body": {"Też to widzę."}}); code != http.StatusOK {
		t.Fatal(code)
	}
	unread := func() int {
		n, _ := e.st.UnreadCount(context.Background(), tw.tenant.ID, userID(e, tw.janEmail))
		return n
	}
	before := unread()
	if before == 0 {
		t.Fatal("no unread notices to test with")
	}
	if code, _ := tw.jan.get("/dom/sprawy/1?fragment=timeline"); code != http.StatusOK {
		t.Fatal(code)
	}
	if unread() != before {
		t.Fatal("a background refresh marked notices as read")
	}
	tw.jan.get("/dom/sprawy/1")
	if unread() != 0 {
		t.Fatal("opening the page did not mark notices as read")
	}
}

// --- B03 ------------------------------------------------------------------------------------------

func TestWithdrawnSupportGivesTheSameNumbersEverywhere(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Stojaki rowerowe przed klatką A", "all", "3h")
	msg := tw.message(1, 0)
	react := func(b *browser, kind string) {
		t.Helper()
		if code, _ := b.post(fmt.Sprintf("/dom/sprawy/1/wiadomosci/%d/reakcja", msg.ID), url.Values{"kind": {kind}}); code != http.StatusOK {
			t.Fatal(code)
		}
	}
	react(tw.piotr, "support")
	react(tw.marta, "support")
	react(tw.piotr, "") // Piotr takes the support back
	// the independent "it concerns me too" of Piotr stays
	if code, _ := tw.piotr.post("/dom/sprawy/1/popieram", url.Values{}); code != http.StatusOK {
		t.Fatal(code)
	}
	react(tw.piotr, "support")
	react(tw.piotr, "")
	if got := tw.issue(1); got.Supporters != 2 {
		t.Fatalf("withdrawing a vote removed 'it concerns me': %d flats", got.Supporters)
	}
	e.advance(4 * time.Hour)
	e.srv.DispatchDue(context.Background())
	e.flush()

	got := tw.message(1, 0)
	if got.State != "sent" || !got.Frozen || got.Support != 2 || got.Affected != 2 || got.Object != 0 {
		t.Fatalf("history: %+v", got)
	}
	var body string
	_ = e.st.DB.QueryRow(`SELECT body FROM outbox WHERE entry_id = ?`, msg.ID).Scan(&body)
	if !strings.Contains(body, "Problem dotyczy 2 lokali.") || !strings.Contains(body, "Tę wiadomość popiera 2 lokale.") {
		t.Fatalf("e-mail: %s", body)
	}
	var text string
	u := userID(e, tw.email("marta"))
	_ = e.st.DB.QueryRow(`SELECT text FROM notifications WHERE user_id = ? AND kind = 'sent'`, u).Scan(&text)
	if !strings.Contains(text, "popiera 2 lokale") {
		t.Fatalf("notification: %q", text)
	}
	// a membership change after the release does not rewrite what was sent
	_, _ = e.st.DB.Exec(`UPDATE memberships SET status = 'blocked' WHERE user_id = ?`, u)
	if again := tw.message(1, 0); again.Support != 2 || again.Affected != 2 {
		t.Fatalf("a sent message was recounted: %+v", again)
	}
}

func TestFlatsThatDisagreeAreShownAsADisagreement(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	// Marta and a flatmate share flat 15
	flat := e.registerAndVerify("dom", "lokator@dom.example.com", "Lokator", "Test", "15")
	e.approve(tw.admin, "dom", "lokator@dom.example.com")
	tw.newIssue(tw.jan, "Stojaki rowerowe przed klatką A", "all", "3h")
	msg := tw.message(1, 0)
	path := fmt.Sprintf("/dom/sprawy/1/wiadomosci/%d/reakcja", msg.ID)
	tw.marta.post(path, url.Values{"kind": {"support"}})
	flat.post(path, url.Values{"kind": {"object"}, "reason": {"Za wąsko"}})
	tw.piotr.post(path, url.Values{"kind": {"object"}})
	got := tw.message(1, 0)
	got, _ = e.st.Reactions(context.Background(), tw.tenant.ID, got)
	if got.Support != 1 || got.Object != 1 || got.Conflict != 1 {
		t.Fatalf("support %d, object %d, conflict %d", got.Support, got.Object, got.Conflict)
	}
	e.advance(4 * time.Hour)
	e.srv.DispatchDue(context.Background())
	var body string
	_ = e.st.DB.QueryRow(`SELECT body FROM outbox WHERE entry_id = ?`, msg.ID).Scan(&body)
	if strings.Contains(strings.ToLower(body), "sprzeciw") || strings.Contains(body, "Za wąsko") || strings.Contains(body, "popiera") {
		t.Fatalf("an objection or a disputed flat leaked into the e-mail to the manager: %s", body)
	}
}

func TestAutomaticFollowingSurvivesDeduplicationAndRespectsOptOut(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	if code, _ := tw.marta.post("/dom/ustawienia", url.Values{"follow_new": {"1"}, "notify_scheduled": {"1"}, "notify_sent": {"1"}, "email_reply": {"1"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if code, _ := tw.piotr.post("/dom/ustawienia", url.Values{"follow_new": {"1"}, "notify_scheduled": {"1"}, "notify_sent": {"1"}, "email_reply": {"1"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	tw.newIssue(tw.jan, "Stojaki rowerowe przed klatką A", "all", "3h")
	issue := tw.issue(1)
	follows := func(email string) bool {
		var active int
		err := e.st.DB.QueryRow(`SELECT COALESCE(MAX(active), -1) FROM subscriptions WHERE issue_id = ? AND user_id = ?`, issue.ID, userID(e, email)).Scan(&active)
		if err != nil {
			t.Fatal(err)
		}
		return active == 1
	}
	for _, who := range []string{"marta", "piotr"} {
		if !follows(tw.email(who)) {
			t.Fatalf("%s was told about the scheduled message but does not follow the issue", who)
		}
		if e.notices(tw.email(who), "scheduled") != 1 || e.notices(tw.email(who), "new_issue") != 0 {
			t.Fatalf("%s: scheduled %d, new_issue %d: a double alert", who, e.notices(tw.email(who), "scheduled"), e.notices(tw.email(who), "new_issue"))
		}
	}
	// an auto-follower gets the answer to the delayed message
	e.advance(4 * time.Hour)
	e.srv.DispatchDue(ctx)
	e.flush()
	mid := e.outboxMessageID(tw.message(1, 0).ID)
	raw := "From: R <zarzadca@administrator24.pl>\r\nSubject: Re: [Dom #1] x\r\nMessage-ID: <o1@administrator24.pl>\r\nIn-Reply-To: " + mid + "\r\n\r\nZamontujemy."
	e.webhook("sprawy@domofon.mleczki.pl", raw)
	if e.notices(tw.email("marta"), "manager_reply") != 1 {
		t.Fatal("the automatic follower did not get the reply to a delayed message")
	}
	if e.notices(tw.email("marta"), "sent") != 1 {
		t.Fatalf("%d 'sent' notices", e.notices(tw.email("marta"), "sent"))
	}
	// a deliberate "do not follow" is never undone by the automatic rules
	if err := e.st.SetFollow(ctx, issue.ID, userID(e, tw.email("piotr")), false); err != nil {
		t.Fatal(err)
	}
	tenant := tw.tenant
	e.srv.notify(ctx, event{Kind: "new_issue", Tenant: &tenant, Issue: issue, Entry: tw.message(1, 0), ActorID: userID(e, tw.janEmail)}, nil)
	if follows(tw.email("piotr")) {
		t.Fatal("an automatic follow overrode the person's own choice")
	}
	tw.marta.post("/dom/sprawy/1/wpisy", url.Values{"body": {"Komentarz Marty."}})
	if follows(tw.email("piotr")) {
		t.Fatal("still switched on")
	}
}

// --- B04 ------------------------------------------------------------------------------------------

func TestClosingNeedsConfirmationAndNothingComesBackAfterARestart(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Stojaki rowerowe przed klatką A", "all", "3h")
	closeURL := "/dom/sprawy/1/status"

	// without confirmation: nothing is cancelled and the page is told why
	if code, _ := tw.jan.post(closeURL, url.Values{"status": {"closed"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if tw.issue(1).Closed() || tw.message(1, 0).State != "scheduled" {
		t.Fatal("closing without confirmation changed something")
	}
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+closeURL, strings.NewReader(url.Values{"status": {"closed"}, "_csrf": {tw.jan.csrf()}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := tw.jan.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), `"pending":1`) {
		t.Fatalf("conflict answer: %d %s", resp.StatusCode, body)
	}
	// a pending message is shown to the page before the decision
	if _, page := tw.jan.get("/dom/sprawy/1"); !strings.Contains(page, "#1") {
		t.Fatal("page")
	}

	// confirmed: the message is withdrawn, the issue closed, one transaction
	if code, _ := tw.jan.post(closeURL, url.Values{"status": {"closed"}, "cancel_pending": {"1"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if !tw.issue(1).Closed() || tw.message(1, 0).State != "cancelled" {
		t.Fatalf("after confirmation: closed %v, %+v", tw.issue(1).Closed(), tw.message(1, 0))
	}
	// "restart": a fresh sender and dispatcher find nothing to send
	e.advance(5 * time.Hour)
	if _, err := e.st.RecoverSending(ctx); err != nil {
		t.Fatal(err)
	}
	e.srv.DispatchDue(ctx)
	e.flush()
	if e.transport.threaded("dom") != 0 {
		t.Fatal("a cancelled message was sent after the restart")
	}
	// the editor is closed on the server too (422 with the typed text, not a lost form)
	if code, _ := tw.jan.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"to_manager"}, "body": {"Jeszcze jedno pytanie."}}); code != http.StatusUnprocessableEntity {
		t.Fatal(code)
	}
	var n int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM entries WHERE kind = 'to_manager'`).Scan(&n)
	if n != 1 {
		t.Fatalf("a message was added to a closed issue: %d", n)
	}
	// a late answer goes into the history, the issue stays closed, the author hears about it
	raw := "From: R <zarzadca@administrator24.pl>\r\nSubject: [Dom #1] Stojaki\r\nMessage-ID: <late@administrator24.pl>\r\n\r\nSerwis był w piątek."
	if code, out := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || !strings.Contains(out, "matched") {
		t.Fatalf("%d %s", code, out)
	}
	if !tw.issue(1).Closed() {
		t.Fatal("a late answer reopened the issue")
	}
	if _, page := tw.jan.get("/dom/sprawy/1"); !strings.Contains(page, "Serwis był w piątek.") {
		t.Fatal("late answer missing from the history")
	}
	var text string
	_ = e.st.DB.QueryRow(`SELECT text FROM notifications WHERE user_id = ? AND kind = 'manager_reply'`, userID(e, tw.janEmail)).Scan(&text)
	if !strings.Contains(text, "po zamknięciu") {
		t.Fatalf("notice: %q", text)
	}
	// reopening is possible
	if code, _ := tw.jan.post(closeURL, url.Values{"status": {"open"}}); code != http.StatusOK || tw.issue(1).Closed() {
		t.Fatal("reopen")
	}
}

// --- B05 ------------------------------------------------------------------------------------------

func TestRedeliveryAfterACrashGivesOneEntryAndOneNotice(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	mid := e.outboxMessageID(tw.message(1, 0).ID)
	raw := "From: R <zarzadca@administrator24.pl>\r\nSubject: Re: [Dom #1] Brama\r\nMessage-ID: <crash@administrator24.pl>\r\nIn-Reply-To: " + mid + "\r\n\r\nDekarz w poniedziałek."
	// the process dies after the database transaction: the mail is stored, no notice was made yet
	res, err := e.srv.Receiver.Handle(ctx, mail.Delivery{EnvelopeTo: "sprawy@domofon.mleczki.pl", Raw: []byte(raw)})
	if err != nil || res.Status != "matched" {
		t.Fatalf("%+v %v", res, err)
	}
	if e.notices(tw.janEmail, "manager_reply") != 0 {
		t.Fatal("notice made before the jobs ran")
	}
	// Cloudflare delivers again: still one entry, and the missing notice is made now, once
	if code, out := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || !strings.Contains(out, "duplicate") {
		t.Fatalf("%d %s", code, out)
	}
	e.srv.ProcessJobs(ctx)
	e.srv.ProcessJobs(ctx)
	e.webhook("sprawy@domofon.mleczki.pl", raw)
	var replies int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM entries WHERE kind = 'manager_reply'`).Scan(&replies)
	if replies != 1 || e.notices(tw.janEmail, "manager_reply") != 1 {
		t.Fatalf("%d replies, %d notices", replies, e.notices(tw.janEmail, "manager_reply"))
	}
	var mails int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM outbox WHERE to_addr = ? AND subject LIKE '%Zarządca odpowiedział%'`, tw.janEmail).Scan(&mails)
	if mails > 1 {
		t.Fatalf("%d e-mails about one reply", mails)
	}
}

func TestTwoCommunitiesOfOneManagerDoNotSwapMail(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.town("alfa", "zarzadca@administrator24.pl", "administrator24.pl", "admin@alfa.example.com")
	b := e.town("beta", "zarzadca@administrator24.pl", "administrator24.pl", "admin@beta.example.com")
	c := e.town("gamma", "inny@example.com", "", "admin@gamma.example.com")
	a.newIssue(a.jan, "Brama w Alfie", "all", "now")
	b.newIssue(b.jan, "Brama w Becie", "all", "now")
	c.newIssue(c.jan, "Brama w Gammie", "all", "now")
	manager := "From: Robert <zarzadca@administrator24.pl>\r\n"
	// no thread header, but the subject names the community: only Beta gets it
	if _, out := e.webhook("sprawy@domofon.mleczki.pl", manager+"Subject: Re: [Beta #1] Brama w Becie\r\nMessage-ID: <t1@administrator24.pl>\r\n\r\nBeta: serwis jutro."); !strings.Contains(out, "matched") {
		t.Fatalf("%s", out)
	}
	if _, page := b.jan.get("/beta/sprawy/1"); !strings.Contains(page, "Beta: serwis jutro.") {
		t.Fatal("Beta did not get its mail")
	}
	if _, page := a.jan.get("/alfa/sprawy/1"); strings.Contains(page, "serwis jutro") {
		t.Fatal("Alfa got Beta's mail")
	}
	// no tag at all: it fits both, so it goes to neither
	if _, out := e.webhook("sprawy@domofon.mleczki.pl", manager+"Subject: Brama\r\nMessage-ID: <t2@administrator24.pl>\r\n\r\nSerwis w środę, który budynek?"); !strings.Contains(out, "unmatched") {
		t.Fatalf("%s", out)
	}
	for name, adm := range map[string]*browser{"alfa": a.admin, "beta": b.admin} {
		if _, panel := adm.get("/" + name + "/admin"); strings.Contains(panel, "Serwis w środę") {
			t.Fatalf("the administrator of %s reads a mail that may belong to another community", name)
		}
	}
	in := e.latestInbound()
	if in.Status != "unmatched" {
		t.Fatalf("%+v", in)
	}
	var tenant any
	_ = e.st.DB.QueryRow(`SELECT tenant_id FROM inbound_mail WHERE id = ?`, in.ID).Scan(&tenant)
	if tenant != nil {
		t.Fatalf("an ambiguous mail was given to community %v", tenant)
	}
	// only a superadministrator sees the queue and decides
	if code, _ := a.admin.get("/konto/poczta"); code != http.StatusForbidden {
		t.Fatalf("community admin on the superadmin queue: %d", code)
	}
	su, _ := e.st.CreateUser(ctx, store.User{Email: "super@example.com", FirstName: "Su", LastName: "Per", PasswordHash: mustHash(t, "super-haslo-super")})
	_ = e.st.SetSuperadmin(ctx, su.ID, true)
	_ = e.st.MarkVerified(ctx, su.ID)
	sb := e.browser()
	if code, _ := sb.post("/logowanie", url.Values{"email": {"super@example.com"}, "password": {"super-haslo-super"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if _, list := sb.get("/konto/poczta"); !strings.Contains(list, "Serwis w środę") || !strings.Contains(list, "alfa") {
		t.Fatalf("queue: %s", list)
	}
	if code, page := sb.getAs("/konto/poczta", "text/html"); code != http.StatusOK || !strings.Contains(page, "Sprawdź podgląd i odbiorców") || strings.Contains(page, `value="gamma"`) {
		t.Fatalf("HTML queue: %d %s", code, page)
	}
	if code, _ := sb.getAs(fmt.Sprintf("/konto/poczta/%d/podglad?tenant=gamma&issue=1", in.ID), "text/html"); code != http.StatusNotFound {
		t.Fatalf("preview allowed an unrelated community: %d", code)
	}
	// without the preview nothing is attached: the browser is sent to the preview page
	var needs struct{ Error, Preview string }
	if code := sb.postJSON(fmt.Sprintf("/konto/poczta/%d", in.ID), url.Values{"tenant": {"alfa"}, "issue": {"1"}}, &needs); code != http.StatusConflict || needs.Error != "preview_required" {
		t.Fatalf("no preview: %d %+v", code, needs)
	}
	if _, page := a.jan.get("/alfa/sprawy/1"); strings.Contains(page, "Serwis w środę") {
		t.Fatal("attached without the preview")
	}
	if code, page := sb.getAs(needs.Preview, "text/html"); code != http.StatusOK || !strings.Contains(page, "Powiadomionych osób") {
		t.Fatalf("preview page: %d", code)
	}
	sb.post(fmt.Sprintf("/konto/poczta/%d", in.ID), url.Values{"tenant": {"alfa"}, "issue": {"1"}})
	if _, page := a.jan.get("/alfa/sprawy/1"); !strings.Contains(page, "Serwis w środę") {
		t.Fatal("assignment failed")
	}
	if _, page := b.jan.get("/beta/sprawy/1"); strings.Contains(page, "Serwis w środę") {
		t.Fatal("assigned to the wrong community too")
	}
}

func TestTwoAdminsAssigningAtOnceMakeOneEntry(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	second := e.makeAdmin("dom", "admin2@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	tw.newIssue(tw.jan, "Winda", "all", "now")
	raw := "From: R <zarzadca@administrator24.pl>\r\nSubject: [Dom #999] Brama\r\nMessage-ID: <u1@administrator24.pl>\r\n\r\nSerwis w środę."
	if _, out := e.webhook("sprawy@domofon.mleczki.pl", raw); !strings.Contains(out, "unmatched") {
		t.Fatal(out)
	}
	in := e.latestInbound()
	// the preview says where it would go and who would hear
	_, preview := tw.admin.getRaw(fmt.Sprintf("/dom/admin/poczta/%d/podglad?issue=2", in.ID))
	if !strings.Contains(preview, `"title":"Winda"`) || !strings.Contains(preview, `"recipients"`) {
		t.Fatalf("preview: %s", preview)
	}
	// no default issue: without a choice nothing is attached
	tw.admin.post(fmt.Sprintf("/dom/admin/poczta/%d", in.ID), url.Values{})
	if got, _ := e.st.InboundByID(ctx, tw.tenant.ID, in.ID); got.Status != "unmatched" {
		t.Fatalf("attached without a choice: %+v", got)
	}
	for i, b := range []*browser{tw.admin, second} {
		b.getRaw(fmt.Sprintf("/dom/admin/poczta/%d/podglad?issue=%d", in.ID, i+1))
	}
	var wg sync.WaitGroup
	for i, b := range []*browser{tw.admin, second} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.post(fmt.Sprintf("/dom/admin/poczta/%d", in.ID), url.Values{"issue": {fmt.Sprint(i + 1)}})
		}()
	}
	wg.Wait()
	var replies int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM entries WHERE kind = 'manager_reply'`).Scan(&replies)
	if replies != 1 {
		t.Fatalf("%d reply entries from two administrators", replies)
	}
}

func mustHash(t *testing.T, password string) string {
	t.Helper()
	h, err := authHash(password)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

var authHash = auth.HashPassword

func TestMailLogHidesOldMailThatNamesAPrivateIssue(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	tw.newIssue(tw.marta, "Sprawa wstydliwa", "private", "now") // number 2
	// a notice written before the privacy flag existed: no flag, no entry, but it names the private issue
	if _, err := e.st.DB.Exec(`INSERT INTO outbox (tenant_id, to_addr, from_name, subject, body, message_id, next_attempt_at, created_at, kind, priority, status, private)
		VALUES (?, 'x@example.com', 'Domofon', 'Nowy wpis w sprawie #2', 'Szczegóły sprawy #2 wstydliwej', '<old1@domofon>', ?, ?, 'notice', 30, 'sent', 0)`,
		tw.tenant.ID, store.Format(time.Now()), store.Format(time.Now())); err != nil {
		t.Fatal(err)
	}
	_, body := tw.admin.get("/dom/admin/poczta")
	if strings.Contains(body, "wstydliwej") || strings.Contains(body, "sprawie #2") {
		t.Fatalf("an old mail about a private issue is visible: %s", body)
	}
}
