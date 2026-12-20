package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

// managerReply feeds a mail from the manager through the webhook.
func (e *env) managerReply(subject, text, msgID string) {
	e.t.Helper()
	raw := "From: Zarządca <zarzadca@administrator24.pl>\r\nSubject: " + subject + "\r\nMessage-ID: <" + msgID + "@administrator24.pl>\r\n\r\n" + text
	if code, out := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || !strings.Contains(out, "matched") {
		e.t.Fatalf("manager reply: %d %s", code, out)
	}
}

func (tw town) status(b *browser, n int, form url.Values) (int, map[string]any) {
	tw.e.t.Helper()
	code, raw := b.request(http.MethodPost, fmt.Sprintf("/%s/sprawy/%d/status", tw.slug, n), form, "application/json")
	var out map[string]any
	_ = json.Unmarshal(raw, &out) // plain-text refusals are not JSON
	return code, out
}

func (tw town) issueStatus(n int64) store.Issue { return tw.issue(n) }

func (tw town) history(n int64) []store.Transition {
	tw.e.t.Helper()
	h, err := tw.e.st.Transitions(context.Background(), tw.tenant.ID, tw.issue(n).ID)
	if err != nil {
		tw.e.t.Fatal(err)
	}
	return h
}

func TestOrderingAServiceDoesNotEndTheIssueAndTheAuthorConfirms(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	if got := tw.issueStatus(1).Status; got != "waiting" {
		t.Fatalf("after sending: %s", got)
	}
	// the manager answers "we ordered a service": that is an answer, not the end
	e.managerReply("Re: [Dom #1] Brama garażowa", "Zamówiliśmy serwis.", "r1")
	if got := tw.issueStatus(1).Status; got != "answered" {
		t.Fatalf("after the reply: %s", got)
	}
	// declared realization
	future := time.Now().AddDate(0, 0, 10).Format(store.DateLayout)
	code, _ := tw.status(tw.jan, 1, url.Values{"status": {"in_progress"}, "declared_on": {future}, "note": {"Serwis w przyszłym tygodniu"}})
	if code != http.StatusOK {
		t.Fatalf("in_progress: %d", code)
	}
	i := tw.issueStatus(1)
	if i.Status != "in_progress" || i.DeclaredOn.Format(store.DateLayout) != future || i.StatusLabel() != "W realizacji" || i.Closed() {
		t.Fatalf("in progress: %+v", i)
	}
	// a manager's reply keeps it in progress
	e.managerReply("Re: [Dom #1] Brama garażowa", "Termin potwierdzony.", "r2")
	if got := tw.issueStatus(1).Status; got != "in_progress" {
		t.Fatalf("a reply changed the status of an issue in progress: %s", got)
	}
	// a neighbour cannot change the status
	if code, _ := tw.status(tw.marta, 1, url.Values{"status": {"resolved"}, "note": {"Naprawione"}}); code != http.StatusForbidden {
		t.Fatalf("a neighbour changed the status: %d", code)
	}
	// resolving needs a description of what was done
	if code, out := tw.status(tw.admin, 1, url.Values{"status": {"resolved"}, "note": {" "}}); code != http.StatusUnprocessableEntity || out["errors"] == nil {
		t.Fatalf("resolved without a note: %d %v", code, out)
	}
	if got := tw.issueStatus(1).Status; got != "in_progress" {
		t.Fatalf("a rejected change moved the issue: %s", got)
	}
	// the administrator marks it resolved; the author is asked to confirm
	if code, _ := tw.status(tw.admin, 1, url.Values{"status": {"resolved"}, "note": {"Brama wyregulowana, siłownik wymieniony"}}); code != http.StatusOK {
		t.Fatalf("resolved: %d", code)
	}
	i = tw.issueStatus(1)
	if i.Status != "resolved" || i.ResolutionNote == "" || i.ResolvedAt.IsZero() || !i.DeclaredOn.IsZero() || i.Closed() {
		t.Fatalf("resolved: %+v", i)
	}
	if e.notices(tw.janEmail, "resolved") != 1 {
		t.Fatal("the author was not asked to confirm")
	}
	// the author confirms
	if code, _ := tw.status(tw.jan, 1, url.Values{"status": {"closed"}}); code != http.StatusOK {
		t.Fatalf("confirm: %d", code)
	}
	if got := tw.issueStatus(1); got.Status != "closed" {
		t.Fatalf("confirm: %+v", got)
	}
	h := tw.history(1)
	var path []string
	for _, x := range h {
		path = append(path, x.From+">"+x.To+":"+x.Reason)
	}
	want := []string{">scheduled:manual", "scheduled>waiting:message", "waiting>answered:reply", "answered>in_progress:manual", "in_progress>resolved:manual", "resolved>closed:author_confirmed"}
	if strings.Join(path, " ") != strings.Join(want, " ") {
		t.Fatalf("history:\n got %v\nwant %v", path, want)
	}
	for _, x := range h {
		if x.To == "resolved" && (x.Note != "Brama wyregulowana, siłownik wymieniony" || x.System) {
			t.Fatalf("resolved transition: %+v", x)
		}
		if x.To == "in_progress" && x.DeclaredOn.Format(store.DateLayout) != future {
			t.Fatalf("declared date lost: %+v", x)
		}
	}
}

