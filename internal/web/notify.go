package web

import (
	"context"
	"fmt"
	"strings"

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

// mailManager sends an entry of an issue to the community's manager, in the issue's thread.
func (s *Server) mailManager(ctx context.Context, t *store.Tenant, issue store.Issue, entry store.Entry, author store.User, unit, role string, first bool) error {
	managers := t.Managers()
	if len(managers) == 0 {
		s.Log.Warn("community has no manager address; issue not mailed", "tenant", t.Slug, "issue", issue.Number)
		return nil
	}
	var b strings.Builder
	if first {
		b.WriteString("Dzień dobry,\n\n")
	}
	b.WriteString(strings.TrimSpace(entry.Body))
	fmt.Fprintf(&b, "\n\nZ poważaniem,\n%s, %s lokalu %s\n", author.FullName(), store.RoleLabel(role), unit)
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
	msgID := s.Addr.MessageID(t.Slug, issue.Number, entry.ID)
	out := store.OutMail{
		TenantID:  t.ID,
		To:        managers[0],
		FromName:  fmt.Sprintf("%s (lok. %s) – Domofon %s", author.ShortName(), unit, t.Name),
		ReplyTo:   s.Addr.ReplyAddress(t.Slug, issue.Number),
		Subject:   subject,
		Body:      b.String(),
		MessageID: msgID,
	}
	if !first {
		thread, err := s.threadIDs(ctx, t, issue, entry.ID)
		if err != nil {
			return err
		}
		if len(thread) > 0 {
			out.InReplyTo = thread[len(thread)-1]
			out.References = strings.Join(thread, " ")
		}
	}
	if err := s.Store.Enqueue(ctx, out); err != nil {
		return err
	}
	s.wakeSender()
	return nil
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
}

func (e event) wantsEmail(m store.Membership) bool {
	switch e.Kind {
	case "manager_reply":
		return m.EmailReply
	case "new_issue":
		return m.EmailNew
	case "comment", "to_manager":
		return m.EmailComment
	case "status":
		return m.EmailStatus
	}
	return false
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
	case "to_manager":
		return fmt.Sprintf("%s napisał(a) do zarządcy w sprawie #%d %s", e.Entry.AuthorLabel, n, e.Issue.Title)
	case "status":
		return fmt.Sprintf("%s %s #%d %s", e.Entry.AuthorLabel, e.Entry.Body, n, e.Issue.Title)
	}
	return e.Issue.Title
}

// notify stores in-app notices, sends live events and queues e-mails for an event.
func (s *Server) notify(ctx context.Context, e event) {
	var recipients []store.Follower
	var err error
	if e.Kind == "new_issue" {
		recipients, err = s.Store.NewIssueFollowers(ctx, e.Tenant.ID)
	} else {
		recipients, err = s.Store.Followers(ctx, e.Tenant.ID, e.Issue.ID)
	}
	if err != nil {
		s.Log.Error("notify: followers", "err", err)
		return
	}
	text := e.text()
	link := s.issueURL(e.Tenant, e.Issue.Number)
	for _, f := range recipients {
		if f.User.ID == e.ActorID {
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
		if err := s.Store.AddNotification(ctx, e.Tenant.ID, f.User.ID, e.Issue.ID, e.Kind, text); err != nil {
			s.Log.Error("notify: store", "err", err)
			continue
		}
		unread, _ := s.Store.UnreadCount(ctx, e.Tenant.ID, f.User.ID)
		s.Hub.Send(e.Tenant.ID, f.User.ID, "notify", map[string]any{"text": text, "url": fmt.Sprintf("/%s/sprawy/%d", e.Tenant.Slug, e.Issue.Number), "unread": unread})
		if e.wantsEmail(f.Membership) {
			body := fmt.Sprintf("%s\n\n%s\n\nZobacz sprawę: %s\n\n-- \nDostajesz tę wiadomość, bo obserwujesz sprawę w Domofonie wspólnoty %s.\n"+
				"Przestań obserwować (dzwoneczek) na stronie sprawy albo zmień ustawienia: %s/%s/ustawienia\n",
				text, quoteBody(e.Entry.Body), link, e.Tenant.Name, s.Cfg.BaseURL, e.Tenant.Slug)
			if err := s.enqueueSystem(ctx, e.Tenant.ID, f.User.Email, text, body); err != nil {
				s.Log.Error("notify: mail", "err", err)
			}
		}
	}
	s.Hub.Broadcast(e.Tenant.ID, "issue", map[string]any{"number": e.Issue.Number})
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
		s.notify(ctx, event{Kind: "manager_reply", Tenant: &r.Tenant, Issue: issue, Entry: r.Entry})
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
