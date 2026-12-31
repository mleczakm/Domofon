package web

import (
	"context"
	"github.com/mleczakm/domofon/internal/store"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAnnouncementsAudiencePublishConfirmAndArchive(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	issuesBefore, outBefore := 0, 0
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM issues`).Scan(&issuesBefore)
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM outbox WHERE kind = 'manager'`).Scan(&outBefore)

	post := func(b *browser, path string, f url.Values, out any) int { return b.postJSON("/dom"+path, f, out) }
	var created announcementJSON
	// validation and permissions
	if code := post(tw.admin, "/admin/ogloszenia", url.Values{"title": {"abc"}, "body": {"x"}}, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("short title: %d", code)
	}
	if code := post(tw.admin, "/admin/ogloszenia", url.Values{"title": {"Przegląd instalacji"}, "body": {"x"}, "audience": {"units"}}, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("units without list: %d", code)
	}
	if code, _ := tw.jan.post("/dom/admin/ogloszenia", url.Values{"title": {"Przegląd instalacji"}, "body": {"x"}}); code == http.StatusCreated || code == http.StatusOK {
		t.Fatal("a resident created an announcement")
	}
	if code := post(tw.admin, "/admin/ogloszenia", url.Values{"title": {"Przegląd instalacji gazowej"}, "body": {"Wtorek, wejścia do lokali 12 i 15."}, "audience": {"units"},
		"units_list": {"12, 15"}, "deliver": {"email"}}, &created); code != http.StatusCreated || created.State != "draft" {
		t.Fatalf("create: %d %+v", code, created)
	}
	// a draft is invisible to residents
	var list struct {
		Announcements []announcementJSON
		CanManage     bool `json:"can_manage"`
	}
	tw.jan.getJSON("/dom/ogloszenia", &list)
	if len(list.Announcements) != 0 || list.CanManage {
		t.Fatalf("resident sees a draft: %+v", list)
	}
	if code, _ := tw.jan.get("/dom/ogloszenia/1"); code != http.StatusNotFound {
		t.Fatalf("draft by id: %d", code)
	}
	tw.admin.getJSON("/dom/ogloszenia", &list)
	if len(list.Announcements) != 1 || !list.CanManage {
		t.Fatalf("admin list: %+v", list)
	}
	// publishing shows the recipients first and sends nothing
	var prev struct {
		Error      string
		Recipients int
		Sample     []string
	}
	if code := post(tw.admin, "/admin/ogloszenia/1/publikuj", url.Values{}, &prev); code != http.StatusConflict || prev.Error != "confirm_required" || prev.Recipients != 2 {
		t.Fatalf("preview: %d %+v", code, prev) // jan (12) and marta (15)
	}
	if n := countNotifications(e, "announcement"); n != 0 {
		t.Fatalf("notifications before publishing: %d", n)
	}
	if code := post(tw.admin, "/admin/ogloszenia/1/publikuj", url.Values{"confirm": {"1"}}, &prev); code != http.StatusOK {
		t.Fatalf("publish: %d", code)
	}
	if n := countNotifications(e, "announcement"); n != 2 {
		t.Fatalf("notifications: %d", n)
	}
	if n := len(e.mailsOfKind(tw.janEmail, "notice")); n == 0 {
		t.Fatal("no e-mail with deliver=email")
	}
	if n := len(e.mailsOfKind(tw.email("piotr"), "notice")); n != 0 {
		t.Fatal("a flat outside the audience got the announcement")
	}
	// a second publication does not repeat anything
	if code := post(tw.admin, "/admin/ogloszenia/1/publikuj", url.Values{"confirm": {"1"}}, nil); code != http.StatusConflict {
		t.Fatalf("second publish: %d", code)
	}
	// who sees what
	tw.jan.getJSON("/dom/ogloszenia", &list)
	if len(list.Announcements) != 1 {
		t.Fatalf("jan: %+v", list)
	}
	tw.piotr.getJSON("/dom/ogloszenia", &list)
	if len(list.Announcements) != 0 {
		t.Fatalf("piotr sees an announcement for other flats: %+v", list)
	}
	if code, _ := tw.piotr.get("/dom/ogloszenia/1"); code != http.StatusNotFound {
		t.Fatalf("piotr by id: %d", code)
	}
	// no issue, no mail to the manager
	var issues, toManager int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM issues`).Scan(&issues)
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM outbox WHERE kind = 'manager'`).Scan(&toManager)
	if issues != issuesBefore || toManager != outBefore {
		t.Fatalf("announcement created issues=%d manager mails=%d", issues, toManager)
	}
	// edit after publication: only title/body/pin/expiry, marked as edited
	var edited announcementJSON
	if code := post(tw.admin, "/admin/ogloszenia/1", url.Values{"title": {"Przegląd instalacji gazowej – godziny"}, "audience": {"all"}}, &edited); code != http.StatusOK ||
		edited.Audience != "units" || !edited.Edited || !strings.Contains(edited.Title, "godziny") {
		t.Fatalf("edit: %d %+v", code, edited)
	}
	post(tw.admin, "/admin/ogloszenia/1/przypnij", url.Values{"pinned": {"1"}}, nil)

	// a second one expires: it moves to the archive and never created a notification more
	var b announcementJSON
	post(tw.admin, "/admin/ogloszenia", url.Values{"title": {"Zbiórka makulatury"}, "body": {"W sobotę przy śmietniku."}, "expires_at": {time.Now().Add(48 * time.Hour).Format(time.RFC3339)}}, &b)
	post(tw.admin, "/admin/ogloszenia/2/publikuj", url.Values{"confirm": {"1"}}, nil)
	tw.piotr.getJSON("/dom/ogloszenia", &list)
	if len(list.Announcements) != 1 || list.Announcements[0].ID != 2 {
		t.Fatalf("piotr: %+v", list)
	}
	now := time.Now()
	e.st.Now = func() time.Time { return now.Add(72 * time.Hour) }
	defer func() { e.st.Now = nil }()
	e.srv.ProcessAnnouncements(ctx)
	tw.piotr.getJSON("/dom/ogloszenia", &list)
	if len(list.Announcements) != 0 {
		t.Fatalf("expired announcement still current: %+v", list)
	}
	tw.piotr.getJSON("/dom/ogloszenia?tab=archiwum", &list)
	if len(list.Announcements) != 1 || list.Announcements[0].State != "archived" {
		t.Fatalf("archive: %+v", list)
	}
}

