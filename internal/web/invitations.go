package web

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/store"
)

func (s *Server) inviteURL(t *store.Tenant, code string) string {
	return fmt.Sprintf("%s/%s/dolacz/%s", s.Cfg.BaseURL, t.Slug, code)
}

type inviteJSON struct {
	ID        int64  `json:"id"`
	Email     string `json:"email,omitempty"`
	Unit      string `json:"unit,omitempty"`
	Note      string `json:"note,omitempty"`
	State     string `json:"state"`
	Targeted  bool   `json:"targeted"`
	Uses      int    `json:"uses"`
	MaxUses   int    `json:"max_uses"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
}

func (s *Server) inviteView(i store.Invitation) inviteJSON {
	return inviteJSON{ID: i.ID, Email: i.Email, Unit: i.Unit, Note: i.Note, State: i.State(s.Store.Now()), Targeted: i.Targeted(), Uses: i.Uses, MaxUses: i.MaxUses,
		CreatedAt: i.CreatedAt.UTC().Format(time.RFC3339), ExpiresAt: i.ExpiresAt.UTC().Format(time.RFC3339)}
}

func jsonError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": code, "message": msg})
}

// createInvite makes an invitation (administrator). The code is shown here once.
func (s *Server) createInvite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	email := strings.TrimSpace(r.PostFormValue("email"))
	unit := strings.TrimSpace(r.PostFormValue("unit"))
	note := strings.TrimSpace(r.PostFormValue("note"))
	if email != "" {
		if a, err := mail.ParseAddress(email); err != nil || a.Address != email || len(email) > 200 {
			jsonError(w, http.StatusUnprocessableEntity, "email", "Podaj poprawny adres e-mail.")
			return
		}
	}
	if len([]rune(unit)) > 20 || len([]rune(note)) > 200 {
		jsonError(w, http.StatusUnprocessableEntity, "field", "Numer lokalu ma najwyżej 20 znaków, notatka 200.")
		return
	}
	days, uses := store.InviteDefaultDays, store.InviteGenericUses
	if email != "" {
		uses = 1
	}
	if v := strings.TrimSpace(r.PostFormValue("ttl_days")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > store.InviteMaxDays {
			jsonError(w, http.StatusUnprocessableEntity, "ttl_days", fmt.Sprintf("Ważność zaproszenia to od 1 do %d dni.", store.InviteMaxDays))
			return
		}
		days = n
	}
	if v := strings.TrimSpace(r.PostFormValue("max_uses")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > store.InviteMaxUses {
			jsonError(w, http.StatusUnprocessableEntity, "max_uses", fmt.Sprintf("Liczba użyć to od 1 do %d.", store.InviteMaxUses))
			return
		}
		uses = n
	}
	send := r.PostFormValue("send") == "1"
	if send && email == "" {
		jsonError(w, http.StatusUnprocessableEntity, "email", "Żeby wysłać zaproszenie, podaj adres e-mail.")
		return
	}
	code := store.NewInviteCode()
	inv, err := s.Store.CreateInvitation(ctx, store.Invitation{TenantID: t.ID, Email: email, Unit: unit, Note: note, MaxUses: uses, ExpiresAt: s.Store.Now().Add(time.Duration(days) * 24 * time.Hour)}, code, *u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	link := s.inviteURL(t, code)
	if send {
		if err := s.mailInvite(r, t, inv, link); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	out := map[string]any{"id": inv.ID, "url": link, "code": code, "expires_at": inv.ExpiresAt.UTC().Format(time.RFC3339), "sent": send}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) mailInvite(r *http.Request, t *store.Tenant, inv store.Invitation, link string) error {
	body := fmt.Sprintf("Dzień dobry,\n\nadministrator wspólnoty %s zaprasza Cię do Domofonu – miejsca, w którym mieszkańcy zgłaszają sprawy zarządcy i widzą, co się z nimi dzieje.\n\nZałóż konto tym linkiem (ważny do %s):\n\n%s\n\nJeśli nie spodziewałeś(-aś) się tego zaproszenia, zignoruj tę wiadomość.\n",
		t.Name, inv.ExpiresAt.In(warsaw).Format("2006-01-02"), link)
	return s.enqueueSystem(r.Context(), t.ID, inv.Email, "Zaproszenie do Domofonu – "+t.Name, body)
}

func (s *Server) listInvites(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.Invitations(r.Context(), tenantFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := []inviteJSON{}
	for _, i := range list {
		out = append(out, s.inviteView(i))
	}
	writeJSON(w, http.StatusOK, map[string]any{"invitations": out})
}

func (s *Server) revokeInvite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	inv, err := s.Store.InvitationByID(ctx, t.ID, id)
	if err != nil {
		s.notFound(w, r)
		return
	}
	if r.PostFormValue("confirm") != "1" {
		cons := []string{"Link i kod przestaną działać. Osoby, które już założyły konto z tym zaproszeniem, zachowują swoje członkostwo (decydujesz o nim osobno)."}
		if left := inv.MaxUses - inv.Uses; left > 0 {
			cons = append(cons, fmt.Sprintf("Zaproszenie miało jeszcze %s.", plural(left, "wolne użycie", "wolne użycia", "wolnych użyć")))
		}
		s.askConfirm(w, r, &confirmData{Decision: "invite_revoke", Name: fmt.Sprintf("Zaproszenie #%d", inv.ID), Consequences: cons})
		return
	}
	if err := s.Store.RevokeInvitation(ctx, t.ID, id, *u); err != nil {
		s.adminBack(w, r, false, "Zaproszenie jest już unieważnione.", map[string]any{"error": "already_revoked"})
		return
	}
	s.adminBack(w, r, true, "Zaproszenie unieważnione.", map[string]any{"state": store.InviteStateRevoked})
}

// joinInvite is the link from the invitation: a valid one leads to registration, any other one gets the same
// answer whatever the reason, so codes cannot be probed.
func (s *Server) joinInvite(w http.ResponseWriter, r *http.Request) {
	if !s.allow(w, r, "invite", 30, 10*time.Minute) {
		return
	}
	t := tenantFrom(r.Context())
	code := store.NormalizeInviteCode(chi.URLParam(r, "kod"))
	if _, err := s.Store.InvitationByCode(r.Context(), t.ID, code); err != nil {
		if !errors.Is(err, store.ErrInviteInvalid) {
			s.fail(w, r, err)
			return
		}
		const msg = "To zaproszenie już nie działa: wygasło, zostało unieważnione albo wykorzystane. Poproś administratora wspólnoty o nowe."
		if wantsJSON(r) {
			jsonError(w, http.StatusGone, "invite_invalid", msg)
			return
		}
		s.render(w, r, http.StatusGone, "message.html", s.view(w, r, "Zaproszenie nie działa", message{Heading: "Zaproszenie nie działa", Text: msg}))
		return
	}
	http.Redirect(w, r, "/"+t.Slug+"/rejestracja?zaproszenie="+url.QueryEscape(code), http.StatusSeeOther)
}

// inviteFromRequest finds the invitation named by the registration form (field invite, or the link's query).
func (s *Server) inviteFromRequest(r *http.Request) (store.Invitation, string, error) {
	code := strings.TrimSpace(r.PostFormValue("invite"))
	if code == "" {
		code = strings.TrimSpace(r.URL.Query().Get("zaproszenie"))
	}
	if code == "" {
		return store.Invitation{}, "", nil
	}
	inv, err := s.Store.InvitationByCode(r.Context(), tenantFrom(r.Context()).ID, code)
	return inv, code, err
}

// ---- units import and change of tenant ----

func (s *Server) listUnits(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.UnitsDetailed(r.Context(), tenantFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"units": list})
}

// importUnits previews (always) and applies (with confirm=1) a list of flats.
func (s *Server) importUnits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	mode := r.PostFormValue("mode")
	if mode == "" {
		mode = "add"
	}
	if mode != "add" && mode != "replace" {
		jsonError(w, http.StatusUnprocessableEntity, "mode", "Tryb to add albo replace.")
		return
	}
	p, err := s.Store.PreviewUnits(ctx, t.ID, r.PostFormValue("list"), mode)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(p.Valid) == 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "empty_list", "message": "Na liście nie ma żadnego poprawnego lokalu.", "preview": p})
		return
	}
	if r.PostFormValue("confirm") != "1" {
		writeJSON(w, http.StatusOK, map[string]any{"preview": p, "can_apply": p.CanApply, "removes_with_members": p.WithMembers()})
		return
	}
	if !p.CanApply && r.PostFormValue("skip_errors") != "1" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "errors_in_list", "message": "Lista zawiera błędne wiersze. Popraw je albo zdecyduj, że mają zostać pominięte.", "preview": p})
		return
	}
	if p.WithMembers() > 0 && r.PostFormValue("remove_with_members") != "1" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "remove_with_members_required", "message": "Import usunąłby lokale, w których są mieszkańcy. Potwierdź to osobno.", "preview": p})
		return
	}
	if err := s.Store.ApplyUnits(ctx, t.ID, p, r.PostFormValue("remove_with_members") == "1", *u); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "applied": true, "preview": p})
}

type memberImpactJSON struct {
	MembershipID int64  `json:"membership_id"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	Status       string `json:"status"`
}

