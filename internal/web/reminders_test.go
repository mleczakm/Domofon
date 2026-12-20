package web

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
	"github.com/mleczakm/domofon/internal/workday"
)

var warsawLoc = workday.Warsaw

// clock fixes the time of the server; a month of sessions fits around it.
func (e *env) clock(t time.Time) { e.st.Now = func() time.Time { return t.UTC() } }

func at(day string, hour int) time.Time {
	d, _ := time.ParseInLocation("2006-01-02", day, warsawLoc)
	return d.Add(time.Duration(hour) * time.Hour)
}

type remStatus struct {
	Waiting        bool   `json:"waiting"`
	Days           int    `json:"days"`
	Level          int    `json:"level"`
	CanNudge       bool   `json:"can_nudge"`
	NudgeReason    string `json:"nudge_reason"`
	CanEscalate    bool   `json:"can_escalate"`
	EscalateReason string `json:"escalate_reason"`
	Events         []struct {
		Threshold int    `json:"threshold"`
		Outcome   string `json:"outcome"`
	} `json:"events"`
}

func (tw town) rem(b *browser, n int) remStatus {
	tw.e.t.Helper()
	var st remStatus
	if code := b.getJSON("/"+tw.slug+"/sprawy/"+itoa(n)+"/przypomnienia", &st); code != http.StatusOK {
		tw.e.t.Fatalf("reminders: %d", code)
	}
	return st
}

func itoa(n int) string { return strconv.Itoa(n) }

