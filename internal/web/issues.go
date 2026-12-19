package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/store"
)

var tabs = []struct{ Key, Label string }{
	{"all", "Otwarte"},
	{"following", "Obserwowane"},
	{"mine", "Moje"},
	{"waiting", "Czeka na zarządcę"},
	{"closed", "Zamknięte"},
}

type listData struct {
	Issues []store.Issue
	Tab    string
	Query  string
	Counts map[string]int
	Tabs   []struct{ Key, Label string }
}

func (s *Server) issueList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	tab := r.URL.Query().Get("widok")
	valid := false
	for _, x := range tabs {
		valid = valid || x.Key == tab
	}
	if !valid {
		tab = "all"
	}
	f := store.IssueFilter{Tab: tab, Query: r.URL.Query().Get("q"), Viewer: u.ID, Admin: isAdmin(ctx)}
	issues, err := s.Store.Issues(ctx, t.ID, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	counts, err := s.Store.IssueCounts(ctx, t.ID, u.ID, f.Admin)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(w, r, "Sprawy – "+t.Name, listData{Issues: issues, Tab: tab, Query: f.Query, Counts: counts, Tabs: tabs})
	v.Nav = "issues"
	s.render(w, r, http.StatusOK, "issues.html", v)
}

type issueForm struct {
	Title, Category, Visibility, Body string
	Errors                            map[string]string
}

func (s *Server) newIssueForm(w http.ResponseWriter, r *http.Request) {
	v := s.view(w, r, "Nowa sprawa", issueForm{Category: "usterka", Visibility: "all"})
	v.Nav = "issues"
	s.render(w, r, http.StatusOK, "issue_new.html", v)
}

func (s *Server) createIssue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	f := issueForm{Title: trimForm(r, "title"), Category: r.PostFormValue("category"), Visibility: r.PostFormValue("visibility"), Body: trimForm(r, "body"), Errors: map[string]string{}}
	if n := len([]rune(f.Title)); n < 5 || n > 140 {
		f.Errors["title"] = "Tytuł powinien mieć od 5 do 140 znaków."
	}
	if !store.ValidCategory(f.Category) {
		f.Errors["category"] = "Wybierz kategorię."
	}
	if f.Visibility != "all" && f.Visibility != "private" {
		f.Errors["visibility"] = "Wybierz, kto widzi sprawę."
	}
	if n := len([]rune(f.Body)); n < 10 || n > 10000 {
		f.Errors["body"] = "Opisz sprawę (od 10 do 10 000 znaków)."
	}
	m := memberFrom(ctx)
	if m == nil {
		f.Errors["title"] = "Zakładać sprawy mogą tylko mieszkańcy tej wspólnoty."
	}
	if len(f.Errors) > 0 {
		v := s.view(w, r, "Nowa sprawa", f)
		v.Nav = "issues"
		s.render(w, r, http.StatusUnprocessableEntity, "issue_new.html", v)
		return
	}
	issue, entry, err := s.Store.CreateIssue(ctx, t.ID, *u, f.Title, f.Category, f.Visibility, f.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.mailManager(ctx, t, issue, entry, *u, m.Unit, m.Role, true); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(ctx, event{Kind: "new_issue", Tenant: t, Issue: issue, Entry: entry, ActorID: u.ID})
	s.setFlash(w, "Sprawa wysłana do zarządcy. Dostaniesz powiadomienie, gdy odpowie.")
	http.Redirect(w, r, fmt.Sprintf("/%s/sprawy/%d", t.Slug, issue.Number), http.StatusSeeOther)
}

// loadIssue returns the issue from the URL if the user may see it.
func (s *Server) loadIssue(w http.ResponseWriter, r *http.Request) (store.Issue, bool) {
	ctx := r.Context()
	n, err := strconv.ParseInt(chi.URLParam(r, "n"), 10, 64)
	if err != nil {
		s.notFound(w, r)
		return store.Issue{}, false
	}
	issue, err := s.Store.Issue(ctx, tenantFrom(ctx).ID, n, userFrom(ctx).ID, isAdmin(ctx))
	if err != nil {
		if isNotFound(err) {
			s.notFound(w, r)
		} else {
			s.fail(w, r, err)
		}
		return store.Issue{}, false
	}
	return issue, true
}

type issueData struct {
	Issue     store.Issue
	Entries   []store.Entry
	CanWrite  bool // author or admin may write to the manager
	IsAuthor  bool
	Manager   string
	Followers int
}

func (s *Server) showIssue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	entries, err := s.Store.Entries(ctx, t.ID, issue.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.Store.MarkRead(ctx, t.ID, u.ID, issue.ID)
	followers, _ := s.Store.Followers(ctx, t.ID, issue.ID)
	manager := ""
	if ms := t.Managers(); len(ms) > 0 {
		manager = ms[0]
	}
	d := issueData{Issue: issue, Entries: entries, IsAuthor: issue.AuthorID == u.ID, Manager: manager, Followers: len(followers)}
	d.CanWrite = d.IsAuthor || isAdmin(ctx)
	v := s.view(w, r, fmt.Sprintf("#%d %s", issue.Number, issue.Title), d)
	v.Nav = "issues"
	v.Issue = issue.Number
	if r.URL.Query().Get("fragment") == "timeline" {
		s.renderBlock(w, "issue.html", "timeline", v)
		return
	}
	s.render(w, r, http.StatusOK, "issue.html", v)
}

