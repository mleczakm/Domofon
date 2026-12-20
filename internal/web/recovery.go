package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

// Limits of B08: how often a confirmation link may be sent again and how often one may write to the administrators.
const (
	resendMax      = 3
	resendWindow   = time.Hour
	contactMax     = 3
	contactWindow  = 24 * time.Hour
	contactMaxText = 1000
)

// stage is one step of the activation path shown to the user.
type stage struct {
	Key, Label string
	State      string // done, current, todo
}

// pendingData is the data of the page that explains where a registration stands.
type pendingData struct {
	Stage         string // verify_email, await_admin, rejected, blocked
	Stages        []stage
	EmailVerified bool
	CanResend     bool
	ResendWait    int // seconds until the next link may be sent; 0 when it may be sent now
	CanCorrect    bool
	AdminContact  bool
	Unit, Role    string
	RejectReason  string
	Errors        map[string]string
}

func stagesFor(stageKey string) []stage {
	steps := []stage{{Key: "account", Label: "Konto założone"}, {Key: "email", Label: "Adres e-mail potwierdzony"}, {Key: "admin", Label: "Akceptacja administratora"}}
	current := map[string]int{"verify_email": 1, "await_admin": 2, "rejected": 2, "blocked": 2}[stageKey]
	for i := range steps {
		switch {
		case i < current:
			steps[i].State = "done"
		case i == current:
			steps[i].State = "current"
		default:
			steps[i].State = "todo"
		}
	}
	return steps
}

func (s *Server) pendingState(r *http.Request, u *store.User, m *store.Membership, errs map[string]string) pendingData {
	d := pendingData{EmailVerified: u.Verified(), Unit: m.Unit, Role: m.Role, RejectReason: m.RejectReason, AdminContact: true, Errors: errs}
	if d.Errors == nil {
		d.Errors = map[string]string{}
	}
	switch {
	case m.Status == "blocked":
		d.Stage = "blocked"
	case !u.Verified():
		d.Stage = "verify_email"
		d.CanResend = true
		d.ResendWait = int(s.resendWait(r, u.ID).Seconds())
		d.CanResend = d.ResendWait == 0
	case m.Status == "rejected":
		d.Stage = "rejected"
	default:
		d.Stage = "await_admin"
	}
	d.CanCorrect = m.Status == "pending" || m.Status == "rejected"
	d.Stages = stagesFor(d.Stage)
	return d
}

// resendWait is how long the user must wait before the next confirmation link (0: may send now). It does not count.
func (s *Server) resendWait(r *http.Request, userID int64) time.Duration {
	n, oldest, err := s.Store.ThrottleState(r.Context(), "verify", fmt.Sprint(userID), resendWindow)
	if err != nil || n < resendMax {
		return 0
	}
	if wait := oldest.Add(resendWindow).Sub(s.Store.Now()); wait > 0 {
		return wait
	}
	return 0
}

func (s *Server) pending(w http.ResponseWriter, r *http.Request) {
	t, u, m := tenantFrom(r.Context()), userFrom(r.Context()), memberFrom(r.Context())
	if u == nil {
		http.Redirect(w, r, "/logowanie?dalej=/"+t.Slug+"/oczekiwanie", http.StatusSeeOther)
		return
	}
	if m == nil {
		http.Redirect(w, r, "/"+t.Slug+"/rejestracja", http.StatusSeeOther)
		return
	}
	if m.Approved() {
		http.Redirect(w, r, "/"+t.Slug+"/", http.StatusSeeOther)
		return
	}
	s.page(w, r, "pending.html", "Czekasz na akceptację", s.pendingState(r, u, m, nil))
}

// resendReply is the one answer given to anybody who asks for a new link, whatever the account state.
func (s *Server) resendReply(w http.ResponseWriter, r *http.Request, email string) {
	s.render(w, r, http.StatusOK, "message.html", s.view(w, r, "Sprawdź skrzynkę", message{
		Heading: "Sprawdź skrzynkę",
		Text:    "Jeśli na adres " + email + " czeka niepotwierdzone konto, wysłaliśmy tam nowy link. Jest ważny 24 godziny. Nie dostajesz listu? Zajrzyj do spamu albo poczekaj kilka minut.",
	}))
}

// resendByEmail sends a new confirmation link without telling whether the address has an account.
func (s *Server) resendByEmail(w http.ResponseWriter, r *http.Request) {
	if !s.allow(w, r, "resend", 10, 10*time.Minute) {
		return
	}
	ctx := r.Context()
	email := trimForm(r, "email")
	if u, err := s.Store.UserByEmail(ctx, email); err == nil && !u.Verified() {
		if t, err := s.Store.UnverifiedMembership(ctx, u.ID, strings.TrimSpace(r.PostFormValue("tenant"))); err == nil {
			s.sendVerificationLimited(r, &t, u)
		}
	}
	s.resendReply(w, r, email)
}

// sendVerificationLimited sends a link unless the user has already asked too often. It reports whether it sent.
func (s *Server) sendVerificationLimited(r *http.Request, t *store.Tenant, u store.User) bool {
	ctx := r.Context()
	ok, _, err := s.Store.Throttle(ctx, "verify", fmt.Sprint(u.ID), resendMax, resendWindow)
	if err != nil {
		s.Log.Error("resend verification: throttle", "err", err)
		return false
	}
	if !ok {
		s.Log.Warn("resend verification refused", "reason", "rate_limited", "user", u.ID)
		return false
	}
	if err := s.sendVerification(ctx, t, u); err != nil {
		s.Log.Error("resend verification", "err", err)
		return false
	}
	return true
}

