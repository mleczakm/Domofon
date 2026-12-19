package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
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
}

func (s *Server) adminHome(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	var d adminData
	var err error
	if d.Pending, err = s.Store.Members(ctx, t.ID, "pending"); err != nil {
		s.fail(w, r, err)
		return
	}
	if d.Approved, err = s.Store.Members(ctx, t.ID, "approved"); err != nil {
		s.fail(w, r, err)
		return
	}
	if d.Unmatched, err = s.Store.Unmatched(ctx, t.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(d.Unmatched) > 0 {
		if d.Open, err = s.Store.Issues(ctx, t.ID, store.IssueFilter{Tab: "all", Viewer: u.ID, Admin: true}); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	units, err := s.Store.Units(ctx, t.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d.Units = strings.Join(units, ", ")
	v := s.view(w, r, "Panel administratora", d)
	v.Nav = "admin"
	s.render(w, r, http.StatusOK, "admin.html", v)
}

func (s *Server) decideMember(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var status, reason string
	switch r.PostFormValue("decision") {
	case "make_admin", "revoke_admin":
		s.setAdmin(w, r, id, r.PostFormValue("decision") == "make_admin")
		return
	case "approve":
		status = "approved"
	case "reject":
		status, reason = "rejected", trimForm(r, "reason")
	case "block":
		status = "blocked"
	default:
		http.Error(w, "Nieznana decyzja.", http.StatusBadRequest)
		return
	}
	m, err := s.Store.DecideMembership(ctx, t.ID, id, u.ID, status, reason)
	if err != nil {
		if isNotFound(err) {
			s.notFound(w, r)
			return
		}
		s.fail(w, r, err)
		return
	}
	member, err := s.Store.UserByID(ctx, m.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	switch status {
	case "approved":
		body := fmt.Sprintf("Dzień dobry %s,\n\nTwoje konto w Domofonie wspólnoty %s jest aktywne. Możesz zgłaszać sprawy do zarządcy i obserwować sprawy sąsiadów:\n\n%s/%s/\n",
			member.FirstName, t.Name, s.Cfg.BaseURL, t.Slug)
		_ = s.enqueueSystem(ctx, t.ID, member.Email, "Konto aktywne – Domofon "+t.Name, body)
		s.setFlash(w, member.FullName()+" ma teraz dostęp.")
	case "rejected":
		why := ""
		if reason != "" {
			why = "\nPowód: " + reason + "\n"
		}
		body := fmt.Sprintf("Dzień dobry %s,\n\nadministrator wspólnoty %s nie zaakceptował zgłoszenia do Domofonu.\n%s\nJeśli to pomyłka, skontaktuj się z administratorem wspólnoty.\n",
			member.FirstName, t.Name, why)
		_ = s.enqueueSystem(ctx, t.ID, member.Email, "Zgłoszenie odrzucone – Domofon "+t.Name, body)
		s.setFlash(w, "Zgłoszenie odrzucone.")
	default:
		s.setFlash(w, "Konto zablokowane.")
	}
	http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
}

// setAdmin grants or takes away administration of the community.
func (s *Server) setAdmin(w http.ResponseWriter, r *http.Request, membershipID int64, on bool) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	target, err := s.Store.MembershipByID(ctx, t.ID, membershipID)
	if err != nil || !target.Approved() {
		s.notFound(w, r)
		return
	}
	if !on && target.UserID == u.ID {
		s.setFlash(w, "Nie możesz odebrać uprawnień samemu sobie; poproś innego administratora.")
		http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
		return
	}
	if err := s.Store.SetMemberAdmin(ctx, t.ID, target.UserID, on); err != nil {
		s.fail(w, r, err)
		return
	}
	member, err := s.Store.UserByID(ctx, target.UserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if on {
		body := fmt.Sprintf("Dzień dobry %s,\n\nmasz teraz uprawnienia administratora Domofonu wspólnoty %s: akceptujesz nowych mieszkańców, "+
			"przypisujesz maile zarządcy do spraw i zmieniasz ustawienia wspólnoty.\n\nPanel: %s/%s/admin\n",
			member.FirstName, t.Name, s.Cfg.BaseURL, t.Slug)
		_ = s.enqueueSystem(ctx, t.ID, member.Email, "Jesteś administratorem – Domofon "+t.Name, body)
		s.setFlash(w, member.FullName()+" administruje teraz wspólnotą.")
	} else {
		s.setFlash(w, member.FullName()+" nie jest już administratorem.")
	}
	s.Log.Info("community admin changed", "tenant", t.Slug, "user", member.ID, "admin", on, "by", u.ID)
	http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
}

func (s *Server) resolveMail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	in, err := s.Store.InboundByID(ctx, t.ID, id)
	if err != nil || in.Status != "unmatched" {
		s.notFound(w, r)
		return
	}
	if r.PostFormValue("action") == "ignore" {
		if err := s.Store.ResolveInbound(ctx, t.ID, id, "ignored", 0); err != nil {
			s.fail(w, r, err)
			return
		}
		s.setFlash(w, "E-mail pominięty.")
		http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
		return
	}
	number, _ := strconv.ParseInt(r.PostFormValue("issue"), 10, 64)
	issue, err := s.Store.IssueByNumber(ctx, t.ID, number)
	if err != nil {
		s.setFlash(w, "Wybierz sprawę.")
		http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
		return
	}
	p, err := mail.Parse(in.Raw)
	label := in.From + " (zarządca)"
	if err == nil && p.FromName != "" {
		label = p.FromName + " (zarządca)"
	}
	entry, err := s.Store.AddEntry(ctx, t.ID, issue.ID, "manager_reply", 0, label, in.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.Store.ResolveInbound(ctx, t.ID, id, "matched", issue.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	issue, _ = s.Store.IssueByID(ctx, t.ID, issue.ID)
	s.notify(ctx, event{Kind: "manager_reply", Tenant: t, Issue: issue, Entry: entry}, nil)
	s.setFlash(w, fmt.Sprintf("E-mail dopisany do sprawy #%d.", issue.Number))
	http.Redirect(w, r, "/"+t.Slug+"/admin", http.StatusSeeOther)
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
	managers, domains := strings.Join(store.SplitList(r.PostFormValue("managers")), ", "), strings.Join(store.SplitList(r.PostFormValue("domains")), ", ")
	if name == "" {
		name = t.Name
	}
	upd := *t
	upd.Name, upd.Address, upd.ManagerEmails, upd.AllowedSenderDomains = name, address, managers, domains
	upd.SendDelay = formDelay(r, t.SendDelay)
	if err := s.Store.UpdateTenantSettings(ctx, upd); err != nil {
		s.fail(w, r, err)
		return
	}
	units := strings.FieldsFunc(r.PostFormValue("units"), func(c rune) bool { return c == ',' || c == '\n' || c == ';' })
	if err := s.Store.SetUnits(ctx, t.ID, units); err != nil {
		s.fail(w, r, err)
		return
	}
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
