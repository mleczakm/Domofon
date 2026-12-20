package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

func TestRestoreCheckReadsAttachmentsAndNoticesDamage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	_, up := tw.jan.upload("/dom/zalaczniki", "a.pdf", []byte(tinyPDF))
	form := url.Values{"title": {"Z plikiem"}, "category": {"inne"}, "visibility": {"all"}, "body": {"Plik jest w załączniku."}, "delay": {"1h"}, "attachment": {id(up["id"])}}
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusOK {
		t.Fatal(code)
	}
	dir := t.TempDir()
	copyDB := filepath.Join(dir, "copy.db")
	if err := e.st.Backup(ctx, copyDB); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.BackupFiles(ctx, copyDB+".files"); err != nil {
		t.Fatal(err)
	}
	rep, err := store.RestoreCheck(ctx, copyDB)
	if err != nil || !rep.OK() || rep.Attachments != 1 || rep.AttachmentsRead != 1 {
		t.Fatalf("good copy: %+v %v", rep, err)
	}
	// the check did not change the copy: no migration, no write
	before, _ := os.ReadFile(copyDB)
	_, _ = store.RestoreCheck(ctx, copyDB)
	if after, _ := os.ReadFile(copyDB); string(before) != string(after) {
		t.Fatal("the check modified the copy")
	}
	// a damaged file is noticed
	var key string
	_ = e.st.DB.QueryRow(`SELECT storage_key FROM attachments WHERE storage_key != ''`).Scan(&key)
	if err := os.WriteFile(filepath.Join(copyDB+".files", filepath.FromSlash(key)), []byte("uszkodzony"), 0o640); err != nil {
		t.Fatal(err)
	}
	if rep, _ := store.RestoreCheck(ctx, copyDB); rep.OK() || len(rep.Problems) != 1 {
		t.Fatalf("damaged file not noticed: %+v", rep)
	}
	if _, err := store.RestoreCheck(ctx, filepath.Join(dir, "brak.db")); err == nil {
		t.Fatal("a missing copy passed")
	}
}

