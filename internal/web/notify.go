package web

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/mail"
	"github.com/mleczakm/domofon/internal/store"
)

// enqueueSystem queues an automatic e-mail to a resident.
func (s *Server) enqueueSystem(ctx context.Context, tenantID int64, to, subject, body string) error {
	err := s.Store.Enqueue(ctx, store.OutMail{
		TenantID:  tenantID,
		To:        to,
		FromName:  s.Cfg.MailFromName,
		Subject:   subject,
		Body:      body,
		MessageID: s.Addr.GenericMessageID("n", auth.RandomToken(12)),
	})
	if err == nil {
		s.wakeSender()
	}
	return err
}

func (s *Server) issueURL(t *store.Tenant, number int64) string {
	return fmt.Sprintf("%s/%s/sprawy/%d", s.Cfg.BaseURL, t.Slug, number)
}

// managerMail builds the e-mail of a message to the manager, in the issue's thread.
func (s *Server) managerMail(ctx context.Context, t *store.Tenant, issue store.Issue, entry store.Entry, author store.User, unit, role string) (store.OutMail, error) {
	thread, err := s.threadIDs(ctx, t, issue, entry.ID)
	if err != nil {
		return store.OutMail{}, err
	}
	first := len(thread) == 0
	var b strings.Builder
	if first {
		b.WriteString("Dzień dobry,\n\n")
	}
	b.WriteString(strings.TrimSpace(entry.Body))
	if unit != "" {
		fmt.Fprintf(&b, "\n\nZ poważaniem,\n%s, %s lokalu %s\n", author.FullName(), store.RoleLabel(role), unit)
	} else {
		fmt.Fprintf(&b, "\n\nZ poważaniem,\n%s, administrator Domofonu wspólnoty %s\n", author.FullName(), t.Name)
	}
	if issue.Supporters > 1 {
		fmt.Fprintf(&b, "\nSprawę popiera %s.\n", plural(issue.Supporters, "lokal", "lokale", "lokali"))
	}
	fmt.Fprintf(&b, "\n-- \nWiadomość wysłana przez Domofon wspólnoty %s (%s/%s/).\n"+
		"Wystarczy odpowiedzieć na ten e-mail: odpowiedź trafi do autora sprawy i obserwujących ją mieszkańców.\n"+
		"Prosimy nie usuwać numeru sprawy z tematu.\n", t.Name, s.Cfg.BaseURL, t.Slug)

	subject := mail.SubjectTag(t.Name, issue.Number) + " " + issue.Title
	if !first {
		subject = "Re: " + subject
	}
	label := author.ShortName()
	if unit != "" {
		label += " (lok. " + unit + ")"
	}
	out := store.OutMail{
		TenantID:  t.ID,
		FromName:  label + " – Domofon " + t.Name,
		ReplyTo:   s.Cfg.SMTP.From,
		Subject:   subject,
		Body:      b.String(),
		MessageID: s.Addr.MessageID(t.Slug, issue.Number, entry.ID),
	}
	if len(thread) > 0 {
		out.InReplyTo = thread[len(thread)-1]
		out.References = strings.Join(thread, " ")
	}
	return out, nil
}

// DispatchDue sends every scheduled message to the manager whose time has come.
func (s *Server) DispatchDue(ctx context.Context) {
	due, err := s.Store.DueMessages(ctx)
	if err != nil {
		s.Log.Error("dispatch: due messages", "err", err)
		return
	}
	for _, d := range due {
		if err := s.dispatch(ctx, d); err != nil {
			s.Log.Error("dispatch", "entry", d.EntryID, "err", err)
		}
	}
}

func (s *Server) dispatch(ctx context.Context, d store.DueMessage) error {
	t, err := s.Store.TenantByID(ctx, d.TenantID)
	if err != nil {
		return err
	}
	issue, err := s.Store.IssueByID(ctx, t.ID, d.IssueID)
	if err != nil {
		return err
	}
	entry, err := s.Store.EntryOf(ctx, t.ID, issue.ID, d.EntryID)
	if err != nil {
		return err
	}
	author, err := s.Store.UserByID(ctx, entry.AuthorID)
	if err != nil {
		return err
	}
	unit, role := "", ""
	if m, err := s.Store.Membership(ctx, t.ID, author.ID); err == nil {
		unit, role = m.Unit, m.Role
	}
	managers := t.Managers()
	if len(managers) == 0 {
		s.Log.Warn("community has no manager address; message not mailed", "tenant", t.Slug, "issue", issue.Number)
		return s.Store.SkipMessage(ctx, t.ID, entry.ID)
	}
	out, err := s.managerMail(ctx, &t, issue, entry, author, unit, role)
	if err != nil {
		return err
	}
	out.To = managers[0]
	sent, err := s.Store.SendMessage(ctx, t.ID, issue.ID, entry.ID, out)
	if err != nil || !sent {
		return err
	}
	s.wakeSender()
	if issue, err = s.Store.IssueByID(ctx, t.ID, issue.ID); err != nil {
		return err
	}
	if entry, err = s.Store.EntryOf(ctx, t.ID, issue.ID, entry.ID); err != nil {
		return err
	}
	if entry, err = s.Store.Reactions(ctx, t.ID, entry); err != nil {
		return err
	}
	s.notify(ctx, event{Kind: "sent", Tenant: &t, Issue: issue, Entry: entry, ActorID: author.ID}, nil)
	return nil
}

