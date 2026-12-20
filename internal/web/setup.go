package web

import (
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/store"
)

type setupStep struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	Done     bool   `json:"done"`
	Required bool   `json:"required"`
	Hint     string `json:"hint"`
}

// setupSteps builds the checklist of starting a community.
func (s *Server) setupSteps(t *store.Tenant, f store.SetupFacts) []setupStep {
	webhook := len(s.Cfg.WebhookSecret) >= 32
	return []setupStep{
		{"manager", "Adres zarządcy", strings.TrimSpace(t.ManagerEmails) != "", true, "Wpisz adres e-mail zarządcy w ustawieniach wspólnoty."},
		{"sender_domains", "Domeny nadawców", strings.TrimSpace(t.AllowedSenderDomains) != "", true, "Podaj domeny, z których zarządca odpowiada — inne wiadomości są odrzucane."},
		{"units", "Lista lokali", f.Units > 0, true, "Zaimportuj lub wpisz numery lokali; bez listy każdy numer jest przyjmowany."},
		{"mail_test", "Test korespondencji", f.MailTest.State == "replied", true, "Wyślij test na adres administratora i odpowiedz na otrzymaną wiadomość."},
		{"reply_path", "Odbiór odpowiedzi", webhook, true, "Skonfiguruj odbiór poczty (Worker i tajny klucz webhooka) po stronie operatora."},
		{"invite", "Pierwsi mieszkańcy", f.Invitations > 0 || f.ApprovedOthers > 0, true, "Utwórz zaproszenie albo zatwierdź pierwszego mieszkańca."},
		{"escalation", "Adres eskalacji", strings.TrimSpace(t.EscalationEmail) != "", false, "Opcjonalnie: adres, do którego można eskalować sprawy bez odpowiedzi."},
		{"digest", "Dzienny skrót", true, false, "Informacyjnie: mieszkańcy mogą włączyć skrót w ustawieniach."},
	}
}

func (s *Server) adminStart(w http.ResponseWriter, r *http.Request) {
	t := tenantFrom(r.Context())
	f, err := s.Store.SetupFactsOf(r.Context(), t.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	steps := s.setupSteps(t, f)
	done, ready := 0, true
	for _, st := range steps {
		if st.Done {
			done++
		} else if st.Required {
			ready = false
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"steps": steps, "done": done, "total": len(steps), "ready": ready, "demo": s.Store.IsDemo(r.Context(), t.ID)})
}

// mailTestState shows the state of the mail test.
func (s *Server) mailTestState(w http.ResponseWriter, r *http.Request) {
	mt, err := s.Store.MailTestOf(r.Context(), tenantFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := map[string]any{"state": mt.State, "to": mt.To}
	if !mt.SentAt.IsZero() {
		out["sent_at"] = mt.SentAt.UTC().Format(time.RFC3339)
	}
	if !mt.RepliedAt.IsZero() {
		out["replied_at"] = mt.RepliedAt.UTC().Format(time.RFC3339)
	}
	if mt.Error != "" {
		out["error"] = mt.Error
	}
	writeJSON(w, http.StatusOK, out)
}

// startMailTest sends a test message to the administrator's own address; its answer proves that replies arrive.
func (s *Server) startMailTest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	to := strings.TrimSpace(r.PostFormValue("to"))
	if a, err := mail.ParseAddress(to); err != nil || a.Address != to {
		jsonError(w, http.StatusUnprocessableEntity, "to", "Podaj poprawny adres e-mail administratora.")
		return
	}
	for _, m := range strings.FieldsFunc(strings.ToLower(t.ManagerEmails), func(c rune) bool { return c == ',' || c == ';' || c == ' ' || c == '\n' }) {
		if strings.EqualFold(m, to) {
			jsonError(w, http.StatusUnprocessableEntity, "to", "To jest adres zarządcy. Test wysyłamy do administratora, żeby nie pisać do zarządcy bez potrzeby.")
			return
		}
	}
	if r.PostFormValue("confirm") != "1" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "confirm_required", "to": to, "consequences": []string{"Wyślemy jedną wiadomość testową na ten adres. Odpowiedz na nią, a test zostanie zaliczony. Nie powstanie sprawa ani wiadomość do zarządcy."}})
		return
	}
	token := auth.RandomToken(12)
	msg := store.OutMail{TenantID: t.ID, To: to, FromName: s.Cfg.MailFromName, Kind: "system", Priority: store.PrioAccount,
		Subject:   "Test poczty Domofonu – " + t.Name,
		Body:      "To jest testowa wiadomość z Domofonu wspólnoty " + t.Name + ".\n\nOdpowiedz na nią (po prostu naciśnij „Odpowiedz”), żeby sprawdzić, że odpowiedzi docierają do aplikacji. Nic więcej nie trzeba robić.\n",
		MessageID: s.Addr.GenericMessageID("t", token), ReplyTo: s.Cfg.SMTP.From}
	if err := s.Store.StartMailTest(ctx, t.ID, msg); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.Store.LogAdmin(ctx, t.ID, *u, store.ActSettings, store.User{}, "test poczty wspólnoty")
	s.wakeSender()
	writeJSON(w, http.StatusAccepted, map[string]any{"state": "queued", "to": to})
}

// startDemo opens the demonstration with a one-off account.
func (s *Server) startDemo(w http.ResponseWriter, r *http.Request) {
	if !s.Cfg.Demo {
		http.NotFound(w, r)
		return
	}
	if !s.allow(w, r, "demo", 10, time.Hour) {
		return
	}
	u, err := s.Store.CreateDemoVisitor(r.Context(), strings.ToLower(auth.RandomToken(8)))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.startSession(w, r, u.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/"+store.DemoSlug+"/", http.StatusSeeOther)
}

// resetDemo is the superadministrator's reset of the demonstration data.
func (s *Server) resetDemo(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if u == nil || !u.IsSuperadmin {
		http.NotFound(w, r)
		return
	}
	if r.PostFormValue("confirm") != "1" {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "confirm_required", "consequences": []string{"Zostaną usunięte wszystkie dane wspólnoty demo i konta gości. Inne wspólnoty nie są ruszane. Dane przykładowe zostaną wgrane od nowa."}})
		return
	}
	if err := s.Store.ResetDemo(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