func (s *Server) addEntry(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	back := fmt.Sprintf("/%s/sprawy/%d", t.Slug, issue.Number)
	body := strings.TrimSpace(r.PostFormValue("body"))
	if n := len([]rune(body)); n < 2 || n > 10000 {
		s.setFlash(w, "Wpis jest pusty albo za długi.")
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	kind := "comment"
	if r.PostFormValue("kind") == "to_manager" {
		if issue.AuthorID != u.ID && !isAdmin(ctx) {
			http.Error(w, "Do zarządcy pisze autor sprawy.", http.StatusForbidden)
			return
		}
		kind = "to_manager"
	}
	entry, err := s.Store.AddEntry(ctx, t.ID, issue.ID, kind, u.ID, u.ShortName(), body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.Store.FollowIfUnset(ctx, issue.ID, u.ID)
	if kind == "to_manager" {
		unit, role := issue.AuthorUnit, issue.AuthorRole
		if m := memberFrom(ctx); m != nil {
			unit, role = m.Unit, m.Role
		}
		if err := s.mailManager(ctx, t, issue, entry, *u, unit, role, false); err != nil {
			s.fail(w, r, err)
			return
		}
		s.setFlash(w, "Wiadomość wysłana do zarządcy.")
	}
	s.notify(ctx, event{Kind: kind, Tenant: t, Issue: issue, Entry: entry, ActorID: u.ID})
	http.Redirect(w, r, back+"#wpis-"+strconv.FormatInt(entry.ID, 10), http.StatusSeeOther)
}

func (s *Server) toggleFollow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	if err := s.Store.SetFollow(ctx, issue.ID, userFrom(ctx).ID, !issue.Following); err != nil {
		s.fail(w, r, err)
		return
	}
	s.backTo(w, r, issue)
}

func (s *Server) toggleSupport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	if issue.AuthorID == userFrom(ctx).ID {
		s.backTo(w, r, issue)
		return
	}
	if err := s.Store.SetSupport(ctx, issue.ID, userFrom(ctx).ID, !issue.Supporting); err != nil {
		s.fail(w, r, err)
		return
	}
	s.Hub.Broadcast(tenantFrom(ctx).ID, "issue", map[string]any{"number": issue.Number})
	s.backTo(w, r, issue)
}

func (s *Server) setStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	if issue.AuthorID != u.ID && !isAdmin(ctx) {
		http.Error(w, "Status zmienia autor sprawy albo administrator.", http.StatusForbidden)
		return
	}
	status := "closed"
	if r.PostFormValue("status") == "open" {
		status = "waiting"
	}
	entry, err := s.Store.SetIssueStatus(ctx, t.ID, issue.ID, status, *u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	issue.Status = status
	s.notify(ctx, event{Kind: "status", Tenant: t, Issue: issue, Entry: entry, ActorID: u.ID})
	s.backTo(w, r, issue)
}

// backTo returns to the page the form was on (list or issue).
func (s *Server) backTo(w http.ResponseWriter, r *http.Request, issue store.Issue) {
	if next := safeNext(r.PostFormValue("dalej")); next != "" {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/%s/sprawy/%d", tenantFrom(r.Context()).Slug, issue.Number), http.StatusSeeOther)
}

func (s *Server) notifications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	list, err := s.Store.Notifications(ctx, t.ID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(w, r, "Powiadomienia", list)
	v.Nav = "notifications"
	s.render(w, r, http.StatusOK, "notifications.html", v)
}

func (s *Server) markRead(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	if err := s.Store.MarkRead(ctx, t.ID, userFrom(ctx).ID, 0); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/"+t.Slug+"/powiadomienia", http.StatusSeeOther)
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	v := s.view(w, r, "Ustawienia", nil)
	v.Nav = "settings"
	s.render(w, r, http.StatusOK, "settings.html", v)
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	m := memberFrom(ctx)
	if m == nil {
		http.Error(w, "Ustawienia ma tylko członek wspólnoty.", http.StatusForbidden)
		return
	}
	on := func(k string) bool { return r.PostFormValue(k) == "1" }
	p := *m
	p.FollowNew, p.EmailReply, p.EmailNew, p.EmailComment, p.EmailStatus = on("follow_new"), on("email_reply"), on("email_new"), on("email_comment"), on("email_status")
	if err := s.Store.UpdatePrefs(ctx, p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.setFlash(w, "Zapisano ustawienia powiadomień.")
	http.Redirect(w, r, "/"+tenantFrom(ctx).Slug+"/ustawienia", http.StatusSeeOther)
}
