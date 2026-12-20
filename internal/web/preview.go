package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

// mailPreview is what would go to the manager. It is built by the same function as the real e-mail.
type mailPreview struct {
	To            string   `json:"to"`
	ToAll         []string `json:"to_all"`
	RecipientOK   bool     `json:"recipient_ok"`
	From          string   `json:"from"`
	ReplyTo       string   `json:"reply_to"`
	Subject       string   `json:"subject"`
	Body          string   `json:"body"`
	Scope         string   `json:"scope"`
	Visibility    string   `json:"visibility"`
	Private       bool     `json:"private"`
	SendAt        string   `json:"send_at"`
	SendLabel     string   `json:"send_label"`
	Immediate     bool     `json:"immediate"`
	CountsVary    bool     `json:"counts_variable"`
	CountsNote    string   `json:"counts_note,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
	RecipientNote string   `json:"recipient_note,omitempty"`
}

type previewResponse struct {
	OK      bool              `json:"ok"`
	Errors  map[string]string `json:"errors"`
	Preview *mailPreview      `json:"preview,omitempty"`
}

// buildPreview renders the e-mail of a message that would be written now. Nothing is saved or sent.
func (s *Server) buildPreview(r *http.Request, issue store.Issue, body, delayKey string, counts store.Counts) (*mailPreview, error) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	unit, role := "", ""
	if m := memberFrom(ctx); m != nil {
		unit, role = m.Unit, m.Role
	}
	entry := store.Entry{Kind: "to_manager", Body: body, AuthorID: u.ID}
	out, err := s.managerMail(ctx, t, issue, entry, *u, unit, role, counts)
	if err != nil {
		return nil, err
	}
	to, code := s.managerAddress(*t)
	p := &mailPreview{
		To: to, ToAll: t.Managers(), RecipientOK: code == "",
		From: out.FromName, ReplyTo: out.ReplyTo, Subject: out.Subject, Body: out.Body,
		Visibility: issue.Visibility, Private: issue.Visibility == "private",
		Immediate: delayKey == "now",
	}
	if p.ToAll == nil {
		p.ToAll = []string{}
	}
	switch code {
	case "":
	case store.FailRecipientMissing:
		p.RecipientNote = "Wspólnota nie ma ustawionego adresu zarządcy. Wiadomość nie zostanie wysłana, dopóki administrator go nie poda."
		p.Warnings = append(p.Warnings, p.RecipientNote)
	default:
		p.RecipientNote = "Adres zarządcy w ustawieniach wspólnoty jest nieprawidłowy. Wiadomość nie zostanie wysłana, dopóki administrator go nie poprawi."
		p.Warnings = append(p.Warnings, p.RecipientNote)
	}
	when := sendAt(delayKey, s.Store.Now())
	p.SendAt = when.UTC().Format(time.RFC3339)
	if p.Immediate {
		p.SendLabel = "od razu"
	} else {
		p.SendLabel = sendTime(when)
	}
	target := "do zarządcy (" + strings.Join(p.ToAll, ", ") + ")"
	if len(p.ToAll) == 0 {
		target = "do zarządcy (brak adresu)"
	}
	if p.Private {
		p.Scope = "Wiadomość pójdzie " + target + ". Sprawę widzisz tylko Ty i zarządca; sąsiedzi nie dostaną powiadomienia i nie mogą jej poprzeć."
	} else if p.Immediate {
		p.Scope = "Wiadomość pójdzie " + target + " od razu. Sąsiedzi widzą sprawę."
	} else {
		p.Scope = "Wiadomość pójdzie " + target + " " + p.SendLabel + ". Do tego czasu sąsiedzi widzą sprawę i mogą ją poprzeć albo zgłosić sprzeciw."
	}
	if !p.Immediate && !p.Private {
		p.CountsVary = true
		p.CountsNote = "Liczba lokali popierających wiadomość może się zmienić do chwili wysyłki; list pokaże stan z tej chwili."
	}
	return p, nil
}

// previewNewIssue answers "what would go out" for the form of a new issue. It saves nothing.
func (s *Server) previewNewIssue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	f := readIssueForm(r, t.SendDelay)
	f.validate(memberFrom(ctx) != nil)
	if len(f.Errors) > 0 {
		writeJSON(w, http.StatusOK, previewResponse{OK: false, Errors: f.Errors})
		return
	}
	next, err := s.Store.NextIssueNumber(ctx, t.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	issue := store.Issue{TenantID: t.ID, Number: next, Title: f.Title, Category: f.Category, Visibility: f.Visibility, Location: f.Location}
	// the author's flat supports its own message; there are no other votes yet
	p, err := s.buildPreview(r, issue, f.Body, f.Delay, store.Counts{Affected: 1, Support: 1})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, previewResponse{OK: true, Errors: map[string]string{}, Preview: p})
}

// previewEntry answers the same for a new message in an existing issue.
func (s *Server) previewEntry(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	if issue.AuthorID != u.ID && !isAdmin(ctx) {
		http.Error(w, "Do zarządcy pisze autor sprawy.", http.StatusForbidden)
		return
	}
	errs := map[string]string{}
	body := trimForm(r, "body")
	if n := len([]rune(body)); n < 2 || n > 10000 {
		errs["body"] = "Wpis jest pusty albo za długi (do 10 000 znaków)."
	}
	if issue.Closed() {
		errs["issue"] = "Sprawa jest zamknięta. Otwórz ją ponownie, żeby napisać."
	}
	if len(errs) > 0 {
		writeJSON(w, http.StatusOK, previewResponse{OK: false, Errors: errs})
		return
	}
	counts, err := s.Store.MessageCounts(ctx, t.ID, issue.ID, 0, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p, err := s.buildPreview(r, issue, body, formDelay(r, t.SendDelay), counts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, previewResponse{OK: true, Errors: map[string]string{}, Preview: p})
}

// similarIssues suggests open issues that look like the one being written. It never blocks the form:
// whatever the input, the answer is 200 with a (possibly empty) list.
func (s *Server) similarIssues(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	q := r.URL.Query()
	category := q.Get("kategoria")
	if !store.ValidCategory(category) {
		category = ""
	}
	title, location := q.Get("title"), q.Get("lokalizacja")
	if n := []rune(title); len(n) > 140 {
		title = string(n[:140])
	}
	if n := []rune(location); len(n) > 100 {
		location = string(n[:100])
	}
	found, err := s.Store.Similar(ctx, t.ID, u.ID, title, category, location, 3)
	if err != nil {
		s.Log.Error("similar issues", "err", err)
		found = nil // a failure here must not stop anybody from writing
	}
	type suggestion struct {
		Number        int64  `json:"number"`
		Title         string `json:"title"`
		Category      string `json:"category"`
		CategoryLabel string `json:"category_label"`
		Status        string `json:"status"`
		StatusLabel   string `json:"status_label"`
		Location      string `json:"location"`
		Affected      int    `json:"affected"`
		URL           string `json:"url"`
		Score         int    `json:"score"`
		CanJoin       bool   `json:"can_join"`
		Mine          bool   `json:"mine"`
	}
	out := make([]suggestion, 0, len(found))
	for _, f := range found {
		i := f.Issue
		out = append(out, suggestion{Number: i.Number, Title: i.Title, Category: i.Category, CategoryLabel: store.CategoryLabel(i.Category), Status: i.Status,
			StatusLabel: i.StatusLabel(), Location: i.Location, Affected: i.Affected, URL: "/" + t.Slug + "/sprawy/" + strconv.FormatInt(i.Number, 10),
			Score: f.Score, CanJoin: !f.Mine && i.Visibility != "private", Mine: f.Mine})
	}
	writeJSON(w, http.StatusOK, map[string]any{"suggestions": out})
}