func TestRawMailRetentionKeepsTextAndMetadata(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Winda", "all", "now")
	e.managerReply("Re: [Dom #1] Winda", "Serwis w piątek.", "r1")
	var raw int
	_ = e.st.DB.QueryRow(`SELECT length(raw) FROM inbound_mail`).Scan(&raw)
	if raw == 0 {
		t.Fatal("no raw message stored")
	}
	if n, _ := e.st.PurgeRawMail(ctx, 90, true); n != 0 {
		t.Fatalf("a fresh message is old: %d", n)
	}
	e.st.Now = func() time.Time { return time.Now().Add(100 * 24 * time.Hour) }
	defer func() { e.st.Now = nil }()
	if n, _ := e.st.PurgeRawMail(ctx, 90, true); n != 1 {
		t.Fatalf("preview: %d", n)
	}
	var still int
	_ = e.st.DB.QueryRow(`SELECT length(raw) FROM inbound_mail`).Scan(&still)
	if still != raw {
		t.Fatal("the preview changed data")
	}
	if n, err := e.st.PurgeRawMail(ctx, 0, false); n != 0 || err != nil {
		t.Fatalf("retention 0 must keep everything: %d %v", n, err)
	}
	if n, err := e.st.PurgeRawMail(ctx, 90, false); n != 1 || err != nil {
		t.Fatalf("purge: %d %v", n, err)
	}
	var left int
	var body, from string
	_ = e.st.DB.QueryRow(`SELECT length(raw), body, from_addr FROM inbound_mail`).Scan(&left, &body, &from)
	if left != 0 || !strings.Contains(body, "Serwis w piątek") || from == "" {
		t.Fatalf("after purge: raw=%d body=%q from=%q", left, body, from)
	}
	var replies int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM entries WHERE kind = 'manager_reply'`).Scan(&replies)
	if replies != 1 {
		t.Fatal("the reply entry disappeared")
	}
}

func TestExportAndAnonymization(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Wilgoć w piwnicy", "private", "now")
	tw.newIssue(tw.marta, "Winda", "all", "now")
	tw.jan.post("/dom/sprawy/2/wpisy", url.Values{"kind": {"comment"}, "body": {"Jan Test potwierdza: u mnie też."}})
	e.flush()

	// export: own data only, no one else's private issue
	var exp map[string]any
	if code := tw.marta.getJSON("/konto/dane", &exp); code != http.StatusOK {
		t.Fatal(code)
	}
	raw := mustJSON(exp)
	if !strings.Contains(raw, "Winda") || strings.Contains(raw, "Wilgoć") || !strings.Contains(raw, "marta@dom.example.com") {
		t.Fatalf("export: %s", raw)
	}
	if code, _ := e.browser().get("/konto/dane"); code == http.StatusOK {
		t.Fatal("anonymous export")
	}

	// the last administrator cannot be anonymised; a member can, first only as a preview
	adm := mustUser(t, e, tw.adminEmail)
	if _, err := e.st.AnonymizeUser(ctx, adm.ID, true); err == nil {
		t.Fatal("the only administrator was offered anonymisation")
	}
	jan := mustUser(t, e, tw.janEmail)
	mem, _ := e.st.Membership(ctx, tw.tenant.ID, jan.ID)
	var prev struct {
		Error       string
		WouldChange map[string]int `json:"would_change"`
	}
	if code := tw.admin.postJSON("/dom/admin/czlonkowie/"+id2s(mem.ID)+"/anonimizuj", url.Values{}, &prev); code != http.StatusConflict || prev.Error != "confirm_required" {
		t.Fatalf("preview: %d %+v", code, prev)
	}
	if prev.WouldChange["users"] != 1 || prev.WouldChange["texts.entries"] == 0 || prev.WouldChange["texts.outbox"] == 0 {
		t.Fatalf("plan: %+v", prev.WouldChange)
	}
	if u := mustUser(t, e, tw.janEmail); u.FirstName != "Jan" {
		t.Fatal("the preview changed the account")
	}
	if code := tw.admin.postJSON("/dom/admin/czlonkowie/"+id2s(mem.ID)+"/anonimizuj", url.Values{"confirm": {"1"}}, nil); code != http.StatusOK {
		t.Fatalf("anonymise: %d", code)
	}
	// The person's own records are anonymized; unrelated recipients' text can remain intact.
	u, _ := e.st.UserByID(ctx, jan.ID)
	if u.FirstName == "Jan" || strings.Contains(u.Email, "jan@") || u.PasswordHash != "!" {
		t.Fatalf("account: %+v", u)
	}
	for _, q := range []string{
		`SELECT COUNT(*) FROM entries WHERE body LIKE '%Jan Test%' OR author_label LIKE '%Jan%'`,
		`SELECT COUNT(*) FROM outbox WHERE to_addr = 'jan@dom.example.com' OR (entry_id IN (SELECT id FROM entries WHERE author_id = ` + id2s(jan.ID) + `) AND (body LIKE '%Jan Test%' OR subject LIKE '%Jan Test%'))`,
		`SELECT COUNT(*) FROM admin_log WHERE actor_name LIKE '%Jan%' OR target_name LIKE '%Jan%'`,
		`SELECT COUNT(*) FROM issue_transitions WHERE actor_label LIKE 'Jan%'`,
		`SELECT COUNT(*) FROM notifications WHERE text LIKE '%Jan Test%' OR user_id = ` + id2s(jan.ID),
		`SELECT COUNT(*) FROM sessions WHERE user_id = ` + id2s(jan.ID),
	} {
		if n := e.count(q); n != 0 {
			t.Errorf("%d copies left: %s", n, q)
		}
	}
	if i := tw.issue(1); i.Title != "Wilgoć w piwnicy" {
		t.Fatalf("the issue is gone: %+v", i)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE issue_id IN (SELECT id FROM issues WHERE number = 2) AND author_label = ?`, "Usunięty użytkownik"); n != 1 {
		t.Fatalf("anonymised entries: %d", n)
	}
	if code, _ := tw.jan.get("/dom/"); code == http.StatusOK {
		// the old session was removed
		t.Log("jan's page after anonymisation:", code)
	}
	// self-service needs the password and a confirmation
	if code := tw.marta.postJSON("/konto/usun", url.Values{"password": {"zle-haslo"}, "confirm": {"1"}}, nil); code != http.StatusForbidden {
		t.Fatalf("wrong password: %d", code)
	}
	if code := tw.marta.postJSON("/konto/usun", url.Values{"password": {"bardzo-dlugie-haslo"}}, nil); code != http.StatusConflict {
		t.Fatalf("no confirm: %d", code)
	}
	if code := tw.marta.postJSON("/konto/usun", url.Values{"password": {"bardzo-dlugie-haslo"}, "confirm": {"1"}}, nil); code != http.StatusOK {
		t.Fatalf("delete: %d", code)
	}
	if m := mustUser(t, e, "usuniety-"+id2s(mustUserByName(t, e, "Usunięty").ID)+"@anonim.invalid"); m.ID == 0 {
		t.Fatal("no anonymised account")
	}
}

