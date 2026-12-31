package web

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

type templates struct{ pages map[string]*template.Template }

var warsaw = mustLoc("Europe/Warsaw")

func mustLoc(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return l
}

var months = []string{"stycznia", "lutego", "marca", "kwietnia", "maja", "czerwca", "lipca", "sierpnia", "września", "października", "listopada", "grudnia"}

// humanTime renders "dziś, 13:21", "wczoraj, 08:12" or "15 grudnia, 18:40".
func humanTime(t time.Time) string { return humanTimeAt(t, time.Now()) }

func humanTimeAt(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t, now = t.In(warsaw), now.In(warsaw)
	day := func(x time.Time) string { return x.Format(time.DateOnly) }
	hm := t.Format("15:04")
	switch day(t) {
	case day(now):
		return "dziś, " + hm
	case day(now.AddDate(0, 0, -1)):
		return "wczoraj, " + hm
	case day(now.AddDate(0, 0, 1)):
		return "jutro, " + hm
	}
	date := fmt.Sprintf("%d %s", t.Day(), months[t.Month()-1])
	switch {
	case t.Year() == now.Year():
		return date + ", " + hm
	case t.After(now): // a message planned in December for January still says at what hour it goes out
		return fmt.Sprintf("%s %d, %s", date, t.Year(), hm)
	}
	return fmt.Sprintf("%s %d", date, t.Year())
}

func daysSince(t time.Time) int { return int(time.Since(t).Hours() / 24) }

// plural picks the Polish form: 1 lokal, 2 lokale, 5 lokali.
func plural(n int, one, few, many string) string {
	switch {
	case n == 1:
		return fmt.Sprintf("%d %s", n, one)
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 10 || n%100 >= 20):
		return fmt.Sprintf("%d %s", n, few)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// paragraphs turns plain text into escaped paragraphs with line breaks.
func paragraphs(s string) template.HTML {
	var b strings.Builder
	for _, p := range strings.Split(strings.ReplaceAll(strings.TrimSpace(s), "\r\n", "\n"), "\n\n") {
		if strings.TrimSpace(p) == "" {
			continue
		}
		lines := strings.Split(p, "\n")
		for i, l := range lines {
			lines[i] = template.HTMLEscapeString(l)
		}
		b.WriteString("<p>" + strings.Join(lines, "<br>") + "</p>")
	}
	return template.HTML(b.String()) //nolint:gosec // every line is escaped above
}

func excerpt(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}

var funcs = template.FuncMap{
	"human":      humanTime,
	"days":       daysSince,
	"plural":     plural,
	"paragraphs": paragraphs,
	"excerpt":    excerpt,
	"roleLabel":  store.RoleLabel,
	"category":   store.CategoryLabel,
	"categories": func() any { return store.Categories },
	"initials": func(u *store.User) string {
		if u == nil {
			return ""
		}
		f, l := []rune(u.FirstName), []rune(u.LastName)
		out := ""
		if len(f) > 0 {
			out += string(f[0])
		}
		if len(l) > 0 {
			out += string(l[0])
		}
		return strings.ToUpper(out)
	},
	"swatches": swatchesOf,
	"year":     func() int { return time.Now().Year() },
	"sendTime": sendTime,
	"delays":   delays,
	"card": func(i store.Issue, slug, csrf, back string) map[string]any {
		return map[string]any{"Issue": i, "Slug": slug, "CSRF": csrf, "Back": back}
	},
}

func loadTemplates() (*templates, error) {
	files, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	t := &templates{pages: map[string]*template.Template{}}
	for _, f := range files {
		name := path.Base(f)
		if name == "base.html" || strings.HasPrefix(name, "_") {
			continue
		}
		tpl, err := template.New(name).Funcs(funcs).ParseFS(templateFS, "templates/base.html", "templates/_*.html", f)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}
		t.pages[name] = tpl
	}
	return t, nil
}

