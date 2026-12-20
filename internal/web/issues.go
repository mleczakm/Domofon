package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/store"
	"github.com/mleczakm/domofon/internal/workday"
)

var tabs = []struct{ Key, Label string }{
	{"all", "Otwarte"},
	{"scheduled", "Zaplanowane"},
	{"following", "Obserwowane"},
	{"mine", "Moje"},
	{"waiting", "Czeka na zarządcę"},
	{"closed", "Zamknięte"},
}

// delay is a choice of when a message goes to the manager.
type delay struct {
	Key   string
	Label string
	hours int
}

// morningHour is when messages scheduled for the next working day go out (Warsaw time).
const morningHour = 8

var delayChoices = []delay{
	{"now", "Od razu", 0},
	{"1h", "Za godzinę", 1},
	{"3h", "Za 3 godziny", 3},
	{"12h", "Za 12 godzin", 12},
	{"24h", "Za 24 godziny", 24},
	{"workday", "Rano następnego dnia roboczego", 0},
}

// sendAt returns when a message with the given delay goes out.
func sendAt(key string, now time.Time) time.Time {
	if key == "workday" {
		return workday.NextMorning(now, morningHour)
	}
	for _, d := range delayChoices {
		if d.Key == key {
			return now.Add(time.Duration(d.hours) * time.Hour)
		}
	}
	return now
}

// delays lists the choices; the working-day one names the actual day ("Rano następnego dnia roboczego: pon. 8:00").
func delays() []delay {
	out := make([]delay, len(delayChoices))
	copy(out, delayChoices)
	for i := range out {
		if out[i].Key == "workday" {
			out[i].Label += " (" + sendTime(sendAt("workday", time.Now())) + ")"
		}
	}
	return out
}

// formDelay reads the chosen delay, falling back to the community's default.
func formDelay(r *http.Request, def string) string {
	v := r.PostFormValue("delay")
	for _, d := range delayChoices {
		if d.Key == v {
			return v
		}
	}
	return def
}

type listData struct {
	Issues     []store.Issue
	Tab        string
	Query      string
	Category   string
	Sort       string
	Counts     map[string]int
	Tabs       []struct{ Key, Label string }
	Categories []struct{ Key, Label string }

	Page, Pages, PerPage int
	Total                int
	Unread               int // unread notifications of the user in this community
	ClosedMatches        int
	PrevURL, NextURL     string
	Self                 string // this list with its parameters, for "dalej"
}

// listURL builds the list address with the parameters that differ from the defaults.
func listURL(slug, tab, q, category, sort string, page int) string {
	v := url.Values{}
	if tab != "" && tab != "all" {
		v.Set("widok", tab)
	}
	if q != "" {
		v.Set("q", q)
	}
	if category != "" {
		v.Set("kategoria", category)
	}
	if sort != "" && sort != "activity" {
		v.Set("sort", sort)
	}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	out := "/" + slug + "/"
	if enc := v.Encode(); enc != "" {
		out += "?" + enc
	}
	return out
}

