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
	if c, _ := tw.admin.post(fmt.Sprintf("/dom/admin/czlonkowie/%d", m.ID), url.Values{"decision": {"reject"}, "reason": {"Nie ma takiego lokalu"}}); c != http.StatusOK {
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
