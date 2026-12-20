package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/store"
)

func (s *Server) landing(w http.ResponseWriter, r *http.Request) {
	v := s.view(w, r, "Domofon: sprawy wspólnoty do zarządcy w jednym miejscu", nil)
	v.Description = "Domofon to prosta aplikacja dla wspólnot mieszkaniowych: mieszkańcy zgłaszają usterki i pytania, zarządca odpowiada zwykłym e-mailem, a odpowiedź od razu widzą wszyscy zainteresowani."
	v.Canonical, v.Index = strings.TrimSuffix(s.Cfg.BaseURL.String(), "/")+"/", true
	s.render(w, r, http.StatusOK, "landing.html", v)
}

func (s *Server) privacy(w http.ResponseWriter, r *http.Request) {
	v := s.view(w, r, "Polityka prywatności · Domofon", nil)
	v.Description = "Jakie dane przetwarza Domofon, w jakim celu i jak długo."
	v.Canonical, v.Index = strings.TrimSuffix(s.Cfg.BaseURL.String(), "/")+"/polityka-prywatnosci", true
	s.render(w, r, http.StatusOK, "privacy.html", v)
}

// tenantHome shows the issue list to members and an introduction to everyone else.
func (s *Server) tenantHome(w http.ResponseWriter, r *http.Request) {
	u, m := userFrom(r.Context()), memberFrom(r.Context())
	if u != nil && (u.IsSuperadmin || m != nil && m.Approved()) {
		s.issueList(w, r)
		return
	}
	if m != nil && !m.Approved() {
		http.Redirect(w, r, "/"+tenantFrom(r.Context()).Slug+"/oczekiwanie", http.StatusSeeOther)
		return
	}
	s.page(w, r, "tenant_intro.html", tenantFrom(r.Context()).Name, nil)
}

type loginData struct {
	Email, Next, Error string
	// Community is the community the person came from (by the "dalej" address), shown so they know where
	// they are signing in; nil means the general sign-in.
	Community *store.Tenant
}

// withCommunity finds the community the next address belongs to, for the sign-in page.
func (s *Server) withCommunity(r *http.Request, d loginData) loginData {
	slug, _, _ := strings.Cut(strings.TrimPrefix(d.Next, "/"), "/")
	if slug == "" || reserved[slug] {
		return d
	}
	if t, err := s.Store.TenantBySlug(r.Context(), slug); err == nil {
		d.Community = &t
	}
	return d
}

