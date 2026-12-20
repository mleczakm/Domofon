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

// readyCheck is one line of the mail readiness report. Required checks decide "ready".
type readyCheck struct {
	Key      string `json:"key"`
	OK       bool   `json:"ok"`
	Required bool   `json:"required"`
	Label    string `json:"label"`
	Hint     string `json:"hint"`
}

// readiness says whether the community can send to its manager and receive the answer. It never contains secrets.
type readiness struct {
	Ready      bool         `json:"ready"`
	Checks     []readyCheck `json:"checks"`
	LastSentAt string       `json:"last_sent_at,omitempty"`
}

func (s *Server) readiness(r *http.Request) (readiness, error) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	var out readiness
	add := func(key string, ok, required bool, label, hint string) {
		c := readyCheck{Key: key, OK: ok, Required: required, Label: label}
		if !ok {
			c.Hint = hint
		}
		out.Checks = append(out.Checks, c)
	}
	add("smtp", s.Cfg.SMTP.Enabled(), true, "Poczta wychodząca skonfigurowana",
		"Serwer pocztowy nie jest ustawiony (tryb demonstracyjny): wiadomości do zarządcy nie wychodzą. Ustaw SMTP_HOST i dane logowania w konfiguracji serwera.")
	managers := t.Managers()
	managerOK, why := len(managers) > 0, "Wpisz adres e-mail zarządcy w ustawieniach wspólnoty."
	if managerOK {
		if _, code := s.managerAddress(*t); code != "" {
			managerOK, why = false, "Adres zarządcy w ustawieniach jest nieprawidłowy. Popraw go."
		}
	}
	add("manager", managerOK, true, "Adres zarządcy jest ustawiony", why)
	add("reply_domain", s.Cfg.MailDomain != "" && !strings.HasPrefix(s.Cfg.MailDomain, "localhost"), true, "Domena odpowiedzi jest ustawiona",
		"Ustaw MAIL_DOMAIN: odpowiedzi zarządcy trafiają na adres w tej domenie.")
	add("webhook_secret", s.Cfg.WebhookSecret != "", true, "Odbiór odpowiedzi jest zabezpieczony",
		"Ustaw EMAIL_WEBHOOK_SECRET i ten sam sekret w Workerze odbierającym pocztę.")
	add("sender_domains", t.AllowedSenderDomains != "" || len(managers) > 0, false, "Wiadomości od zarządcy mogą być rozpoznane",
		"Dodaj adres zarządcy albo domeny nadawców w ustawieniach.")

	stats, err := s.Store.SendStatistics(ctx)
	if err != nil {
		return out, err
	}
	if !stats.LastSentAt.IsZero() {
		out.LastSentAt = stats.LastSentAt.UTC().Format(time.RFC3339)
	}
	add("last_send", !stats.LastSentAt.IsZero(), false, "Poczta już raz wyszła", "Jeszcze nic nie wysłano: wyślij próbną sprawę z opóźnieniem „Od razu”.")
	q, err := s.Store.Queue(ctx, t.ID, userFrom(ctx).ID)
	if err != nil {
		return out, err
	}
	add("failed_pending", q.Failed+q.Unsure == 0, false, "Brak wiadomości, które się nie wysłały",
		fmt.Sprintf("Wiadomości wymagające uwagi: %d. Zobacz kolejkę w panelu.", q.Failed+q.Unsure))
	admins, err := s.Store.AdminsOf(ctx, t.ID)
	if err != nil {
		return out, err
	}
	add("admin_count", len(admins) >= 2, false, "Są co najmniej dwie osoby z uprawnieniami administratora",
		"Nadaj uprawnienia drugiej osobie, żeby wspólnota nie została bez administratora.")
	out.Ready = true
	for _, c := range out.Checks {
		if c.Required && !c.OK {
			out.Ready = false
		}
	}
	return out, nil
}

func (s *Server) readinessJSON(w http.ResponseWriter, r *http.Request) {
	rd, err := s.readiness(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rd)
}

type queueItemJSON struct {
	EntryID           int64  `json:"entry_id"`
	IssueNumber       int64  `json:"issue_number"`
	Title             string `json:"title"`
	State             string `json:"state"`
	StateLabel        string `json:"state_label"`
	FailureCode       string `json:"failure_code,omitempty"`
	FailureLabel      string `json:"failure_label,omitempty"`
	Attempts          int    `json:"attempts"`
	NextAttemptAt     string `json:"next_attempt_at,omitempty"`
	CanRetry          bool   `json:"can_retry"`
	NeedsVerification bool   `json:"needs_verification"`
}

