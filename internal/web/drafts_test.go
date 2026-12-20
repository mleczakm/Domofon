package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

type draftResp struct {
	Error   string            `json:"error"`
	Gone    bool              `json:"gone"`
	Version int               `json:"version"`
	Data    map[string]string `json:"data"`
	Current *struct {
		Version int               `json:"version"`
		Data    map[string]string `json:"data"`
	} `json:"current"`
}

func (tw town) draft(b *browser, method, scope string, form url.Values) (int, draftResp) {
	tw.e.t.Helper()
	path := "/" + tw.slug + "/szkice/" + scope
	if method == "DELETE" {
		path += "/usun"
		method = http.MethodPost
	}
	code, raw := b.request(method, path, form, "application/json")
	var out draftResp
	_ = json.Unmarshal(raw, &out)
	return code, out
}

func saveForm(version string, kv ...string) url.Values {
	data := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		data[kv[i]] = kv[i+1]
	}
	raw, _ := json.Marshal(data)
	return url.Values{"version": {version}, "data": {string(raw)}}
}

func TestDraftSurvivesReturnAndBelongsToOneAccount(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	if code, _ := tw.draft(tw.jan, http.MethodGet, "nowa-sprawa", nil); code != http.StatusNotFound {
		t.Fatalf("no draft yet: %d", code)
	}
	code, d := tw.draft(tw.jan, http.MethodPost, "nowa-sprawa", saveForm("0", "title", "Cieknący dach", "body", "Zaczynam opis"))
	if code != http.StatusOK || d.Version != 1 {
		t.Fatalf("first save: %d %+v", code, d)
	}
	code, d = tw.draft(tw.jan, http.MethodPost, "nowa-sprawa", saveForm("1", "title", "Cieknący dach", "body", "Dłuższy opis"))
	if code != http.StatusOK || d.Version != 2 {
		t.Fatalf("second save: %d %+v", code, d)
	}
	// "refresh": a new session of the same account gets the draft back
	again := e.login(tw.janEmail)
	code, d = tw.draft(again, http.MethodGet, "nowa-sprawa", nil)
	if code != http.StatusOK || d.Version != 2 || d.Data["body"] != "Dłuższy opis" {
		t.Fatalf("after return: %d %+v", code, d)
	}
	var list struct {
		Drafts []struct{ Scope string } `json:"drafts"`
	}
	if again.getJSON("/dom/szkice", &list); len(list.Drafts) != 1 || list.Drafts[0].Scope != "nowa-sprawa" {
		t.Fatalf("list: %+v", list)
	}
	// another account, and another community, have their own
	if code, _ := tw.draft(tw.marta, http.MethodGet, "nowa-sprawa", nil); code != http.StatusNotFound {
		t.Fatalf("a neighbour reads the draft: %d", code)
	}
	if code, _ := tw.draft(tw.admin, http.MethodGet, "nowa-sprawa", nil); code != http.StatusNotFound {
		t.Fatalf("an administrator reads the draft: %d", code)
	}
	if code, d := tw.draft(tw.marta, http.MethodPost, "nowa-sprawa", saveForm("0", "title", "Marty")); code != http.StatusOK || d.Version != 1 {
		t.Fatalf("a neighbour's own draft: %d %+v", code, d)
	}
	if _, d := tw.draft(tw.jan, http.MethodGet, "nowa-sprawa", nil); d.Data["title"] != "Cieknący dach" {
		t.Fatalf("drafts mixed up: %+v", d)
	}
	other := e.town("inna", "zarzadca@administrator24.pl", "", "admin@inna.example.com")
	if code, _ := other.draft(other.jan, http.MethodGet, "nowa-sprawa", nil); code != http.StatusNotFound {
		t.Fatalf("draft crossed communities: %d", code)
	}
	// discarding
	if code, _ := tw.draft(tw.jan, "DELETE", "nowa-sprawa", url.Values{}); code != http.StatusOK {
		t.Fatal(code)
	}
	if code, _ := tw.draft(tw.jan, http.MethodGet, "nowa-sprawa", nil); code != http.StatusNotFound {
		t.Fatal("draft survived deleting")
	}
}

