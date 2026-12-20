package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

func TestMetricsKnownDataset(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	jan := mustUser(t, e, tw.janEmail)
	sent := time.Now().Add(-10 * 24 * time.Hour).UTC().Truncate(time.Second)
	mk := func(title, cat, vis, loc string) store.Issue {
		i, _, err := e.st.CreateIssueWith(ctx, tw.tenant.ID, jan, store.NewIssue{Title: title, Category: cat, Visibility: vis, Body: "Treść zgłoszenia " + title, Location: loc, SendAt: sent})
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.st.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	replyHours := []int{2, 4, 6, 8, 10, -1} // -1: never answered
	for i, h := range replyHours {
		loc := ""
		if i < 3 {
			loc = "Brama"
		}
		is := mk("Sprawa numer "+string(rune('A'+i)), "usterka", "all", loc)
		exec(`UPDATE issues SET created_at = ? WHERE id = ?`, store.Format(sent.Add(-time.Hour)), is.ID)
		exec(`UPDATE entries SET state = 'sent', delivery = 'smtp', sent_at = ?, released_at = ? WHERE issue_id = ? AND kind = 'to_manager'`, store.Format(sent), store.Format(sent), is.ID)
		if h > 0 {
			exec(`INSERT INTO entries (tenant_id, issue_id, kind, body, state, created_at) VALUES (?, ?, 'manager_reply', 'odp', 'done', ?)`, tw.tenant.ID, is.ID, store.Format(sent.Add(time.Duration(h)*time.Hour)))
			if h <= 10 && i < 5 {
				exec(`UPDATE issues SET resolved_at = ? WHERE id = ?`, store.Format(sent.Add(time.Duration(24*(i+1))*time.Hour)), is.ID)
			}
		}
	}
	// private issue: not counted at all; undelivered: left out of the time figures; other category: too small
	priv := mk("Prywatna", "usterka", "private", "")
	exec(`UPDATE issues SET created_at = ? WHERE id = ?`, store.Format(sent.Add(-time.Hour)), priv.ID)
	nd := mk("Niewysłana", "inne", "all", "")
	exec(`UPDATE issues SET created_at = ? WHERE id = ?`, store.Format(sent.Add(-time.Hour)), nd.ID)

	var out struct{ Metrics store.Metrics }
	if code := tw.admin.getJSON("/dom/admin/statystyki", &out); code != http.StatusOK {
		t.Fatal(code)
	}
	m := out.Metrics
	if m.Issues != 7 || m.Excluded.NotDelivered != 1 {
		t.Fatalf("scope: %+v", m)
	}
	if m.FirstReply.N != 5 || m.FirstReply.Denominator != 6 || m.FirstReply.MedianHours == nil || *m.FirstReply.MedianHours != 6 {
		t.Fatalf("first reply: %+v", m.FirstReply)
	}
	if m.Resolution.N != 5 || m.Resolution.MedianHours == nil || *m.Resolution.MedianHours != 72 {
		t.Fatalf("resolution: %+v", m.Resolution)
	}
	if m.Unanswered.N != 1 || m.Unanswered.Denominator != 6 {
		t.Fatalf("unanswered: %+v", m.Unanswered)
	}
	if len(m.Categories) != 2 || m.Categories[0].Category != "usterka" || m.Categories[0].Issues != 6 || m.Categories[0].Repeats != 3 ||
		m.Categories[1].Category != "pozostałe" || !m.Categories[1].Suppressed {
		t.Fatalf("categories: %+v", m.Categories)
	}
	// a period without issues: no figures, no zeros
	var empty struct{ Metrics store.Metrics }
	tw.admin.getJSON("/dom/admin/statystyki?from=2020-01-01&to=2020-02-01", &empty)
	if empty.Metrics.Issues != 0 || empty.Metrics.FirstReply.MedianHours != nil {
		t.Fatalf("empty: %+v", empty.Metrics)
	}
	// residents have no access; bad parameters are refused; CSV carries aggregates only
	if code, _ := tw.jan.get("/dom/admin/statystyki"); code == http.StatusOK {
		t.Fatal("a resident reads the statistics")
	}
	if code := tw.admin.getJSON("/dom/admin/statystyki?from=zle", &struct{}{}); code != http.StatusUnprocessableEntity {
		t.Fatalf("bad from: %d", code)
	}
	// nothing in the answer says that private issues exist, and a hidden group shows no size
	if code, raw := tw.admin.get("/dom/admin/statystyki"); code != http.StatusOK || strings.Contains(raw, "private") || strings.Contains(raw, "prywatn") {
		t.Fatalf("raw answer mentions private issues: %d %s", code, raw)
	}
	if m.Categories[1].Issues != 0 {
		t.Fatalf("the size of a hidden group is shown: %+v", m.Categories[1])
	}
	code, csv := tw.admin.get("/dom/admin/statystyki?format=csv")
	if code != http.StatusOK || !strings.Contains(csv, "pierwsza_odpowiedz,5,6,6.0") || strings.Contains(csv, "Sprawa numer") || strings.Contains(csv, "Prywatna") {
		t.Fatalf("csv: %d %s", code, csv)
	}
}
