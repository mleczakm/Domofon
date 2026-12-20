package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

// postNoFollow posts a form and returns the status and Location without following the redirect.
func (b *browser) postNoFollow(path string, form url.Values) (int, string) {
	b.e.t.Helper()
	form.Set("_csrf", b.csrf())
	c := &http.Client{Jar: b.jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.PostForm(b.e.ts.URL+path, form)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header.Get("Location")
}

func TestListParametersAreSafeAndPreserved(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	for i := 0; i < 30; i++ {
		tw.newIssue(tw.jan, "Sprawa testowa "+string(rune('A'+i%26)), "all", "1h")
	}
	// anything in the parameters is accepted without an error page
	for _, q := range []string{
		"", "?page=2", "?page=0", "?page=-5", "?page=abc", "?page=99999999999999999999",
		"?sort=zly", "?sort=waiting", "?sort=affected", "?kategoria=nie-ma", "?kategoria=usterka",
		"?q=%23" + "12", "?q=12", "?q=%25", "?q=" + strings.Repeat("x", 500), "?widok=closed&page=3", "?widok=%3Cscript%3E",
	} {
		if code, body := tw.marta.get("/dom/" + q); code != http.StatusOK || !strings.Contains(body, "Sprawy") {
			t.Fatalf("GET /dom/%s: %d", q, code)
		}
	}
	// page 2 shows other issues than page 1, both 25 at most
	_, p1 := tw.marta.get("/dom/")
	_, p2 := tw.marta.get("/dom/?page=2")
	if p1 == p2 {
		t.Fatal("page 2 equals page 1")
	}
	if n := strings.Count(p1, `class="card issue`); n > 25 {
		t.Fatalf("page 1 has %d cards", n)
	}
}

func TestListURLKeepsOnlyNonDefaults(t *testing.T) {
	for _, c := range []struct {
		got, want string
	}{
		{listURL("dom", "all", "", "", "activity", 1), "/dom/"},
		{listURL("dom", "mine", "brama", "usterka", "waiting", 3), "/dom/?kategoria=usterka&page=3&q=brama&sort=waiting&widok=mine"},
		{listURL("dom", "all", "#24", "", "", 0), "/dom/?q=%2324"},
	} {
		if c.got != c.want {
			t.Fatalf("got %s want %s", c.got, c.want)
		}
	}
}

func TestReturnAddressStaysInTheCommunity(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "1h")
	for _, c := range []struct{ dalej, want string }{
		{"/dom/?widok=mine&q=brama&page=2", "/dom/?widok=mine&q=brama&page=2"},
		{"/dom/sprawy/1", "/dom/sprawy/1"},
		{"//evil.example.com/", "/dom/sprawy/1"},
		{"https://evil.example.com/", "/dom/sprawy/1"},
		{"/innadom/", "/dom/sprawy/1"},
		{"/domek/", "/dom/sprawy/1"},
		{"/\\evil.example.com", "/dom/sprawy/1"},
		{"", "/dom/sprawy/1"},
	} {
		code, loc := tw.marta.postNoFollow("/dom/sprawy/1/obserwuj", url.Values{"dalej": {c.dalej}})
		if code != http.StatusSeeOther || loc != c.want {
			t.Fatalf("dalej %q: %d %q, want %q", c.dalej, code, loc, c.want)
		}
	}
}

// previewJSON posts to a preview route and decodes the answer.
func (b *browser) previewJSON(path string, form url.Values) (int, previewResponse) {
	b.e.t.Helper()
	code, body := b.post(path, form)
	var out previewResponse
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		b.e.t.Fatalf("preview %s: %d %q: %v", path, code, body, err)
	}
	return code, out
}

func TestPreviewIsTheSameMailAndSendsNothing(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	form := url.Values{"title": {"Brama garażowa"}, "category": {"usterka"}, "visibility": {"all"}, "body": {"Brama stoi otwarta od dwóch dni."}, "delay": {"now"}}
	before := len(e.outbox())

	code, pv := tw.jan.previewJSON("/dom/sprawy/podglad", form)
	if code != http.StatusOK || !pv.OK || pv.Preview == nil {
		t.Fatalf("preview: %d %+v", code, pv)
	}
	p := pv.Preview
	if p.To != "zarzad@example.com" || !p.RecipientOK || !p.Immediate || p.CountsVary {
		t.Fatalf("preview fields: %+v", p)
	}
	if !strings.Contains(p.Body, "Brama stoi otwarta") || !strings.Contains(p.Body, "Jan Test, ") || !strings.Contains(p.Subject, "Brama garażowa") || !strings.Contains(p.Scope, "zarzad@example.com") {
		t.Fatalf("preview text: %+v", p)
	}
	if got := len(e.outbox()); got != before {
		t.Fatalf("the preview queued mail: %d -> %d", before, got)
	}
	if _, err := e.st.IssueByNumber(context.Background(), tw.tenant.ID, 1); err == nil {
		t.Fatal("the preview created an issue")
	}
	if e.transport.threaded("dom") != 0 {
		t.Fatal("the preview sent mail")
	}

	// saving the same form produces exactly the previewed subject, sender label and body
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusOK {
		t.Fatalf("create: %d", code)
	}
	var sent store.OutMail
	for _, m := range e.outbox() {
		if m.To == "zarzad@example.com" {
			sent = m
		}
	}
	if sent.Body != p.Body || sent.Subject != p.Subject || sent.FromName != p.From || sent.ReplyTo != p.ReplyTo {
		t.Fatalf("the e-mail differs from the preview:\npreview %q / %q\nmail    %q / %q", p.Subject, p.Body, sent.Subject, sent.Body)
	}
}