func TestTwoTabsDoNotOverwriteEachOther(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tabA, tabB := tw.jan, e.login(tw.janEmail)
	tw.draft(tabA, http.MethodPost, "nowa-sprawa", saveForm("0", "body", "wersja z karty A"))
	// tab B opens later and edits on top of version 1
	_, seen := tw.draft(tabB, http.MethodGet, "nowa-sprawa", nil)
	if code, d := tw.draft(tabA, http.MethodPost, "nowa-sprawa", saveForm("1", "body", "A dopisuje")); code != http.StatusOK || d.Version != 2 {
		t.Fatalf("A: %d %+v", code, d)
	}
	code, d := tw.draft(tabB, http.MethodPost, "nowa-sprawa", saveForm("1", "body", "B dopisuje"))
	if code != http.StatusConflict || d.Error != "conflict" || d.Current == nil || d.Current.Version != 2 || d.Current.Data["body"] != "A dopisuje" {
		t.Fatalf("B must get a conflict with A's text: %d %+v (seen %+v)", code, d, seen)
	}
	if _, now := tw.draft(tabA, http.MethodGet, "nowa-sprawa", nil); now.Data["body"] != "A dopisuje" {
		t.Fatalf("the conflict overwrote the draft: %+v", now)
	}
	// B decides to keep its own text: it sends the version it was told about
	if code, d := tw.draft(tabB, http.MethodPost, "nowa-sprawa", saveForm("2", "body", "B dopisuje")); code != http.StatusOK || d.Version != 3 {
		t.Fatalf("overwrite after the decision: %d %+v", code, d)
	}
	// the draft was sent (deleted) in tab A: tab B learns it is gone instead of resurrecting it
	tw.draft(tabA, "DELETE", "nowa-sprawa", url.Values{})
	code, d = tw.draft(tabB, http.MethodPost, "nowa-sprawa", saveForm("3", "body", "B jeszcze pisze"))
	if code != http.StatusConflict || !d.Gone {
		t.Fatalf("B after delete: %d %+v", code, d)
	}
	// at the same moment: exactly one of many saves on the same version wins
	tw.draft(tabA, http.MethodPost, "nowa-sprawa", saveForm("0", "body", "start"))
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := tabA.request(http.MethodPost, "/dom/szkice/nowa-sprawa", saveForm("1", "body", "równolegle"), "application/json")
			mu.Lock()
			codes[code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if codes[http.StatusOK] != 1 || codes[http.StatusConflict] != 7 {
		t.Fatalf("parallel saves on one version: %v", codes)
	}
}

func TestDraftValidationAndVisibility(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.marta, "Prywatna sprawa Marty", "private", "1h")
	tw.newIssue(tw.marta, "Wspólna sprawa", "all", "1h")
	for _, scope := range []string{"inne", "sprawa-0", "sprawa-abc", "sprawa-01", "../x", "sprawa-1/../2"} {
		if code, _ := tw.draft(tw.jan, http.MethodGet, scope, nil); code != http.StatusNotFound {
			t.Errorf("scope %q: %d", scope, code)
		}
	}
	// a draft answer to a private issue is only for its author (the issue does not exist for others)
	if code, _ := tw.draft(tw.jan, http.MethodPost, "sprawa-1", saveForm("0", "body", "podglądam")); code != http.StatusNotFound {
		t.Fatalf("draft under a private issue of another person: %d", code)
	}
	if code, _ := tw.draft(tw.admin, http.MethodPost, "sprawa-1", saveForm("0", "body", "admin")); code != http.StatusNotFound {
		t.Fatalf("administrator draft under a private issue: %d", code)
	}
	if code, d := tw.draft(tw.marta, http.MethodPost, "sprawa-1", saveForm("0", "body", "moja odpowiedź")); code != http.StatusOK {
		t.Fatalf("author: %d %+v", code, d)
	}
	if code, _ := tw.draft(tw.jan, http.MethodPost, "sprawa-2", saveForm("0", "body", "komentarz")); code != http.StatusOK {
		t.Fatal(code)
	}
	for name, form := range map[string]url.Values{
		"no version":     {"data": {"{}"}},
		"bad version":    {"version": {"-1"}, "data": {"{}"}},
		"not json":       {"version": {"0"}, "data": {"to nie json"}},
		"not an object":  {"version": {"0"}, "data": {"[1,2]"}},
		"non-text value": {"version": {"0"}, "data": {`{"body": 5}`}},
	} {
		if code, _ := tw.draft(tw.jan, http.MethodPost, "nowa-sprawa", form); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
	long := saveForm("0", "body", strings.Repeat("ż", 12001))
	if code, _ := tw.draft(tw.jan, http.MethodPost, "nowa-sprawa", long); code != http.StatusUnprocessableEntity {
		t.Errorf("long value: %d", code)
	}
	if code, _ := tw.draft(tw.jan, http.MethodPost, "nowa-sprawa", saveForm("0", "Zły-Klucz", "x")); code != http.StatusUnprocessableEntity {
		t.Errorf("bad key: %d", code)
	}
	// the list leaves out drafts under issues that are no longer visible
	var list struct {
		Drafts []struct{ Scope string } `json:"drafts"`
	}
	tw.jan.getJSON("/dom/szkice", &list)
	if len(list.Drafts) != 1 || list.Drafts[0].Scope != "sprawa-2" {
		t.Fatalf("list: %+v", list)
	}
	// at most 30 drafts per person
	for i := 3; i < 3+30; i++ {
		tw.draft(tw.marta, http.MethodPost, "sprawa-"+itoa(i), saveForm("0", "body", "x"))
	}
}

func TestRepeatedPostCreatesOneIssueOneMailOneNotice(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	tw.draft(tw.jan, http.MethodPost, "nowa-sprawa", saveForm("0", "title", "Brama garażowa"))
	form := func() url.Values {
		return url.Values{"title": {"Brama garażowa"}, "category": {"usterka"}, "visibility": {"all"}, "body": {"Brama nie domyka się od tygodnia."}, "delay": {"now"}, "submission": {"tok-AAAAAAAAAAAAAAAA"}}
	}
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form()); code != http.StatusOK {
		t.Fatal(code)
	}
	// the second click: the same form, the same token — lands on the same issue
	code, raw := tw.jan.request(http.MethodPost, "/dom/sprawy/nowa", form(), "application/json")
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if code != http.StatusOK || out["duplicate"] != true || out["url"] != "/dom/sprawy/1" {
		t.Fatalf("duplicate: %d %s", code, raw)
	}
	if code, body := tw.jan.post("/dom/sprawy/nowa", form()); code != http.StatusOK || !strings.Contains(body, "Brama garażowa") {
		t.Fatalf("duplicate in a page: %d", code)
	}
	e.flush()
	if n := e.count(`SELECT COUNT(*) FROM issues`); n != 1 {
		t.Fatalf("issues: %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE kind = 'to_manager'`); n != 1 {
		t.Fatalf("messages: %d", n)
	}
	if n := e.transport.accepted("zarzadca@administrator24.pl"); n != 1 {
		t.Fatalf("mails to the manager: %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM notifications WHERE kind = 'new_issue'`); n != e.count(`SELECT COUNT(DISTINCT user_id) FROM notifications WHERE kind = 'new_issue'`) {
		t.Fatal("a notification was repeated")
	}
	// the draft is gone after the successful submission
	if code, _ := tw.draft(tw.jan, http.MethodGet, "nowa-sprawa", nil); code != http.StatusNotFound {
		t.Fatalf("draft after sending: %d", code)
	}
	// the same token for different content is not silently swallowed
	other := form()
	other.Set("title", "Zupełnie inna sprawa")
	if code, _ := tw.jan.post("/dom/sprawy/nowa", other); code != http.StatusConflict {
		t.Fatalf("reused token: %d", code)
	}
	if n := e.count(`SELECT COUNT(*) FROM issues`); n != 1 {
		t.Fatalf("issues after a reused token: %d", n)
	}
	// another person may use the same token string
	other = form()
	if code, _ := tw.marta.post("/dom/sprawy/nowa", other); code != http.StatusOK || e.count(`SELECT COUNT(*) FROM issues`) != 2 {
		t.Fatalf("another account with the same token: %d", code)
	}
	// a malformed token is refused, no token means no protection
	bad := form()
	bad.Set("submission", "krótki")
	if code, _ := tw.jan.post("/dom/sprawy/nowa", bad); code != http.StatusUnprocessableEntity {
		t.Fatalf("malformed token: %d", code)
	}
	none := form()
	none.Del("submission")
	none.Set("title", "Bez żadnego tokenu")
	tw.jan.post("/dom/sprawy/nowa", none)
	tw.jan.post("/dom/sprawy/nowa", none)
	if n := e.count(`SELECT COUNT(*) FROM issues`); n != 4 {
		t.Fatalf("issues without a token: %d", n)
	}
}

func TestParallelPostsWithOneTokenCreateOneIssue(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	form := url.Values{"title": {"Winda stoi"}, "category": {"usterka"}, "visibility": {"all"}, "body": {"Winda nie jeździ od rana."}, "delay": {"1h"}, "submission": {"par-AAAAAAAAAAAAAAAA"}}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f := url.Values{}
			for k, v := range form {
				f[k] = v
			}
			tw.jan.request(http.MethodPost, "/dom/sprawy/nowa", f, "application/json")
		}()
	}
	wg.Wait()
	if n := e.count(`SELECT COUNT(*) FROM issues`); n != 1 {
		t.Fatalf("issues: %d", n)
	}
	if n := e.count(`SELECT COUNT(*) FROM entries`); n != 1 {
		t.Fatalf("entries: %d", n)
	}
}

