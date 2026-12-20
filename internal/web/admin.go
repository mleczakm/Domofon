package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	netmail "net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/mail"
	"github.com/mleczakm/domofon/internal/store"
)

type adminData struct {
	Pending   []store.MemberRow
	Approved  []store.MemberRow
	Unmatched []store.InMail
	Open      []store.Issue
	Units     string

	Queue     store.MailQueue // delivery of messages to the manager
	Readiness readiness       // is the mail configuration complete
	Confirm   *confirmData    // set when an action waits for "confirm=1"
}

func (s *Server) adminData(r *http.Request) (adminData, error) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	var d adminData
	var err error
	if d.Pending, err = s.Store.Members(ctx, t.ID, "pending"); err != nil {
		return d, err
	}
	if d.Approved, err = s.Store.Members(ctx, t.ID, "approved"); err != nil {
		return d, err
	}
	if d.Unmatched, err = s.Store.Unmatched(ctx, t.ID); err != nil {
		return d, err
	}
	if len(d.Unmatched) > 0 {
		if d.Open, err = s.Store.Issues(ctx, t.ID, store.IssueFilter{Tab: "all", Viewer: u.ID}); err != nil {
			return d, err
		}
	}
	units, err := s.Store.Units(ctx, t.ID)
	if err != nil {
		return d, err
	}
	d.Units = strings.Join(units, ", ")
	if d.Queue, err = s.Store.Queue(ctx, t.ID, u.ID); err != nil {
		return d, err
	}
	d.Readiness, err = s.readiness(r)
	return d, err
}

func (s *Server) adminHome(w http.ResponseWriter, r *http.Request) {
	d, err := s.adminData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(w, r, "Panel administratora", d)
	v.Nav = "admin"
	s.render(w, r, http.StatusOK, "admin.html", v)
}

func (s *Server) resolveMail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	in, err := s.Store.InboundByID(ctx, t.ID, id)
	if err != nil {
		s.notFound(w, r)
		return
	}
	handled := func() {
		s.setFlash(w, "Ten e-mail został już obsłużony.")
		http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
	}
	if in.Status != "unmatched" {
		handled()
		return
	}
	if r.PostFormValue("action") == "ignore" {
		switch err := s.Store.ResolveInbound(ctx, t.ID, id, "ignored", 0); {
		case errors.Is(err, store.ErrAlreadyHandled):
			handled()
			return
		case err != nil:
			s.fail(w, r, err)
			return
		}
		_ = s.Store.LogAdmin(ctx, t.ID, *userFrom(ctx), store.ActIgnoreMail, store.User{}, fmt.Sprintf("e-mail nr %d", id))
		s.setFlash(w, "E-mail pominięty.")
		http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
		return
	}
	if in.Restricted {
		s.setFlash(w, "Ten e-mail dotyczy sprawy prywatnej: można go tylko pominąć.")
		http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
		return
	}
	// the choice of the issue is explicit: no default
	number, _ := strconv.ParseInt(r.PostFormValue("issue"), 10, 64)
	issue, err := s.Store.IssueByNumber(ctx, t.ID, number)
	if err != nil || issue.Visibility == "private" {
		s.setFlash(w, "Wybierz sprawę.")
		http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
		return
	}
	followers, err := s.Store.Followers(ctx, t.ID, issue.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	key := previewKey{"mail", t.ID, id, issue.ID, userFrom(ctx).ID}
	if !s.previewed(key, len(followers)) {
		// the preview comes first, also without JavaScript: the page asks for the confirmation
		to := fmt.Sprintf("/%s/admin/poczta/%d/podglad?issue=%d", t.Slug, id, issue.Number)
		if wantsJSON(r) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "preview_required", "preview": to})
			return
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	out, err := s.Store.AssignInbound(ctx, t.ID, id, issue.ID, s.replyLabel(in))
	switch {
	case errors.Is(err, store.ErrAlreadyHandled):
		handled()
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	_ = out
	_ = s.Store.LogAdmin(ctx, t.ID, *userFrom(ctx), store.ActResolveMail, store.User{}, fmt.Sprintf("e-mail nr %d → sprawa #%d", id, issue.Number))
	s.ProcessJobs(ctx)
	s.setFlash(w, fmt.Sprintf("E-mail dopisany do sprawy #%d.", issue.Number))
	http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
}