func TestPreviewReportsErrorsAndMissingRecipient(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "", "", "admin@dom.example.com") // no manager address
	_, pv := tw.jan.previewJSON("/dom/sprawy/podglad", url.Values{"title": {"x"}, "category": {"zly"}, "visibility": {"?"}, "body": {"krótko"}, "delay": {"1h"}})
	if pv.OK || pv.Preview != nil || pv.Errors["title"] == "" || pv.Errors["category"] == "" || pv.Errors["visibility"] == "" || pv.Errors["body"] == "" {
		t.Fatalf("errors: %+v", pv)
	}
	_, pv = tw.jan.previewJSON("/dom/sprawy/podglad", url.Values{"title": {"Brama garażowa"}, "category": {"usterka"}, "visibility": {"all"}, "body": {"Brama stoi otwarta od dwóch dni."}, "delay": {"1h"}})
	if !pv.OK || pv.Preview.RecipientOK || pv.Preview.To != "" || len(pv.Preview.Warnings) == 0 || !pv.Preview.CountsVary || pv.Preview.CountsNote == "" {
		t.Fatalf("missing recipient: %+v", pv.Preview)
	}
	// a stranger cannot ask for a preview
	if code, loc := e.browser().postNoFollow("/dom/sprawy/podglad", url.Values{"title": {"Brama garażowa"}}); code != http.StatusSeeOther || !strings.HasPrefix(loc, "/logowanie") {
		t.Fatalf("anonymous preview: %d %s", code, loc)
	}
}

func TestPreviewInAnExistingIssueUsesCurrentCountsAndChecksWho(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	// two more flats say it concerns them
	for _, b := range []*browser{tw.marta, tw.piotr} {
		if code, _ := b.post("/dom/sprawy/1/popieram", url.Values{}); code != http.StatusOK {
			t.Fatalf("support: %d", code)
		}
	}
	_, pv := tw.jan.previewJSON("/dom/sprawy/1/podglad", url.Values{"body": {"Dalej nic się nie dzieje."}, "delay": {"1h"}})
	if !pv.OK || !strings.Contains(pv.Preview.Body, "Problem dotyczy 3 lokali") || !strings.Contains(pv.Preview.Subject, "Re:") {
		t.Fatalf("existing issue preview: %+v", pv.Preview)
	}
	if !pv.Preview.CountsVary {
		t.Fatal("a delayed message must say its counts may change")
	}
	// a neighbour cannot preview a message to the manager of someone else's issue
	if code, _ := tw.marta.post("/dom/sprawy/1/podglad", url.Values{"body": {"Dalej nic się nie dzieje."}}); code != http.StatusForbidden {
		t.Fatalf("neighbour preview: %d", code)
	}
	// the same validation as saving
	_, pv = tw.jan.previewJSON("/dom/sprawy/1/podglad", url.Values{"body": {" "}})
	if pv.OK || pv.Errors["body"] == "" {
		t.Fatalf("empty body: %+v", pv)
	}
}

func TestRejectedEntryComesBackWithTheTypedText(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "1h")
	// too long: the text must come back in the form, nothing is saved
	long := strings.Repeat("a", 10001)
	code, _ := tw.jan.post("/dom/sprawy/1/wpisy", url.Values{"body": {long}, "kind": {"comment"}})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("too long: %d", code)
	}
	// close it, then write: rejected with 422 and the closed notice, the text is kept
	if code, _ := tw.jan.post("/dom/sprawy/1/status", url.Values{"status": {"closed"}, "cancel_pending": {"1"}}); code != http.StatusOK {
		t.Fatalf("close: %d", code)
	}
	code, _ = tw.jan.post("/dom/sprawy/1/wpisy", url.Values{"body": {"Moja ważna wiadomość"}, "kind": {"to_manager"}, "delay": {"now"}})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("closed: %d", code)
	}
	// scripts get the typed text back as JSON; the HTML page gets it as Data.Draft
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/dom/sprawy/1/wpisy", strings.NewReader(url.Values{"body": {"Moja ważna wiadomość"}, "kind": {"to_manager"}, "_csrf": {tw.jan.csrf()}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := tw.jan.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "Moja ważna wiadomość") || !strings.Contains(string(raw), "zamknięta") {
		t.Fatalf("json draft: %d %s", resp.StatusCode, raw)
	}
	// a comment never becomes a message to the manager, whatever delay was posted
	tw.jan.post("/dom/sprawy/1/status", url.Values{"status": {"open"}})
	before := len(entriesOf(t, e, tw, 1, "to_manager"))
	tw.jan.post("/dom/sprawy/1/wpisy", url.Values{"body": {"Zwykły komentarz"}, "kind": {"comment"}, "delay": {"now"}})
	if after := len(entriesOf(t, e, tw, 1, "to_manager")); after != before {
		t.Fatalf("a comment created a message to the manager: %d -> %d", before, after)
	}
}

