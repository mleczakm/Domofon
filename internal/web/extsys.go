package web

import (
	"net/http"
	"strconv"

	"github.com/mleczakm/domofon/internal/extsys"
)

// The pages below drive the local simulator of an external system of the manager (B25). They exist only
// with EXTSYS_ENABLED=1 and never contact a real provider; with the flag off every route answers 404.

func (s *Server) extEnabled(w http.ResponseWriter) bool {
	if s.ext == nil {
		jsonError(w, http.StatusNotFound, "disabled", "Integracja z systemem zewnętrznym jest wyłączona.")
		return false
	}
	return true
}

// extState lists the issues of the community that were sent to the simulator and the state of the link.
func (s *Server) extState(w http.ResponseWriter, r *http.Request) {
	if !s.extEnabled(w) {
		return
	}
	t := tenantFrom(r.Context())
	links, err := s.Store.ExtLinks(r.Context(), s.ext.Provider.Name(), t.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(links))
	for _, l := range links {
		out = append(out, map[string]any{"issue": l.IssueNumber, "ext_id": l.ExtID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "provider": s.ext.Provider.Name(), "simulator": true, "links": out})
}

// extPush sends one issue (field issue = its number) to the simulator; repeating it creates no second case.
func (s *Server) extPush(w http.ResponseWriter, r *http.Request) {
	if !s.extEnabled(w) {
		return
	}
	ctx := r.Context()
	t := tenantFrom(ctx)
	number, _ := strconv.ParseInt(r.PostFormValue("issue"), 10, 64)
	issue, err := s.Store.IssueByNumber(ctx, t.ID, number)
	if err != nil {
		s.notFound(w, r)
		return
	}
	id, err := s.ext.Push(ctx, t.ID, issue.ID)
	state := extsys.Classify(err)
	if err != nil {
		code := http.StatusBadGateway
		if state == "fail" {
			code = http.StatusUnprocessableEntity
		}
		writeJSON(w, code, map[string]any{"ok": false, "state": state, "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": state, "ext_id": id})
}

// extImport takes the answers waiting at the simulator; running it again adds nothing.
func (s *Server) extImport(w http.ResponseWriter, r *http.Request) {
	if !s.extEnabled(w) {
		return
	}
	n, err := s.ext.Import(r.Context(), "")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "state": extsys.Classify(err), "message": err.Error()})
		return
	}
	s.ProcessJobs(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "imported": n})
}

// extSimulate lets the "manager" at the simulator answer (fields ext_id, note, event_id) or makes its next
// call fail (field fail = temporary, permanent or lost: the case is made but the answer is lost).
func (s *Server) extSimulate(w http.ResponseWriter, r *http.Request) {
	if !s.extEnabled(w) {
		return
	}
	switch fail := r.PostFormValue("fail"); fail {
	case "temporary":
		s.sim.FailNext(extsys.ErrTemporary)
	case "permanent":
		s.sim.FailNext(extsys.ErrPermanent)
	case "lost":
		s.sim.LoseNextAnswer()
	case "":
		extID, event := trimForm(r, "ext_id"), trimForm(r, "event_id")
		if extID == "" || event == "" {
			jsonError(w, http.StatusUnprocessableEntity, "fields", "Podaj ext_id i event_id.")
			return
		}
		s.sim.Answer(event, extID, trimForm(r, "note"))
	default:
		jsonError(w, http.StatusUnprocessableEntity, "fail", "Nieznany rodzaj błędu.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