// View is what every page template gets.
type View struct {
	Title              string
	User               *store.User
	Tenant             *store.Tenant
	Member             *store.Membership
	Admin              bool
	CSRF               string
	Flash              string
	Unread             int
	Nav                string
	Turnstile          string
	ContactURL         string
	BaseURL            string
	DemoEnabled        bool // DEMO_ENABLED: the landing page may offer the demonstration
	IntegrationEnabled bool // local simulator only
	// the look of the community: palette, browser bar colours and cover photo (empty for the default look)
	ThemeCSS                   template.CSS
	ThemeColor, ThemeColorDark string
	Cover, CoverSmall          string
	// for search engines and link previews
	Description, Canonical string
	Index                  bool   // only public pages of Domofon itself may be indexed
	Task                   bool   // a page with one task (sign-in, new password, sign-up): no distracting links in the header
	Asset                  string // release, appended to style and script addresses so a deploy refreshes them
	Events                 string // live updates stream of the community, for approved members
	Issue                  int64  // number of the issue shown, for live timeline refresh
	Data                   any
}

func (s *Server) view(w http.ResponseWriter, r *http.Request, title string, data any) View {
	ctx := r.Context()
	v := View{
		Title:              title,
		User:               userFrom(ctx),
		Tenant:             tenantFrom(ctx),
		Member:             memberFrom(ctx),
		Admin:              isAdmin(ctx),
		CSRF:               fmt.Sprint(ctx.Value(ctxCSRF)),
		Flash:              s.takeFlash(w, r),
		Turnstile:          s.Cfg.TurnstileSiteKey,
		ContactURL:         s.Cfg.ContactFormEndpoint,
		BaseURL:            s.Cfg.BaseURL.String(),
		DemoEnabled:        s.Cfg.Demo,
		IntegrationEnabled: s.ext != nil,
		Asset:              assetVersion,
		Data:               data,
	}
	v.ThemeCSS, v.ThemeColor, v.ThemeColorDark, v.Cover, v.CoverSmall = themeOf(v.Tenant)
	if v.User != nil && v.Tenant != nil {
		v.Unread, _ = s.Store.UnreadCount(ctx, v.Tenant.ID, v.User.ID)
		if v.Admin || v.Member != nil && v.Member.Approved() {
			v.Events = "/" + v.Tenant.Slug + "/zdarzenia"
		}
	}
	return v
}

var taskPages = map[string]bool{"login.html": true, "reset_request.html": true, "reset.html": true, "register.html": true}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, v View) {
	tpl, ok := s.tpl.pages[page]
	if !ok {
		http.Error(w, "missing template "+page, http.StatusInternalServerError)
		return
	}
	v.Task = taskPages[page]
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "base", v); err != nil {
		s.Log.Error("render", "page", page, "err", err)
		http.Error(w, "Błąd strony.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// renderBlock renders one named block of a page (for live updates of a fragment).
func (s *Server) renderBlock(w http.ResponseWriter, page, block string, v View) {
	var buf bytes.Buffer
	if err := s.tpl.pages[page].ExecuteTemplate(&buf, block, v); err != nil {
		s.Log.Error("render block", "page", page, "block", block, "err", err)
		http.Error(w, "Błąd strony.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func (s *Server) page(w http.ResponseWriter, r *http.Request, page, title string, data any) {
	s.render(w, r, http.StatusOK, page, s.view(w, r, title, data))
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusNotFound, "message.html", s.view(w, r, "Nie ma takiej strony", message{
		Heading: "Nie ma takiej strony",
		Text:    "Sprawdź adres. Każda wspólnota ma własny adres, np. domofon.mleczki.pl/nazwa-ulicy.",
	}))
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.Log.Error("request failed", "path", r.URL.Path, "err", err)
	s.render(w, r, http.StatusInternalServerError, "message.html", s.view(w, r, "Coś poszło nie tak", message{
		Heading: "Coś poszło nie tak",
		Text:    "Spróbuj ponownie za chwilę. Jeśli błąd się powtarza, napisz do administratora.",
	}))
}

type message struct {
	Heading  string
	Text     string
	LinkURL  string
	LinkText string
	Resend   bool // offer "send a new confirmation link": a form posting `email` to /weryfikacja/ponow
}