func TestResolvedIssueComesBackOnReplyMessageOrReopening(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Cieknący dach", "all", "now")
	e.flush()
	resolve := func() {
		t.Helper()
		if code, _ := tw.status(tw.jan, 1, url.Values{"status": {"resolved"}, "note": {"Dach załatany"}}); code != http.StatusOK {
			t.Fatal(code)
		}
	}
	// 1. the manager replies after it was marked resolved: the issue is answered again
	resolve()
	e.managerReply("Re: [Dom #1] Cieknący dach", "Jeszcze sprawdzimy.", "r1")
	i := tw.issueStatus(1)
	if i.Status != "answered" || i.ReopenedCount != 1 || i.ResolutionNote != "" || !i.ResolvedAt.IsZero() {
		t.Fatalf("reply after resolved: %+v", i)
	}
	// 2. a new message to the manager after it was marked resolved: back to waiting
	resolve()
	if code, _ := tw.jan.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"to_manager"}, "body": {"Dach znów przecieka."}, "delay": {"now"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	e.flush()
	i = tw.issueStatus(1)
	if i.Status != "waiting" || i.ReopenedCount != 2 {
		t.Fatalf("message after resolved: %+v", i)
	}
	// 3. the author reopens an issue that was marked resolved
	resolve()
	if code, _ := tw.status(tw.jan, 1, url.Values{"status": {"open"}, "note": {"Nadal cieknie"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	i = tw.issueStatus(1)
	if i.Status != "waiting" || i.ReopenedCount != 3 {
		t.Fatalf("reopen from resolved: %+v", i)
	}
	// 4. closed: a late reply stays in the history, the issue stays closed; in_progress cannot be set
	if code, _ := tw.status(tw.jan, 1, url.Values{"status": {"closed"}, "cancel_pending": {"1"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	e.managerReply("Re: [Dom #1] Cieknący dach", "Późna odpowiedź.", "r2")
	if got := tw.issueStatus(1).Status; got != "closed" {
		t.Fatalf("late reply reopened the issue: %s", got)
	}
	if code, out := tw.status(tw.jan, 1, url.Values{"status": {"in_progress"}}); code != http.StatusConflict || out["error"] != "closed" {
		t.Fatalf("in_progress on a closed issue: %d %v", code, out)
	}
	if code, _ := tw.status(tw.jan, 1, url.Values{"status": {"open"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if got := tw.issueStatus(1); got.Status != "waiting" || got.ReopenedCount != 4 {
		t.Fatalf("reopen from closed: %+v", got)
	}
	// "open" on an issue that is open does nothing
	before := len(tw.history(1))
	tw.status(tw.jan, 1, url.Values{"status": {"open"}})
	if len(tw.history(1)) != before {
		t.Fatal("reopening an open issue wrote history")
	}
}

func TestStatusChangeValidation(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Cieknący dach", "all", "1h")
	past := time.Now().AddDate(0, 0, -3).Format(store.DateLayout)
	far := time.Now().AddDate(3, 0, 0).Format(store.DateLayout)
	for _, c := range []struct {
		form url.Values
		key  string
	}{
		{url.Values{"status": {"in_progress"}, "declared_on": {past}}, "declared_on"},
		{url.Values{"status": {"in_progress"}, "declared_on": {far}}, "declared_on"},
		{url.Values{"status": {"in_progress"}, "declared_on": {"jutro"}}, "declared_on"},
		{url.Values{"status": {"in_progress"}, "note": {strings.Repeat("x", 1001)}}, "note"},
		{url.Values{"status": {"resolved"}}, "note"},
		{url.Values{"status": {"resolved"}, "note": {strings.Repeat("x", 2001)}}, "note"},
	} {
		code, out := tw.status(tw.jan, 1, c.form)
		errs, _ := out["errors"].(map[string]any)
		if code != http.StatusUnprocessableEntity || errs[c.key] == nil {
			t.Fatalf("%v: %d %v", c.form, code, out)
		}
	}
	if code, _ := tw.status(tw.jan, 1, url.Values{"status": {"wybuchla"}}); code != http.StatusBadRequest {
		t.Fatalf("unknown status: %d", code)
	}
	if got := tw.issueStatus(1).Status; got != "scheduled" {
		t.Fatalf("a rejected change moved the issue: %s", got)
	}
	// in the page (no JSON) the typed text comes back with the rejection
	code, body := tw.jan.post("/dom/sprawy/1/status", url.Values{"status": {"resolved"}, "note": {"x"}})
	if code != http.StatusUnprocessableEntity || strings.Contains(body, "panic") {
		t.Fatalf("page rejection: %d", code)
	}
}

func TestPrivateIssueHistoryIsForItsAuthorOnly(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Prywatna sprawa o pleśni", "private", "now")
	if code, _ := tw.status(tw.marta, 1, url.Values{"status": {"resolved"}, "note": {"Załatwione"}}); code != http.StatusNotFound {
		t.Fatalf("a neighbour touched a private issue: %d", code)
	}
	if code, _ := tw.status(tw.admin, 1, url.Values{"status": {"resolved"}, "note": {"Załatwione"}}); code != http.StatusNotFound {
		t.Fatalf("an administrator touched a private issue: %d", code)
	}
	if code, _ := tw.status(tw.jan, 1, url.Values{"status": {"resolved"}, "note": {"Załatwione"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if e.notices("marta@dom.example.com", "status") != 0 || e.notices("admin@dom.example.com", "status") != 0 {
		t.Fatal("a private status change was announced to neighbours")
	}
}

func TestSimilarIssuesFindOpenThreadsOfTheCommunityOnly(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	other := e.town("inna", "zarzadca@administrator24.pl", "", "admin@inna.example.com")
	tw.newIssue(tw.marta, "Brama garażowa nie zamyka się", "all", "1h")
	tw.newIssue(tw.marta, "Prywatna brama garażowa Marty", "private", "1h")
	tw.newIssue(tw.piotr, "Zamknięta brama garażowa", "all", "1h")
	if code, _ := tw.piotr.post("/dom/sprawy/3/status", url.Values{"status": {"closed"}, "cancel_pending": {"1"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	other.newIssue(other.marta, "Brama garażowa u sąsiadów", "all", "1h")
	tw.newIssue(tw.piotr, "Cieknący dach nad klatką", "all", "1h")

	type sug struct {
		Number  int64  `json:"number"`
		Title   string `json:"title"`
		CanJoin bool   `json:"can_join"`
		URL     string `json:"url"`
	}
	var out struct {
		Suggestions []sug `json:"suggestions"`
	}
	get := func(b *browser, q string) []sug {
		t.Helper()
		out.Suggestions = nil
		if code := b.getJSON("/dom/sprawy/podobne?"+q, &out); code != http.StatusOK {
			t.Fatalf("%s: %d", q, code)
		}
		return out.Suggestions
	}
	got := get(tw.jan, "title="+url.QueryEscape("Brama garazowa"))
	if len(got) != 1 || got[0].Number != 1 || !got[0].CanJoin || got[0].URL != "/dom/sprawy/1" {
		t.Fatalf("jan's suggestions: %+v", got)
	}
	// the author sees her own private issue, flagged as not joinable; nobody else sees it
	got = get(tw.marta, "title="+url.QueryEscape("brama garażowa"))
	if len(got) != 2 {
		t.Fatalf("marta's suggestions: %+v", got)
	}
	for _, g := range got {
		if g.Number == 2 && g.CanJoin {
			t.Fatal("a private issue of the viewer can be joined")
		}
		if g.Number == 1 && g.CanJoin {
			t.Fatal("her own issue can be joined")
		}
		if g.Number == 3 || g.Number == 4 {
			t.Fatalf("closed or foreign issue suggested: %+v", g)
		}
	}
	for _, g := range get(tw.admin, "title=brama+garażowa") {
		if g.Number == 2 {
			t.Fatal("an administrator got a private issue title")
		}
	}
	// declensions and missing diacritics still match; short or odd input gives nothing and never fails
	if got := get(tw.jan, "title="+url.QueryEscape("brama garażowej")); len(got) != 1 {
		t.Fatalf("declension: %+v", got)
	}
	for _, q := range []string{"", "title=br", "title=%25%25%25", "title=" + strings.Repeat("a", 500), "title=brama&kategoria=nie-ma"} {
		get(tw.jan, q)
	}
	// at most three
	for i := 0; i < 5; i++ {
		tw.newIssue(tw.piotr, fmt.Sprintf("Winda %d nie działa", i), "all", "1h")
	}
	if got := get(tw.jan, "title=winda"); len(got) != 3 {
		t.Fatalf("limit: %d", len(got))
	}
	// the form is never blocked: a new issue is created whatever the suggestions said
	tw.newIssue(tw.jan, "Brama garażowa jeszcze raz", "all", "1h")
}

func TestLocationIsSavedPreviewedAndMailed(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	form := url.Values{"title": {"Wilgoć w piwnicy"}, "category": {"usterka"}, "visibility": {"all"}, "body": {"Na ścianie jest grzyb od tygodnia."}, "delay": {"now"}, "location": {"klatka B, piwnica"}}
	_, pv := tw.jan.previewJSON("/dom/sprawy/podglad", form)
	if !pv.OK || !strings.Contains(pv.Preview.Body, "Miejsce: klatka B, piwnica") {
		t.Fatalf("preview: %+v", pv)
	}
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusOK {
		t.Fatal(code)
	}
	if got := tw.issue(1).Location; got != "klatka B, piwnica" {
		t.Fatalf("location: %q", got)
	}
	var sent store.OutMail
	for _, m := range e.outbox() {
		if m.To == "zarzadca@administrator24.pl" {
			sent = m
		}
	}
	if sent.Body != pv.Preview.Body {
		t.Fatal("the mail differs from the preview")
	}
	form.Set("location", strings.Repeat("x", 101))
	_, pv = tw.jan.previewJSON("/dom/sprawy/podglad", form)
	if pv.OK || pv.Errors["location"] == "" {
		t.Fatalf("long location accepted: %+v", pv)
	}
}

func jsonUnmarshal(raw []byte, v any) error { return json.Unmarshal(raw, v) }