func entriesOf(t *testing.T, e *env, tw town, issue int64, kind string) []store.Entry {
	t.Helper()
	i := tw.issue(issue)
	es, err := e.st.Entries(context.Background(), tw.tenant.ID, i.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []store.Entry
	for _, x := range es {
		if x.Kind == kind {
			out = append(out, x)
		}
	}
	return out
}

// --- B08 ------------------------------------------------------------------------------------------

func (e *env) registerOnly(slug, email, unit string) *browser {
	e.t.Helper()
	b := e.browser()
	code, body := b.post("/"+slug+"/rejestracja", url.Values{
		"email": {email}, "first_name": {"Ewa"}, "last_name": {"Nowak"}, "unit": {unit}, "role": {"owner"},
		"password": {"bardzo-dlugie-haslo"}, "consent": {"1"},
	})
	if code != http.StatusOK || !strings.Contains(body, "Sprawdź skrzynkę") {
		e.t.Fatalf("register: %d %s", code, body)
	}
	return b
}

// mailsTo returns the pending mail to an address, newest last.
func (e *env) mailsTo(to string) []store.OutMail {
	var out []store.OutMail
	for _, m := range e.outbox() {
		if m.To == to {
			out = append(out, m)
		}
	}
	return out
}

func TestResendVerificationDoesNotRevealAccountsAndIsLimited(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	e.registerOnly("dom", "ewa@example.com", "30")
	reply := func(email string) string {
		t.Helper()
		e.srv.limiter = newLimiter()
		code, body := e.browser().post("/weryfikacja/ponow", url.Values{"email": {email}})
		if code != http.StatusOK || !strings.Contains(body, "Sprawdź skrzynkę") {
			t.Fatalf("resend %s: %d", email, code)
		}
		return strings.ReplaceAll(body, email, "ADRES")
	}
	janMails := len(e.mailsTo(tw.email("jan")))
	// the same words for a waiting account, an unknown address and a verified one
	known := reply("ewa@example.com")
	unknown := reply("nikt@example.com")
	verified := reply(tw.email("jan")) // jan is already confirmed
	if known != unknown || known != verified {
		t.Fatal("the answer differs between an existing and an unknown account")
	}
	if n := len(e.mailsTo("ewa@example.com")); n != 2 { // registration + the new link
		t.Fatalf("mails to the waiting account: %d", n)
	}
	if n := len(e.mailsTo("nikt@example.com")); n != 0 {
		t.Fatal("mail to an unknown address")
	}
	if n := len(e.mailsTo(tw.email("jan"))); n != janMails {
		t.Fatalf("a verified account got mail: %d -> %d", janMails, n)
	}
	// the limit: three links per hour; the fourth request gets the same words and no mail
	reply("ewa@example.com")
	reply("ewa@example.com")
	reply("ewa@example.com")
	if n := len(e.mailsTo("ewa@example.com")); n != 4 { // registration + 3 links
		t.Fatalf("after the limit: %d mails", n)
	}
	// an hour later it works again
	e.advance(61 * time.Minute)
	reply("ewa@example.com")
	if n := len(e.mailsTo("ewa@example.com")); n != 5 {
		t.Fatalf("after the window: %d mails", n)
	}
}

func TestExpiredLinkLetsTheUserFinishWithoutPasswordReset(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	b := e.registerOnly("dom", "ewa@example.com", "30")
	old := linkRe.FindStringSubmatch(e.lastMailTo("ewa@example.com").Body)[1]
	e.advance(25 * time.Hour)
	if code, body := e.browser().get(old); code != http.StatusGone || !strings.Contains(body, "nie działa") {
		t.Fatalf("expired link: %d", code)
	}
	e.srv.limiter = newLimiter()
	if code, _ := e.browser().post("/weryfikacja/ponow", url.Values{"email": {"ewa@example.com"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	ms := e.mailsTo("ewa@example.com")
	fresh := linkRe.FindStringSubmatch(ms[len(ms)-1].Body)
	if fresh == nil || fresh[1] == old {
		t.Fatal("no new link")
	}
	if code, body := b.get(fresh[1]); code != http.StatusOK || !strings.Contains(body, "czeka na akceptację") {
		t.Fatalf("new link: %d", code)
	}
	// she can sign in with the password she chose, and the administrators hear about her only now
	if u, err := e.st.UserByEmail(context.Background(), "ewa@example.com"); err != nil || !u.Verified() {
		t.Fatalf("not verified: %+v %v", u, err)
	}
	found := false
	for _, m := range e.mailsTo("admin@dom.example.com") {
		found = found || strings.Contains(m.Subject, "Nowe konto do akceptacji")
	}
	if !found {
		t.Fatal("administrators were not told about the confirmed account")
	}
	_ = tw
}

func TestRegistrationIsAllOrNothing(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	ctx := context.Background()
	// a failure while saving the membership leaves no account behind
	_, err := e.st.RegisterAccount(ctx, store.Registration{
		User: store.User{Email: "polowa@example.com", FirstName: "P", LastName: "P", PasswordHash: "x"}, TenantID: tw.tenant.ID,
		Unit: "5", Role: "nie-ma-takiej", TokenHash: "h1", TokenTTL: time.Hour,
		Mail: store.OutMail{TenantID: tw.tenant.ID, To: "polowa@example.com", Subject: "s", Body: "b", MessageID: "<a@x>"},
	})
	if err == nil {
		t.Fatal("registration with an invalid role succeeded")
	}
	if _, err := e.st.UserByEmail(ctx, "polowa@example.com"); err == nil {
		t.Fatal("an account was left behind")
	}
	if n := len(e.mailsTo("polowa@example.com")); n != 0 {
		t.Fatal("a mail was left behind")
	}
	// success: account, membership, token and mail exist together
	if _, err := e.st.RegisterAccount(ctx, store.Registration{
		User: store.User{Email: "caly@example.com", FirstName: "C", LastName: "C", PasswordHash: "x"}, TenantID: tw.tenant.ID,
		Unit: "5", Role: "owner", TokenHash: "h2", TokenTTL: time.Hour,
		Mail: store.OutMail{TenantID: tw.tenant.ID, To: "caly@example.com", Subject: "s", Body: "b", MessageID: "<b@x>"},
	}); err != nil {
		t.Fatal(err)
	}
	u, _ := e.st.UserByEmail(ctx, "caly@example.com")
	if _, err := e.st.Membership(ctx, tw.tenant.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(e.mailsTo("caly@example.com")); n != 1 {
		t.Fatalf("mails: %d", n)
	}
	if uid, _, err := e.st.UseToken(ctx, "h2", "verify"); err != nil || uid != u.ID {
		t.Fatalf("token: %d %v", uid, err)
	}
	// the same address a second time
	_, err = e.st.RegisterAccount(ctx, store.Registration{
		User: store.User{Email: "CALY@example.com", FirstName: "C", LastName: "C", PasswordHash: "x"}, TenantID: tw.tenant.ID,
		Unit: "6", Role: "owner", TokenHash: "h3", TokenTTL: time.Hour, Mail: store.OutMail{To: "caly@example.com", Subject: "s", Body: "b", MessageID: "<c@x>"},
	})
	if !errors.Is(err, store.ErrEmailTaken) {
		t.Fatalf("duplicate: %v", err)
	}
}

func TestRejectedMemberCorrectsDataAndBlockStaysEffective(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	ctx := context.Background()
	ewa := e.registerAndVerify("dom", "ewa@example.com", "Ewa", "Nowak", "99")
	u, _ := e.st.UserByEmail(ctx, "ewa@example.com")
	m, _ := e.st.Membership(ctx, tw.tenant.ID, u.ID)
	post := func(b *browser, path string, f url.Values) int { c, _ := b.post(path, f); return c }
	if c, _ := tw.admin.post(fmt.Sprintf("/dom/admin/czlonkowie/%d", m.ID), url.Values{"decision": {"reject"}, "reason": {"Nie ma takiego lokalu"}, "confirm": {"1"}}); c != http.StatusOK {
		t.Fatal(c)
	}
	if got, _ := e.st.Membership(ctx, tw.tenant.ID, u.ID); got.Status != "rejected" || got.RejectReason == "" {
		t.Fatalf("not rejected: %+v", got)
	}
	// invalid correction: nothing changes, the typed values come back
	if c := post(ewa, "/dom/oczekiwanie/popraw", url.Values{"unit": {""}, "role": {"owner"}}); c != http.StatusUnprocessableEntity {
		t.Fatalf("invalid correction: %d", c)
	}
	if got, _ := e.st.Membership(ctx, tw.tenant.ID, u.ID); got.Status != "rejected" {
		t.Fatal("an invalid correction changed the status")
	}
	before := len(e.mailsTo("admin@dom.example.com"))
	if c := post(ewa, "/dom/oczekiwanie/popraw", url.Values{"unit": {"14"}, "role": {"resident"}}); c != http.StatusOK {
		t.Fatalf("correction: %d", c)
	}
	got, _ := e.st.Membership(ctx, tw.tenant.ID, u.ID)
	if got.Status != "pending" || got.Unit != "14" || got.Role != "resident" || got.RejectReason != "" {
		t.Fatalf("after correction: %+v", got)
	}
	if len(e.mailsTo("admin@dom.example.com")) != before+1 {
		t.Fatal("administrators were not told about the corrected request")
	}
	// the administrator blocks: the person cannot go back to pending by correcting the data
	tw.admin.post(fmt.Sprintf("/dom/admin/czlonkowie/%d", m.ID), url.Values{"decision": {"block"}, "confirm": {"1"}})
	if got, _ := e.st.Membership(ctx, tw.tenant.ID, u.ID); got.Status != "blocked" {
		t.Fatalf("not blocked: %+v", got)
	}
	if c := post(ewa, "/dom/oczekiwanie/popraw", url.Values{"unit": {"15"}, "role": {"owner"}}); c != http.StatusForbidden {
		t.Fatalf("blocked correction: %d", c)
	}
	if got, _ := e.st.Membership(ctx, tw.tenant.ID, u.ID); got.Status != "blocked" || got.Unit != "14" {
		t.Fatalf("the block was lifted or the data changed: %+v", got)
	}
	// a blocked person can still write to the administrators, three times a day
	for i := 0; i < 3; i++ {
		if c := post(ewa, "/dom/oczekiwanie/kontakt", url.Values{"message": {"Proszę o ponowne rozpatrzenie."}}); c != http.StatusOK {
			t.Fatalf("contact: %d", c)
		}
	}
	n := 0
	for _, m := range e.mailsTo("admin@dom.example.com") {
		if strings.Contains(m.Subject, "Wiadomość od mieszkańca") {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("messages to the administrator: %d", n)
	}
	post(ewa, "/dom/oczekiwanie/kontakt", url.Values{"message": {"Czwarta wiadomość."}})
	for _, m := range e.mailsTo("admin@dom.example.com") {
		if strings.Contains(m.Subject, "Wiadomość od mieszkańca") {
			n--
		}
	}
	if n != 0 {
		t.Fatal("the fourth message went through the limit")
	}
}

func TestPendingStageDescribesWhereTheRegistrationStands(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	ctx := context.Background()
	e.registerOnly("dom", "ewa@example.com", "30")
	u, _ := e.st.UserByEmail(ctx, "ewa@example.com")
	m, _ := e.st.Membership(ctx, tw.tenant.ID, u.ID)
	req := httptest.NewRequest(http.MethodGet, "/dom/oczekiwanie", nil)
	d := e.srv.pendingState(req, &u, &m, nil)
	if d.Stage != "verify_email" || !d.CanResend || !d.CanCorrect || d.Stages[1].State != "current" || d.Stages[0].State != "done" || d.Stages[2].State != "todo" {
		t.Fatalf("unverified: %+v", d)
	}
	_ = e.st.MarkVerified(ctx, u.ID)
	u, _ = e.st.UserByEmail(ctx, "ewa@example.com")
	d = e.srv.pendingState(req, &u, &m, nil)
	if d.Stage != "await_admin" || d.Stages[2].State != "current" || d.Stages[1].State != "done" {
		t.Fatalf("verified: %+v", d)
	}
	m.Status = "blocked"
	if d = e.srv.pendingState(req, &u, &m, nil); d.Stage != "blocked" || d.CanCorrect || !d.AdminContact {
		t.Fatalf("blocked: %+v", d)
	}
}

// --- B09 / B10 -----------------------------------------------------------------------------------

func (b *browser) request(method, path string, form url.Values, accept string) (int, []byte) {
	b.e.t.Helper()
	var body io.Reader
	if form != nil {
		form.Set("_csrf", b.csrf())
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, b.e.ts.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func (b *browser) getJSON(path string, out any) int {
	b.e.t.Helper()
	code, raw := b.request(http.MethodGet, path, nil, "application/json")
	if err := json.Unmarshal(raw, out); err != nil {
		b.e.t.Fatalf("GET %s: %d %s: %v", path, code, raw, err)
	}
	return code
}

func (b *browser) postJSON(path string, form url.Values, out any) int {
	b.e.t.Helper()
	code, raw := b.request(http.MethodPost, path, form, "application/json")
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			b.e.t.Fatalf("POST %s: %d %s: %v", path, code, raw, err)
		}
	}
	return code
}

func (tw town) membershipOf(name string) store.Membership {
	tw.e.t.Helper()
	u, err := tw.e.st.UserByEmail(context.Background(), tw.email(name))
	if err != nil {
		tw.e.t.Fatal(err)
	}
	m, err := tw.e.st.Membership(context.Background(), tw.tenant.ID, u.ID)
	if err != nil {
		tw.e.t.Fatal(err)
	}
	return m
}

func TestImportantAdminActionsNeedConfirmationAndAreLogged(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	ctx := context.Background()
	tw.newIssue(tw.marta, "Prywatna sprawa Marty o pleśni", "private", "1h")
	tw.newIssue(tw.marta, "Brama garażowa", "all", "1h")
	m := tw.membershipOf("marta")
	path := fmt.Sprintf("/dom/admin/czlonkowie/%d", m.ID)

	// the consequences are shown before anything happens
	var sk struct {
		Consequences         []string `json:"consequences"`
		Blocking             any      `json:"blocking"`
		RequiresConfirmation bool     `json:"requires_confirmation"`
	}
	if code := tw.admin.getJSON(path+"/skutki?decision=block", &sk); code != http.StatusOK || !sk.RequiresConfirmation || len(sk.Consequences) < 3 {
		t.Fatalf("consequences: %d %+v", code, sk)
	}
	all := strings.Join(sk.Consequences, "\n")
	if strings.Contains(strings.ToLower(all), "prywatn") || !strings.Contains(all, "Zaplanowane wiadomości do zarządcy (2)") {
		t.Fatalf("consequences miss the numbers: %s", all)
	}
	if strings.Contains(all, "pleśni") || strings.Contains(all, "Brama") {
		t.Fatal("consequences repeat private or issue text")
	}

	// without confirmation nothing changes (script and page alike)
	var conf struct {
		Error string `json:"error"`
	}
	if code := tw.admin.postJSON(path, url.Values{"decision": {"block"}}, &conf); code != http.StatusConflict || conf.Error != "confirm_required" {
		t.Fatalf("unconfirmed block: %d %+v", code, conf)
	}
	if code, body := tw.admin.post(path, url.Values{"decision": {"block"}}); code != http.StatusOK || !strings.Contains(body, "Panel administratora") {
		t.Fatalf("unconfirmed block page: %d", code)
	}
	if got := tw.membershipOf("marta"); got.Status != "approved" {
		t.Fatalf("an unconfirmed block changed the status: %s", got.Status)
	}
	if code, _ := tw.marta.get("/dom/"); code != http.StatusOK {
		t.Fatal("marta lost access without confirmation")
	}

	// confirmed
	if code := tw.admin.postJSON(path, url.Values{"decision": {"block"}, "confirm": {"1"}}, nil); code != http.StatusOK {
		t.Fatalf("confirmed block: %d", code)
	}
	if got := tw.membershipOf("marta"); got.Status != "blocked" {
		t.Fatalf("not blocked: %s", got.Status)
	}
	if _, body := tw.marta.get("/dom/sprawy/2"); strings.Contains(body, "Brama garażowa") || !strings.Contains(body, "zablokowane") {
		t.Fatal("blocked member still reads issues")
	}
	// "approve" must not quietly undo a block; unblock is explicit and confirmed
	if code := tw.admin.postJSON(path, url.Values{"decision": {"approve"}}, nil); code != http.StatusConflict {
		t.Fatalf("approve of a blocked member: %d", code)
	}
	if got := tw.membershipOf("marta"); got.Status != "blocked" {
		t.Fatal("approve lifted the block")
	}
	if code := tw.admin.postJSON(path, url.Values{"decision": {"unblock"}}, nil); code != http.StatusConflict {
		t.Fatalf("unblock without confirmation: %d", code)
	}
	if code := tw.admin.postJSON(path, url.Values{"decision": {"unblock"}, "confirm": {"1"}}, nil); code != http.StatusOK {
		t.Fatalf("unblock: %d", code)
	}
	if got := tw.membershipOf("marta"); got.Status != "approved" {
		t.Fatal("not unblocked")
	}

	// the log names who, when and what; it never carries the content of private correspondence
	var lg struct {
		Entries []struct {
			Actor, Action, Target, Detail string
			At                            string
		} `json:"entries"`
		Total int `json:"total"`
	}
	if code := tw.admin.getJSON("/dom/admin/dziennik", &lg); code != http.StatusOK || lg.Total < 4 {
		t.Fatalf("log: %d %+v", code, lg)
	}
	var actions []string
	for _, x := range lg.Entries {
		actions = append(actions, x.Action)
		if x.Actor == "" || x.At == "" {
			t.Fatalf("a log line without actor or time: %+v", x)
		}
		if strings.Contains(x.Detail+x.Target+x.Actor, "pleśni") || strings.Contains(x.Detail, "Treść zgłoszenia") {
			t.Fatalf("private text in the log: %+v", x)
		}
	}
	if strings.Join(actions, ",") != "unblock,block,approve,approve,approve" && !strings.HasPrefix(strings.Join(actions, ","), "unblock,block") {
		t.Fatalf("log order: %v", actions)
	}
	// only the community's administrators read it
	if code, _ := tw.jan.get("/dom/admin/dziennik"); code != http.StatusForbidden {
		t.Fatalf("a resident reads the log: %d", code)
	}
	// filter by action
	if code := tw.admin.getJSON("/dom/admin/dziennik?akcja=block", &lg); code != http.StatusOK || lg.Total != 1 {
		t.Fatalf("filtered log: %d %+v", code, lg)
	}
	_ = ctx
}

func TestChangeMemberUnitIsSafeAndExplained(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	ctx := context.Background()
	tw.newIssue(tw.jan, "Brama garażowa", "all", "1h")
	// marta (flat 15) says it concerns her; piotr lives in 27
	tw.marta.post("/dom/sprawy/1/popieram", url.Values{})
	m := tw.membershipOf("marta")
	path := fmt.Sprintf("/dom/admin/czlonkowie/%d", m.ID)
	cnt := func() store.Counts {
		c, err := e.st.MessageCounts(ctx, tw.tenant.ID, tw.issue(1).ID, tw.message(1, 0).ID, tw.message(1, 0).AuthorID)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := cnt(); c.Affected != 2 {
		t.Fatalf("before: %+v", c)
	}
	// moving marta into jan's flat 12: the same flat counts once
	var sk struct{ Consequences []string }
	tw.admin.getJSON(path+"/skutki?decision=change_member&unit=12&role=owner", &sk)
	joined := strings.Join(sk.Consequences, "\n")
	if !strings.Contains(joined, "Lokal 15 → 12") || !strings.Contains(joined, "inni zatwierdzeni mieszkańcy") || !strings.Contains(joined, "już jest policzony") {
		t.Fatalf("consequences: %s", joined)
	}
	// invalid data
	if code := tw.admin.postJSON(path, url.Values{"decision": {"change_member"}, "unit": {strings.Repeat("9", 30)}, "role": {"owner"}, "confirm": {"1"}}, nil); code != http.StatusConflict {
		t.Fatalf("invalid unit accepted: %d", code)
	}
	if code := tw.admin.postJSON(path, url.Values{"decision": {"change_member"}, "unit": {"12"}, "role": {"wlasciciel"}, "confirm": {"1"}}, nil); code != http.StatusConflict {
		t.Fatalf("invalid role accepted: %d", code)
	}
	// unconfirmed: nothing
	if code := tw.admin.postJSON(path, url.Values{"decision": {"change_member"}, "unit": {"12"}, "role": {"owner"}}, nil); code != http.StatusConflict {
		t.Fatalf("unconfirmed change: %d", code)
	}
	if got := tw.membershipOf("marta"); got.Unit != "15" {
		t.Fatal("an unconfirmed change was applied")
	}
	before := len(e.mailsTo(tw.email("marta")))
	if code := tw.admin.postJSON(path, url.Values{"decision": {"change_member"}, "unit": {"12"}, "role": {"owner"}, "confirm": {"1"}}, nil); code != http.StatusOK {
		t.Fatalf("change: %d", code)
	}
	if got := tw.membershipOf("marta"); got.Unit != "12" || got.Role != "owner" || got.Status != "approved" {
		t.Fatalf("after the change: %+v", got)
	}
	if c := cnt(); c.Affected != 1 {
		t.Fatalf("flats after the move: %+v (the same flat must count once)", c)
	}
	if len(e.mailsTo(tw.email("marta"))) != before+1 {
		t.Fatal("the person was not told about the change")
	}
	var lg struct {
		Entries []struct{ Action, Detail, Target string }
	}
	tw.admin.getJSON("/dom/admin/dziennik?akcja=change_member", &lg)
	if len(lg.Entries) != 1 || !strings.Contains(lg.Entries[0].Detail, "lokal 15 → 12") || !strings.Contains(lg.Entries[0].Detail, "rola both → owner") {
		t.Fatalf("log: %+v", lg)
	}
	// a resident cannot do it
	if code, _ := tw.jan.post(path, url.Values{"decision": {"change_member"}, "unit": {"1"}, "role": {"owner"}, "confirm": {"1"}}); code != http.StatusForbidden {
		t.Fatalf("a resident changed a flat: %d", code)
	}
}

func TestTheLastAdministratorCannotBeRemovedWithoutReplacement(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	ctx := context.Background()
	admin, _ := e.st.UserByEmail(ctx, "admin@dom.example.com")
	jan, _ := e.st.UserByEmail(ctx, tw.email("jan"))
	resident := store.User{ID: jan.ID, FirstName: "Jan", LastName: "Test"}

	if err := e.st.ChangeAdmin(ctx, tw.tenant.ID, admin.ID, false, resident); !errors.Is(err, store.ErrLastAdmin) {
		t.Fatalf("the last admin was removed: %v", err)
	}
	am, _ := e.st.Membership(ctx, tw.tenant.ID, admin.ID)
	if _, err := e.st.DecideMember(ctx, tw.tenant.ID, am.ID, resident, "blocked", ""); !errors.Is(err, store.ErrLastAdmin) {
		t.Fatalf("the last admin was blocked: %v", err)
	}
	if _, err := e.st.DecideMember(ctx, tw.tenant.ID, am.ID, resident, "rejected", ""); !errors.Is(err, store.ErrLastAdmin) {
		t.Fatalf("the last admin was rejected: %v", err)
	}
	// a replacement exists: now one of them can go
	if err := e.st.ChangeAdmin(ctx, tw.tenant.ID, jan.ID, true, admin); err != nil {
		t.Fatal(err)
	}
	// two administrators removing each other at the same moment: exactly one succeeds
	var wg sync.WaitGroup
	results := make([]error, 2)
	pairs := [2][2]store.User{{admin, jan}, {jan, admin}}
	for i, p := range pairs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = e.st.ChangeAdmin(ctx, tw.tenant.ID, p[1].ID, false, p[0])
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
		} else if !errors.Is(err, store.ErrLastAdmin) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d of two concurrent removals succeeded: %v", ok, results)
	}
	if n, _ := e.st.AdminsOf(ctx, tw.tenant.ID); len(n) != 1 {
		t.Fatalf("administrators left: %d", len(n))
	}
	// a superadministrator is a replacement in itself
	super := store.User{ID: 0, IsSuperadmin: true, FirstName: "Boss"}
	left, _ := e.st.AdminsOf(ctx, tw.tenant.ID)
	if err := e.st.ChangeAdmin(ctx, tw.tenant.ID, left[0].ID, false, super); err != nil {
		t.Fatalf("superadmin was refused: %v", err)
	}
}

func TestMemberSearchFilterAndPaging(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	ctx := context.Background()
	for i := 1; i <= 40; i++ {
		u, err := e.st.CreateUser(ctx, store.User{Email: fmt.Sprintf("os%02d@example.com", i), FirstName: fmt.Sprintf("Osoba%02d", i), LastName: "Testowa", PasswordHash: "x"})
		if err != nil {
			t.Fatal(err)
		}
		if i%3 != 0 {
			_ = e.st.MarkVerified(ctx, u.ID)
		}
		m, _ := e.st.CreateMembership(ctx, tw.tenant.ID, u.ID, fmt.Sprint(100+i), "owner")
		if i%4 == 0 {
			_, _ = e.st.DecideMember(ctx, tw.tenant.ID, m.ID, store.User{}, "approved", "")
		}
	}
	var out struct {
		Members []struct {
			ID            int64  `json:"id"`
			Name          string `json:"name"`
			Status        string `json:"status"`
			Unit          string `json:"unit"`
			EmailVerified bool   `json:"email_verified"`
		} `json:"members"`
		Total, Page, Pages int
	}
	get := func(q string) {
		t.Helper()
		out.Members = nil
		if code := tw.admin.getJSON("/dom/admin/czlonkowie"+q, &out); code != http.StatusOK {
			t.Fatalf("%s: %d", q, code)
		}
	}
	get("")
	if out.Total != 44 || out.Pages != 2 || len(out.Members) != 25 { // 40 + jan, marta, piotr + admin
		t.Fatalf("all: total %d pages %d len %d", out.Total, out.Pages, len(out.Members))
	}
	get("?q=Osoba07")
	if out.Total != 1 || out.Members[0].Name != "Osoba07 Testowa" {
		t.Fatalf("by name: %+v", out)
	}
	get("?q=os12@")
	if out.Total != 1 {
		t.Fatalf("by e-mail: %d", out.Total)
	}
	get("?q=130")
	if out.Total != 1 || out.Members[0].Unit != "130" {
		t.Fatalf("by flat: %+v", out)
	}
	get("?status=pending")
	if out.Total != 40-10 { // 10 of the 40 were approved (every 4th)
		t.Fatalf("pending: %d", out.Total)
	}
	unverified := 0
	for _, m := range out.Members {
		if !m.EmailVerified {
			unverified++
		}
	}
	if unverified == 0 {
		t.Fatal("the list does not say who has not confirmed the address")
	}
	get("?status=approved&admin=1")
	if out.Total != 1 {
		t.Fatalf("admins: %d", out.Total)
	}
	get("?page=2&sort=unit")
	if out.Page != 2 || len(out.Members) != 44-25 {
		t.Fatalf("page 2: %d %d", out.Page, len(out.Members))
	}
	get("?q=%25") // wildcard characters are literal
	if out.Total != 0 {
		t.Fatalf("percent matched %d", out.Total)
	}
	if code, _ := tw.jan.get("/dom/admin/czlonkowie"); code != http.StatusForbidden {
		t.Fatalf("a resident lists the members: %d", code)
	}
}

func TestQueueViewControlledRetryAndPrivacy(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	e.transport.err = func(string) error { return sendErr(store.Permanent, "550 no such user") }
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	tw.newIssue(tw.marta, "Prywatna sprawa o pleśni", "private", "now")
	e.flush()
	e.flush()

	var q struct {
		Failed int `json:"failed"`
		Hidden int `json:"hidden"`
		Items  []struct {
			EntryID     int64  `json:"entry_id"`
			IssueNumber int64  `json:"issue_number"`
			Title       string `json:"title"`
			State       string `json:"state"`
			CanRetry    bool   `json:"can_retry"`
			Label       string `json:"failure_label"`
		}
	}
	if code := tw.admin.getJSON("/dom/admin/kolejka", &q); code != http.StatusOK || q.Failed != 2 || q.Hidden != 1 || len(q.Items) != 1 {
		t.Fatalf("queue: %d %+v", code, q)
	}
	for _, it := range q.Items {
		if it.State != "failed" || !it.CanRetry || it.Label == "" {
			t.Fatalf("item: %+v", it)
		}
		if it.IssueNumber == 2 {
			t.Fatalf("a private issue of somebody else in the queue: %+v", it)
		}
	}
	// the administrator cannot touch the private message, not even to mark it delivered
	var private int64
	if err := e.st.DB.QueryRow(`SELECT e.id FROM entries e JOIN issues i ON i.id = e.issue_id WHERE i.visibility = 'private'`).Scan(&private); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"mark_sent", "resend"} {
		if code, _ := tw.admin.post(fmt.Sprintf("/dom/admin/kolejka/%d/ponow", private), url.Values{"action": {action}, "confirm": {"1"}}); code != http.StatusNotFound {
			t.Fatalf("%s on a private message by an administrator: %d", action, code)
		}
	}
	if code, _ := tw.jan.get("/dom/admin/kolejka"); code != http.StatusForbidden {
		t.Fatalf("a resident reads the queue: %d", code)
	}

	// repair the manager's address, then retry from the queue
	e.transport.err = nil
	first := q.Items[0].EntryID
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if code := tw.admin.postJSON(fmt.Sprintf("/dom/admin/kolejka/%d/ponow", first), url.Values{"action": {"resend"}}, &res); code != http.StatusOK || !res.OK {
		t.Fatalf("retry: %d %+v", code, res)
	}
	e.flush()
	e.flush()
	tw.admin.getJSON("/dom/admin/kolejka", &q)
	if q.Failed != 1 {
		t.Fatalf("after the retry: %+v", q)
	}
	// repeated retry of a message that is no longer failed does nothing
	if code := tw.admin.postJSON(fmt.Sprintf("/dom/admin/kolejka/%d/ponow", first), url.Values{"action": {"resend"}}, &res); code != http.StatusConflict || res.Error != "not_failed" {
		t.Fatalf("second retry: %d %+v", code, res)
	}
	if e.transport.accepted("zarzad@example.com") != 1 {
		t.Fatalf("accepted %d", e.transport.accepted("zarzad@example.com"))
	}
	// a message of another community cannot be reached through this one
	tw2 := e.town("dom2", "zarzad2@example.com", "", "admin2@dom2.example.com")
	if code := tw2.admin.postJSON(fmt.Sprintf("/dom2/admin/kolejka/%d/ponow", first), url.Values{"action": {"resend"}}, nil); code != http.StatusNotFound {
		t.Fatalf("cross-community retry: %d", code)
	}
	// logged without text
	var lg struct {
		Entries []struct{ Action, Detail string }
	}
	tw.admin.getJSON("/dom/admin/dziennik?akcja=retry_mail", &lg)
	if len(lg.Entries) != 1 || strings.Contains(lg.Entries[0].Detail, "pleśni") || !strings.Contains(lg.Entries[0].Detail, "sprawa #") {
		t.Fatalf("retry log: %+v", lg)
	}
}

func TestReadinessReportsWhatIsMissingWithoutSecrets(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "", "", "admin@dom.example.com")
	code, raw := tw.admin.request(http.MethodGet, "/dom/admin/gotowosc", nil, "application/json")
	if code != http.StatusOK {
		t.Fatal(code)
	}
	if strings.Contains(string(raw), webhookSecret) {
		t.Fatal("the secret is in the readiness report")
	}
	var rd readiness
	if err := json.Unmarshal(raw, &rd); err != nil {
		t.Fatal(err)
	}
	by := map[string]readyCheck{}
	for _, c := range rd.Checks {
		by[c.Key] = c
	}
	if rd.Ready || by["smtp"].OK || by["manager"].OK || by["manager"].Hint == "" || !by["webhook_secret"].OK || by["last_send"].OK || by["admin_count"].OK {
		t.Fatalf("report: %+v", rd)
	}
	// with an address the manager check passes
	if code, _ := tw.admin.post("/dom/admin/ustawienia", url.Values{"name": {"Dom"}, "managers": {"zarzad@example.com"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	tw.admin.getJSON("/dom/admin/gotowosc", &rd)
	for _, c := range rd.Checks {
		if c.Key == "manager" && !c.OK {
			t.Fatalf("manager check: %+v", c)
		}
	}
	if code, _ := tw.jan.get("/dom/admin/gotowosc"); code != http.StatusForbidden {
		t.Fatal(code)
	}
}

func TestBlockPreviewDoesNotRevealPrivateIssues(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "1h")
	tw.newIssue(tw.jan, "Sprawa wstydliwa", "private", "1h")
	jan := mustUser(t, e, tw.janEmail)
	mem, _ := e.st.Membership(context.Background(), tw.tenant.ID, jan.ID)
	for _, decision := range []string{"block", "unblock"} {
		code, body := tw.admin.get(fmt.Sprintf("/dom/admin/czlonkowie/%d/skutki?decision=%s", mem.ID, decision))
		if code != http.StatusOK || strings.Contains(strings.ToLower(body), "prywatn") {
			t.Fatalf("%s preview: %d %s", decision, code, body)
		}
	}
}

// getRaw is GET with Accept: application/json, returning the body as text.
func (b *browser) getRaw(path string) (int, string) {
	b.e.t.Helper()
	code, raw := b.request(http.MethodGet, path, nil, "application/json")
	return code, string(raw)
}

func (b *browser) getAs(path, accept string) (int, string) {
	b.e.t.Helper()
	code, raw := b.request(http.MethodGet, path, nil, accept)
	return code, string(raw)
}
