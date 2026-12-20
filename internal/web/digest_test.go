package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

func (e *env) mailsOfKind(addr, kind string) []store.OutMail {
	e.t.Helper()
	rows, err := e.st.DB.Query(`SELECT subject, body, kind, priority FROM outbox WHERE to_addr = ? AND kind = ? ORDER BY id`, addr, kind)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []store.OutMail
	for rows.Next() {
		var m store.OutMail
		_ = rows.Scan(&m.Subject, &m.Body, &m.Kind, &m.Priority)
		out = append(out, m)
	}
	return out
}

func memberPrefs(extra url.Values) url.Values {
	v := url.Values{"follow_new": {"1"}, "email_reply": {"1"}, "email_new": {"1"}, "email_comment": {"1"}, "email_status": {"1"}, "notify_scheduled": {"1"}, "notify_sent": {"1"}}
	for k, x := range extra {
		v[k] = x
	}
	return v
}

func TestDailyDigestIsOneDeduplicatedMessageAndImmediateMailIsSkipped(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	ctx := context.Background()
	marta := tw.email("marta")
	if code, _ := tw.marta.post("/dom/ustawienia", memberPrefs(url.Values{"digest": {"daily"}, "digest_hour": {"9"}})); code != http.StatusOK {
		t.Fatal(code)
	}
	if code, _ := tw.marta.post("/dom/ustawienia", url.Values{"digest": {"co-godzine"}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("bad mode: %d", code)
	}
	if code, _ := tw.marta.post("/dom/ustawienia", memberPrefs(url.Values{"digest": {"daily"}, "digest_hour": {"3"}})); code != http.StatusUnprocessableEntity {
		t.Fatalf("bad hour: %d", code)
	}
	m, _ := e.st.Membership(ctx, tw.tenant.ID, mustUser(t, e, marta).ID)
	if m.Digest != "daily" || m.DigestHour != 9 {
		t.Fatalf("prefs: %+v", m)
	}
	// jan keeps immediate mail
	tw.jan.post("/dom/ustawienia", memberPrefs(nil))

	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	tw.newIssue(tw.jan, "Winda", "all", "now")
	e.flush()
	tw.piotr.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"comment"}, "body": {"U mnie też stoi."}})
	tw.piotr.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"comment"}, "body": {"Drugi komentarz."}})
	e.managerReply("Re: [Dom #1] Brama garażowa", "Serwis w piątek.", "d1")
	e.srv.ProcessJobs(ctx)
	tw.jan.post("/dom/sprawy/1/status", url.Values{"status": {"in_progress"}, "declared_on": {"2999-01-01"}})

	// nothing is mailed to Marta at once for those events, the bell still works
	if n := len(e.mailsOfKind(marta, "notice")); n != 0 {
		t.Fatalf("immediate mails to a digest subscriber: %d", n)
	}
	if e.notices(marta, "comment") != 2 {
		t.Fatal("in-app notifications are missing")
	}
	if n := len(e.mailsOfKind(tw.janEmail, "notice")); n == 0 {
		t.Fatal("a member without the digest lost immediate mail")
	}

	// before the digest hour nothing happens; at 9:00 one message
	e.srv.ProcessDigests(ctx, at("2027-03-02", 8))
	if n := len(e.mailsOfKind(marta, "digest")); n != 0 {
		t.Fatalf("digest before its hour: %d", n)
	}
	e.srv.ProcessDigests(ctx, at("2027-03-02", 9))
	e.srv.ProcessDigests(ctx, at("2027-03-02", 14))
	got := e.mailsOfKind(marta, "digest")
	if len(got) != 1 {
		t.Fatalf("digests: %d", len(got))
	}
	d := got[0]
	if d.Priority != store.PrioDigest || !strings.Contains(d.Subject, "Skrót dnia") {
		t.Fatalf("digest: %+v", d)
	}
	// one section per issue, each event once, in issue order
	if strings.Count(d.Body, "\n#1 Brama garażowa\n") != 1 || strings.Count(d.Body, "\n#2 Winda\n") != 1 || strings.Index(d.Body, "\n#1 ") > strings.Index(d.Body, "\n#2 ") {
		t.Fatalf("body:\n%s", d.Body)
	}
	if strings.Count(d.Body, "Zarządca odpowiedział") != 1 || !strings.Contains(d.Body, "skomentował(a) sprawę #1 Brama garażowa (×2)") {
		t.Fatalf("events:\n%s", d.Body)
	}
	// a second window the same day waits: one message per day
	tw.piotr.post("/dom/sprawy/2/wpisy", url.Values{"kind": {"comment"}, "body": {"Winda nadal nie jeździ."}})
	e.srv.ProcessDigests(ctx, at("2027-03-02", 18))
	if n := len(e.mailsOfKind(marta, "digest")); n != 1 {
		t.Fatalf("second digest the same day: %d", n)
	}
	e.srv.ProcessDigests(ctx, at("2027-03-03", 9))
	got = e.mailsOfKind(marta, "digest")
	if len(got) != 2 || !strings.Contains(got[1].Body, "#2 Winda") || strings.Contains(got[1].Body, "#1 Brama") {
		t.Fatalf("next day: %d %v", len(got), got)
	}
	// preview: sample when nothing waits
	var pv struct {
		Mode, Sample any
		Preview      struct{ Body string }
	}
	if code := tw.marta.getJSON("/dom/ustawienia/skrot", &pv); code != http.StatusOK || pv.Sample != true || !strings.Contains(pv.Preview.Body, "przykład") {
		t.Fatalf("preview: %d %+v", code, pv)
	}
}

