package web

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/store"
)

// RunDigest builds the daily digests, once an hour, until ctx ends.
func (s *Server) RunDigest(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		s.ProcessDigests(ctx, s.Store.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

type digestLine struct {
	IssueNumber int64    `json:"issue_number"`
	Title       string   `json:"title"`
	Texts       []string `json:"texts"`
	Count       int      `json:"count"`
	Private     bool     `json:"-"`

	seen map[string]int // how many times each text came; folded into Texts by finish
}

func (l *digestLine) add(text string) {
	if l.seen == nil {
		l.seen = map[string]int{}
	}
	if l.seen[text] == 0 {
		l.Texts = append(l.Texts, text)
	}
	l.seen[text]++
}

// finish writes repeated events as one line with a count: "… (×2)".
func (l *digestLine) finish() {
	for i, t := range l.Texts {
		if n := l.seen[t]; n > 1 {
			l.Texts[i] = fmt.Sprintf("%s (×%d)", t, n)
		}
	}
}

type digestMail struct {
	Subject string
	Body    string
	Lines   []digestLine
	Private bool
	Items   []int64 // items shown in the mail
	Dropped []int64 // items the person may no longer see
}

// ProcessDigests sends the digests whose hour has come: one message per person and community per day.
func (s *Server) ProcessDigests(ctx context.Context, now time.Time) {
	targets, err := s.Store.DigestTargets(ctx, now)
	if err != nil {
		s.Log.Error("digest: targets", "err", err)
		return
	}
	for _, t := range targets {
		if err := s.sendDigest(ctx, t); err != nil {
			s.Log.Error("digest: send", "user", t.User.ID, "tenant", t.Tenant.Slug, "err", err)
		}
	}
}

func (s *Server) sendDigest(ctx context.Context, t store.DigestTarget) error {
	items, err := s.Store.DigestItems(ctx, t.Tenant.ID, t.User.ID)
	if err != nil {
		return err
	}
	m, err := s.composeDigest(ctx, &t.Tenant, t.User, items)
	if err != nil {
		return err
	}
	if len(m.Items) == 0 && len(m.Dropped) == 0 {
		return nil
	}
	out := store.OutMail{TenantID: t.Tenant.ID, To: t.User.Email, Subject: m.Subject, Body: m.Body, Kind: "digest", Priority: store.PrioDigest,
		DedupeKey: fmt.Sprintf("digest:%d:%d:%s", t.User.ID, t.Tenant.ID, t.Day), Private: m.Private,
		FromName: s.Cfg.MailFromName, MessageID: s.Addr.GenericMessageID("n", auth.RandomToken(12))}
	// queued and marked in one transaction: one digest a day, never lost, never doubled
	added, err := s.Store.QueueDigest(ctx, out, m.Items, m.Dropped)
	if err == nil && added {
		s.wakeSender()
	}
	return err
}

// composeDigest turns waiting items into one message. Items about issues the person may no longer see are
// dropped, not shown; the same event never appears twice.
func (s *Server) composeDigest(ctx context.Context, t *store.Tenant, u store.User, items []store.DigestItem) (digestMail, error) {
	var m digestMail
	byIssue := map[int64]*digestLine{}
	var order []int64
	for _, it := range items {
		var line *digestLine
		if it.IssueID > 0 {
			issue, err := s.Store.IssueByID(ctx, t.ID, it.IssueID)
			if err != nil || !mayHear(issue, u.ID) {
				m.Dropped = append(m.Dropped, it.ID)
				continue
			}
			line = byIssue[it.IssueID]
			if line == nil {
				line = &digestLine{IssueNumber: issue.Number, Title: issue.Title, Private: issue.Visibility == "private"}
				byIssue[it.IssueID] = line
				order = append(order, it.IssueID)
			}
		} else {
			line = byIssue[0]
			if line == nil {
				line = &digestLine{}
				byIssue[0] = line
				order = append(order, 0)
			}
		}
		line.Count++
		if line.Private {
			m.Private = true
		}
		line.add(it.Text)
		m.Items = append(m.Items, it.ID)
	}
	for _, l := range byIssue {
		l.finish()
	}
	sort.SliceStable(order, func(a, b int) bool { return byIssue[order[a]].IssueNumber < byIssue[order[b]].IssueNumber })
	var b strings.Builder
	fmt.Fprintf(&b, "Dzień dobry, %s!\n\nCo się działo we wspólnocie %s:\n", u.FirstName, t.Name)
	for _, id := range order {
		l := byIssue[id]
		m.Lines = append(m.Lines, *l)
		if l.IssueNumber > 0 {
			fmt.Fprintf(&b, "\n#%d %s\n", l.IssueNumber, l.Title)
		} else {
			b.WriteString("\nOgólne\n")
		}
		for i, tx := range l.Texts {
			if i == 4 {
				fmt.Fprintf(&b, "  • …i jeszcze %d\n", len(l.Texts)-4)
				break
			}
			fmt.Fprintf(&b, "  • %s\n", tx)
		}
		if l.IssueNumber > 0 {
			fmt.Fprintf(&b, "  %s\n", s.issueURL(t, l.IssueNumber))
		}
	}
	fmt.Fprintf(&b, "\n-- \nTo jest dzienny skrót z Domofonu wspólnoty %s. Zmień go albo wyłącz: %s/%s/ustawienia\n", t.Name, s.Cfg.BaseURL, t.Slug)
	m.Body = b.String()
	m.Subject = fmt.Sprintf("Skrót dnia – %s (%s)", t.Name, plural(len(m.Items), "zdarzenie", "zdarzenia", "zdarzeń"))
	return m, nil
}

// digestPreview shows what the digest would look like for the signed-in member: from the waiting items, or
// from sample data when there are none.
func (s *Server) digestPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u, mem := tenantFrom(ctx), userFrom(ctx), memberFrom(ctx)
	if mem == nil {
		http.Error(w, "Ustawienia ma tylko członek wspólnoty.", http.StatusForbidden)
		return
	}
	items, err := s.Store.DigestItems(ctx, t.ID, u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pending := len(items)
	sample := false
	m, err := s.composeDigest(ctx, t, *u, items)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(m.Items) == 0 {
		sample = true
		m.Lines = []digestLine{
			{IssueNumber: 12, Title: "Brama garażowa", Texts: []string{"Zarządca odpowiedział w sprawie #12 Brama garażowa", "Anna skomentowała sprawę #12 Brama garażowa"}, Count: 2},
			{IssueNumber: 15, Title: "Oświetlenie klatki", Texts: []string{"Nowa sprawa #15 Oświetlenie klatki"}, Count: 1},
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Dzień dobry, %s!\n\nCo się działo we wspólnocie %s:\n", u.FirstName, t.Name)
		for _, l := range m.Lines {
			fmt.Fprintf(&b, "\n#%d %s\n", l.IssueNumber, l.Title)
			for _, tx := range l.Texts {
				fmt.Fprintf(&b, "  • %s\n", tx)
			}
		}
		b.WriteString("\n-- \nTo jest przykład dziennego skrótu.\n")
		m.Body, m.Subject = b.String(), "Skrót dnia – "+t.Name+" (przykład)"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode": orStr(mem.Digest, "off"), "hour": mem.DigestHour, "pending": pending, "sample": sample,
		"preview": map[string]any{"subject": m.Subject, "body": m.Body, "items": m.Lines},
	})
}

func orStr(v, d string) string {
	if v == "" {
		return d
	}
	return v
}
