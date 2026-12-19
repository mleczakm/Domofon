package web

import (
	"context"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/store"
)

// setupLinkTTL is how long the "set your password" link of a new superadmin works.
const setupLinkTTL = 72 * time.Hour

// EnsureSuperadmin makes sure the account of email exists and manages every community.
// A new account gets no usable password: its owner receives a link to set one.
// It runs at every start (SUPERADMIN_EMAIL), so it must not mail anyone twice.
func (s *Server) EnsureSuperadmin(ctx context.Context, email, name string) error {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil
	}
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email {
		return fmt.Errorf("SUPERADMIN_EMAIL %q is not an e-mail address", email)
	}
	u, err := s.Store.UserByEmail(ctx, email)
	switch {
	case err == nil:
		if u.IsSuperadmin {
			return nil
		}
		if err := s.Store.SetSuperadmin(ctx, u.ID, true); err != nil {
			return err
		}
		s.Log.Info("superadmin rights granted", "user", u.ID)
		return nil
	case !isNotFound(err):
		return err
	}
	first, last := "Administrator", "Domofonu"
	if f := strings.Fields(name); len(f) > 0 {
		first, last = f[0], strings.Join(f[1:], " ")
	}
	hash, err := auth.HashPassword(auth.RandomToken(32)) // nobody knows it; the owner sets a real one
	if err != nil {
		return err
	}
	u, err = s.Store.CreateUser(ctx, store.User{Email: email, FirstName: first, LastName: last, PasswordHash: hash})
	if err != nil {
		return err
	}
	if err := s.Store.MarkVerified(ctx, u.ID); err != nil {
		return err
	}
	if err := s.Store.SetSuperadmin(ctx, u.ID, true); err != nil {
		return err
	}
	token := auth.RandomToken(32)
	if err := s.Store.CreateToken(ctx, auth.HashToken(token), u.ID, "reset", 0, setupLinkTTL); err != nil {
		return err
	}
	body := fmt.Sprintf("Dzień dobry,\n\nw Domofonie (%s) powstało Twoje konto superadministratora.\n"+
		"Ustaw hasło (link ważny 3 dni):\n\n%s/haslo/%s\n\n"+
		"Potem zaloguj się i na stronie %s/konto załóż pierwszą wspólnotę.\n"+
		"Gdy link wygaśnie, poproś o nowy na %s/haslo.\n",
		s.Cfg.BaseURL, s.Cfg.BaseURL, token, s.Cfg.BaseURL, s.Cfg.BaseURL)
	if err := s.enqueueSystem(ctx, 0, email, "Ustaw hasło do Domofonu", body); err != nil {
		return err
	}
	s.Log.Info("superadmin created, password setup link mailed", "user", u.ID)
	return nil
}

type tenantForm struct {
	Slug, Name, Address, Manager, Domain string
	Errors                               map[string]string
}

// createTenant adds a community from the superadmin's account page.
func (s *Server) createTenant(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if u == nil || !u.IsSuperadmin {
		http.Error(w, "Wspólnoty zakłada tylko superadministrator.", http.StatusForbidden)
		return
	}
	f := tenantForm{
		Slug: strings.ToLower(trimForm(r, "slug")), Name: trimForm(r, "name"), Address: trimForm(r, "address"),
		Manager: strings.ToLower(trimForm(r, "manager")), Domain: strings.ToLower(strings.TrimPrefix(trimForm(r, "domain"), "@")),
		Errors: map[string]string{},
	}
	if !ValidSlug(f.Slug) {
		f.Errors["slug"] = "Adres: 2–40 znaków, małe litery bez polskich znaków, cyfry i myślniki, np. slowackiego2."
	} else if _, err := s.Store.TenantBySlug(ctx, f.Slug); err == nil {
		f.Errors["slug"] = "Ten adres jest już zajęty."
	}
	if n := len([]rune(f.Name)); n < 2 || n > 80 || strings.ContainsAny(f.Name, "[]#") {
		f.Errors["name"] = "Podaj nazwę (2–80 znaków, bez [ ] #), np. Słowackiego 2. Pojawia się w temacie maili."
	}
	if a, err := mail.ParseAddress(f.Manager); err != nil || a.Address != f.Manager {
		f.Errors["manager"] = "Podaj adres e-mail zarządcy."
	}
	if f.Domain != "" && (strings.ContainsAny(f.Domain, " @/") || !strings.Contains(f.Domain, ".")) {
		f.Errors["domain"] = "Podaj samą domenę, np. administrator24.pl."
	}
	if len(f.Errors) > 0 {
		s.renderAccount(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	t, err := s.Store.CreateTenant(ctx, store.Tenant{Slug: f.Slug, Name: f.Name, Address: f.Address, ManagerEmails: f.Manager, AllowedSenderDomains: f.Domain})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.Log.Info("community created", "tenant", t.Slug, "by", u.ID)
	s.setFlash(w, "Wspólnota "+t.Name+" działa pod adresem "+s.Cfg.BaseURL.Host+"/"+t.Slug+". Uzupełnij listę lokali i przekaż adres mieszkańcom.")
	http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
}

type passwordData struct{ Error string }

func (s *Server) passwordForm(w http.ResponseWriter, r *http.Request) {
	if userFrom(r.Context()) == nil {
		http.Redirect(w, r, "/logowanie?dalej=/konto/haslo", http.StatusSeeOther)
		return
	}
	s.page(w, r, "password.html", "Zmień hasło", passwordData{})
}

// changePassword lets a logged-in user replace the password; other sessions are logged out.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if u == nil {
		http.Redirect(w, r, "/logowanie?dalej=/konto/haslo", http.StatusSeeOther)
		return
	}
	if !s.allow(w, r, "password", 5, 10*time.Minute) {
		return
	}
	fail := func(msg string) {
		s.render(w, r, http.StatusUnprocessableEntity, "password.html", s.view(w, r, "Zmień hasło", passwordData{Error: msg}))
	}
	if !auth.CheckPassword(u.PasswordHash, r.PostFormValue("current")) {
		fail("Obecne hasło jest nieprawidłowe.")
		return
	}
	next := r.PostFormValue("password")
	if err := auth.ValidatePassword(next); err != nil {
		fail(err.Error())
		return
	}
	if next != r.PostFormValue("password2") {
		fail("Nowe hasła się różnią.")
		return
	}
	hash, err := auth.HashPassword(next)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.Store.SetPassword(r.Context(), u.ID, hash); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.startSession(w, r, u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.setFlash(w, "Hasło zmienione. Inne urządzenia zostały wylogowane.")
	http.Redirect(w, r, "/konto/haslo", http.StatusSeeOther)
}