func (s *Server) replyLabel(in store.InMail) string {
	label := in.From + " (zarządca)"
	if p, err := mail.Parse(in.Raw); err == nil && p.FromName != "" {
		label = p.FromName + " (zarządca)"
	}
	return label
}

// previewMail shows, before an administrator attaches an e-mail, where it would go and who would be told.
func (s *Server) previewMail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	number, _ := strconv.ParseInt(r.URL.Query().Get("issue"), 10, 64)
	in, err := s.Store.InboundByID(ctx, t.ID, id)
	if err != nil || in.Status != "unmatched" || in.Restricted {
		s.notFound(w, r)
		return
	}
	issue, err := s.Store.IssueByNumber(ctx, t.ID, number)
	if err != nil || issue.Visibility == "private" {
		s.notFound(w, r)
		return
	}
	followers, err := s.Store.Followers(ctx, t.ID, issue.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notePreview(previewKey{"mail", t.ID, id, issue.ID, userFrom(ctx).ID}, len(followers))
	s.answerPreview(w, r, mailPreviewPage{Action: fmt.Sprintf("/%s/admin/poczta/%d", t.Slug, id), Back: "/" + t.Slug + "/admin", MailID: id, Number: issue.Number,
		Title: issue.Title, Author: issue.Author.ShortName(), Recipients: len(followers), Closed: issue.Closed(), Excerpt: excerpt(in.Body, 300)}, issue)
}

// previewAmbiguousMail is the same preview for the superadministrator's queue of e-mails that fit several
// communities (query: tenant, issue).
func (s *Server) previewAmbiguousMail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if u == nil || !u.IsSuperadmin {
		http.Error(w, "Tylko dla superadministratora.", http.StatusForbidden)
		return
	}
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	in, err := s.Store.AmbiguousByID(ctx, id)
	if err != nil {
		s.notFound(w, r)
		return
	}
	t, err := s.Store.TenantBySlug(ctx, r.URL.Query().Get("tenant"))
	if err != nil || !mailCandidate(in, t.ID) {
		s.notFound(w, r)
		return
	}
	number, _ := strconv.ParseInt(r.URL.Query().Get("issue"), 10, 64)
	issue, err := s.Store.IssueByNumber(ctx, t.ID, number)
	if err != nil || issue.Visibility == "private" {
		s.notFound(w, r)
		return
	}
	followers, err := s.Store.Followers(ctx, t.ID, issue.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notePreview(previewKey{"ambiguous", t.ID, id, issue.ID, u.ID}, len(followers))
	s.answerPreview(w, r, mailPreviewPage{Action: fmt.Sprintf("/konto/poczta/%d", id), Back: "/konto/poczta", Tenant: t.Slug, MailID: id, Number: issue.Number,
		Title: issue.Title, Author: issue.Author.ShortName(), Recipients: len(followers), Closed: issue.Closed(), Excerpt: excerpt(in.Body, 300), Ambiguous: true}, issue)
}