func (s *Server) issueList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	qv := r.URL.Query()
	tab := qv.Get("widok")
	valid := false
	for _, x := range tabs {
		valid = valid || x.Key == tab
	}
	if !valid {
		tab = "all"
	}
	sortKey := qv.Get("sort")
	if !slices.Contains(store.SortKeys, sortKey) {
		sortKey = "activity"
	}
	category := qv.Get("kategoria")
	if !store.ValidCategory(category) {
		category = ""
	}
	query := strings.TrimSpace(qv.Get("q"))
	if n := []rune(query); len(n) > 100 {
		query = string(n[:100])
	}
	page, _ := strconv.Atoi(qv.Get("page"))
	f := store.IssueFilter{Tab: tab, Query: query, Category: category, Sort: sortKey, Page: page, Viewer: u.ID}
	pg, err := s.Store.IssuePage(ctx, t.ID, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	counts, err := s.Store.IssueCounts(ctx, t.ID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	unread, _ := s.Store.UnreadCount(ctx, t.ID, u.ID)
	d := listData{Issues: pg.Issues, Tab: tab, Query: query, Category: category, Sort: sortKey, Counts: counts, Tabs: tabs, Categories: store.Categories,
		Page: pg.Page, Pages: pg.Pages, PerPage: pg.PerPage, Total: pg.Total, Unread: unread, ClosedMatches: pg.ClosedMatches,
		Self: listURL(t.Slug, tab, query, category, sortKey, pg.Page)}
	if pg.Page > 1 {
		d.PrevURL = listURL(t.Slug, tab, query, category, sortKey, pg.Page-1)
	}
	if pg.Page < pg.Pages {
		d.NextURL = listURL(t.Slug, tab, query, category, sortKey, pg.Page+1)
	}
	v := s.view(w, r, "Sprawy – "+t.Name, d)
	v.Nav = "issues"
	s.render(w, r, http.StatusOK, "issues.html", v)
}

type issueForm struct {
	Title, Category, Visibility, Body string
	Location                          string // optional, where in the building
	Delay                             string
	Errors                            map[string]string
	// Token goes back in the hidden field "submission": the same form sent twice creates one issue.
	Token string
}

func readIssueForm(r *http.Request, defaultDelay string) issueForm {
	return issueForm{Title: trimForm(r, "title"), Category: r.PostFormValue("category"), Visibility: r.PostFormValue("visibility"), Body: trimForm(r, "body"),
		Location: trimForm(r, "location"), Delay: formDelay(r, defaultDelay), Errors: map[string]string{}, Token: r.PostFormValue("submission")}
}

// newToken is a fresh submission token for a form that is being shown.
func newToken() string { return auth.RandomToken(16) }

// submissionToken reads the token of a form. An empty one is allowed (no protection); a malformed one is not.
func submissionToken(r *http.Request) (string, bool) {
	tok := strings.TrimSpace(r.PostFormValue("submission"))
	return tok, tok == "" || store.ValidToken(tok)
}

// validate fills Errors; the same rules apply to saving and to the preview.
func (f *issueForm) validate(isMember bool) {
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
	if len([]rune(f.Location)) > 100 {
		f.Errors["location"] = "Miejsce może mieć do 100 znaków."
	}
	if !isMember {
		f.Errors["title"] = "Zakładać sprawy mogą tylko mieszkańcy tej wspólnoty."
	}
}

func (s *Server) newIssueForm(w http.ResponseWriter, r *http.Request) {
	v := s.view(w, r, "Nowa sprawa", issueForm{Category: "usterka", Visibility: "all", Delay: tenantFrom(r.Context()).SendDelay, Token: newToken()})
	v.Nav = "issues"
	s.render(w, r, http.StatusOK, "issue_new.html", v)
}

func (s *Server) createIssue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	f := readIssueForm(r, t.SendDelay)
	f.validate(memberFrom(ctx) != nil)
	if _, ok := submissionToken(r); !ok {
		f.Errors["submission"] = "Formularz wygasł. Odśwież stronę i wyślij ponownie."
	}
	if len(f.Errors) > 0 {
		v := s.view(w, r, "Nowa sprawa", f)
		v.Nav = "issues"
		s.render(w, r, http.StatusUnprocessableEntity, "issue_new.html", v)
		return
	}
	when := sendAt(f.Delay, s.Store.Now())
	issue, entry, err := s.Store.CreateIssueWith(ctx, t.ID, *u, store.NewIssue{Title: f.Title, Category: f.Category, Visibility: f.Visibility, Body: f.Body, Location: f.Location, SendAt: when, Attach: attachmentIDs(r), Token: f.Token})
	var dup *store.ErrDuplicate
	if errors.As(err, &dup) { // the same form again: show the first result, create and tell nothing more
		_ = s.Store.DeleteDraft(ctx, t.ID, u.ID, "nowa-sprawa")
		dup.EntryID = 0 // an issue is opened at its top, like after the first submission
		s.duplicate(w, r, t, dup)
		return
	}
	if errors.Is(err, store.ErrTokenReused) {
		f.Errors["submission"] = "Ten formularz został już wysłany z inną treścią. Odśwież stronę, żeby wysłać nową sprawę."
		v := s.view(w, r, "Nowa sprawa", f)
		v.Nav = "issues"
		s.render(w, r, http.StatusConflict, "issue_new.html", v)
		return
	}
	var refused store.ErrAttachment
	if errors.As(err, &refused) {
		f.Errors["attachment"] = refused.Error()
		v := s.view(w, r, "Nowa sprawa", f)
		v.Nav = "issues"
		s.render(w, r, http.StatusUnprocessableEntity, "issue_new.html", v)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.Store.DeleteDraft(ctx, t.ID, u.ID, "nowa-sprawa")
	var told map[int64]bool
	if f.Delay != "now" {
		told = s.notify(ctx, event{Kind: "scheduled", Tenant: t, Issue: issue, Entry: entry, ActorID: u.ID}, nil)
		s.setFlash(w, fmt.Sprintf("Wiadomość wyjdzie do zarządcy %s. Do tego czasu sąsiedzi mogą ją poprzeć albo zgłosić sprzeciw.", sendTime(when)))
	} else {
		s.setFlash(w, "Sprawa przekazana do wysyłki. Dostaniesz powiadomienie, gdy serwer pocztowy ją przyjmie, i gdy zarządca odpowie.")
	}
	s.notify(ctx, event{Kind: "new_issue", Tenant: t, Issue: issue, Entry: entry, ActorID: u.ID}, told)
	if f.Delay == "now" {
		s.DispatchDue(ctx)
	}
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
	issue, err := s.Store.Issue(ctx, tenantFrom(ctx).ID, n, userFrom(ctx).ID)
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
	Delay     string // the community's default delay for new messages
	Issue     store.Issue
	Entries   []store.Entry
	CanWrite  bool // author or admin may write to the manager
	IsAuthor  bool
	Manager   string
	Followers int

	Back  string      // the list the user came from ("dalej"), only inside this community, else ""
	Draft *entryDraft // typed text returned after a rejected POST; nil otherwise

	// Token goes into the hidden field "submission" of the forms on the page.
	Token string

	History    []store.Transition // changes of status, oldest first
	StatusForm *statusForm        // typed data returned after a rejected status change; nil otherwise

	Closed        bool // no new messages; reopen first
	PendingCount  int  // messages to the manager that wait to go out (scheduled, queued, retrying)
	InFlightCount int  // of them, being handed to the mail server right now
	FailedCount   int  // messages that could not be sent
}

// entryDraft is what the user typed into the form under the timeline, returned after a rejected POST.
type entryDraft struct {
	Body  string
	Kind  string // comment or to_manager
	Delay string
	Error string
}

// issueView prepares the data of the issue page.
func (s *Server) issueView(w http.ResponseWriter, r *http.Request, issue store.Issue) (View, bool) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	entries, err := s.Store.Entries(ctx, t.ID, issue.ID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return View{}, false
	}
	followers, _ := s.Store.Followers(ctx, t.ID, issue.ID)
	manager := ""
	if ms := t.Managers(); len(ms) > 0 {
		manager = ms[0]
	}
	d := issueData{Token: newToken(), Issue: issue, Entries: entries, IsAuthor: issue.AuthorID == u.ID, Manager: manager, Followers: len(followers), Delay: t.SendDelay}
	d.CanWrite = (d.IsAuthor || isAdmin(ctx)) && !issue.Closed()
	d.Closed = issue.Closed()
	d.Back = safeNextIn(t.Slug, r.URL.Query().Get("dalej"))
	d.History, err = s.Store.Transitions(ctx, t.ID, issue.ID)
	if err != nil {
		s.fail(w, r, err)
		return View{}, false
	}
	for _, e := range entries {
		if e.Kind != "to_manager" {
			continue
		}
		if e.Pending() {
			d.PendingCount++
		}
		if e.InFlight {
			d.InFlightCount++
		}
		if e.State == "failed" {
			d.FailedCount++
		}
	}
	v := s.view(w, r, fmt.Sprintf("#%d %s", issue.Number, issue.Title), d)
	v.Nav = "issues"
	v.Issue = issue.Number
	return v, true
}

