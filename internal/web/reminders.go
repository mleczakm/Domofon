package web

import (
	"context"
	"fmt"
	"net/http"
	netmail "net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

// RunReminders looks for issues that wait too long for the manager, once an hour, until ctx ends.
func (s *Server) RunReminders(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		s.ProcessReminders(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// ProcessReminders records the thresholds that issues have reached and does what each one calls for.
// Nothing is sent to the manager or to anybody outside the community here: a nudge and an escalation are only
// proposed, and go out when a person confirms them.
func (s *Server) ProcessReminders(ctx context.Context) {
	due, err := s.Store.ClaimReminders(ctx, s.Store.Now())
	if err != nil {
		s.Log.Error("reminders: claim", "err", err)
		return
	}
	for _, r := range due {
		outcome, err := s.actOnReminder(ctx, r)
		if err != nil {
			s.Log.Error("reminders: act", "issue", r.IssueID, "threshold", r.Threshold, "err", err)
			continue // stays due, tried again on the next pass
		}
		if err := s.Store.FinishReminder(ctx, r.ID, outcome); err != nil {
			s.Log.Error("reminders: finish", "err", err)
		}
	}
}

func (s *Server) actOnReminder(ctx context.Context, r store.Reminder) (string, error) {
	t, err := s.Store.TenantByID(ctx, r.TenantID)
	if err != nil {
		return "", err
	}
	issue, err := s.Store.IssueByID(ctx, r.TenantID, r.IssueID)
	if err != nil {
		return "", err
	}
	if issue.Status != "waiting" {
		return store.RemindSuperseded, nil
	}
	private := issue.Visibility == "private"
	days := plural(r.Threshold, "dzień roboczy", "dni robocze", "dni roboczych")
	key := fmt.Sprintf("remind:%d:%d:%d", issue.ID, r.Anchor, r.Threshold)
	tell := func(userID int64, text string) error {
		nid, fresh, err := s.Store.AddNotificationOnceID(ctx, t.ID, userID, issue.ID, "reminder", text, key)
		if err != nil || !fresh {
			return err
		}
		s.queuePush(ctx, t.ID, nid)
		unread, _ := s.Store.UnreadCount(ctx, t.ID, userID)
		s.Hub.Send(t.ID, userID, "notify", map[string]any{"text": text, "url": fmt.Sprintf("/%s/sprawy/%d", t.Slug, issue.Number), "unread": unread})
		return nil
	}
	admins := func(text string) error {
		list, err := s.Store.AdminsOf(ctx, t.ID)
		if err != nil {
			return err
		}
		for _, a := range list {
			if err := tell(a.ID, text); err != nil {
				return err
			}
		}
		return nil
	}
	label := fmt.Sprintf("#%d %s", issue.Number, issue.Title)
	switch r.Level {
	case store.LevelBadge:
		if err := tell(issue.AuthorID, fmt.Sprintf("Zarządca nie odpowiedział w sprawie %s od %s.", label, days)); err != nil {
			return "", err
		}
	case store.LevelNudge:
		if err := tell(issue.AuthorID, fmt.Sprintf("Zarządca milczy w sprawie %s od %s. Możesz zaproponować ponaglenie: zobaczysz je i zatwierdzisz przed wysłaniem.", label, days)); err != nil {
			return "", err
		}
	case store.LevelAdmin:
		if private { // administrators have no access to a private issue, so they are not told about it
			return store.RemindPrivate, nil
		}
		if err := admins(fmt.Sprintf("Sprawa %s czeka na zarządcę od %s.", label, days)); err != nil {
			return "", err
		}
	case store.LevelEscalation:
		if t.EscalationEmail == "" {
			return store.RemindNoRecipient, nil
		}
		text := fmt.Sprintf("Sprawa %s czeka na zarządcę od %s. Możesz zaproponować eskalację do %s: zobaczysz wiadomość i zatwierdzisz ją przed wysłaniem.", label, days, t.EscalationEmail)
		if private {
			return store.RemindDone, tell(issue.AuthorID, text)
		}
		if err := admins(text); err != nil {
			return "", err
		}
		if err := tell(issue.AuthorID, text); err != nil {
			return "", err
		}
	}
	s.Hub.Issue(t.ID, issue)
	return store.RemindDone, nil
}

type reminderEvent struct {
	Threshold int    `json:"threshold"`
	At        string `json:"at"`
	Outcome   string `json:"outcome"`
}

type reminderStatus struct {
	Waiting          bool            `json:"waiting"`
	Days             int             `json:"days"`
	Since            string          `json:"since,omitempty"`
	Thresholds       [4]int          `json:"thresholds"`
	Level            int             `json:"level"`
	CanNudge         bool            `json:"can_nudge"`
	NudgeReason      string          `json:"nudge_reason,omitempty"`
	CanEscalate      bool            `json:"can_escalate"`
	EscalateReason   string          `json:"escalate_reason,omitempty"`
	EscalationTo     string          `json:"escalation_to,omitempty"`
	AdminSignalShown bool            `json:"admin_signal"`
	Events           []reminderEvent `json:"events"`
}

// reminderState works out what the viewer may do about an issue that waits.
func (s *Server) reminderState(r *http.Request, issue store.Issue) (reminderStatus, error) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	st := reminderStatus{Thresholds: t.Thresholds(), Events: []reminderEvent{}}
	w, waiting, err := s.Store.WaitingOf(ctx, t.ID, issue, s.Store.Now())
	if err != nil {
		return st, err
	}
	if waiting {
		st.Waiting, st.Days, st.Since, st.Level = true, w.Days, w.Since.UTC().Format(time.RFC3339), t.Level(w.Days)
	}
	evs, err := s.Store.IssueReminders(ctx, t.ID, issue.ID)
	if err != nil {
		return st, err
	}
	for _, e := range evs {
		if e.Anchor == w.Since.Unix() {
			st.Events = append(st.Events, reminderEvent{Threshold: e.Threshold, At: e.CreatedAt.UTC().Format(time.RFC3339), Outcome: e.Outcome})
		}
	}
	st.AdminSignalShown = issue.Visibility != "private"
	mayWrite := issue.AuthorID == u.ID || isAdmin(ctx)
	switch {
	case !waiting:
		st.NudgeReason, st.EscalateReason = "not_waiting", "not_waiting"
	case !mayWrite:
		st.NudgeReason, st.EscalateReason = "forbidden", "forbidden"
	default:
		if st.Level >= 2 {
			st.CanNudge = true
		} else {
			st.NudgeReason = "not_due"
		}
		switch {
		case st.Level < 4:
			st.EscalateReason = "not_due"
		case t.EscalationEmail == "":
			st.EscalateReason = "no_recipient"
		default:
			st.CanEscalate, st.EscalationTo = true, t.EscalationEmail
		}
		if recent, err := s.Store.RecentMessage(ctx, issue.ID, 24*time.Hour); err == nil && recent && st.CanNudge {
			st.CanNudge, st.NudgeReason = false, "recent_message"
		}
	}
	return st, nil
}

// reminders tells what the person may do about the silence of the manager in an issue.
func (s *Server) reminders(w http.ResponseWriter, r *http.Request) {
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	st, err := s.reminderState(r, issue)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func nudgeBody(issue store.Issue, days int, note string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Dzień dobry,\n\nwracam do sprawy „%s” (zgłoszonej %s). Od %s nie dostaliśmy odpowiedzi.\n\n"+
		"Prosimy o odpowiedź albo o informację, kiedy sprawa zostanie zajęta.",
		issue.Title, issue.CreatedAt.In(warsaw).Format("02.01.2006"), plural(days, "dnia roboczego", "dni roboczych", "dni roboczych"))
	if note = strings.TrimSpace(note); note != "" {
		b.WriteString("\n\n" + note)
	}
	return b.String()
}

// nudge proposes (and, once confirmed, sends) a reminder to the manager in the thread of the issue.
func (s *Server) nudge(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	st, err := s.reminderState(r, issue)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !st.CanNudge {
		code := http.StatusConflict
		if st.NudgeReason == "forbidden" {
			code = http.StatusForbidden
		}
		writeJSON(w, code, map[string]any{"error": st.NudgeReason, "days": st.Days, "thresholds": st.Thresholds})
		return
	}
	note := trimForm(r, "note")
	if len([]rune(note)) > 1000 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"errors": map[string]string{"note": "Dopisek może mieć do 1000 znaków."}})
		return
	}
	body := nudgeBody(issue, st.Days, note)
	counts, err := s.Store.MessageCounts(ctx, t.ID, issue.ID, 0, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.PostFormValue("confirm") != "1" {
		p, err := s.buildPreview(r, issue, body, "now", counts)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"error": "confirm_required", "preview": p, "days": st.Days})
		return
	}
	entry, err := s.Store.ScheduleMessage(ctx, t.ID, issue.ID, u.ID, u.ShortName(), body, s.Store.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.DispatchDue(ctx)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "entry_id": entry.ID})
}