// resendOwn is the same for a signed-in person waiting on the "oczekiwanie" page.
func (s *Server) resendOwn(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	if u == nil {
		http.Redirect(w, r, "/logowanie?dalej=/"+t.Slug+"/oczekiwanie", http.StatusSeeOther)
		return
	}
	switch {
	case u.Verified():
		s.setFlash(w, "Adres e-mail jest już potwierdzony.")
	case s.sendVerificationLimited(r, t, *u):
		s.setFlash(w, "Wysłaliśmy nowy link na "+u.Email+".")
	default:
		wait := s.resendWait(r, u.ID)
		s.setFlash(w, fmt.Sprintf("Link wysłaliśmy już kilka razy. Spróbuj ponownie za %d min.", int(wait.Minutes())+1))
	}
	http.Redirect(w, r, "/"+t.Slug+"/oczekiwanie", http.StatusSeeOther)
}

// correctMembership lets a waiting or rejected person fix the flat and role; the request returns to the administrators.
func (s *Server) correctMembership(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u, m := tenantFrom(ctx), userFrom(ctx), memberFrom(ctx)
	if u == nil || m == nil {
		http.Redirect(w, r, "/"+t.Slug+"/oczekiwanie", http.StatusSeeOther)
		return
	}
	if m.Status == "blocked" {
		http.Error(w, "Dostęp jest zablokowany. Napisz do administratora wspólnoty.", http.StatusForbidden)
		return
	}
	if m.Approved() {
		http.Redirect(w, r, "/"+t.Slug+"/ustawienia", http.StatusSeeOther)
		return
	}
	unit, role := trimForm(r, "unit"), r.PostFormValue("role")
	errs := map[string]string{}
	if unit == "" || len(unit) > 20 {
		errs["unit"] = "Podaj numer lokalu."
	}
	if !validRoles[role] {
		errs["role"] = "Wybierz rolę."
	}
	if len(errs) > 0 {
		d := s.pendingState(r, u, m, errs)
		d.Unit, d.Role = unit, role
		s.render(w, r, http.StatusUnprocessableEntity, "pending.html", s.view(w, r, "Czekasz na akceptację", d))
		return
	}
	updated, err := s.Store.ResubmitMembership(ctx, t.ID, u.ID, unit, role)
	switch {
	case errors.Is(err, store.ErrBlocked):
		http.Error(w, "Dostęp jest zablokowany. Napisz do administratora wspólnoty.", http.StatusForbidden)
		return
	case errors.Is(err, store.ErrAlreadyApproved):
		http.Redirect(w, r, "/"+t.Slug+"/ustawienia", http.StatusSeeOther)
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	if u.Verified() {
		s.notifyAdminsNewMember(ctx, t, *u, updated.Unit)
	}
	s.setFlash(w, "Zapisaliśmy poprawione dane. Administrator sprawdzi je ponownie.")
	http.Redirect(w, r, "/"+t.Slug+"/oczekiwanie", http.StatusSeeOther)
}

// contactAdmins sends a short message from a waiting, rejected or blocked person to the administrators.
// It is the only way for a blocked person to ask for a review, so it works in every state but "approved".
func (s *Server) contactAdmins(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u, m := tenantFrom(ctx), userFrom(ctx), memberFrom(ctx)
	if u == nil || m == nil {
		http.Redirect(w, r, "/"+t.Slug+"/oczekiwanie", http.StatusSeeOther)
		return
	}
	if s.Store.IsDemo(ctx, t.ID) {
		http.Error(w, "Demonstracja nie wysyła wiadomości.", http.StatusForbidden)
		return
	}
	back := "/" + t.Slug + "/oczekiwanie"
	text := strings.TrimSpace(r.PostFormValue("message"))
	if n := len([]rune(text)); n < 3 || n > contactMaxText {
		s.setFlash(w, "Napisz od 3 do 1000 znaków.")
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	ok, _, err := s.Store.Throttle(ctx, "contact", fmt.Sprintf("%d|%d", t.ID, u.ID), contactMax, contactWindow)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		s.setFlash(w, "Wysłaliście już kilka wiadomości do administratora. Poczekaj na odpowiedź.")
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	admins, err := s.Store.AdminsOf(ctx, t.ID)
	if err == nil && len(admins) == 0 {
		admins, err = s.Store.Superadmins(ctx)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := map[string]string{"pending": "czeka na akceptację", "rejected": "zgłoszenie odrzucone", "blocked": "dostęp zablokowany", "approved": "ma dostęp"}[m.Status]
	for _, a := range admins {
		body := fmt.Sprintf("%s (%s), lokal %s, %s, pisze w sprawie dostępu do Domofonu wspólnoty %s:\n\n%s\n\nPanel: %s/%s/admin\nOdpowiedz bezpośrednio na adres %s.\n",
			u.FullName(), u.Email, m.Unit, status, t.Name, text, s.Cfg.BaseURL, t.Slug, u.Email)
		if err := s.enqueueNotice(ctx, t.ID, a.Email, "Wiadomość od mieszkańca – Domofon "+t.Name, body, "", false); err != nil {
			s.Log.Error("contact admins: mail", "err", err)
		}
	}
	s.setFlash(w, "Wiadomość poszła do administratorów wspólnoty.")
	http.Redirect(w, r, back, http.StatusSeeOther)
}