func (s *Server) showIssue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	fragment := r.URL.Query().Get("fragment") == "timeline"
	if !fragment { // a live refresh of the timeline must not mark anything as read in the background
		_ = s.Store.MarkRead(ctx, t.ID, u.ID, issue.ID)
	}
	v, ok := s.issueView(w, r, issue)
	if !ok {
		return
	}
	if fragment {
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
	kind := "comment"
	if r.PostFormValue("kind") == "to_manager" {
		if issue.AuthorID != u.ID && !isAdmin(ctx) {
			http.Error(w, "Do zarządcy pisze autor sprawy.", http.StatusForbidden)
			return
		}
		kind = "to_manager"
	}
	// A rejected entry comes back as the issue page with the typed text, never as a lost form.
	reject := func(msg string) {
		if wantsJSON(r) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": msg, "body": r.PostFormValue("body"), "kind": kind})
			return
		}
		v, ok := s.issueView(w, r, issue)
		if !ok {
			return
		}
		d := v.Data.(issueData)
		d.Draft = &entryDraft{Body: r.PostFormValue("body"), Kind: kind, Delay: formDelay(r, t.SendDelay), Error: msg}
		v.Data = d
		s.render(w, r, http.StatusUnprocessableEntity, "issue.html", v)
	}
	if issue.Closed() {
		reject("Sprawa jest zamknięta. Otwórz ją ponownie, żeby napisać.")
		return
	}
	if n := len([]rune(body)); n < 2 || n > 10000 {
		reject("Wpis jest pusty albo za długi (do 10 000 znaków).")
		return
	}
	token, okToken := submissionToken(r)
	if !okToken {
		reject("Formularz wygasł. Odśwież stronę i wyślij ponownie.")
		return
	}
	draft := "sprawa-" + strconv.FormatInt(issue.Number, 10)
	// a duplicate or a refused file leaves the issue as it was
	handle := func(err error) bool {
		var dup *store.ErrDuplicate
		switch {
		case errors.As(err, &dup):
			_ = s.Store.DeleteDraft(ctx, t.ID, u.ID, draft)
			s.duplicate(w, r, t, dup)
		case errors.Is(err, store.ErrTokenReused):
			if wantsJSON(r) {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "token_reused"})
			} else {
				http.Error(w, "Ten formularz został już wysłany z inną treścią. Odśwież stronę.", http.StatusConflict)
			}
		default:
			return false
		}
		return true
	}
	_ = s.Store.FollowIfUnset(ctx, issue.ID, u.ID)
	if kind == "comment" {
		entry, err := s.Store.AddEntryWith(ctx, t.ID, issue.ID, "comment", u.ID, u.ShortName(), body, attachmentIDs(r), token)
		if handle(err) {
			return
		}
		var refused store.ErrAttachment
		if errors.As(err, &refused) {
			reject(refused.Error())
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		_ = s.Store.DeleteDraft(ctx, t.ID, u.ID, draft)
		s.notify(ctx, event{Kind: "comment", Tenant: t, Issue: issue, Entry: entry, ActorID: u.ID}, nil)
		http.Redirect(w, r, back+"#wpis-"+strconv.FormatInt(entry.ID, 10), http.StatusSeeOther)
		return
	}
	choice := formDelay(r, t.SendDelay)
	when := sendAt(choice, s.Store.Now())
	entry, err := s.Store.ScheduleMessageWith(ctx, t.ID, issue.ID, u.ID, u.ShortName(), body, when, attachmentIDs(r), token)
	if handle(err) {
		return
	}
	var refused store.ErrAttachment
	if errors.As(err, &refused) {
		reject(refused.Error())
		return
	}
	if errors.Is(err, store.ErrClosed) {
		reject("Sprawa jest zamknięta. Otwórz ją ponownie, żeby napisać.")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.Store.DeleteDraft(ctx, t.ID, u.ID, draft)
	if choice != "now" {
		s.notify(ctx, event{Kind: "scheduled", Tenant: t, Issue: issue, Entry: entry, ActorID: u.ID}, nil)
		s.setFlash(w, fmt.Sprintf("Wiadomość wyjdzie do zarządcy %s. Do tego czasu sąsiedzi mogą ją poprzeć albo zgłosić sprzeciw.", sendTime(when)))
	} else {
		s.DispatchDue(ctx)
		s.setFlash(w, "Wiadomość przekazana do wysyłki. Zobaczysz potwierdzenie, gdy serwer pocztowy ją przyjmie.")
	}
	http.Redirect(w, r, back+"#wpis-"+strconv.FormatInt(entry.ID, 10), http.StatusSeeOther)
}

// messageFromURL loads the issue and the scheduled message addressed by the URL.
func (s *Server) messageFromURL(w http.ResponseWriter, r *http.Request) (store.Issue, store.Entry, bool) {
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return issue, store.Entry{}, false
	}
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	entry, err := s.Store.EntryOf(r.Context(), tenantFrom(r.Context()).ID, issue.ID, id)
	if err != nil || entry.Kind != "to_manager" {
		s.notFound(w, r)
		return issue, entry, false
	}
	return issue, entry, true
}