// RunDispatcher sends scheduled messages until ctx ends.
func (s *Server) RunDispatcher(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		s.DispatchDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wakeDispatch:
		}
	}
}

// threadIDs returns the Message-IDs of the issue's thread, oldest first, for In-Reply-To and References.
func (s *Server) threadIDs(ctx context.Context, t *store.Tenant, issue store.Issue, exceptEntry int64) ([]string, error) {
	refs, err := s.Store.Thread(ctx, issue.ID, exceptEntry)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range refs {
		switch {
		case r.EntryID > 0:
			ids = append(ids, s.Addr.MessageID(t.Slug, issue.Number, r.EntryID))
		case !strings.HasPrefix(r.MessageID, "noid-"):
			ids = append(ids, "<"+strings.Trim(r.MessageID, "<>")+">")
		}
	}
	// keep References short: the first message and the last few
	if len(ids) > 8 {
		ids = append(ids[:1], ids[len(ids)-7:]...)
	}
	return ids, nil
}

// event is what happened to an issue, for notifications.
type event struct {
	Kind    string // new_issue, manager_reply, comment, to_manager, status
	Tenant  *store.Tenant
	Issue   store.Issue
	Entry   store.Entry
	ActorID int64
	Actor   string // label of the actor, for objections
}

// wants reports whether a member wants this event on the page and by e-mail.
func (e event) wants(m store.Membership) (inApp, email bool) {
	switch e.Kind {
	case "manager_reply":
		return true, m.EmailReply
	case "new_issue":
		return true, m.EmailNew
	case "comment":
		return true, m.EmailComment
	case "status":
		return true, m.EmailStatus
	case "scheduled":
		return m.NotifyScheduled, m.EmailScheduled
	case "sent":
		return m.NotifySent, m.EmailSent
	case "objection":
		return true, m.EmailComment
	}
	return true, false
}

func (e event) text() string {
	n := e.Issue.Number
	switch e.Kind {
	case "manager_reply":
		return fmt.Sprintf("Zarządca odpowiedział w sprawie #%d %s", n, e.Issue.Title)
	case "new_issue":
		return fmt.Sprintf("Nowa sprawa #%d %s", n, e.Issue.Title)
	case "comment":
		return fmt.Sprintf("%s skomentował(a) sprawę #%d %s", e.Entry.AuthorLabel, n, e.Issue.Title)
	case "scheduled":
		return fmt.Sprintf("%s wyśle %s do zarządcy wiadomość w sprawie #%d %s. Możesz ją poprzeć albo zgłosić sprzeciw.",
			e.Entry.AuthorLabel, sendTime(e.Entry.SendAt), n, e.Issue.Title)
	case "sent":
		return fmt.Sprintf("Wysłano do zarządcy wiadomość w sprawie #%d %s (popiera %s)", n, e.Issue.Title, plural(e.Entry.Support, "lokal", "lokale", "lokali"))
	case "objection":
		return fmt.Sprintf("%s zgłasza sprzeciw wobec Twojej wiadomości do zarządcy w sprawie #%d %s", e.Actor, n, e.Issue.Title)
	case "status":
		return fmt.Sprintf("%s %s #%d %s", e.Entry.AuthorLabel, e.Entry.Body, n, e.Issue.Title)
	}
	return e.Issue.Title
}

// recipients returns who may hear about an event.
func (s *Server) recipients(ctx context.Context, e event) ([]store.Follower, error) {
	switch e.Kind {
	case "new_issue":
		return s.Store.NewIssueFollowers(ctx, e.Tenant.ID)
	case "scheduled":
		return s.Store.ApprovedMembers(ctx, e.Tenant.ID)
	case "objection":
		all, err := s.Store.Followers(ctx, e.Tenant.ID, e.Issue.ID)
		var out []store.Follower
		for _, f := range all {
			if f.User.ID == e.Entry.AuthorID {
				out = append(out, f)
			}
		}
		return out, err
	}
	return s.Store.Followers(ctx, e.Tenant.ID, e.Issue.ID)
}