func (e *env) reminderNotices(email string) []string {
	e.t.Helper()
	u, _ := e.st.UserByEmail(context.Background(), email)
	rows, err := e.st.DB.Query(`SELECT text FROM notifications WHERE user_id = ? AND kind = 'reminder' ORDER BY id`, u.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func TestRemindersFollowWorkingDaysAndFireOncePerThreshold(t *testing.T) {
	e := newEnv(t)
	e.clock(at("2027-03-01", 9)) // Monday
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	ctx := context.Background()
	// small thresholds so that the whole story fits in the lifetime of a session
	tn := tw.tenant
	tn.ReminderDays = "2,4,6,8"
	if err := e.st.UpdateTenantSettings(ctx, tn); err != nil {
		t.Fatal(err)
	}
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush() // sent Monday 09:00
	if tw.rem(tw.jan, 1).Days != 0 {
		t.Fatal("days right after sending")
	}

	// Tuesday: 1 working day, nothing yet
	e.clock(at("2027-03-02", 10))
	e.srv.ProcessReminders(ctx)
	if n := len(e.reminderNotices(tw.janEmail)); n != 0 {
		t.Fatalf("too early: %d", n)
	}
	// Wednesday 07:00: the second working day, but reminders go out from 8:00
	e.clock(at("2027-03-03", 7))
	e.srv.ProcessReminders(ctx)
	if n := len(e.reminderNotices(tw.janEmail)); n != 0 {
		t.Fatalf("before 8:00: %d", n)
	}
	e.clock(at("2027-03-03", 9))
	e.srv.ProcessReminders(ctx)
	e.srv.ProcessReminders(ctx) // asking again changes nothing
	if got := e.reminderNotices(tw.janEmail); len(got) != 1 || !strings.Contains(got[0], "2 dni robocze") {
		t.Fatalf("badge notice: %v", got)
	}
	st := tw.rem(tw.jan, 1)
	if st.Days != 2 || st.Level != 1 || st.CanNudge || st.NudgeReason != "not_due" {
		t.Fatalf("status at 2 days: %+v", st)
	}
	if got := tw.issue(1); got.Status != "waiting" {
		t.Fatal(got.Status)
	}
	if code, _ := tw.jan.get("/dom/"); code != http.StatusOK {
		t.Fatal(code)
	}
	page, _ := e.st.IssuePage(ctx, tw.tenant.ID, store.IssueFilter{Tab: "open", Viewer: 0})
	if len(page.Issues) != 1 || page.Issues[0].WaitingDays != 2 || page.Issues[0].WaitingLevel != 1 {
		t.Fatalf("badge data in the list: %+v", page.Issues)
	}

	// Friday (4 days): nudge proposed; the weekend does not count
	e.clock(at("2027-03-05", 9))
	e.srv.ProcessReminders(ctx)
	got := e.reminderNotices(tw.janEmail)
	if len(got) != 2 || !strings.Contains(got[1], "ponaglenie") {
		t.Fatalf("nudge notice: %v", got)
	}
	if n := len(e.reminderNotices(tw.adminEmail)); n != 0 {
		t.Fatalf("the administration is not told yet: %d", n)
	}
	e.clock(at("2027-03-07", 12)) // Sunday
	e.srv.ProcessReminders(ctx)
	if st := tw.rem(tw.jan, 1); st.Days != 4 {
		t.Fatalf("weekend counted: %+v", st)
	}

	// a neighbour cannot nudge; the author can: preview first, then confirm
	if code, out := tw.status2(tw.marta, "ponaglenie", 1, url.Values{}); code != http.StatusForbidden {
		t.Fatalf("neighbour nudge: %d %v", code, out)
	}
	sentBefore := len(e.transport.msgs)
	code, out := tw.status2(tw.jan, "ponaglenie/podglad", 1, url.Values{"note": {"Brama stoi otwarta od tygodnia."}})
	if code != http.StatusOK || out["error"] != "confirm_required" {
		t.Fatalf("nudge preview: %d %v", code, out)
	}
	pv := out["preview"].(map[string]any)
	if !strings.Contains(pv["body"].(string), "4 dni roboczych") || !strings.Contains(pv["body"].(string), "Brama stoi otwarta") {
		t.Fatalf("preview body: %v", pv["body"])
	}
	if code, out := tw.status2(tw.jan, "ponaglenie", 1, url.Values{}); code != http.StatusOK || out["error"] != "confirm_required" {
		t.Fatalf("nudge without confirm: %d %v", code, out)
	}
	if len(e.transport.msgs) != sentBefore || e.count(`SELECT COUNT(*) FROM entries WHERE kind = 'to_manager'`) != 1 {
		t.Fatal("a preview sent something")
	}
	e.clock(at("2027-03-08", 9))
	if code, out := tw.status2(tw.jan, "ponaglenie", 1, url.Values{"confirm": {"1"}, "note": {"Brama stoi otwarta od tygodnia."}}); code != http.StatusOK || out["ok"] != true {
		t.Fatalf("nudge: %d %v", code, out)
	}
	e.flush()
	// the nudge is in the thread of the first message
	var last []byte
	for _, m := range e.transport.msgs {
		if bytes.Contains(m, []byte("administrator24")) {
			last = m
		}
	}
	if !bytes.Contains(last, []byte("In-Reply-To: <")) || !bytes.Contains(last, []byte("References: <")) {
		t.Fatalf("the nudge is not threaded:\n%s", last)
	}
	// a second one right away is refused, and a new waiting period starts from the nudge
	if code, out := tw.status2(tw.jan, "ponaglenie", 1, url.Values{"confirm": {"1"}}); code != http.StatusConflict {
		t.Fatalf("second nudge: %d %v", code, out)
	}
	if st := tw.rem(tw.jan, 1); st.Days != 0 || st.Level != 0 || len(st.Events) != 0 {
		t.Fatalf("new period: %+v", st)
	}
}

func (tw town) status2(b *browser, what string, n int, form url.Values) (int, map[string]any) {
	tw.e.t.Helper()
	return tw.postMap(b, "/"+tw.slug+"/sprawy/"+itoa(n)+"/"+what, form)
}

func (tw town) postMap(b *browser, path string, form url.Values) (int, map[string]any) {
	tw.e.t.Helper()
	code, raw := b.request(http.MethodPost, path, form, "application/json")
	out := map[string]any{}
	_ = jsonUnmarshal(raw, &out)
	return code, out
}

func TestAdministrationSignalAndEscalationNeedAccessAndAnAddress(t *testing.T) {
	e := newEnv(t)
	e.clock(at("2027-03-01", 9))
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	ctx := context.Background()
	tn := tw.tenant
	tn.ReminderDays = "1,2,3,4"
	_ = e.st.UpdateTenantSettings(ctx, tn)
	tw.newIssue(tw.jan, "Wspólna sprawa o windzie", "all", "now")
	tw.newIssue(tw.marta, "Prywatna sprawa o rozliczeniu", "private", "now")
	e.flush()

	// day 3: the administration threshold. The community issue is signalled, the private one is not.
	for _, d := range []string{"2027-03-02", "2027-03-03", "2027-03-04"} { // the server runs every day
		e.clock(at(d, 9))
		e.srv.ProcessReminders(ctx)
	}
	if got := e.reminderNotices(tw.adminEmail); len(got) != 1 || !strings.Contains(got[0], "Wspólna sprawa o windzie") || strings.Contains(got[0], "rozliczeniu") {
		t.Fatalf("admin signals: %v", got)
	}
	for _, n := range e.reminderNotices(tw.adminEmail) {
		if strings.Contains(n, "Prywatna") {
			t.Fatal("a private issue was signalled to the administration")
		}
	}
	if got := e.reminderNotices(tw.email("marta")); len(got) == 0 {
		t.Fatal("the author of the private issue was not told")
	}
	var list struct {
		Issues []struct {
			Number int64 `json:"number"`
			Days   int   `json:"days"`
		} `json:"issues"`
	}
	if code := tw.admin.getJSON("/dom/admin/oczekujace", &list); code != http.StatusOK || len(list.Issues) != 1 || list.Issues[0].Number != 1 || list.Issues[0].Days != 3 {
		t.Fatalf("waiting list: %d %+v", code, list)
	}
	if code, _ := tw.jan.get("/dom/admin/oczekujace"); code == http.StatusOK {
		t.Fatal("a neighbour got the administration list")
	}

	// day 4: escalation, but the community has no escalation address
	e.clock(at("2027-03-05", 9))
	e.srv.ProcessReminders(ctx)
	rows, _ := tw.e.st.IssueReminders(ctx, tw.tenant.ID, tw.issue(1).ID)
	if len(rows) != 4 || rows[3].Outcome != store.RemindNoRecipient {
		t.Fatalf("events: %+v", rows)
	}
	for _, r := range rows[:3] {
		if r.Outcome != store.RemindDone {
			t.Fatalf("lower threshold: %+v", r)
		}
	}
	st := tw.rem(tw.admin, 1)
	if st.CanEscalate || st.EscalateReason != "no_recipient" {
		t.Fatalf("escalation without an address: %+v", st)
	}
	if code, out := tw.status2(tw.admin, "eskalacja", 1, url.Values{"confirm": {"1"}}); code != http.StatusConflict || out["error"] != "no_recipient" {
		t.Fatalf("escalate without an address: %d %v", code, out)
	}
	if n := e.count(`SELECT COUNT(*) FROM outbox WHERE to_addr LIKE 'zarzad-gora%'`); n != 0 {
		t.Fatal("mail went out")
	}

	// a bad address is refused and nothing else in the settings is saved
	base := url.Values{"name": {"Dom"}, "managers": {"zarzadca@administrator24.pl"}, "domains": {"administrator24.pl"}, "delay": {"now"}}
	bad := url.Values{"name": {"Zmieniona"}, "managers": base["managers"], "escalation_email": {"to nie adres"}}
	tw.admin.post("/dom/admin/ustawienia", bad)
	if tn, _ := e.st.TenantByID(ctx, tw.tenant.ID); tn.Name != "Dom" || tn.EscalationEmail != "" {
		t.Fatalf("bad address saved: %+v", tn)
	}
	bad = url.Values{"name": {"Zmieniona"}, "managers": base["managers"], "reminder_days": {"5, 3, 9, 10"}}
	tw.admin.post("/dom/admin/ustawienia", bad)
	if tn, _ := e.st.TenantByID(ctx, tw.tenant.ID); tn.Name != "Dom" || tn.ReminderDays != "1,2,3,4" {
		t.Fatalf("bad thresholds saved: %+v", tn)
	}
	good := url.Values{"name": {"Dom"}, "managers": base["managers"], "domains": base["domains"], "reminder_days": {"1, 2, 3, 4"}, "escalation_email": {"Zarzad-Gora@Example.com"}}
	tw.admin.post("/dom/admin/ustawienia", good)
	if tn, _ := e.st.TenantByID(ctx, tw.tenant.ID); tn.EscalationEmail != "zarzad-gora@example.com" || tn.ReminderDays != "1,2,3,4" {
		t.Fatalf("settings: %+v", tn)
	}

	// now it can be proposed; a neighbour cannot, an administrator previews and confirms
	if st := tw.rem(tw.admin, 1); !st.CanEscalate {
		t.Fatalf("escalation not offered: %+v", st)
	}
	if code, _ := tw.status2(tw.marta, "eskalacja", 1, url.Values{"confirm": {"1"}}); code != http.StatusForbidden {
		t.Fatalf("neighbour escalated: %d", code)
	}
	code, out := tw.status2(tw.admin, "eskalacja/podglad", 1, url.Values{})
	pv, _ := out["preview"].(map[string]any)
	if code != http.StatusOK || pv["to"] != "zarzad-gora@example.com" || !strings.Contains(pv["body"].(string), "Treść zgłoszenia: Wspólna sprawa o windzie") {
		t.Fatalf("preview: %d %v", code, out)
	}
	if e.count(`SELECT COUNT(*) FROM outbox WHERE to_addr = 'zarzad-gora@example.com'`) != 0 {
		t.Fatal("preview sent mail")
	}
	if code, out := tw.status2(tw.admin, "eskalacja", 1, url.Values{"confirm": {"1"}}); code != http.StatusOK || out["ok"] != true {
		t.Fatalf("escalate: %d %v", code, out)
	}
	if code, out := tw.status2(tw.admin, "eskalacja", 1, url.Values{"confirm": {"1"}}); code != http.StatusConflict || out["error"] != "already_sent" {
		t.Fatalf("second escalation in the same period: %d %v", code, out)
	}
	if n := e.count(`SELECT COUNT(*) FROM outbox WHERE to_addr = 'zarzad-gora@example.com'`); n != 1 {
		t.Fatalf("escalation mails: %d", n)
	}
	// the private issue of Marta: the administrator has no way to escalate it; the author may
	if code, _ := tw.status2(tw.admin, "eskalacja", 2, url.Values{"confirm": {"1"}}); code != http.StatusNotFound {
		t.Fatalf("administrator and a private issue: %d", code)
	}
	if code, out := tw.status2(tw.marta, "eskalacja", 2, url.Values{"confirm": {"1"}}); code != http.StatusOK {
		t.Fatalf("author escalates her private issue: %d %v", code, out)
	}
	var private int
	_ = e.st.DB.QueryRow(`SELECT private FROM outbox WHERE to_addr = 'zarzad-gora@example.com' ORDER BY id DESC LIMIT 1`).Scan(&private)
	if private != 1 {
		t.Fatal("the escalation of a private issue is visible in the administrators' mail log")
	}
}

func TestRemindersStopOnReplyResolutionOrClosing(t *testing.T) {
	e := newEnv(t)
	e.clock(at("2027-03-01", 9))
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	ctx := context.Background()
	tn := tw.tenant
	tn.ReminderDays = "1,2,3,4"
	_ = e.st.UpdateTenantSettings(ctx, tn)
	for _, title := range []string{"Pierwsza", "Druga", "Trzecia", "Czwarta"} {
		tw.newIssue(tw.jan, title, "all", "now")
	}
	e.flush()
	// the manager answers the first, the second is resolved, the third closed, the fourth is left
	e.managerReply("Re: [Dom #1] Pierwsza", "Zajmiemy się.", "s1")
	tw.status(tw.jan, 2, url.Values{"status": {"resolved"}, "note": {"Załatwione"}})
	tw.status(tw.jan, 3, url.Values{"status": {"closed"}, "cancel_pending": {"1"}})
	for _, d := range []string{"2027-03-02", "2027-03-03", "2027-03-04"} {
		e.clock(at(d, 9))
		e.srv.ProcessReminders(ctx)
	}
	// only the fourth issue is reminded about
	notes := e.reminderNotices(tw.janEmail)
	for _, n := range notes {
		if !strings.Contains(n, "Czwarta") {
			t.Fatalf("reminder about an issue that is not waiting: %s", n)
		}
	}
	if len(notes) == 0 {
		t.Fatal("no reminder for the waiting issue")
	}
	for i := int64(1); i <= 3; i++ {
		if rows, _ := e.st.IssueReminders(ctx, tw.tenant.ID, tw.issue(i).ID); len(rows) != 0 {
			t.Fatalf("issue %d got reminder events: %+v", i, rows)
		}
	}
	// a reply after the event was recorded stops the action that was still due
	e.clock(at("2027-03-05", 9))
	e.srv.ProcessReminders(ctx)
	before := len(e.reminderNotices(tw.janEmail))
	e.managerReply("Re: [Dom #4] Czwarta", "Już jedziemy.", "s4")
	e.clock(at("2027-03-12", 9))
	e.srv.ProcessReminders(ctx)
	if got := len(e.reminderNotices(tw.janEmail)); got != before {
		t.Fatalf("reminders after the reply: %d → %d", before, got)
	}
	if st := tw.rem(tw.jan, 4); st.Waiting || st.CanNudge || st.CanEscalate {
		t.Fatalf("status after the reply: %+v", st)
	}
	// reopening starts a new waiting period: events can happen again
	e.clock(at("2027-03-15", 9))
	tw.status(tw.jan, 2, url.Values{"status": {"open"}})
	if st := tw.rem(tw.jan, 2); !st.Waiting || st.Days != 0 {
		t.Fatalf("a reopened issue keeps the old silence: %+v", st)
	}
	for _, d := range []string{"2027-03-16", "2027-03-17"} {
		e.clock(at(d, 9))
		e.srv.ProcessReminders(ctx)
	}
	if rows, _ := e.st.IssueReminders(ctx, tw.tenant.ID, tw.issue(2).ID); len(rows) == 0 {
		t.Fatal("no reminder after reopening")
	}
}

func TestReminderAfterDowntimeActsOnTheHighestThresholdOnly(t *testing.T) {
	e := newEnv(t)
	e.clock(at("2027-03-01", 9))
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	ctx := context.Background()
	tn := tw.tenant
	tn.ReminderDays = "1,2,3,4"
	tn.EscalationEmail = "gora@example.com"
	_ = e.st.UpdateTenantSettings(ctx, tn)
	tw.newIssue(tw.jan, "Brama", "all", "now")
	e.flush()
	// the server was down for two weeks
	e.clock(at("2027-03-15", 9))
	e.srv.ProcessReminders(ctx)
	rows, _ := e.st.IssueReminders(ctx, tw.tenant.ID, tw.issue(1).ID)
	if len(rows) != 4 {
		t.Fatalf("events: %+v", rows)
	}
	for i, r := range rows {
		want := store.RemindSuperseded
		if i == 3 {
			want = store.RemindDone
		}
		if r.Outcome != want {
			t.Errorf("threshold %d: %s, want %s", r.Threshold, r.Outcome, want)
		}
	}
	if n := len(e.reminderNotices(tw.janEmail)); n != 1 {
		t.Fatalf("the author got %d notices after the downtime", n)
	}
	// nothing on a weekend (Saturday 2027-03-20) — a new issue waiting since then is evaluated on Monday
	e.clock(at("2027-03-19", 17))
	tw.newIssue(tw.marta, "Druga", "all", "now")
	e.flush()
	e.clock(at("2027-03-20", 12))
	e.srv.ProcessReminders(ctx)
	if rows, _ := e.st.IssueReminders(ctx, tw.tenant.ID, tw.issue(2).ID); len(rows) != 0 {
		t.Fatalf("events on a weekend: %+v", rows)
	}
	e.clock(at("2027-03-22", 9))
	e.srv.ProcessReminders(ctx)
	if rows, _ := e.st.IssueReminders(ctx, tw.tenant.ID, tw.issue(2).ID); len(rows) != 1 {
		t.Fatalf("Monday after a Friday evening message: %+v", rows)
	}
}

func TestDefaultThresholdsAreThreeSevenFourteenThirty(t *testing.T) {
	var tn store.Tenant
	if got := tn.Thresholds(); got != [4]int{3, 7, 14, 30} {
		t.Fatalf("defaults: %v", got)
	}
	for days, level := range map[int]int{0: 0, 2: 0, 3: 1, 6: 1, 7: 2, 13: 2, 14: 3, 29: 3, 30: 4, 99: 4} {
		if got := tn.Level(days); got != level {
			t.Errorf("%d days: level %d, want %d", days, got, level)
		}
	}
	for _, bad := range []string{"3,7,14", "3,7,14,30,60", "0,1,2,3", "3,3,4,5", "5,3,9,10", "a,b,c,d", "1,2,3,121"} {
		if _, err := store.ParseReminderDays(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// a stored value that cannot be read falls back to the defaults instead of breaking the page
	if got := (store.Tenant{ReminderDays: "zepsute"}).Thresholds(); got != [4]int{3, 7, 14, 30} {
		t.Fatalf("fallback: %v", got)
	}
	// a Friday message has one working day of silence on Monday; a holiday week does not count
	if got := workday.Elapsed(at("2027-03-05", 16), at("2027-03-08", 9)); got != 1 {
		t.Fatalf("Fri→Mon: %d", got)
	}
	if got := workday.Elapsed(at("2026-12-22", 10), at("2026-12-28", 10)); got != 2 { // 24 and 25 Dec are holidays, 26–27 the weekend
		t.Fatalf("Christmas: %d", got)
	}
}

// Silence is counted only from a delivery that is confirmed: a message that failed, was only simulated or
// has an unknown outcome starts no waiting period and offers no nudge.
func TestSilenceIsNotCountedWithoutConfirmedDelivery(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	e.clock(at("2026-03-02", 9))
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	for _, delivery := range []string{"simulated", "unknown", "smtp"} {
		if _, err := e.st.DB.Exec(`UPDATE entries SET state = 'sent', delivery = ?, sent_at = ? WHERE kind = 'to_manager'`, delivery, store.Format(at("2026-03-02", 9))); err != nil {
			t.Fatal(err)
		}
		e.clock(at("2026-03-12", 9)) // eight working days later
		st := tw.rem(tw.jan, 1)
		confirmed := delivery == "smtp"
		if confirmed && (!st.Waiting || st.Level == 0 || !st.CanNudge) {
			t.Fatalf("%s: %+v", delivery, st)
		}
		if !confirmed && (st.Waiting || st.Level != 0 || st.CanNudge) {
			t.Fatalf("%s counted silence: %+v", delivery, st)
		}
	}
	// a message that never left the server
	if _, err := e.st.DB.Exec(`UPDATE entries SET state = 'failed', delivery = '', sent_at = NULL WHERE kind = 'to_manager'`); err != nil {
		t.Fatal(err)
	}
	if st := tw.rem(tw.jan, 1); st.Waiting || st.CanNudge || st.Level != 0 {
		t.Fatalf("failed delivery counted silence: %+v", st)
	}
}