func id2s(n int64) string { return strings.TrimSpace(strings.Repeat(" ", 0) + itoa(int(n))) }

func mustUserByName(t *testing.T, e *env, first string) store.User {
	t.Helper()
	var uid int64
	if err := e.st.DB.QueryRow(`SELECT id FROM users WHERE first_name = ? ORDER BY id DESC LIMIT 1`, first).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	u, _ := e.st.UserByID(context.Background(), uid)
	return u
}

func TestAnonymizationDoesNotRewriteMentionsOfNamesakes(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.marta, "Winda", "all", "now")
	mk := func(email string) store.User {
		u, err := e.st.CreateUser(ctx, store.User{Email: email, FirstName: "Adam", LastName: "Kowalski", PasswordHash: "x"})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	one, two := mk("adam1@example.com"), mk("adam2@example.com")
	issue := tw.issue(1)
	add := func(author int64, body string) {
		if _, err := e.st.DB.Exec(`INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, created_at) VALUES (?, ?, 'comment', ?, 'Marta', ?, 'done', ?)`,
			tw.tenant.ID, issue.ID, author, body, store.Format(time.Now())); err != nil {
			t.Fatal(err)
		}
	}
	marta := mustUser(t, e, "marta@dom.example.com")
	add(marta.ID, "Pisał o tym Adam Kowalski z klatki B.")
	add(one.ID, "Mówi Adam Kowalski, a Adam Kowalskiego nie znam. Adam Kowalski-Nowak też nie.")
	prev, err := e.st.AnonymizeUser(ctx, one.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if prev.Tables["texts.entries"] != 1 { // only the person's own entry: the namesake makes the mention in the other one ambiguous
		t.Fatalf("plan: %+v", prev.Tables)
	}
	if _, err := e.st.AnonymizeUser(ctx, one.ID, false); err != nil {
		t.Fatal(err)
	}
	var theirs, mine string
	_ = e.st.DB.QueryRow(`SELECT body FROM entries WHERE author_id = ? AND body LIKE 'Pisał%'`, marta.ID).Scan(&theirs)
	_ = e.st.DB.QueryRow(`SELECT body FROM entries WHERE author_id = ?`, one.ID).Scan(&mine)
	if theirs != "Pisał o tym Adam Kowalski z klatki B." {
		t.Fatalf("a mention that may be about the namesake was rewritten: %q", theirs)
	}
	if !strings.Contains(mine, "Mówi Usunięty użytkownik,") || !strings.Contains(mine, "Adam Kowalskiego") || !strings.Contains(mine, "Adam Kowalski-Nowak") {
		t.Fatalf("own text: %q", mine)
	}
	_ = two
}

func TestMentionsInOtherPeoplesTextsChangeOnlyWhenAskedFor(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.marta, "Winda", "all", "now")
	u, err := e.st.CreateUser(ctx, store.User{Email: "zuzanna@example.com", FirstName: "Zuzanna", LastName: "Wyjątkowa", PasswordHash: "x"})
	if err != nil {
		t.Fatal(err)
	}
	issue := tw.issue(1)
	marta := mustUser(t, e, "marta@dom.example.com")
	for _, addr := range []string{u.Email, marta.Email} {
		if _, err := e.st.EnqueueNew(ctx, store.OutMail{To: addr, Subject: "Wiadomość Zuzanna Wyjątkowa", Body: "Wspomina Zuzanna Wyjątkowa.", Kind: "notice", MessageID: "<privacy-" + addr + ">"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.DB.Exec(`INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, created_at) VALUES (?, ?, 'comment', ?, 'Marta', 'Pisała o tym Zuzanna Wyjątkowa z klatki B.', 'done', ?)`,
		tw.tenant.ID, issue.ID, marta.ID, store.Format(time.Now())); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		var b string
		_ = e.st.DB.QueryRow(`SELECT body FROM entries WHERE author_id = ? AND body LIKE 'Pisała%'`, marta.ID).Scan(&b)
		return b
	}
	prev, err := e.st.AnonymizeUserWith(ctx, u.ID, true, true)
	if err != nil || prev.Tables["mentions.entries"] != 1 {
		t.Fatalf("plan counts the mentions: %+v %v", prev.Tables, err)
	}
	if _, err := e.st.AnonymizeUserWith(ctx, u.ID, false, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(), "Zuzanna Wyjątkowa") {
		t.Fatalf("somebody else's text changed without being asked: %q", read())
	}
	var otherMail string
	if err := e.st.DB.QueryRow(`SELECT body FROM outbox WHERE to_addr = ? AND message_id = ?`, marta.Email, "<privacy-"+marta.Email+">").Scan(&otherMail); err != nil || otherMail != "Wspomina Zuzanna Wyjątkowa." {
		t.Fatalf("somebody else's notification changed: %q, %v", otherMail, err)
	}
	var ownSubject string
	if err := e.st.DB.QueryRow(`SELECT subject FROM outbox WHERE message_id = ?`, "<privacy-"+u.Email+">").Scan(&ownSubject); err != nil || strings.Contains(ownSubject, "Zuzanna Wyjątkowa") {
		t.Fatalf("own notification retains the name: %q, %v", ownSubject, err)
	}
	// with the option, and a name nobody else has, the mention is rewritten
	b, _ := e.st.CreateUser(ctx, store.User{Email: "bogumila@example.com", FirstName: "Bogumiła", LastName: "Niepowtarzalna", PasswordHash: "x"})
	if _, err := e.st.DB.Exec(`INSERT INTO entries (tenant_id, issue_id, kind, author_id, author_label, body, state, created_at) VALUES (?, ?, 'comment', ?, 'Marta', 'Mówiła Bogumiła Niepowtarzalna, nie Bogumiłę Niepowtarzalną.', 'done', ?)`,
		tw.tenant.ID, issue.ID, marta.ID, store.Format(time.Now())); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.AnonymizeUserWith(ctx, b.ID, false, true); err != nil {
		t.Fatal(err)
	}
	var got string
	_ = e.st.DB.QueryRow(`SELECT body FROM entries WHERE body LIKE 'Mówiła%'`).Scan(&got)
	if !strings.Contains(got, "Mówiła Usunięty użytkownik,") || !strings.Contains(got, "Bogumiłę Niepowtarzalną") {
		t.Fatalf("mention: %q", got)
	}
}