// notify stores in-app notices, sends live events and queues e-mails for an event.
// It returns who was told, so a related event can skip them.
func (s *Server) notify(ctx context.Context, e event, skip map[int64]bool) map[int64]bool {
	told := map[int64]bool{}
	recipients, err := s.recipients(ctx, e)
	if err != nil {
		s.Log.Error("notify: recipients", "err", err)
		return told
	}
	text := e.text()
	link := s.issueURL(e.Tenant, e.Issue.Number)
	for _, f := range recipients {
		if f.User.ID == e.ActorID || skip[f.User.ID] {
			continue
		}
		if e.Issue.Visibility == "private" && f.User.ID != e.Issue.AuthorID && !f.Membership.IsAdmin && !f.User.IsSuperadmin {
			continue
		}
		if e.Kind == "new_issue" {
			if err := s.Store.FollowIfUnset(ctx, e.Issue.ID, f.User.ID); err != nil {
				s.Log.Error("notify: follow", "err", err)
			}
		}
		inApp, email := e.wants(f.Membership)
		if inApp {
			if err := s.Store.AddNotification(ctx, e.Tenant.ID, f.User.ID, e.Issue.ID, e.Kind, text); err != nil {
				s.Log.Error("notify: store", "err", err)
				continue
			}
			unread, _ := s.Store.UnreadCount(ctx, e.Tenant.ID, f.User.ID)
			s.Hub.Send(e.Tenant.ID, f.User.ID, "notify", map[string]any{"text": text, "url": fmt.Sprintf("/%s/sprawy/%d", e.Tenant.Slug, e.Issue.Number), "unread": unread})
		}
		if email {
			body := fmt.Sprintf("%s\n\n%s\n\nZobacz sprawę: %s\n\n-- \nDostajesz tę wiadomość z Domofonu wspólnoty %s.\n"+
				"Zmień powiadomienia: %s/%s/ustawienia (obserwowanie sprawy wyłączysz dzwoneczkiem na jej stronie).\n",
				text, quoteBody(e.Entry.Body), link, e.Tenant.Name, s.Cfg.BaseURL, e.Tenant.Slug)
			if err := s.enqueueSystem(ctx, e.Tenant.ID, f.User.Email, text, body); err != nil {
				s.Log.Error("notify: mail", "err", err)
			}
		}
		if inApp || email {
			told[f.User.ID] = true
		}
	}
	s.Hub.Broadcast(e.Tenant.ID, "issue", map[string]any{"number": e.Issue.Number})
	return told
}

// sendTime renders when a scheduled message goes out: "dziś o 18:40", "jutro o 9:00".
func sendTime(t time.Time) string {
	h := humanTime(t)
	if i := strings.Index(h, ", "); i > 0 {
		return h[:i] + " o " + h[i+2:]
	}
	return h
}

func quoteBody(b string) string {
	b = strings.TrimSpace(b)
	if b == "" {
		return ""
	}
	r := []rune(b)
	if len(r) > 2000 {
		b = string(r[:2000]) + "…"
	}
	return b
}

// onInbound reacts to an e-mail processed by the receiver.
func (s *Server) onInbound(ctx context.Context, r mail.Result) {
	switch r.Status {
	case "matched":
		issue, err := s.Store.IssueByID(ctx, r.Tenant.ID, r.Issue.ID)
		if err != nil {
			s.Log.Error("inbound: reload issue", "err", err)
			return
		}
		s.notify(ctx, event{Kind: "manager_reply", Tenant: &r.Tenant, Issue: issue, Entry: r.Entry}, nil)
	case "unmatched":
		admins, err := s.Store.AdminsOf(ctx, r.Tenant.ID)
		if err != nil {
			s.Log.Error("inbound: admins", "err", err)
			return
		}
		for _, a := range admins {
			body := fmt.Sprintf("Przyszedł e-mail, którego nie udało się przypisać do sprawy (%s).\n\nPrzypisz go w panelu: %s/%s/admin\n", r.Note, s.Cfg.BaseURL, r.Tenant.Slug)
			if err := s.enqueueSystem(ctx, r.Tenant.ID, a.Email, "Nieprzypisany e-mail od zarządcy – Domofon "+r.Tenant.Name, body); err != nil {
				s.Log.Error("inbound: mail admin", "err", err)
			}
		}
	}
}

// notifyAdminsNewMember tells the community's administrators that someone waits for approval.
func (s *Server) notifyAdminsNewMember(ctx context.Context, t *store.Tenant, u store.User, unit string) {
	admins, err := s.Store.AdminsOf(ctx, t.ID)
	if err != nil {
		s.Log.Error("new member: admins", "err", err)
		return
	}
	if len(admins) == 0 {
		admins, err = s.Store.Superadmins(ctx)
		if err != nil {
			s.Log.Error("new member: superadmins", "err", err)
			return
		}
	}
	for _, a := range admins {
		body := fmt.Sprintf("%s (%s), lokal %s, prosi o dostęp do Domofonu wspólnoty %s.\n\nZaakceptuj albo odrzuć: %s/%s/admin\n",
			u.FullName(), u.Email, unit, t.Name, s.Cfg.BaseURL, t.Slug)
		if err := s.enqueueSystem(ctx, t.ID, a.Email, "Nowe konto do akceptacji – Domofon "+t.Name, body); err != nil {
			s.Log.Error("new member: mail", "err", err)
		}
	}
}