func (s *Server) loginForm(w http.ResponseWriter, r *http.Request) {
	if userFrom(r.Context()) != nil {
		http.Redirect(w, r, "/konto", http.StatusSeeOther)
		return
	}
	s.page(w, r, "login.html", "Logowanie", s.withCommunity(r, loginData{Next: safeNext(r.URL.Query().Get("dalej"))}))
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.allow(w, r, "login", 10, time.Minute) {
		return
	}
	d := s.withCommunity(r, loginData{Email: trimForm(r, "email"), Next: safeNext(r.PostFormValue("dalej"))})
	u, err := s.Store.UserByEmail(r.Context(), d.Email)
	if err != nil {
		auth.CheckDummy(r.PostFormValue("password"))
	}
	if err != nil || !auth.CheckPassword(u.PasswordHash, r.PostFormValue("password")) {
		d.Error = "Nieprawidłowy e-mail lub hasło."
		s.render(w, r, http.StatusUnauthorized, "login.html", s.view(w, r, "Logowanie", d))
		return
	}
	if !u.Verified() {
		d.Error = "Najpierw potwierdź adres e-mail: kliknij link z wiadomości, którą wysłaliśmy po rejestracji."
		s.render(w, r, http.StatusForbidden, "login.html", s.view(w, r, "Logowanie", d))
		return
	}
	if err := s.startSession(w, r, u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	next := d.Next
	if next == "" {
		next = "/konto"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	// the browser may say which push device it is: after signing out nothing of this account may reach it
	if ep := strings.TrimSpace(r.PostFormValue("push_endpoint")); ep != "" {
		if u := userFrom(r.Context()); u != nil {
			_, _ = s.Store.DeletePush(r.Context(), u.ID, ep)
		}
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.Store.DeleteSession(r.Context(), auth.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/logowanie", http.StatusSeeOther)
}

type accountRow struct {
	Membership store.Membership
	Tenant     store.Tenant
}

// account lists the communities of the user, or goes straight to the only one.
func (s *Server) account(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if u == nil {
		http.Redirect(w, r, "/logowanie", http.StatusSeeOther)
		return
	}
	ms, ts, err := s.Store.MembershipsOfUser(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(ms) == 1 && !u.IsSuperadmin && r.URL.Query().Get("lista") == "" {
		http.Redirect(w, r, "/"+ts[0].Slug+"/", http.StatusSeeOther)
		return
	}
	s.renderAccount(w, r, http.StatusOK, tenantForm{})
}

func (s *Server) renderAccount(w http.ResponseWriter, r *http.Request, status int, form tenantForm) {
	u := userFrom(r.Context())
	ms, ts, err := s.Store.MembershipsOfUser(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rows := make([]accountRow, len(ms))
	for i := range ms {
		rows[i] = accountRow{ms[i], ts[i]}
	}
	data := map[string]any{"Rows": rows, "Form": form}
	if u.IsSuperadmin {
		all, err := s.Store.Tenants(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
		data["All"] = all
	}
	s.render(w, r, status, "account.html", s.view(w, r, "Twoje konto", data))
}

type registerData struct {
	FirstName, LastName, Email, Unit, Role string
	Errors                                 map[string]string
	Joining                                bool   // logged in, only joins this community
	Invite                                 string // the invitation code carried by the form (hidden field `invite`)
}

func (s *Server) registerForm(w http.ResponseWriter, r *http.Request) {
	if m := memberFrom(r.Context()); m != nil {
		http.Redirect(w, r, "/"+tenantFrom(r.Context()).Slug+"/", http.StatusSeeOther)
		return
	}
	d := registerData{Role: "both", Joining: userFrom(r.Context()) != nil, Errors: map[string]string{}}
	if inv, code, err := s.inviteFromRequest(r); code != "" {
		if err != nil {
			d.Errors["invite"] = inviteInvalidText
		} else {
			d.Invite = code
			if inv.Targeted() { // the address and flat the invitation was made for
				d.Email, d.Unit = inv.Email, inv.Unit
			}
		}
	}
	s.page(w, r, "register.html", "Załóż konto", d)
}

const inviteInvalidText = "To zaproszenie już nie działa. Poproś administratora o nowe albo załóż konto bez zaproszenia."

var validRoles = map[string]bool{"owner": true, "resident": true, "both": true}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !s.allow(w, r, "register", 5, 10*time.Minute) {
		return
	}
	ctx := r.Context()
	t := tenantFrom(ctx)
	current := userFrom(ctx)
	if s.Store.IsDemo(ctx, t.ID) { // the demonstration is entered only through /demo/start
		http.Error(w, "Rejestracja w demonstracji jest wyłączona. Użyj przycisku „Wypróbuj demo”.", http.StatusForbidden)
		return
	}
	if memberFrom(ctx) != nil {
		http.Redirect(w, r, "/"+t.Slug+"/", http.StatusSeeOther)
		return
	}
	d := registerData{
		FirstName: trimForm(r, "first_name"), LastName: trimForm(r, "last_name"), Email: trimForm(r, "email"),
		Unit: trimForm(r, "unit"), Role: r.PostFormValue("role"), Errors: map[string]string{}, Joining: current != nil,
	}
	password := r.PostFormValue("password")
	if current == nil {
		if d.FirstName == "" {
			d.Errors["first_name"] = "Podaj imię."
		}
		if d.LastName == "" {
			d.Errors["last_name"] = "Podaj nazwisko."
		}
		if a, err := mail.ParseAddress(d.Email); err != nil || a.Address != d.Email || len(d.Email) > 200 {
			d.Errors["email"] = "Podaj poprawny adres e-mail."
		}
		if err := auth.ValidatePassword(password); err != nil {
			d.Errors["password"] = err.Error()
		}
	}
	if d.Unit == "" || len(d.Unit) > 20 {
		d.Errors["unit"] = "Podaj numer lokalu."
	}
	if !validRoles[d.Role] {
		d.Errors["role"] = "Wybierz rolę."
	}
	if r.PostFormValue("consent") == "" {
		d.Errors["consent"] = "Bez zgody nie możemy założyć konta."
	}
	invite, inviteCode, inviteErr := s.inviteFromRequest(r)
	if inviteCode != "" {
		d.Invite = inviteCode
		if inviteErr != nil {
			d.Errors["invite"] = inviteInvalidText
		}
	}
	if !s.turnstileOK(r) {
		d.Errors["turnstile"] = "Potwierdź, że nie jesteś robotem."
	}
	if len(d.Errors) > 0 {
		s.render(w, r, http.StatusUnprocessableEntity, "register.html", s.view(w, r, "Załóż konto", d))
		return
	}

	if current != nil {
		var err error
		if invite.ID > 0 {
			_, err = s.Store.JoinWithInvitation(ctx, t.ID, current.ID, d.Unit, d.Role, invite.ID)
			if errors.Is(err, store.ErrInviteInvalid) {
				d.Errors["invite"] = inviteInvalidText
				s.render(w, r, http.StatusUnprocessableEntity, "register.html", s.view(w, r, "Załóż konto", d))
				return
			}
		} else {
			_, err = s.Store.CreateMembership(ctx, t.ID, current.ID, d.Unit, d.Role)
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if ok, err := s.Store.ApproveInvited(ctx, t.ID, *current); err != nil {
			s.fail(w, r, err)
			return
		} else if ok { // an invitation for this very address and flat, and the address is already verified
			http.Redirect(w, r, "/"+t.Slug+"/", http.StatusSeeOther)
			return
		}
		s.notifyAdminsNewMember(ctx, t, *current, d.Unit)
		http.Redirect(w, r, "/"+t.Slug+"/oczekiwanie", http.StatusSeeOther)
		return
	}

	existing, err := s.Store.UserByEmail(ctx, d.Email)
	switch {
	case err == nil:
		// Do not reveal whether the address has an account: tell its owner by e-mail instead.
		s.mailExistingAccount(ctx, t, existing)
	case isNotFound(err):
		hash, err := auth.HashPassword(password)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		u := store.User{Email: d.Email, FirstName: d.FirstName, LastName: d.LastName, PasswordHash: hash}
		token := auth.RandomToken(32)
		// account, membership, link and the mail with it are saved together: no account without a way to confirm it
		_, err = s.Store.RegisterAccount(ctx, store.Registration{
			User: u, TenantID: t.ID, Unit: d.Unit, Role: d.Role, InviteID: invite.ID,
			TokenHash: auth.HashToken(token), TokenTTL: verifyTTL, Mail: s.verificationMail(t, u, token),
		})
		switch {
		case errors.Is(err, store.ErrInviteInvalid): // the invitation was used up or revoked a moment ago
			d.Errors["invite"] = inviteInvalidText
			s.render(w, r, http.StatusUnprocessableEntity, "register.html", s.view(w, r, "Załóż konto", d))
			return
		case errors.Is(err, store.ErrEmailTaken): // somebody registered the same address a moment ago
			if again, err := s.Store.UserByEmail(ctx, d.Email); err == nil {
				s.mailExistingAccount(ctx, t, again)
			}
		case err != nil:
			s.fail(w, r, err)
			return
		default:
			s.wakeSender()
		}
	default:
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "message.html", s.view(w, r, "Sprawdź skrzynkę", message{
		Heading: "Sprawdź skrzynkę",
		Text: "Wysłaliśmy wiadomość na " + d.Email + ". Kliknij link w środku, żeby potwierdzić adres. " +
			"Potem administrator wspólnoty sprawdzi zgłoszenie i aktywuje konto. Link jest ważny 24 godziny.",
	}))
}

// verifyTTL is how long the e-mail confirmation link works.
const verifyTTL = 24 * time.Hour

// verificationMail is the message with the link that confirms the address.
func (s *Server) verificationMail(t *store.Tenant, u store.User, token string) store.OutMail {
	link := s.Cfg.BaseURL.String() + "/potwierdz/" + token
	body := fmt.Sprintf("Dzień dobry %s,\n\nktoś (miejmy nadzieję, że Ty) założył konto w Domofonie wspólnoty %s.\n"+
		"Potwierdź adres e-mail, klikając link (ważny 24 godziny):\n\n%s\n\n"+
		"Po potwierdzeniu administrator wspólnoty sprawdzi zgłoszenie i aktywuje konto.\n"+
		"Jeśli to nie Ty, zignoruj tę wiadomość.\n\n-- \nDomofon %s\n%s/%s/\n",
		u.FirstName, t.Name, link, t.Name, s.Cfg.BaseURL, t.Slug)
	return store.OutMail{TenantID: t.ID, To: u.Email, Subject: "Potwierdź adres e-mail – Domofon " + t.Name, Body: body,
		Kind: "system", Priority: store.PrioAccount, FromName: s.Cfg.MailFromName, MessageID: s.Addr.GenericMessageID("n", auth.RandomToken(12))}
}

// sendVerification stores a new link and queues the mail with it.
func (s *Server) sendVerification(ctx context.Context, t *store.Tenant, u store.User) error {
	token := auth.RandomToken(32)
	if err := s.Store.CreateToken(ctx, auth.HashToken(token), u.ID, "verify", t.ID, verifyTTL); err != nil {
		return err
	}
	if err := s.Store.Enqueue(ctx, s.verificationMail(t, u, token)); err != nil {
		return err
	}
	s.wakeSender()
	return nil
}

func (s *Server) mailExistingAccount(ctx context.Context, t *store.Tenant, u store.User) {
	body := fmt.Sprintf("Dzień dobry %s,\n\nktoś próbował założyć konto w Domofonie wspólnoty %s na ten adres, "+
		"ale masz już u nas konto.\n\nZaloguj się (%s/logowanie?dalej=/%s/rejestracja) i dołącz do wspólnoty, "+
		"albo ustaw nowe hasło: %s/haslo\n\nJeśli to nie Ty, zignoruj tę wiadomość.\n",
		u.FirstName, t.Name, s.Cfg.BaseURL, t.Slug, s.Cfg.BaseURL)
	if err := s.enqueueSystem(ctx, t.ID, u.Email, "Masz już konto w Domofonie", body); err != nil {
		s.Log.Error("mail existing account", "err", err)
	}
}

func (s *Server) verifyEmail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, tenantID, err := s.Store.UseToken(ctx, auth.HashToken(chi.URLParam(r, "token")), "verify")
	if err != nil {
		s.render(w, r, http.StatusGone, "message.html", s.view(w, r, "Link wygasł", message{
			Heading: "Ten link już nie działa",
			Text:    "Link był już użyty albo minęły 24 godziny. Jeśli adres nie jest jeszcze potwierdzony, możesz poprosić o nowy link – nie trzeba zakładać konta od nowa ani zmieniać hasła.",
			Resend:  true,
		}))
		return
	}
	if err := s.Store.MarkVerified(ctx, userID); err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.Store.UserByID(ctx, userID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.startSession(w, r, u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	if tenantID > 0 {
		t, err := s.Store.TenantByID(ctx, tenantID)
		if err == nil {
			// an invitation made for exactly this address (and flat) is honoured once the address is confirmed
			if ok, err := s.Store.ApproveInvited(ctx, t.ID, u); err != nil {
				s.fail(w, r, err)
				return
			} else if ok {
				http.Redirect(w, r, "/"+t.Slug+"/", http.StatusSeeOther)
				return
			}
			if m, err := s.Store.Membership(ctx, t.ID, u.ID); err == nil && m.Status == "pending" {
				s.notifyAdminsNewMember(ctx, &t, u, m.Unit)
			}
			http.Redirect(w, r, "/"+t.Slug+"/oczekiwanie", http.StatusSeeOther)
			return
		}
	}
	http.Redirect(w, r, "/konto", http.StatusSeeOther)
}

func (s *Server) resetRequestForm(w http.ResponseWriter, r *http.Request) {
	s.page(w, r, "reset_request.html", "Nowe hasło", nil)
}

func (s *Server) resetRequest(w http.ResponseWriter, r *http.Request) {
	if !s.allow(w, r, "reset", 5, 10*time.Minute) {
		return
	}
	ctx := r.Context()
	email := trimForm(r, "email")
	if u, err := s.Store.UserByEmail(ctx, email); err == nil {
		token := auth.RandomToken(32)
		if err := s.Store.CreateToken(ctx, auth.HashToken(token), u.ID, "reset", 0, time.Hour); err != nil {
			s.fail(w, r, err)
			return
		}
		body := fmt.Sprintf("Dzień dobry %s,\n\nustaw nowe hasło do Domofonu, klikając link (ważny godzinę):\n\n%s/haslo/%s\n\nJeśli to nie Ty prosisz o zmianę, zignoruj tę wiadomość.\n",
			u.FirstName, s.Cfg.BaseURL, token)
		if err := s.enqueueSystem(ctx, 0, u.Email, "Nowe hasło do Domofonu", body); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.render(w, r, http.StatusOK, "message.html", s.view(w, r, "Sprawdź skrzynkę", message{
		Heading: "Sprawdź skrzynkę",
		Text:    "Jeśli " + email + " ma konto w Domofonie, wysłaliśmy tam link do ustawienia nowego hasła.",
	}))
}

func (s *Server) resetForm(w http.ResponseWriter, r *http.Request) {
	s.page(w, r, "reset.html", "Ustaw nowe hasło", map[string]string{"Token": chi.URLParam(r, "token")})
}

func (s *Server) reset(w http.ResponseWriter, r *http.Request) {
	if !s.allow(w, r, "reset", 5, 10*time.Minute) {
		return
	}
	token := chi.URLParam(r, "token")
	password := r.PostFormValue("password")
	if err := auth.ValidatePassword(password); err != nil {
		s.render(w, r, http.StatusUnprocessableEntity, "reset.html", s.view(w, r, "Ustaw nowe hasło", map[string]string{"Token": token, "Error": err.Error()}))
		return
	}
	userID, _, err := s.Store.UseToken(r.Context(), auth.HashToken(token), "reset")
	if err != nil {
		s.render(w, r, http.StatusGone, "message.html", s.view(w, r, "Link wygasł", message{
			Heading: "Ten link już nie działa", Text: "Poproś o nowy link do zmiany hasła.", LinkURL: "/haslo", LinkText: "Wyślij nowy link",
		}))
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.Store.SetPassword(r.Context(), userID, hash); err != nil {
		s.fail(w, r, err)
		return
	}
	// The link came by e-mail, so the address is confirmed.
	_ = s.Store.MarkVerified(r.Context(), userID)
	if err := s.startSession(w, r, userID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.setFlash(w, "Hasło zmienione.")
	http.Redirect(w, r, "/konto", http.StatusSeeOther)
}

// turnstileOK verifies Cloudflare Turnstile when it is configured.
func (s *Server) turnstileOK(r *http.Request) bool {
	if s.Cfg.TurnstileSecret == "" {
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	form := url.Values{"secret": {s.Cfg.TurnstileSecret}, "response": {r.PostFormValue("cf-turnstile-response")}, "remoteip": {clientIP(r)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://challenges.cloudflare.com/turnstile/v0/siteverify", strings.NewReader(form.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.Log.Warn("turnstile", "err", err)
		return false
	}
	defer resp.Body.Close()
	var out struct {
		Success bool `json:"success"`
	}
	return json.NewDecoder(resp.Body).Decode(&out) == nil && out.Success
}