// ambiguousMail lists e-mails from managers that fit several communities (superadmin only; JSON until
// the page exists).
func (s *Server) ambiguousMail(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if u == nil || !u.IsSuperadmin {
		http.Error(w, "Tylko dla superadministratora.", http.StatusForbidden)
		return
	}
	list, err := s.Store.AmbiguousInbound(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tenants, err := s.Store.Tenants(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	names := map[string]string{}
	for _, t := range tenants {
		names[strconv.FormatInt(t.ID, 10)] = t.Slug
	}
	out := make([]map[string]any, 0, len(list))
	for _, m := range list {
		var cands []string
		for _, c := range store.SplitList(m.Candidates) {
			cands = append(cands, names[c])
		}
		out = append(out, map[string]any{"id": m.ID, "from": m.From, "subject": m.Subject, "body": excerpt(m.Body, 500), "received_at": m.ReceivedAt.UTC().Format(time.RFC3339), "candidates": cands})
	}
	if strings.Contains(r.Header.Get("Accept"), "text/html") {
		v := s.view(w, r, "Nieprzypisana poczta", out)
		s.render(w, r, http.StatusOK, "ambiguous_mail.html", v)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func mailCandidate(in store.InMail, tenantID int64) bool {
	for _, candidate := range store.SplitList(in.Candidates) {
		if candidate == strconv.FormatInt(tenantID, 10) {
			return true
		}
	}
	return false
}

// resolveAmbiguousMail attaches an e-mail of that queue to an issue of a community (fields tenant, issue) or
// drops it (action=ignore).
func (s *Server) resolveAmbiguousMail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if u == nil || !u.IsSuperadmin {
		http.Error(w, "Tylko dla superadministratora.", http.StatusForbidden)
		return
	}
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	in, err := s.Store.AmbiguousByID(ctx, id)
	if err != nil {
		s.notFound(w, r)
		return
	}
	done := func(msg string) {
		s.setFlash(w, msg)
		http.Redirect(w, r, "/konto/poczta", http.StatusSeeOther)
	}
	if r.PostFormValue("action") == "ignore" {
		if err := s.Store.IgnoreAmbiguous(ctx, id); err != nil && !errors.Is(err, store.ErrAlreadyHandled) {
			s.fail(w, r, err)
			return
		}
		done("E-mail pominięty.")
		return
	}
	t, err := s.Store.TenantBySlug(ctx, trimForm(r, "tenant"))
	if err != nil || !mailCandidate(in, t.ID) {
		done("Wybierz wspólnotę.")
		return
	}
	number, _ := strconv.ParseInt(r.PostFormValue("issue"), 10, 64)
	issue, err := s.Store.IssueByNumber(ctx, t.ID, number)
	if err != nil || issue.Visibility == "private" {
		done("Wybierz sprawę.")
		return
	}
	followers, err := s.Store.Followers(ctx, t.ID, issue.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !s.previewed(previewKey{"ambiguous", t.ID, id, issue.ID, u.ID}, len(followers)) {
		to := fmt.Sprintf("/konto/poczta/%d/podglad?tenant=%s&issue=%d", id, t.Slug, issue.Number)
		if wantsJSON(r) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "preview_required", "preview": to})
			return
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	switch _, err := s.Store.AssignAmbiguous(ctx, id, t.ID, issue.ID, s.replyLabel(in)); {
	case errors.Is(err, store.ErrAlreadyHandled):
		done("Ten e-mail został już obsłużony.")
		return
	case err != nil:
		s.fail(w, r, err)
		return
	}
	s.ProcessJobs(ctx)
	done(fmt.Sprintf("E-mail dopisany do sprawy #%d wspólnoty %s.", issue.Number, t.Name))
}

func (s *Server) mailLog(w http.ResponseWriter, r *http.Request) {
	list, err := s.Store.RecentMail(r.Context(), tenantFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(w, r, "Dziennik poczty", list)
	v.Nav = "admin"
	s.render(w, r, http.StatusOK, "mail_log.html", v)
}

func (s *Server) saveTenantSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	name, address := trimForm(r, "name"), trimForm(r, "address")
	managerList := store.SplitList(r.PostFormValue("managers"))
	for _, m := range managerList {
		if a, err := netmail.ParseAddress(m); err != nil || a.Address != m {
			s.setFlash(w, "Nieprawidłowy adres zarządcy: "+m+". Nic nie zapisano.")
			http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
			return
		}
	}
	managers, domains := strings.Join(managerList, ", "), strings.Join(store.SplitList(r.PostFormValue("domains")), ", ")
	if name == "" {
		name = t.Name
	}
	upd := *t
	upd.Name, upd.Address, upd.ManagerEmails, upd.AllowedSenderDomains = name, address, managers, domains
	upd.SendDelay = formDelay(r, t.SendDelay)
	days, escalation, bad := readReminderSettings(r, t)
	for _, f := range []string{"reminder_days", "escalation_email"} {
		if msg := bad[f]; msg != "" {
			s.setFlash(w, msg+" Nic nie zapisano.")
			http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
			return
		}
	}
	upd.ReminderDays, upd.EscalationEmail = days, escalation
	if err := s.Store.UpdateTenantSettings(ctx, upd); err != nil {
		s.fail(w, r, err)
		return
	}
	units := strings.FieldsFunc(r.PostFormValue("units"), func(c rune) bool { return c == ',' || c == '\n' || c == ';' })
	oldUnits, _ := s.Store.Units(ctx, t.ID)
	if err := s.Store.SetUnits(ctx, t.ID, units); err != nil {
		s.fail(w, r, err)
		return
	}
	newUnits, _ := s.Store.Units(ctx, t.ID)
	var changed []string
	for _, c := range []struct {
		name string
		diff bool
	}{{"nazwa", upd.Name != t.Name}, {"adres", upd.Address != t.Address}, {"adresy zarządcy", upd.ManagerEmails != t.ManagerEmails},
		{"domeny nadawców", upd.AllowedSenderDomains != t.AllowedSenderDomains}, {"opóźnienie wysyłki", upd.SendDelay != t.SendDelay},
		{"progi przypomnień", upd.ReminderDays != t.ReminderDays}, {"adres eskalacji", upd.EscalationEmail != t.EscalationEmail}} {
		if c.diff {
			changed = append(changed, c.name)
		}
	}
	if strings.Join(oldUnits, ",") != strings.Join(newUnits, ",") {
		changed = append(changed, "lista lokali")
	}
	if len(changed) == 0 {
		changed = []string{"nic (zapisano bez zmian)"}
	}
	_ = s.Store.LogAdmin(ctx, t.ID, *userFrom(ctx), store.ActSettings, store.User{}, "zmieniono: "+strings.Join(changed, ", "))
	s.setFlash(w, "Zapisano ustawienia wspólnoty.")
	http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
}

// emailWebhook receives raw e-mails from the Cloudflare Email Worker.
//
// The Worker signs "<unix time>.<raw body>" with HMAC-SHA256 using EMAIL_WEBHOOK_SECRET and sends
// X-Domofon-Timestamp, X-Domofon-Signature, X-Envelope-From and X-Envelope-To headers.
func (s *Server) emailWebhook(w http.ResponseWriter, r *http.Request) {
	if s.Cfg.WebhookSecret == "" {
		http.Error(w, "webhook disabled", http.StatusServiceUnavailable)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mail.MaxRawSize))
	if err != nil {
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	ts := r.Header.Get("X-Domofon-Timestamp")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || absDuration(time.Since(time.Unix(sec, 0))) > 5*time.Minute {
		http.Error(w, "stale", http.StatusUnauthorized)
		return
	}
	if !ValidSignature(s.Cfg.WebhookSecret, ts, raw, r.Header.Get("X-Domofon-Signature")) {
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}
	res, err := s.Receiver.Handle(r.Context(), mail.Delivery{
		EnvelopeFrom: r.Header.Get("X-Envelope-From"),
		EnvelopeTo:   r.Header.Get("X-Envelope-To"),
		Raw:          raw,
	})
	if err != nil {
		s.Log.Error("webhook", "err", err)
		http.Error(w, "processing failed", http.StatusInternalServerError)
		return
	}
	s.ProcessJobs(r.Context()) // also picks up work left by an earlier delivery that crashed after its transaction
	writeJSON(w, http.StatusOK, map[string]any{"status": res.Status, "issue": res.Issue.Number, "note": res.Note})
}

// Sign returns the hex HMAC the Worker sends for a body.
func Sign(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// ValidSignature checks a webhook signature in constant time.
func ValidSignature(secret, ts string, body []byte, sig string) bool {
	return hmac.Equal([]byte(Sign(secret, ts, body)), []byte(strings.ToLower(sig)))
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