func TestRepeatedEntryPostAddsOneEntryAndClearsItsDraft(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama", "all", "now")
	e.flush()
	tw.draft(tw.marta, http.MethodPost, "sprawa-1", saveForm("0", "body", "U mnie to samo"))
	form := func() url.Values {
		return url.Values{"kind": {"comment"}, "body": {"U mnie to samo."}, "submission": {"ent-AAAAAAAAAAAAAAAA"}}
	}
	for i := 0; i < 3; i++ {
		if code, _ := tw.marta.post("/dom/sprawy/1/wpisy", form()); code != http.StatusOK {
			t.Fatal(code)
		}
	}
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE kind = 'comment'`); n != 1 {
		t.Fatalf("comments: %d", n)
	}
	if code, _ := tw.draft(tw.marta, http.MethodGet, "sprawa-1", nil); code != http.StatusNotFound {
		t.Fatalf("draft after sending: %d", code)
	}
	// the author's second message to the manager, sent twice
	msg := func() url.Values {
		return url.Values{"kind": {"to_manager"}, "body": {"Dopisuję szczegóły do sprawy."}, "delay": {"now"}, "submission": {"msg-AAAAAAAAAAAAAAAA"}}
	}
	tw.jan.post("/dom/sprawy/1/wpisy", msg())
	tw.jan.post("/dom/sprawy/1/wpisy", msg())
	e.flush()
	if n := e.count(`SELECT COUNT(*) FROM entries WHERE kind = 'to_manager'`); n != 2 {
		t.Fatalf("messages to the manager: %d", n)
	}
	if n := e.transport.accepted("zarzadca@administrator24.pl"); n != 2 {
		t.Fatalf("mails: %d", n)
	}
	// a closed issue does not use up the token: the person can try again after reopening
	tw.jan.post("/dom/sprawy/1/status", url.Values{"status": {"closed"}, "cancel_pending": {"1"}})
	retry := url.Values{"kind": {"comment"}, "body": {"Po zamknięciu."}, "submission": {"cls-AAAAAAAAAAAAAAAA"}}
	if code, _ := tw.marta.post("/dom/sprawy/1/wpisy", retry); code != http.StatusUnprocessableEntity {
		t.Fatalf("closed: %d", code)
	}
	tw.jan.post("/dom/sprawy/1/status", url.Values{"status": {"open"}})
	if code, _ := tw.marta.post("/dom/sprawy/1/wpisy", retry); code != http.StatusOK {
		t.Fatalf("after reopening with the same token: %d", code)
	}
}

// login opens a second session (another tab or device) of a member registered by registerAndVerify.
func (e *env) login(email string) *browser {
	e.t.Helper()
	e.srv.limiter = newLimiter()
	b := e.browser()
	if code, _ := b.post("/logowanie", url.Values{"email": {email}, "password": {"bardzo-dlugie-haslo"}}); code != http.StatusOK {
		e.t.Fatalf("login %s: %d", email, code)
	}
	return b
}