// react records support or objection to a scheduled message. A vote concerns this message only.
func (s *Server) react(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, entry, ok := s.messageFromURL(w, r)
	if !ok {
		return
	}
	if issue.Visibility == "private" { // no neighbour actions on a private issue
		s.notFound(w, r)
		return
	}
	back := fmt.Sprintf("/%s/sprawy/%d#wpis-%d", t.Slug, issue.Number, entry.ID)
	if entry.State != "scheduled" {
		s.setFlash(w, "Ta wiadomość została już wysłana albo wycofana.")
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if entry.AuthorID == u.ID {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	kind := r.PostFormValue("kind")
	if kind != "support" && kind != "object" {
		kind = ""
	}
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if r := []rune(reason); len(r) > 500 {
		reason = string(r[:500])
	}
	if kind != "object" {
		reason = ""
	}
	before, err := s.Store.ReactionOf(ctx, entry.ID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.Store.SetReaction(ctx, t.ID, issue.ID, entry.ID, u.ID, kind, reason); err != nil {
		if isNotFound(err) {
			s.setFlash(w, "Ta wiadomość została już wysłana albo wycofana.")
			http.Redirect(w, r, back, http.StatusSeeOther)
			return
		}
		s.fail(w, r, err)
		return
	}
	if kind == "object" && before != "object" {
		label := u.ShortName()
		if m := memberFrom(ctx); m != nil {
			label += " (lok. " + m.Unit + ")"
		}
		if reason != "" {
			entry.Body = "Powód: " + reason
		} else {
			entry.Body = ""
		}
		s.notify(ctx, event{Kind: "objection", Tenant: t, Issue: issue, Entry: entry, ActorID: u.ID, Actor: label}, nil)
	} else {
		s.Hub.Issue(t.ID, issue)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// sendNow lets the author (or an administrator) send a scheduled message at once.
func (s *Server) sendNow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, entry, ok := s.messageFromURL(w, r)
	if !ok {
		return
	}
	if entry.AuthorID != u.ID && !isAdmin(ctx) {
		http.Error(w, "Wysłać może autor wiadomości albo administrator.", http.StatusForbidden)
		return
	}
	if moved, err := s.Store.SendNow(ctx, t.ID, entry.ID); err != nil {
		s.fail(w, r, err)
		return
	} else if moved {
		s.DispatchDue(ctx)
		s.setFlash(w, "Wiadomość przekazana do wysyłki.")
	}
	http.Redirect(w, r, fmt.Sprintf("/%s/sprawy/%d#wpis-%d", t.Slug, issue.Number, entry.ID), http.StatusSeeOther)
}

// withdraw cancels a message that has not gone out (scheduled, queued, retrying or failed).
func (s *Server) withdraw(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, entry, ok := s.messageFromURL(w, r)
	if !ok {
		return
	}
	if entry.AuthorID != u.ID && !isAdmin(ctx) {
		http.Error(w, "Wycofać może autor wiadomości albo administrator.", http.StatusForbidden)
		return
	}
	res, err := s.Store.WithdrawMessage(ctx, t.ID, issue.ID, entry.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	switch res {
	case store.Withdrawn:
		s.setFlash(w, "Wiadomość wycofana, zarządca jej nie dostanie.")
		s.Hub.Issue(t.ID, issue)
	case store.WithdrawInFlight:
		s.setFlash(w, "Wiadomość jest właśnie wysyłana, nie można jej już wycofać.")
	default:
		s.setFlash(w, "Tej wiadomości nie da się już wycofać.")
	}
	http.Redirect(w, r, fmt.Sprintf("/%s/sprawy/%d", t.Slug, issue.Number), http.StatusSeeOther)
}

// retryMessage sends a failed message again (action=resend), or records that a person verified an
// uncertain one reached the manager (action=mark_sent). An uncertain message needs confirm=1.
func (s *Server) retryMessage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, entry, ok := s.messageFromURL(w, r)
	if !ok {
		return
	}
	if entry.AuthorID != u.ID && !isAdmin(ctx) {
		http.Error(w, "Ponowić może autor wiadomości albo administrator.", http.StatusForbidden)
		return
	}
	back := fmt.Sprintf("/%s/sprawy/%d#wpis-%d", t.Slug, issue.Number, entry.ID)
	confirm := r.PostFormValue("confirm") == "1"
	if r.PostFormValue("action") == "mark_sent" {
		if !confirm {
			s.setFlash(w, "Potwierdź, że zarządca dostał tę wiadomość.")
			http.Redirect(w, r, back, http.StatusSeeOther)
			return
		}
		done, err := s.Store.MarkDelivered(ctx, t.ID, issue.ID, entry.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if done {
			s.setFlash(w, "Zapisano, że wiadomość doszła do zarządcy.")
			s.Hub.Issue(t.ID, issue)
		}
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	to, code := s.managerAddress(*t)
	if code != "" {
		s.setFlash(w, "Wspólnota nie ma poprawnego adresu zarządcy. Popraw go w ustawieniach.")
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	switch err := s.Store.RetryMessage(ctx, t.ID, issue.ID, entry.ID, to, confirm); {
	case errors.Is(err, store.ErrNeedsConfirm):
		s.setFlash(w, "Nie wiadomo, czy ta wiadomość doszła. Sprawdź to u zarządcy i potwierdź, zanim wyślesz ją ponownie.")
	case errors.Is(err, store.ErrNotFailed):
		s.setFlash(w, "Ta wiadomość nie wymaga ponowienia.")
	case errors.Is(err, store.ErrClosed):
		s.setFlash(w, "Sprawa jest zamknięta. Otwórz ją ponownie, żeby wysłać wiadomość.")
	case err != nil:
		s.fail(w, r, err)
		return
	default:
		s.DispatchDue(ctx)
		s.wakeSender()
		s.setFlash(w, "Wiadomość wróciła do wysyłki.")
		s.Hub.Issue(t.ID, issue)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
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
	if issue.Visibility == "private" { // no neighbour actions on a private issue
		s.notFound(w, r)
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
	s.Hub.Issue(tenantFrom(ctx).ID, issue)
	s.backTo(w, r, issue)
}

// statusForm is what the person typed into a status change, returned after a rejected POST.
type statusForm struct {
	Status     string
	DeclaredOn string
	Note       string
	Errors     map[string]string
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
	requested := r.PostFormValue("status")
	switch requested {
	case "open":
		requested = "waiting"
	case "in_progress", "resolved", "closed":
	default:
		http.Error(w, "Nieznany status.", http.StatusBadRequest)
		return
	}
	change := store.StatusChange{To: requested, DeclaredOn: trimForm(r, "declared_on"), Note: trimForm(r, "note")}
	rejected := func(code int, errs map[string]string) {
		if wantsJSON(r) {
			writeJSON(w, code, map[string]any{"errors": errs})
			return
		}
		v, ok := s.issueView(w, r, issue)
		if !ok {
			return
		}
		d := v.Data.(issueData)
		d.StatusForm = &statusForm{Status: r.PostFormValue("status"), DeclaredOn: change.DeclaredOn, Note: r.PostFormValue("note"), Errors: errs}
		v.Data = d
		s.render(w, r, code, "issue.html", v)
	}
	if errs := change.Validate(s.Store.Now()); len(errs) > 0 {
		rejected(http.StatusUnprocessableEntity, errs)
		return
	}
	var entry store.Entry
	switch requested {
	case "waiting": // reopening
		if !issue.Closed() && issue.Status != "resolved" {
			s.backTo(w, r, issue)
			return
		}
		var err error
		if entry, err = s.Store.ChangeStatus(ctx, t.ID, issue.ID, *u, change); err != nil {
			s.fail(w, r, err)
			return
		}
	case "in_progress", "resolved":
		var err error
		entry, err = s.Store.ChangeStatus(ctx, t.ID, issue.ID, *u, change)
		if errors.Is(err, store.ErrClosed) {
			if wantsJSON(r) {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "closed"})
				return
			}
			s.setFlash(w, "Sprawa jest zamknięta. Otwórz ją ponownie, żeby zmienić status.")
			s.backTo(w, r, issue)
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
	default: // closed
		if issue.Closed() {
			s.backTo(w, r, issue)
			return
		}
		res, err := s.Store.CloseIssue(ctx, t.ID, issue.ID, *u, r.PostFormValue("cancel_pending") == "1")
		var pending *store.PendingError
		if errors.As(err, &pending) {
			// nothing changed: the person decides again, knowing what closing would cancel
			if wantsJSON(r) {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "pending_deliveries", "pending": pending.Pending, "in_flight": pending.InFlight})
				return
			}
			s.setFlash(w, fmt.Sprintf("Sprawa ma %s czekających na wysłanie. Zamknięcie je anuluje; potwierdź albo wróć bez zmian.", plural(pending.Pending, "wiadomość", "wiadomości", "wiadomości")))
			http.Redirect(w, r, fmt.Sprintf("/%s/sprawy/%d?zamkniecie=potwierdz", t.Slug, issue.Number), http.StatusSeeOther)
			return
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		entry = res.Entry
		if res.InFlight > 0 {
			s.setFlash(w, "Sprawa zamknięta. Jedna wiadomość była już przekazywana do serwera pocztowego i zostanie zapisana w historii.")
		}
	}
	issue.Status = requested
	s.notify(ctx, event{Kind: "status", Tenant: t, Issue: issue, Entry: entry, ActorID: u.ID}, nil)
	if requested == "resolved" && issue.AuthorID != u.ID {
		// the author is asked to confirm, whether or not they follow the issue
		text := fmt.Sprintf("Sprawa #%d %s została oznaczona jako rozwiązana. Potwierdź naprawę albo wznów sprawę.", issue.Number, issue.Title)
		if nid, fresh, err := s.Store.AddNotificationOnceID(ctx, t.ID, issue.AuthorID, issue.ID, "resolved", text, "resolved:"+strconv.FormatInt(entry.ID, 10)); err == nil && fresh {
			s.queuePush(ctx, t.ID, nid)
		}
		s.Hub.Issue(t.ID, issue)
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": requested, "status_label": store.StatusLabelFor(requested)})
		return
	}
	s.backTo(w, r, issue)
}

// wantsJSON reports a script (fetch) asking for a machine-readable answer.
func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json") || r.Header.Get("X-Requested-With") == "fetch"
}

// backTo returns to the page the form was on (list or issue).
func (s *Server) backTo(w http.ResponseWriter, r *http.Request, issue store.Issue) {
	slug := tenantFrom(r.Context()).Slug
	if next := safeNextIn(slug, r.PostFormValue("dalej")); next != "" {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/%s/sprawy/%d", slug, issue.Number), http.StatusSeeOther)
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
	p.NotifyScheduled, p.EmailScheduled, p.NotifySent, p.EmailSent = on("notify_scheduled"), on("email_scheduled"), on("notify_sent"), on("email_sent")
	p.FollowManager, p.EmailManager = on("follow_manager"), on("email_manager")
	// the digest settings are read only when the form sends them
	if v, sent := r.PostForm["digest"]; sent && len(v) > 0 {
		if v[0] != "off" && v[0] != "daily" {
			http.Error(w, "Nieznany tryb skrótu.", http.StatusUnprocessableEntity)
			return
		}
		p.Digest = v[0]
	}
	if v := strings.TrimSpace(r.PostFormValue("digest_hour")); v != "" {
		h, err := strconv.Atoi(v)
		if err != nil || h < 6 || h > 20 {
			http.Error(w, "Godzina skrótu to liczba od 6 do 20.", http.StatusUnprocessableEntity)
			return
		}
		p.DigestHour = h
	}
	if err := s.Store.UpdatePrefs(ctx, p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.setFlash(w, "Zapisano ustawienia powiadomień.")
	http.Redirect(w, r, "/"+tenantFrom(ctx).Slug+"/ustawienia", http.StatusSeeOther)
}

// duplicate answers a form that was already submitted: the person lands where the first submission went.
func (s *Server) duplicate(w http.ResponseWriter, r *http.Request, t *store.Tenant, dup *store.ErrDuplicate) {
	issue, err := s.Store.IssueByID(r.Context(), t.ID, dup.IssueID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	url := fmt.Sprintf("/%s/sprawy/%d", t.Slug, issue.Number)
	if dup.EntryID > 0 {
		url += "#wpis-" + strconv.FormatInt(dup.EntryID, 10)
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "duplicate": true, "url": url})
		return
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}