func (s *Server) escalationMail(ctx context.Context, t *store.Tenant, issue store.Issue, days int, note string) (subject, body string, err error) {
	sent, err := s.Store.SentMessages(ctx, issue.ID, 5)
	if err != nil {
		return "", "", err
	}
	subject = fmt.Sprintf("Eskalacja: sprawa „%s” bez odpowiedzi zarządcy od %s – %s", issue.Title, plural(days, "dnia roboczego", "dni roboczych", "dni roboczych"), t.Name)
	var b strings.Builder
	fmt.Fprintf(&b, "Dzień dobry,\n\nw Domofonie wspólnoty %s sprawa „%s” (#%d, zgłoszona %s) czeka na odpowiedź zarządcy od %s.\n",
		t.Name, issue.Title, issue.Number, issue.CreatedAt.In(warsaw).Format("02.01.2006"), plural(days, "dnia roboczego", "dni roboczych", "dni roboczych"))
	if t.Address != "" {
		fmt.Fprintf(&b, "Adres: %s\n", t.Address)
	}
	if len(sent) > 0 {
		b.WriteString("\nWiadomości wysłane do zarządcy:\n")
		for _, e := range sent {
			fmt.Fprintf(&b, "\n— %s\n%s\n", e.SentAt.In(warsaw).Format("02.01.2006 15:04"), quoteBody(e.Body))
		}
	}
	if note = strings.TrimSpace(note); note != "" {
		b.WriteString("\n" + note + "\n")
	}
	b.WriteString("\nProsimy o zajęcie się sprawą.\n")
	return subject, b.String(), nil
}

