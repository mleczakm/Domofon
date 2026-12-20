package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/store"
)

// exportData gives the signed-in person their own data as a JSON file.
func (s *Server) exportData(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if u == nil {
		http.Error(w, "Zaloguj się.", http.StatusUnauthorized)
		return
	}
	data, err := s.Store.ExportUser(r.Context(), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="moje-dane.json"`)
	writeJSON(w, http.StatusOK, data)
}

// deleteAccount anonymises the account of the signed-in person after the password was given again.
func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if u == nil {
		http.Error(w, "Zaloguj się.", http.StatusUnauthorized)
		return
	}
	full, err := s.Store.UserByID(ctx, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !auth.CheckPassword(full.PasswordHash, r.PostFormValue("password")) {
		jsonError(w, http.StatusForbidden, "password", "Podaj swoje aktualne hasło.")
		return
	}
	preview := r.PostFormValue("confirm") != "1"
	plan, err := s.Store.AnonymizeUser(ctx, u.ID, preview)
	if errors.Is(err, store.ErrLastAdminAnonymize) {
		jsonError(w, http.StatusConflict, "last_admin", "Jesteś jedynym administratorem wspólnoty. Najpierw nadaj te uprawnienia komuś innemu.")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if preview {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "confirm_required", "would_change": plan.Tables,
			"consequences": []string{"Konto zostanie zanonimizowane i nie da się go odzyskać. Twoje sprawy i wpisy zostaną w historii wspólnoty jako „Usunięty użytkownik”."}})
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "changed": plan.Tables})
}

// anonymizeMember lets an administrator anonymise a member of the community (preview unless confirm=1).
func (s *Server) anonymizeMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, actor := tenantFrom(ctx), userFrom(ctx)
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	m, err := s.Store.MembershipByID(ctx, t.ID, id)
	if err != nil {
		s.notFound(w, r)
		return
	}
	preview := r.PostFormValue("confirm") != "1"
	plan, err := s.Store.AnonymizeUserWith(ctx, m.UserID, preview, r.PostFormValue("mentions") == "1")
	switch {
	case errors.Is(err, store.ErrLastAdminAnonymize):
		jsonError(w, http.StatusConflict, "last_admin", lastAdminMessage())
		return
	case err != nil:
		jsonError(w, http.StatusConflict, "refused", err.Error())
		return
	}
	if preview {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "confirm_required", "would_change": plan.Tables,
			"consequences": []string{"Dane osoby zostaną nieodwracalnie zanonimizowane we wszystkich wspólnotach, w których ma konto."}})
		return
	}
	_ = s.Store.LogAdmin(ctx, t.ID, *actor, store.ActSettings, store.User{}, "anonimizacja konta członka")
	s.Hub.Kick(t.ID, m.UserID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "changed": plan.Tables})
}

// RunRetention empties old raw inbound mail once a day.
func (s *Server) RunRetention(ctx context.Context) {
	tick := time.NewTicker(24 * time.Hour)
	defer tick.Stop()
	for {
		if n, err := s.Store.PurgeRawMail(ctx, s.Cfg.RawMailRetentionDays, false); err != nil {
			s.Log.Error("retention", "err", err)
		} else if n > 0 {
			s.Log.Info("retention: raw mail emptied", "messages", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
