package web

import (
	"context"
	"errors"
	"fmt"
	netmail "net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/mail"
	"github.com/mleczakm/domofon/internal/store"
)

// enqueueSystem queues an account mail (verification, password reset, access decisions) with the
// highest priority.
func (s *Server) enqueueSystem(ctx context.Context, tenantID int64, to, subject, body string) error {
	return s.enqueue(ctx, store.OutMail{TenantID: tenantID, To: to, Subject: subject, Body: body, Kind: "system", Priority: store.PrioAccount})
}

// enqueueNotice queues a notification to a resident. dedupe (may be empty) makes a repeat a no-op;
// private hides the mail's subject and text from administrators in the mail log.
func (s *Server) enqueueNotice(ctx context.Context, tenantID int64, to, subject, body, dedupe string, private bool) error {
	return s.enqueue(ctx, store.OutMail{TenantID: tenantID, To: to, Subject: subject, Body: body, Kind: "notice", Priority: store.PrioNotice, DedupeKey: dedupe, Private: private})
}

func (s *Server) enqueue(ctx context.Context, m store.OutMail) error {
	_, err := s.enqueueAdded(ctx, m)
	return err
}

// enqueueAdded reports whether the mail was new: a second one with the same dedupe key is ignored.
func (s *Server) enqueueAdded(ctx context.Context, m store.OutMail) (bool, error) {
	m.FromName = s.Cfg.MailFromName
	m.MessageID = s.Addr.GenericMessageID("n", auth.RandomToken(12))
	added, err := s.Store.EnqueueNew(ctx, m)
	if err == nil && added {
		s.wakeSender()
	}
	return added, err
}

func (s *Server) issueURL(t *store.Tenant, number int64) string {
	return fmt.Sprintf("%s/%s/sprawy/%d", s.Cfg.BaseURL, t.Slug, number)
}

