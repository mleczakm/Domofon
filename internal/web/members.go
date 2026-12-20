package web

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/store"
)

// confirmData describes an action that waits for the administrator to say "confirm=1".
type confirmData struct {
	Decision     string   `json:"decision"`
	MembershipID int64    `json:"membership_id"`
	Name         string   `json:"name"`
	Unit         string   `json:"unit,omitempty"`
	Role         string   `json:"role,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Consequences []string `json:"consequences"`
}

// importantDecisions need an explicit confirmation: they take access away, give it back or change who counts.
var importantDecisions = map[string]bool{"block": true, "reject": true, "revoke_admin": true, "unblock": true, "change_member": true}

var decisionLabels = map[string]string{
	"approve": "zaakceptować", "reject": "odrzucić", "block": "zablokować", "unblock": "odblokować",
	"make_admin": "nadać uprawnienia administratora", "revoke_admin": "odebrać uprawnienia administratora", "change_member": "zmienić dane",
}

// consequences says in plain words what the decision changes. It uses numbers only, never private text.
func consequences(decision string, im store.Impact, m store.Membership, newUnit, newRole string) []string {
	var out []string
	switch decision {
	case "block", "reject":
		out = append(out, "Ta osoba straci dostęp do Domofonu tej wspólnoty; jej otwarte strony przestaną odbierać zmiany.")
		if im.OwnIssues > 0 {
			line := fmt.Sprintf("Jej sprawy (%d) zostają widoczne dla sąsiadów", im.OwnIssues)
			if im.OwnPrivate > 0 {
				line += fmt.Sprintf("; prywatne (%d) przestaną być dla kogokolwiek widoczne w Domofonie", im.OwnPrivate)
			}
			out = append(out, line+".")
		}
		if im.ScheduledOwn > 0 {
			out = append(out, fmt.Sprintf("Zaplanowane wiadomości do zarządcy (%d) nadal wyjdą o wyznaczonej porze. Wycofaj je w sprawie, jeśli mają nie wyjść.", im.ScheduledOwn))
		}
		if im.ReleasedOwn > 0 {
			out = append(out, fmt.Sprintf("Wiadomości już w kolejce wysyłki (%d) wyjdą.", im.ReleasedOwn))
		}
		if im.Supports > 0 || im.Reactions > 0 {
			out = append(out, fmt.Sprintf("Jej głosy (%d × „dotyczy mnie”, %d reakcji w niewysłanych wiadomościach) przestaną być liczone w nowych wiadomościach; wysłane zachowują zapisane liczby.", im.Supports, im.Reactions))
		}
		if im.IsAdmin {
			out = append(out, "Jest administratorem wspólnoty: po tej zmianie nim nie będzie.")
		}
		if im.LastAdmin {
			out = append(out, "To ostatni administrator wspólnoty; po tej zmianie wspólnotą zarządza tylko superadministrator.")
		}
	case "unblock":
		out = append(out, "Ta osoba odzyska pełny dostęp do wspólnoty i do swoich spraw.")
		if im.OwnIssues > 0 {
			out = append(out, fmt.Sprintf("Znów zobaczy swoje sprawy (%d, w tym prywatnych %d).", im.OwnIssues, im.OwnPrivate))
		}
		out = append(out, "Jej głosy znów będą liczone w niewysłanych wiadomościach.")
	case "revoke_admin":
		out = append(out, "Ta osoba nie będzie mogła akceptować mieszkańców, zmieniać ustawień ani przypisywać listów od zarządcy. Zostanie zwykłym mieszkańcem.")
		if im.LastAdmin {
			out = append(out, "To ostatni administrator wspólnoty; po tej zmianie wspólnotą zarządza tylko superadministrator.")
		}
	case "change_member":
		changed := false
		if newUnit != "" && newUnit != m.Unit {
			changed = true
			out = append(out, fmt.Sprintf("Lokal %s → %s: głosy tej osoby liczą się od teraz dla lokalu %s w niewysłanych wiadomościach; wysłane wiadomości zachowują zapisane liczby.", m.Unit, newUnit, newUnit))
			if im.NewUnitMates > 0 {
				out = append(out, fmt.Sprintf("W lokalu %s są już inni zatwierdzeni mieszkańcy (%d). Liczymy lokale, nie osoby, więc ich wspólne głosy to jeden lokal.", newUnit, im.NewUnitMates))
			}
			if im.SupportsInNewFlt > 0 {
				out = append(out, fmt.Sprintf("W %d otwartych sprawach lokal %s już jest policzony przez innego mieszkańca; liczba lokali „dotyczy mnie” się tam nie zwiększy.", im.SupportsInNewFlt, newUnit))
			}
			if !im.NewUnitKnown {
				out = append(out, fmt.Sprintf("Lokalu %s nie ma na liście lokali wspólnoty.", newUnit))
			}
			if im.UnitMates > 0 {
				out = append(out, fmt.Sprintf("W lokalu %s zostają inni mieszkańcy (%d); lokal nadal się liczy.", m.Unit, im.UnitMates))
			}
		}
		if newRole != "" && newRole != m.Role {
			changed = true
			out = append(out, fmt.Sprintf("Rola %s → %s: zmienia się opis w podpisie przyszłych wiadomości do zarządcy.", store.RoleLabel(m.Role), store.RoleLabel(newRole)))
		}
		if !changed {
			out = append(out, "Nic się nie zmieni: dane są takie same.")
		}
	}
	return out
}

// adminBack finishes an admin action: a redirect with a flash for pages, JSON for scripts.
func (s *Server) adminBack(w http.ResponseWriter, r *http.Request, ok bool, msg string, extra map[string]any) {
	t := tenantFrom(r.Context())
	if wantsJSON(r) {
		body := map[string]any{"ok": ok, "message": msg}
		for k, v := range extra {
			body[k] = v
		}
		status := http.StatusOK
		if !ok {
			status = http.StatusConflict
		}
		writeJSON(w, status, body)
		return
	}
	s.setFlash(w, msg)
	http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
}

func lastAdminMessage() string {
	return "Wspólnota musi mieć co najmniej jednego administratora. Najpierw nadaj te uprawnienia komuś innemu."
}

func (s *Server) decideMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	decision := r.PostFormValue("decision")
	if _, known := decisionLabels[decision]; !known {
		http.Error(w, "Nieznana decyzja.", http.StatusBadRequest)
		return
	}
	target, err := s.Store.MembershipByID(ctx, t.ID, id)
	if err != nil {
		if isNotFound(err) {
			s.notFound(w, r)
			return
		}
		s.fail(w, r, err)
		return
	}
	member, err := s.Store.UserByID(ctx, target.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	self := target.UserID == u.ID
	reason := trimForm(r, "reason")
	newUnit, newRole := trimForm(r, "unit"), r.PostFormValue("role")

	switch {
	case self && decision == "revoke_admin":
		s.adminBack(w, r, false, "Nie możesz odebrać uprawnień samemu sobie; poproś innego administratora.", nil)
		return
	case self && (decision == "block" || decision == "reject"):
		s.adminBack(w, r, false, "Nie możesz zablokować ani odrzucić samego siebie.", nil)
		return
	case decision == "approve" && target.Status == "blocked":
		s.adminBack(w, r, false, "To konto jest zablokowane. Odblokuj je osobno, żeby przywrócić dostęp.", nil)
		return
	case decision == "unblock" && target.Status != "blocked":
		s.adminBack(w, r, false, "To konto nie jest zablokowane.", nil)
		return
	case (decision == "make_admin" || decision == "revoke_admin") && !target.Approved():
		s.notFound(w, r)
		return
	}
	if decision == "change_member" {
		if newUnit == "" {
			newUnit = target.Unit
		}
		if newRole == "" {
			newRole = target.Role
		}
		if newUnit == "" || len(newUnit) > 20 || !validRoles[newRole] {
			s.adminBack(w, r, false, "Podaj numer lokalu (do 20 znaków) i poprawną rolę.", nil)
			return
		}
	}

	if importantDecisions[decision] || decision == "make_admin" {
		im, _, err := s.Store.MemberImpact(ctx, t.ID, id, map[bool]string{true: newUnit}[decision == "change_member" && newUnit != target.Unit])
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if im.LastAdmin && !u.IsSuperadmin && (decision == "block" || decision == "reject" || decision == "revoke_admin") {
			s.adminBack(w, r, false, lastAdminMessage(), map[string]any{"error": "last_admin"})
			return
		}
		if importantDecisions[decision] && r.PostFormValue("confirm") != "1" {
			c := &confirmData{Decision: decision, MembershipID: id, Name: member.FullName(), Unit: newUnit, Role: newRole, Reason: reason,
				Consequences: consequences(decision, im, target, newUnit, newRole)}
			s.askConfirm(w, r, c)
			return
		}
	}

	var status string
	switch decision {
	case "make_admin", "revoke_admin":
		s.setAdmin(w, r, target, member, decision == "make_admin")
		return
	case "change_member":
		old, _, err := s.Store.ChangeMember(ctx, t.ID, id, *u, newUnit, newRole)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		body := fmt.Sprintf("Dzień dobry %s,\n\nadministrator wspólnoty %s zmienił Twoje dane w Domofonie: lokal %s, rola: %s.\nJeśli to pomyłka, napisz do administratora.\n",
			member.FirstName, t.Name, newUnit, store.RoleLabel(newRole))
		if old.Unit == newUnit && old.Role == newRole {
			s.adminBack(w, r, true, "Dane były już takie same.", nil)
			return
		}
		_ = s.enqueueSystem(ctx, t.ID, member.Email, "Zmiana danych – Domofon "+t.Name, body)
		s.adminBack(w, r, true, "Zapisano zmianę danych: "+member.FullName()+".", nil)
		return
	case "approve", "unblock":
		status = "approved"
	case "reject":
		status = "rejected"
	case "block":
		status = "blocked"
	}
	m, err := s.Store.DecideMember(ctx, t.ID, id, *u, status, reason)
	switch {
	case errors.Is(err, store.ErrLastAdmin):
		s.adminBack(w, r, false, lastAdminMessage(), map[string]any{"error": "last_admin"})
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	if status != "approved" {
		s.Hub.Kick(t.ID, m.UserID) // open pages of this person stop receiving live data at once
	}
	var msg string
	switch {
	case status == "approved":
		body := fmt.Sprintf("Dzień dobry %s,\n\nTwoje konto w Domofonie wspólnoty %s jest aktywne. Możesz zgłaszać sprawy do zarządcy i obserwować sprawy sąsiadów:\n\n%s/%s/\n",
			member.FirstName, t.Name, s.Cfg.BaseURL, t.Slug)
		_ = s.enqueueSystem(ctx, t.ID, member.Email, "Konto aktywne – Domofon "+t.Name, body)
		msg = member.FullName() + " ma teraz dostęp."
	case status == "rejected":
		why := ""
		if reason != "" {
			why = "\nPowód: " + reason + "\n"
		}
		body := fmt.Sprintf("Dzień dobry %s,\n\nadministrator wspólnoty %s nie zaakceptował zgłoszenia do Domofonu.\n%s\nMożesz poprawić numer lokalu i rolę na stronie zgłoszenia (%s/%s/oczekiwanie) albo napisać do administratora.\n",
			member.FirstName, t.Name, why, s.Cfg.BaseURL, t.Slug)
		_ = s.enqueueSystem(ctx, t.ID, member.Email, "Zgłoszenie odrzucone – Domofon "+t.Name, body)
		msg = "Zgłoszenie odrzucone."
	default:
		msg = "Konto zablokowane."
	}
	s.adminBack(w, r, true, msg, map[string]any{"status": m.Status})
}

// askConfirm answers an important action that has not been confirmed: nothing was changed.
func (s *Server) askConfirm(w http.ResponseWriter, r *http.Request, c *confirmData) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "confirm_required", "consequences": c.Consequences, "confirm": c})
		return
	}
	d, err := s.adminData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Confirm = c
	v := s.view(w, r, "Potwierdź działanie", d)
	v.Nav = "admin"
	s.render(w, r, http.StatusOK, "admin.html", v)
}

// setAdmin grants or takes away administration of the community.
func (s *Server) setAdmin(w http.ResponseWriter, r *http.Request, target store.Membership, member store.User, on bool) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	if err := s.Store.ChangeAdmin(ctx, t.ID, target.UserID, on, *u); err != nil {
		if errors.Is(err, store.ErrLastAdmin) {
			s.adminBack(w, r, false, lastAdminMessage(), map[string]any{"error": "last_admin"})
			return
		}
		s.fail(w, r, err)
		return
	}
	if on {
		body := fmt.Sprintf("Dzień dobry %s,\n\nmasz teraz uprawnienia administratora Domofonu wspólnoty %s: akceptujesz nowych mieszkańców, "+
			"przypisujesz maile zarządcy do spraw i zmieniasz ustawienia wspólnoty.\n\nPanel: %s/%s/admin\n",
			member.FirstName, t.Name, s.Cfg.BaseURL, t.Slug)
		_ = s.enqueueSystem(ctx, t.ID, member.Email, "Jesteś administratorem – Domofon "+t.Name, body)
		s.adminBack(w, r, true, member.FullName()+" administruje teraz wspólnotą.", nil)
	} else {
		s.adminBack(w, r, true, member.FullName()+" nie jest już administratorem.", nil)
	}
	s.Log.Info("community admin changed", "tenant", t.Slug, "user", member.ID, "admin", on, "by", u.ID)
}

// memberConsequences shows what a decision would change, without changing it.
func (s *Server) memberConsequences(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	decision := r.URL.Query().Get("decision")
	if _, known := decisionLabels[decision]; !known {
		http.Error(w, "Nieznana decyzja.", http.StatusBadRequest)
		return
	}
	target, err := s.Store.MembershipByID(ctx, t.ID, id)
	if err != nil {
		s.notFound(w, r)
		return
	}
	newUnit, newRole := strings.TrimSpace(r.URL.Query().Get("unit")), r.URL.Query().Get("role")
	if newUnit == "" {
		newUnit = target.Unit
	}
	if newRole == "" {
		newRole = target.Role
	}
	probe := ""
	if decision == "change_member" && newUnit != target.Unit {
		probe = newUnit
	}
	im, _, err := s.Store.MemberImpact(ctx, t.ID, id, probe)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var blocking any
	if im.LastAdmin && !userFrom(ctx).IsSuperadmin && (decision == "block" || decision == "reject" || decision == "revoke_admin") {
		blocking = "last_admin"
	}
	writeJSON(w, http.StatusOK, map[string]any{"decision": decision, "consequences": consequences(decision, im, target, newUnit, newRole), "blocking": blocking,
		"requires_confirmation": importantDecisions[decision]})
}

// memberRowJSON is one member in the machine-readable list.
type memberRowJSON struct {
	ID            int64  `json:"id"`
	UserID        int64  `json:"user_id"`
	Name          string `json:"name"`
	Email         string `json:"email"`
	Unit          string `json:"unit"`
	UnitKnown     bool   `json:"unit_known"`
	Role          string `json:"role"`
	RoleLabel     string `json:"role_label"`
	Status        string `json:"status"`
	IsAdmin       bool   `json:"is_admin"`
	RejectReason  string `json:"reject_reason"`
	EmailVerified bool   `json:"email_verified"`
	CreatedAt     string `json:"created_at"`
}

// memberList searches and filters the members of the community (25 per page).
func (s *Server) memberList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	f := store.MemberFilter{Status: q.Get("status"), Query: strings.TrimSpace(q.Get("q")), Role: q.Get("rola"), AdminOnly: q.Get("admin") == "1", Sort: q.Get("sort"), Page: page}
	if n := []rune(f.Query); len(n) > 100 {
		f.Query = string(n[:100])
	}
	p, err := s.Store.SearchMembers(ctx, t.ID, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rows := make([]memberRowJSON, 0, len(p.Rows))
	for _, m := range p.Rows {
		rows = append(rows, memberRowJSON{ID: m.ID, UserID: m.UserID, Name: m.User.FullName(), Email: m.User.Email, Unit: m.Unit, UnitKnown: m.UnitKnown,
			Role: m.Role, RoleLabel: store.RoleLabel(m.Role), Status: m.Status, IsAdmin: m.IsAdmin, RejectReason: m.RejectReason,
			EmailVerified: m.User.Verified(), CreatedAt: m.CreatedAt.UTC().Format(time.RFC3339)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": rows, "total": p.Total, "page": p.Page, "pages": p.Pages, "per_page": p.PerPage})
}

// adminLog shows the change log of the community.
func (s *Server) adminLog(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	target, _ := strconv.ParseInt(q.Get("osoba"), 10, 64)
	action := q.Get("akcja")
	if store.ActionLabel(action) == action { // not a known action
		action = ""
	}
	p, err := s.Store.AdminLog(ctx, t.ID, store.AdminLogFilter{Action: action, TargetID: target, Page: page})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, ok := s.tpl.pages["admin_log.html"]; ok && !wantsJSON(r) {
		v := s.view(w, r, "Dziennik zmian", p)
		v.Nav = "admin"
		s.render(w, r, http.StatusOK, "admin_log.html", v)
		return
	}
	type row struct {
		ID          int64  `json:"id"`
		At          string `json:"at"`
		Actor       string `json:"actor"`
		Action      string `json:"action"`
		ActionLabel string `json:"action_label"`
		Target      string `json:"target"`
		Detail      string `json:"detail"`
	}
	rows := make([]row, 0, len(p.Rows))
	for _, x := range p.Rows {
		rows = append(rows, row{x.ID, x.At.UTC().Format(time.RFC3339), x.Actor, x.Action, x.ActionLabel, x.Target, x.Detail})
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": rows, "total": p.Total, "page": p.Page, "pages": p.Pages, "per_page": p.PerPage})
}
