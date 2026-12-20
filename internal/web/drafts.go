package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/store"
)

type draftJSON struct {
	Scope     string            `json:"scope"`
	Version   int               `json:"version"`
	Data      map[string]string `json:"data"`
	UpdatedAt string            `json:"updated_at"`
}

func toDraftJSON(d store.Draft) draftJSON {
	if d.Data == nil {
		d.Data = map[string]string{}
	}
	return draftJSON{Scope: d.Scope, Version: d.Version, Data: d.Data, UpdatedAt: d.UpdatedAt.UTC().Format(time.RFC3339)}
}

// draftScope validates the scope in the URL. A draft of an issue is only for people who may see that issue.
func (s *Server) draftScope(w http.ResponseWriter, r *http.Request) (string, bool) {
	scope := chi.URLParam(r, "scope")
	if !store.ValidDraftScope(scope) {
		s.notFound(w, r)
		return "", false
	}
	if n, ok := strings.CutPrefix(scope, "sprawa-"); ok {
		num, _ := strconv.ParseInt(n, 10, 64)
		ctx := r.Context()
		if _, err := s.Store.Issue(ctx, tenantFrom(ctx).ID, num, userFrom(ctx).ID); err != nil {
			s.notFound(w, r)
			return "", false
		}
	}
	return scope, true
}

// listDrafts returns the drafts of the signed-in person in this community, for recovering after a return.
// Drafts of issues the person can no longer see are left out.
func (s *Server) listDrafts(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	list, err := s.Store.Drafts(ctx, t.ID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := []draftJSON{}
	for _, d := range list {
		if n, ok := strings.CutPrefix(d.Scope, "sprawa-"); ok {
			num, _ := strconv.ParseInt(n, 10, 64)
			if _, err := s.Store.Issue(ctx, t.ID, num, u.ID); err != nil {
				continue
			}
		}
		out = append(out, toDraftJSON(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"drafts": out})
}

// getDraft returns the draft of one form; 404 when there is none.
func (s *Server) getDraft(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.draftScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	d, err := s.Store.Draft(ctx, tenantFrom(ctx).ID, userFrom(ctx).ID, scope)
	if err != nil {
		if isNotFound(err) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "no_draft"})
			return
		}
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toDraftJSON(d))
}

// saveDraft stores the draft of one form. The form sends "version" (what it last saw; 0 when it has not saved
// before) and "data" (a JSON object of text fields). A draft changed in another tab since then is not
// overwritten: the answer is 409 with the current content, and the person chooses; sending the returned
// version overwrites.
func (s *Server) saveDraft(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.draftScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	version, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("version")))
	if err != nil || version < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Brak numeru wersji szkicu."})
		return
	}
	var data map[string]string
	if err := json.Unmarshal([]byte(r.PostFormValue("data")), &data); err != nil || data == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Dane szkicu muszą być obiektem JSON z tekstowymi polami."})
		return
	}
	d, err := s.Store.SaveDraft(ctx, t.ID, u.ID, scope, version, data)
	var conflict *store.DraftConflict
	var invalid store.ErrDraftInvalid
	switch {
	case errors.As(err, &conflict):
		body := map[string]any{"error": "conflict", "gone": conflict.Gone}
		if !conflict.Gone {
			body["current"] = toDraftJSON(conflict.Current)
		}
		writeJSON(w, http.StatusConflict, body)
	case errors.As(err, &invalid):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": invalid.Error()})
	case err != nil:
		s.fail(w, r, err)
	default:
		writeJSON(w, http.StatusOK, toDraftJSON(d))
	}
}

// deleteDraft removes the draft of one form (the person discards it).
func (s *Server) deleteDraft(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.draftScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if err := s.Store.DeleteDraft(ctx, tenantFrom(ctx).ID, userFrom(ctx).ID, scope); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