// impactToken identifies the exact people a tenant change would affect.
func impactToken(unit string, im store.TenantChangeImpact) string {
	var ids []string
	for _, m := range im.Leaving {
		ids = append(ids, "l"+strconv.FormatInt(m.ID, 10)+m.Status+m.Role)
	}
	for _, m := range im.Staying {
		ids = append(ids, "s"+strconv.FormatInt(m.ID, 10)+m.Status+m.Role)
	}
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(unit + "\x00" + strings.Join(ids, ",")))
	return hex.EncodeToString(sum[:8])
}

// changeTenant ends the access of the residents of a flat whose tenant moved out; owners stay.
func (s *Server) changeTenant(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	unit, err := url.PathUnescape(chi.URLParam(r, "lokal"))
	if err != nil || strings.TrimSpace(unit) == "" {
		s.notFound(w, r)
		return
	}
	if known, err := s.Store.UnitKnown(ctx, t.ID, unit); err != nil {
		s.fail(w, r, err)
		return
	} else if !known {
		s.notFound(w, r)
		return
	}
	inviteEmail := strings.TrimSpace(r.PostFormValue("invite_email"))
	if inviteEmail != "" {
		if a, err := mail.ParseAddress(inviteEmail); err != nil || a.Address != inviteEmail || len(inviteEmail) > 200 {
			jsonError(w, http.StatusUnprocessableEntity, "invite_email", "Podaj poprawny adres e-mail nowego najemcy.")
			return
		}
	}
	im, err := s.Store.PreviewTenantChange(ctx, t.ID, unit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	view := func(ms []store.Membership) []memberImpactJSON {
		out := []memberImpactJSON{}
		for _, m := range ms {
			out = append(out, memberImpactJSON{MembershipID: m.ID, Name: im.Users[m.UserID].FullName(), Role: m.Role, Status: m.Status})
		}
		return out
	}
	// the confirmation is bound to the list the administrator saw: if people joined or left the flat since,
	// the preview must be seen again
	token := impactToken(unit, im)
	if r.PostFormValue("confirm") != "1" || r.PostFormValue("token") != token {
		changed := r.PostFormValue("confirm") == "1"
		cons := []string{}
		if len(im.Leaving) > 0 {
			cons = append(cons, fmt.Sprintf("Dostęp straci %s (rola: najemca). Ich dotychczasowe sprawy i wypowiedzi zostają w historii.", plural(len(im.Leaving), "osoba", "osoby", "osób")))
		} else {
			cons = append(cons, "W tym lokalu nie ma najemców z dostępem.")
		}
		if len(im.Staying) > 0 {
			cons = append(cons, fmt.Sprintf("Zostaje %s (właściciel).", plural(len(im.Staying), "osoba", "osoby", "osób")))
		}
		if inviteEmail != "" {
			cons = append(cons, "Nowy najemca dostanie zaproszenie na podany adres.")
		}
		code := "confirm_required"
		if changed {
			code = "preview_changed"
			cons = append([]string{"Lista osób w tym lokalu zmieniła się od podglądu. Sprawdź ją jeszcze raz i potwierdź."}, cons...)
		}
		writeJSON(w, http.StatusConflict, map[string]any{"error": code, "token": token, "unit": unit, "leaving": view(im.Leaving), "staying": view(im.Staying), "consequences": cons})
		return
	}
	if err := s.Store.ApplyTenantChange(ctx, t.ID, im, *u); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, m := range im.Leaving {
		s.Hub.Kick(t.ID, m.UserID)
		who := im.Users[m.UserID]
		body := fmt.Sprintf("Dzień dobry %s,\n\nadministrator wspólnoty %s zakończył Twój dostęp do Domofonu, bo zmienił się najemca lokalu %s.\nJeśli to pomyłka, napisz do administratora.\n", who.FirstName, t.Name, unit)
		_ = s.enqueueSystem(ctx, t.ID, who.Email, "Zakończony dostęp – Domofon "+t.Name, body)
	}
	out := map[string]any{"ok": true, "unit": unit, "removed": len(im.Leaving), "kept": len(im.Staying)}
	if inviteEmail != "" {
		code := store.NewInviteCode()
		inv, err := s.Store.CreateInvitation(ctx, store.Invitation{TenantID: t.ID, Email: inviteEmail, Unit: unit, Note: "Zmiana najemcy lokalu", MaxUses: 1,
			ExpiresAt: s.Store.Now().Add(store.InviteDefaultDays * 24 * time.Hour)}, code, *u)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if err := s.mailInvite(r, t, inv, s.inviteURL(t, code)); err != nil {
			s.fail(w, r, err)
			return
		}
		out["invitation_id"] = inv.ID
	}
	s.wakeSender()
	writeJSON(w, http.StatusOK, out)
}