func mustUser(t *testing.T, e *env, email string) store.User {
	t.Helper()
	u, err := e.st.UserByEmail(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestDigestExcludesWhatThePersonMayNotSeeAnymore(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	ctx := context.Background()
	tw.marta.post("/dom/ustawienia", memberPrefs(url.Values{"digest": {"daily"}}))
	tw.piotr.post("/dom/ustawienia", memberPrefs(url.Values{"digest": {"daily"}}))
	tw.newIssue(tw.jan, "Wspólna sprawa", "all", "1h")
	tw.newIssue(tw.jan, "Prywatna sprawa Jana", "private", "1h")
	// Marta follows the private issue by mistake in the store: its events must still not reach her
	pid := tw.issue(2).ID
	mu := mustUser(t, e, tw.email("marta"))
	if _, err := e.st.AddDigestItem(ctx, tw.tenant.ID, mu.ID, pid, "comment", "Ktoś skomentował sprawę #2 Prywatna sprawa Jana", "k-private"); err != nil {
		t.Fatal(err)
	}
	// Piotr loses access after events were collected
	pu := mustUser(t, e, tw.email("piotr"))
	tw.jan.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"comment"}, "body": {"Dopisek do wspólnej sprawy."}})
	if n := len(mustItems(t, e, tw.tenant.ID, pu.ID)); n == 0 {
		t.Fatal("no digest items were collected for Piotr")
	}
	mem, _ := e.st.Membership(ctx, tw.tenant.ID, pu.ID)
	if _, err := e.st.DecideMember(ctx, tw.tenant.ID, mem.ID, store.User{}, "blocked", ""); err != nil {
		t.Fatal(err)
	}
	if n := len(mustItems(t, e, tw.tenant.ID, pu.ID)); n != 0 {
		t.Fatalf("items of a blocked member: %d", n)
	}
	e.srv.ProcessDigests(ctx, at("2027-03-02", 10))
	if n := len(e.mailsOfKind(tw.email("piotr"), "digest")); n != 0 {
		t.Fatal("a blocked member got a digest")
	}
	got := e.mailsOfKind(tw.email("marta"), "digest")
	if len(got) != 1 {
		t.Fatalf("marta's digest: %d", len(got))
	}
	if strings.Contains(got[0].Body, "Prywatna") || strings.Contains(got[0].Body, "#2") {
		t.Fatalf("a private issue of somebody else leaked:\n%s", got[0].Body)
	}
	if !strings.Contains(got[0].Body, "#1 Wspólna sprawa") {
		t.Fatalf("the visible issue is missing:\n%s", got[0].Body)
	}
	if n := len(mustItems(t, e, tw.tenant.ID, mu.ID)); n != 0 {
		t.Fatalf("items left after the digest: %d", n)
	}
}

func mustItems(t *testing.T, e *env, tenantID, userID int64) []store.DigestItem {
	t.Helper()
	items, err := e.st.DigestItems(context.Background(), tenantID, userID)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestAccountMailGoesBeforeADigestBacklog(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		_, err := e.st.EnqueueNew(ctx, store.OutMail{To: "a@example.com", Subject: "skrót", Body: "x", Kind: "digest", Priority: store.PrioDigest, DedupeKey: "d" + itoa(i), MessageID: "<d" + itoa(i) + "@x>"})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.EnqueueNew(ctx, store.OutMail{To: "b@example.com", Subject: "Reset hasła", Body: "x", Kind: "system", Priority: store.PrioAccount, MessageID: "<r@x>"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.EnqueueNew(ctx, store.OutMail{To: "c@example.com", Subject: "powiadomienie", Body: "x", Kind: "notice", Priority: store.PrioNotice, MessageID: "<n@x>"}); err != nil {
		t.Fatal(err)
	}
	claimed, err := e.st.ClaimMail(ctx, 2)
	if err != nil || len(claimed) != 2 || claimed[0].Subject != "Reset hasła" || claimed[1].Subject != "powiadomienie" {
		t.Fatalf("claim order: %+v %v", claimed, err)
	}
}

func TestHistoricalNotificationsOfPrivateIssuesAreHiddenFromOthers(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Wilgoć w piwnicy lokalu 12", "private", "1h")
	adm := mustUser(t, e, tw.adminEmail)
	issue := tw.issue(1)
	// an old row, as written before the rule: the administrator was told about somebody's private issue
	if _, err := e.st.DB.Exec(`INSERT INTO notifications (tenant_id, user_id, issue_id, kind, text, created_at) VALUES (?, ?, ?, 'new', 'HISTORYCZNE PRYWATNE POWIADOMIENIE #1', ?)`,
		tw.tenant.ID, adm.ID, issue.ID, store.Format(time.Now())); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.st.UnreadCount(context.Background(), tw.tenant.ID, adm.ID); n != 0 {
		t.Fatalf("unread count includes a private issue of somebody else: %d", n)
	}
	if code, body := tw.admin.get("/dom/powiadomienia"); code != http.StatusOK || strings.Contains(body, "HISTORYCZNE") {
		t.Fatalf("notifications page: %d", code)
	}
	// the author still sees their own
	jan := mustUser(t, e, tw.janEmail)
	_, _ = e.st.DB.Exec(`INSERT INTO notifications (tenant_id, user_id, issue_id, kind, text, created_at) VALUES (?, ?, ?, 'reply', 'Odpowiedź w Twojej sprawie', ?)`, tw.tenant.ID, jan.ID, issue.ID, store.Format(time.Now()))
	ns, _ := e.st.Notifications(context.Background(), tw.tenant.ID, mustUser(t, e, tw.janEmail).ID)
	if len(ns) == 0 {
		t.Fatal("the author lost notifications about their own private issue")
	}
}