// managerMail builds the e-mail of a message to the manager, in the issue's thread.
func (s *Server) managerMail(ctx context.Context, t *store.Tenant, issue store.Issue, entry store.Entry, author store.User, unit, role string, c store.Counts) (store.OutMail, error) {
	thread, err := s.threadIDs(ctx, t, issue, entry.ID)
	if err != nil {
		return store.OutMail{}, err
	}
	first := len(thread) == 0
	var b strings.Builder
	if first {
		b.WriteString("Dzień dobry,\n\n")
		if issue.Location != "" {
			fmt.Fprintf(&b, "Miejsce: %s\n\n", issue.Location)
		}
	}
	b.WriteString(strings.TrimSpace(entry.Body))
	if unit != "" {
		fmt.Fprintf(&b, "\n\nZ poważaniem,\n%s, %s lokalu %s\n", author.FullName(), store.RoleLabel(role), unit)
	} else {
		fmt.Fprintf(&b, "\n\nZ poważaniem,\n%s, administrator Domofonu wspólnoty %s\n", author.FullName(), t.Name)
	}
	// the same numbers are saved with the message when it is queued; an objection stays internal
	if c.Affected > 1 {
		fmt.Fprintf(&b, "\nProblem dotyczy %s.\n", plural(c.Affected, "lokalu", "lokali", "lokali"))
	}
	if c.Support > 1 {
		fmt.Fprintf(&b, "Tę wiadomość popiera %s.\n", plural(c.Support, "lokal", "lokale", "lokali"))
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

// dispatch queues one due message: it checks the manager's address, builds the e-mail with the current
// counts and moves the message to the outbox in one transaction. Sending is the sender's job; the
// "sent" notification waits for the mail server to accept the message.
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
	if entry.State != "scheduled" {
		return nil
	}
	if issue.Closed() {
		_, err := s.Store.WithdrawMessage(ctx, t.ID, issue.ID, entry.ID)
		return err
	}
	author, err := s.Store.UserByID(ctx, entry.AuthorID)
	if err != nil {
		return err
	}
	to, code := s.managerAddress(t)
	if code != "" {
		s.Log.Warn("message to the manager cannot be sent", "tenant", t.Slug, "issue", issue.Number, "reason", code)
		if ok, err := s.Store.FailRelease(ctx, t.ID, entry.ID, code); err != nil || !ok {
			return err
		}
		s.afterDelivery(ctx, store.DeliveryResult{EntryID: entry.ID, Transitions: true, State: "failed"})
		return nil
	}
	unit, role := "", ""
	if m, err := s.Store.Membership(ctx, t.ID, author.ID); err == nil {
		unit, role = m.Unit, m.Role
	}
	for range 3 {
		counts, err := s.Store.MessageCounts(ctx, t.ID, issue.ID, entry.ID, entry.AuthorID)
		if err != nil {
			return err
		}
		out, err := s.managerMail(ctx, &t, issue, entry, author, unit, role, counts)
		if err != nil {
			return err
		}
		out.To = to
		released, err := s.Store.ReleaseMessage(ctx, t.ID, issue.ID, entry.ID, counts, out)
		if errors.Is(err, store.ErrCountsChanged) {
			continue // somebody voted while the text was prepared: prepare it again
		}
		if err != nil || !released {
			return err
		}
		s.wakeSender()
		s.Hub.Issue(t.ID, issue)
		return nil
	}
	return errors.New("counts kept changing while the message was prepared")
}

// managerAddress returns the address of the manager, or the failure code explaining why there is none.
func (s *Server) managerAddress(t store.Tenant) (string, string) {
	managers := t.Managers()
	if len(managers) == 0 {
		return "", store.FailRecipientMissing
	}
	a, err := netmail.ParseAddress(managers[0])
	if err != nil || a.Address != managers[0] {
		return "", store.FailRecipientInvalid
	}
	return a.Address, ""
}

// OnMailResult is called by the sender after the state of a message to the manager changed.
func (s *Server) OnMailResult(ctx context.Context, r store.DeliveryResult) { s.afterDelivery(ctx, r) }

// afterDelivery tells people what a delivery report means: one notice when the server accepted the
// message, one to the author when it failed; open pages refresh either way.
func (s *Server) afterDelivery(ctx context.Context, r store.DeliveryResult) {
	if r.EntryID == 0 {
		return
	}
	tenantID, issueID, err := s.Store.EntryRef(ctx, r.EntryID)
	if err != nil {
		s.Log.Error("delivery report: entry", "err", err)
		return
	}
	t, err := s.Store.TenantByID(ctx, tenantID)
	if err != nil {
		return
	}
	issue, err := s.Store.IssueByID(ctx, tenantID, issueID)
	if err != nil {
		return
	}
	entry, err := s.Store.EntryOf(ctx, tenantID, issueID, r.EntryID)
	if err != nil {
		return
	}
	if entry, err = s.Store.Reactions(ctx, tenantID, entry); err != nil {
		return
	}
	switch r.State {
	case "sent":
		s.notify(ctx, event{Kind: "sent", Tenant: &t, Issue: issue, Entry: entry}, nil) // the author hears it too: sending is asynchronous
	case "failed":
		s.notify(ctx, event{Kind: "delivery_failed", Tenant: &t, Issue: issue, Entry: entry}, nil)
	default:
		s.Hub.Issue(tenantID, issue)
	}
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
	Kind    string // new_issue, manager_reply, comment, scheduled, sent, delivery_failed, objection, status
	Tenant  *store.Tenant
	Issue   store.Issue
	Entry   store.Entry
	ActorID int64
	Actor   string // label of the actor, for objections
	Late    bool   // a manager's reply that came after the issue was closed
}

// wants reports whether a member wants this event on the page and by e-mail.
func (e event) wants(m store.Membership) (inApp, email bool) {
	switch e.Kind {
	case "manager_reply":
		return true, m.EmailReply
	case "new_issue":
		return true, m.EmailNew
	case "manager_issue":
		return true, (m.FollowManager && m.EmailManager) || (m.FollowNew && m.EmailNew)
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
	case "delivery_failed":
		return true, true
	}
	return true, false
}

func (e event) text() string {
	n := e.Issue.Number
	switch e.Kind {
	case "manager_reply":
		if e.Late {
			return fmt.Sprintf("Zarządca odpowiedział po zamknięciu sprawy #%d %s", n, e.Issue.Title)
		}
		return fmt.Sprintf("Zarządca odpowiedział w sprawie #%d %s", n, e.Issue.Title)
	case "new_issue":
		return fmt.Sprintf("Nowa sprawa #%d %s", n, e.Issue.Title)
	case "manager_issue":
		return fmt.Sprintf("Nowa wiadomość od zarządcy #%d %s", n, e.Issue.Title)
	case "comment":
		return fmt.Sprintf("%s skomentował(a) sprawę #%d %s", e.Entry.AuthorLabel, n, e.Issue.Title)
	case "scheduled":
		return fmt.Sprintf("%s wyśle %s do zarządcy wiadomość w sprawie #%d %s. Możesz ją poprzeć albo zgłosić sprzeciw.",
			e.Entry.AuthorLabel, sendTime(e.Entry.SendAt), n, e.Issue.Title)
	case "sent":
		t := fmt.Sprintf("Wysłano do zarządcy wiadomość w sprawie #%d %s", n, e.Issue.Title)
		if e.Entry.Support > 1 {
			t += fmt.Sprintf(" (popiera %s)", plural(e.Entry.Support, "lokal", "lokale", "lokali"))
		}
		return t
	case "delivery_failed":
		return fmt.Sprintf("Nie udało się wysłać wiadomości do zarządcy w sprawie #%d %s. %s", n, e.Issue.Title, e.Entry.FailureLabel())
	case "objection":
		return fmt.Sprintf("%s zgłasza sprzeciw wobec Twojej wiadomości do zarządcy w sprawie #%d %s", e.Actor, n, e.Issue.Title)
	case "status":
		return fmt.Sprintf("%s %s #%d %s", e.Entry.AuthorLabel, e.Entry.Body, n, e.Issue.Title)
	}
	return e.Issue.Title
}

// dedupeKey identifies an event for one recipient: the same event is never announced twice.
func (e event) dedupeKey() string {
	if e.Entry.ID == 0 {
		return ""
	}
	k := e.Kind + ":" + strconv.FormatInt(e.Entry.ID, 10)
	if e.Kind == "objection" {
		k += ":" + strconv.FormatInt(e.ActorID, 10)
	}
	return k
}

// mayHear is the recipient rule of notifications, the same as for reading: a private issue is told to
// its author only, whatever role the recipient has.
func mayHear(i store.Issue, userID int64) bool {
	return i.Visibility != "private" || userID == i.AuthorID
}

// recipients returns who may hear about an event.
func (s *Server) recipients(ctx context.Context, e event) ([]store.Follower, error) {
	var all []store.Follower
	var err error
	switch e.Kind {
	case "new_issue":
		all, err = s.Store.NewIssueFollowers(ctx, e.Tenant.ID)
	case "manager_issue":
		all, err = s.Store.ManagerIssueFollowers(ctx, e.Tenant.ID)
	case "scheduled":
		all, err = s.Store.ApprovedMembers(ctx, e.Tenant.ID)
	case "objection", "delivery_failed":
		var fs []store.Follower
		fs, err = s.Store.Followers(ctx, e.Tenant.ID, e.Issue.ID)
		for _, f := range fs {
			if f.User.ID == e.Issue.AuthorID || f.User.ID == e.Entry.AuthorID {
				all = append(all, f)
			}
		}
		if e.Kind == "delivery_failed" && len(all) == 0 {
			// the author stopped following: they still hear that their message did not go out
			if m, merr := s.Store.Membership(ctx, e.Tenant.ID, e.Entry.AuthorID); merr == nil && m.Approved() {
				if u, uerr := s.Store.UserByID(ctx, e.Entry.AuthorID); uerr == nil {
					all = append(all, store.Follower{User: u, Membership: m})
				}
			}
		}
	default:
		all, err = s.Store.Followers(ctx, e.Tenant.ID, e.Issue.ID)
	}
	var out []store.Follower
	for _, f := range all {
		if mayHear(e.Issue, f.User.ID) {
			out = append(out, f)
		}
	}
	return out, err
}

// notify stores in-app notices, sends live events and queues e-mails for an event.
// It returns who was told, so a related event can skip them. Automatic following (follow_new) is saved
// before the "already told" check, so a person told about a scheduled message still follows the issue.
func (s *Server) notify(ctx context.Context, e event, skip map[int64]bool) map[int64]bool {
	told := map[int64]bool{}
	recipients, err := s.recipients(ctx, e)
	if err != nil {
		s.Log.Error("notify: recipients", "err", err)
		return told
	}
	text := e.text()
	link := s.issueURL(e.Tenant, e.Issue.Number)
	private := e.Issue.Visibility == "private"
	key := e.dedupeKey()
	for _, f := range recipients {
		if f.User.ID == e.ActorID {
			continue
		}
		if e.Kind == "new_issue" || e.Kind == "manager_issue" {
			if err := s.Store.FollowIfUnset(ctx, e.Issue.ID, f.User.ID); err != nil {
				s.Log.Error("notify: follow", "err", err)
			}
		}
		if skip[f.User.ID] {
			continue
		}
		inApp, email := e.wants(f.Membership)
		if inApp {
			nid, fresh, err := s.Store.AddNotificationOnceID(ctx, e.Tenant.ID, f.User.ID, e.Issue.ID, e.Kind, text, key)
			if err != nil {
				s.Log.Error("notify: store", "err", err)
				continue
			}
			if fresh {
				s.queuePush(ctx, e.Tenant.ID, nid)
				unread, _ := s.Store.UnreadCount(ctx, e.Tenant.ID, f.User.ID)
				s.Hub.Send(e.Tenant.ID, f.User.ID, "notify", map[string]any{"text": text, "url": fmt.Sprintf("/%s/sprawy/%d", e.Tenant.Slug, e.Issue.Number), "unread": unread})
			}
		}
		if email && f.Membership.Digest == "daily" && e.Kind != "delivery_failed" {
			// the person asked for one summary a day: the event waits for it instead of being mailed now
			if _, err := s.Store.AddDigestItem(ctx, e.Tenant.ID, f.User.ID, e.Issue.ID, e.Kind, text, key); err != nil {
				s.Log.Error("notify: digest", "err", err)
			}
		} else if email {
			body := fmt.Sprintf("%s\n\n%s\n\nZobacz sprawę: %s\n\n-- \nDostajesz tę wiadomość z Domofonu wspólnoty %s.\n"+
				"Zmień powiadomienia: %s/%s/ustawienia (obserwowanie sprawy wyłączysz dzwoneczkiem na jej stronie).\n",
				text, quoteBody(e.Entry.Body), link, e.Tenant.Name, s.Cfg.BaseURL, e.Tenant.Slug)
			dedupe := ""
			if key != "" {
				dedupe = fmt.Sprintf("n:%s:%d", key, f.User.ID)
			}
			if err := s.enqueueNotice(ctx, e.Tenant.ID, f.User.Email, text, body, dedupe, private); err != nil {
				s.Log.Error("notify: mail", "err", err)
			}
		}
		if inApp || email {
			told[f.User.ID] = true
		}
	}
	s.Hub.Issue(e.Tenant.ID, e.Issue)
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

// RunJobs processes follow-up jobs (notifications of received mail) until ctx ends.
func (s *Server) RunJobs(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		s.ProcessJobs(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wakeJobs:
		}
	}
}

// ProcessJobs runs the jobs that are due once. A job that fails is tried again later, so a crash after
// the transaction that stored a received mail never loses its notifications.
func (s *Server) ProcessJobs(ctx context.Context) {
	jobs, err := s.Store.ClaimJobs(ctx, 20, 2*time.Minute)
	if err != nil {
		s.Log.Error("jobs: claim", "err", err)
		return
	}
	for _, j := range jobs {
		if err := s.runJob(ctx, j); err != nil {
			s.Log.Error("job failed", "kind", j.Kind, "ref", j.RefID, "err", err)
			if err := s.Store.FailJob(ctx, j, err.Error(), time.Duration(1<<min(j.Attempts, 6))*time.Minute, 10); err != nil {
				s.Log.Error("jobs: fail", "err", err)
			}
			continue
		}
		if err := s.Store.FinishJob(ctx, j.ID); err != nil {
			s.Log.Error("jobs: finish", "err", err)
		}
	}
}

func (s *Server) runJob(ctx context.Context, j store.Job) error {
	switch j.Kind {
	case store.JobManagerIssue:
		tenantID, issueID, err := s.Store.EntryRef(ctx, j.RefID)
		if err != nil {
			return err
		}
		t, err := s.Store.TenantByID(ctx, tenantID)
		if err != nil {
			return err
		}
		issue, err := s.Store.IssueByID(ctx, tenantID, issueID)
		if err != nil {
			return err
		}
		entry, err := s.Store.EntryOf(ctx, tenantID, issueID, j.RefID)
		if err != nil {
			return err
		}
		s.notify(ctx, event{Kind: "manager_issue", Tenant: &t, Issue: issue, Entry: entry}, nil)
	case store.JobReplyNotify:
		tenantID, issueID, err := s.Store.EntryRef(ctx, j.RefID)
		if err != nil {
			return err
		}
		t, err := s.Store.TenantByID(ctx, tenantID)
		if err != nil {
			return err
		}
		issue, err := s.Store.IssueByID(ctx, tenantID, issueID)
		if err != nil {
			return err
		}
		entry, err := s.Store.EntryOf(ctx, tenantID, issueID, j.RefID)
		if err != nil {
			return err
		}
		s.notify(ctx, event{Kind: "manager_reply", Tenant: &t, Issue: issue, Entry: entry, Late: issue.Closed()}, nil)
	case store.JobPush:
		return s.sendPush(ctx, j.RefID)
	case store.JobUnmatchedAlert:
		in, err := s.Store.InboundByID(ctx, j.TenantID, j.RefID)
		if err != nil {
			return err
		}
		t, err := s.Store.TenantByID(ctx, j.TenantID)
		if err != nil {
			return err
		}
		admins, err := s.Store.AdminsOf(ctx, t.ID)
		if err != nil {
			return err
		}
		for _, a := range admins {
			body := fmt.Sprintf("Przyszedł e-mail, którego nie udało się przypisać do sprawy (%s).\n\nPrzypisz go w panelu: %s/%s/admin\n", in.Note, s.Cfg.BaseURL, t.Slug)
			if err := s.enqueueNotice(ctx, t.ID, a.Email, "Nieprzypisany e-mail od zarządcy – Domofon "+t.Name, body, fmt.Sprintf("unmatched:%d:%d", in.ID, a.ID), false); err != nil {
				return err
			}
		}
	case store.JobAmbiguousAlert:
		supers, err := s.Store.Superadmins(ctx)
		if err != nil {
			return err
		}
		for _, a := range supers {
			body := fmt.Sprintf("Przyszedł e-mail od zarządcy, który pasuje do kilku wspólnot i nie ma numeru sprawy w wątku.\n\nPrzypisz go albo pomiń: %s/konto/poczta\n", s.Cfg.BaseURL)
			if err := s.enqueueNotice(ctx, 0, a.Email, "E-mail od zarządcy do ręcznej weryfikacji – Domofon", body, fmt.Sprintf("ambiguous:%d:%d", j.RefID, a.ID), false); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unknown job kind %q", j.Kind)
	}
	return nil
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
		if err := s.enqueueNotice(ctx, t.ID, a.Email, "Nowe konto do akceptacji – Domofon "+t.Name, body, "", false); err != nil {
			s.Log.Error("new member: mail", "err", err)
		}
	}
}

// MailFrame tells the sender which community a message comes from, for the common header and footer of
// every e-mail.
func (s *Server) MailFrame(ctx context.Context, m store.OutMail) mail.Frame {
	if m.TenantID <= 0 {
		return mail.Frame{}
	}
	t, err := s.Store.TenantByID(ctx, m.TenantID)
	if err != nil {
		return mail.Frame{}
	}
	return mail.Frame{Community: t.Name, CommunityURL: strings.TrimSuffix(s.Cfg.BaseURL.String(), "/") + "/" + t.Slug + "/"}
}