func TestScheduledAnnouncementWaitsAndRespectsDigest(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.marta.post("/dom/ustawienia", memberPrefs(url.Values{"digest": {"daily"}}))
	when := time.Now().Add(24 * time.Hour)
	var a announcementJSON
	tw.admin.postJSON("/dom/admin/ogloszenia", url.Values{"title": {"Wyłączenie wody"}, "body": {"Jutro 9–12."}, "deliver": {"email"}, "publish_at": {when.Format(time.RFC3339)}}, &a)
	var out struct{ State string }
	if code := tw.admin.postJSON("/dom/admin/ogloszenia/1/publikuj", url.Values{"confirm": {"1"}}, &out); code != http.StatusOK || out.State != "scheduled" {
		t.Fatalf("schedule: %d %+v", code, out)
	}
	e.srv.ProcessAnnouncements(ctx)
	if countNotifications(e, "announcement") != 0 {
		t.Fatal("published before its time")
	}
	e.st.Now = func() time.Time { return when.Add(time.Minute) }
	defer func() { e.st.Now = nil }()
	e.srv.ProcessAnnouncements(ctx)
	e.srv.ProcessAnnouncements(ctx) // repeated rounds change nothing
	if n := countNotifications(e, "announcement"); n != 4 {
		t.Fatalf("notifications: %d", n)
	}
	// Marta wanted a digest: no immediate mail, an item in the digest; the others get the mail now
	if n := len(e.mailsOfKind(tw.email("marta"), "notice")); n != 0 {
		t.Fatalf("immediate mail to a digest subscriber: %d", n)
	}
	mu := mustUser(t, e, tw.email("marta"))
	if items := mustItems(t, e, tw.tenant.ID, mu.ID); len(items) != 1 || items[0].Kind != "announcement" {
		t.Fatalf("digest items: %+v", items)
	}
	if n := len(e.mailsOfKind(tw.janEmail, "notice")); n != 1 {
		t.Fatalf("jan's mails: %d", n)
	}
}

func countNotifications(e *env, kind string) int {
	var n int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM notifications WHERE kind = ?`, kind).Scan(&n)
	return n
}

func TestAnnouncementLinksOpenAReadablePageWithoutScript(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	var made announcementJSON
	if code := tw.admin.postJSON("/dom/admin/ogloszenia", url.Values{"title": {"Przegląd instalacji gazowej"}, "body": {"W piątek od 9:00 wejdzie serwis."}, "audience": {"all"}}, &made); code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("create: %d", code)
	}
	if code := tw.admin.postJSON("/dom/admin/ogloszenia/"+itoa(int(made.ID))+"/publikuj", url.Values{"confirm": {"1"}}, nil); code != http.StatusOK {
		t.Fatalf("publish: %d", code)
	}
	for _, path := range []string{"/dom/ogloszenia", "/dom/ogloszenia/" + itoa(int(made.ID))} {
		code, body := tw.jan.get(path)
		if code != http.StatusOK || !strings.Contains(body, "<html") || !strings.Contains(body, "Przegląd instalacji gazowej") || !strings.Contains(body, "W piątek od 9:00") {
			t.Fatalf("%s: %d %.200s", path, code, body)
		}
	}
	// the menu leads to the announcements, not to the issue list; only administrators get the editor
	if _, body := tw.jan.get("/dom/"); !strings.Contains(body, `href="/dom/ogloszenia"`) || strings.Contains(body, "#ogloszenia") {
		t.Fatal("the menu does not lead to the announcements page")
	}
	if _, body := tw.jan.get("/dom/ogloszenia"); strings.Contains(body, "data-ann-form") {
		t.Fatal("a resident got the announcement editor")
	}
	if _, body := tw.admin.get("/dom/ogloszenia"); !strings.Contains(body, "data-ann-form") {
		t.Fatal("the administrator has no announcement editor")
	}
	n := store.Notification{Kind: "announcement"}
	if n.Path("dom") != "/dom/ogloszenia" || (store.Notification{Number: 7}).Path("dom") != "/dom/sprawy/7" {
		t.Fatal("notification paths")
	}
}