func (s *Server) queueJSON(w http.ResponseWriter, r *http.Request) {
	q, err := s.Store.Queue(r.Context(), tenantFrom(r.Context()).ID, userFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items := make([]queueItemJSON, 0, len(q.Items))
	for _, it := range q.Items {
		j := queueItemJSON{EntryID: it.EntryID, IssueNumber: it.IssueNumber, Title: it.Title, State: it.State, StateLabel: it.Entry.StateLabel(),
			FailureCode: it.FailureCode, FailureLabel: it.Entry.FailureLabel(), Attempts: it.Attempts, CanRetry: it.Entry.CanRetry(), NeedsVerification: it.Entry.NeedsVerification()}
		if !it.NextAttemptAt.IsZero() {
			j.NextAttemptAt = it.NextAttemptAt.UTC().Format(time.RFC3339)
		}
		items = append(items, j)
	}
	body := map[string]any{"scheduled": q.Scheduled, "queued": q.Queued, "retrying": q.Retrying, "failed": q.Failed, "unsure": q.Unsure, "hidden": q.Hidden, "items": items}
	if !q.OldestPendingAt.IsZero() {
		body["oldest_pending_at"] = q.OldestPendingAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, body)
}

// retryFromQueue is the controlled retry of a failed message by an administrator, from the queue view.
// action=resend puts the message back in the queue; action=mark_sent records that it did arrive after all.
// A message that may have been delivered needs confirm=1 for either.
func (s *Server) retryFromQueue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	entryID, _ := strconv.ParseInt(chi.URLParam(r, "entryID"), 10, 64)
	tenantID, issueID, err := s.Store.EntryRef(ctx, entryID)
	if err != nil || tenantID != t.ID {
		s.notFound(w, r)
		return
	}
	issue, err := s.Store.IssueByID(ctx, t.ID, issueID)
	if err != nil || (issue.Visibility == "private" && issue.AuthorID != u.ID) {
		s.notFound(w, r) // a private issue of somebody else does not exist for an administrator
		return
	}
	confirm := r.PostFormValue("confirm") == "1"
	result := func(ok bool, code, msg string) {
		if wantsJSON(r) {
			status := http.StatusOK
			if !ok {
				status = http.StatusConflict
			}
			writeJSON(w, status, map[string]any{"ok": ok, "error": code, "message": msg})
			return
		}
		s.setFlash(w, msg)
		http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
	}
	detail := fmt.Sprintf("sprawa #%d", issue.Number)
	if r.PostFormValue("action") == "mark_sent" {
		if !confirm {
			result(false, "confirm_required", "Potwierdź, że zarządca dostał tę wiadomość.")
			return
		}
		done, err := s.Store.MarkDelivered(ctx, t.ID, issue.ID, entryID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !done {
			result(false, "not_failed", "Ta wiadomość nie wymaga oznaczenia.")
			return
		}
		_ = s.Store.LogAdmin(ctx, t.ID, *u, store.ActRetryMail, store.User{}, detail+": oznaczono jako dostarczoną")
		s.Hub.Issue(t.ID, issue)
		result(true, "", "Zapisano, że wiadomość doszła do zarządcy.")
		return
	}
	to, code := s.managerAddress(*t)
	if code != "" {
		result(false, code, "Wspólnota nie ma poprawnego adresu zarządcy. Popraw go w ustawieniach.")
		return
	}
	switch err := s.Store.RetryMessage(ctx, t.ID, issue.ID, entryID, to, confirm); {
	case errors.Is(err, store.ErrNeedsConfirm):
		result(false, "confirm_required", "Nie wiadomo, czy ta wiadomość doszła. Sprawdź to u zarządcy i potwierdź, zanim wyślesz ją ponownie.")
	case errors.Is(err, store.ErrNotFailed):
		result(false, "not_failed", "Ta wiadomość nie wymaga ponowienia.")
	case errors.Is(err, store.ErrClosed):
		result(false, "closed", "Sprawa jest zamknięta. Otwórz ją ponownie, żeby wysłać wiadomość.")
	case err != nil:
		s.fail(w, r, err)
	default:
		_ = s.Store.LogAdmin(ctx, t.ID, *u, store.ActRetryMail, store.User{}, detail+": ponowiono wysyłkę")
		s.DispatchDue(ctx)
		s.wakeSender()
		s.Hub.Issue(t.ID, issue)
		result(true, "", "Wiadomość wróciła do wysyłki.")
	}
}