// escalate proposes (and, once confirmed, sends) an e-mail to the escalation address of the community.
func (s *Server) escalate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	issue, ok := s.loadIssue(w, r)
	if !ok {
		return
	}
	st, err := s.reminderState(r, issue)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !st.CanEscalate {
		code := http.StatusConflict
		if st.EscalateReason == "forbidden" {
			code = http.StatusForbidden
		}
		writeJSON(w, code, map[string]any{"error": st.EscalateReason, "days": st.Days, "thresholds": st.Thresholds})
		return
	}
	note := trimForm(r, "note")
	if len([]rune(note)) > 1000 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"errors": map[string]string{"note": "Dopisek może mieć do 1000 znaków."}})
		return
	}
	subject, body, err := s.escalationMail(ctx, t, issue, st.Days, note)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.PostFormValue("confirm") != "1" {
		reply := s.Cfg.SMTP.From
		writeJSON(w, http.StatusOK, map[string]any{"error": "confirm_required", "days": st.Days,
			"preview": map[string]any{"to": t.EscalationEmail, "reply_to": reply, "subject": subject, "body": body, "private": issue.Visibility == "private",
				"scope": "Wiadomość pójdzie na adres eskalacji " + t.EscalationEmail + " i zawiera treść wysłanych do zarządcy wiadomości."}})
		return
	}
	key := fmt.Sprintf("escalation:%d:%d", issue.ID, mustSince(st.Since))
	added, err := s.enqueueAdded(ctx, store.OutMail{TenantID: t.ID, To: t.EscalationEmail, Subject: subject, Body: body, ReplyTo: s.Cfg.SMTP.From,
		Kind: "notice", Priority: store.PrioNotice, DedupeKey: key, Private: issue.Visibility == "private"})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !added { // the same escalation was already sent in this waiting period
		writeJSON(w, http.StatusConflict, map[string]any{"error": "already_sent"})
		return
	}
	if _, err := s.Store.AddEntry(ctx, t.ID, issue.ID, "status", u.ID, u.ShortName(), "wysłał(a) eskalację na adres "+t.EscalationEmail); err != nil {
		s.fail(w, r, err)
		return
	}
	s.Hub.Issue(t.ID, issue)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func mustSince(rfc string) int64 {
	if t, err := time.Parse(time.RFC3339, rfc); err == nil {
		return t.Unix()
	}
	return 0
}

// waitingList lists community issues that wait for the manager longer than the administration threshold.
// Private issues are never listed: administrators have no access to them.
func (s *Server) waitingList(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	list, err := s.Store.WaitingIssues(ctx, t.ID, s.Store.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	th := t.Thresholds()
	type row struct {
		Number int64  `json:"number"`
		Title  string `json:"title"`
		Days   int    `json:"days"`
		Level  int    `json:"level"`
		URL    string `json:"url"`
	}
	out := []row{}
	for _, x := range list {
		if x.Issue.Visibility == "private" || x.Days < th[store.LevelAdmin] {
			continue
		}
		out = append(out, row{Number: x.Issue.Number, Title: x.Issue.Title, Days: x.Days, Level: t.Level(x.Days), URL: "/" + t.Slug + "/sprawy/" + strconv.FormatInt(x.Issue.Number, 10)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"thresholds": th, "issues": out})
}

// readReminderSettings reads the thresholds and the escalation address from the settings form. Fields the
// form does not send keep their value. A refusal names the field.
func readReminderSettings(r *http.Request, t *store.Tenant) (days, escalation string, errs map[string]string) {
	days, escalation, errs = t.ReminderDays, t.EscalationEmail, map[string]string{}
	if _, sent := r.PostForm["reminder_days"]; sent {
		v := strings.Join(strings.Fields(strings.ReplaceAll(r.PostFormValue("reminder_days"), ",", " ")), ",")
		if _, err := store.ParseReminderDays(v); err != nil {
			errs["reminder_days"] = err.Error()
		} else {
			days = v
		}
	}
	if _, sent := r.PostForm["escalation_email"]; sent {
		v := strings.ToLower(strings.TrimSpace(r.PostFormValue("escalation_email")))
		if a, err := netmail.ParseAddress(v); v != "" && (err != nil || a.Address != v) {
			errs["escalation_email"] = "Nieprawidłowy adres e-mail eskalacji."
		} else {
			escalation = v
		}
	}
	return days, escalation, errs
}
