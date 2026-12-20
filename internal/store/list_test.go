package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// 250 issues: the oldest can be found by number, by phrase and by paging; the order is stable.
func TestIssueListSearchSortAndPaging(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	f := community(t, st, "dom", map[string]string{"anna": "1", "jan": "2", "ola": "3"})
	anna, jan := f.users["anna"], f.users["jan"]
	cats := []string{"usterka", "czystosc", "rozliczenia", "bezpieczenstwo", "inne"}
	for n := 1; n <= 250; n++ {
		title := fmt.Sprintf("Sprawa numer %03d", n)
		if n == 1 {
			title = "Najstarsza zagadka piwnicy"
		}
		author := anna
		if n%2 == 0 {
			author = jan
		}
		if _, _, err := st.CreateIssue(ctx, f.tenant.ID, author, title, cats[n%5], "all", "Opis sprawy numer "+fmt.Sprint(n), time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	list := func(fl IssueFilter) IssuePage {
		t.Helper()
		fl.Viewer = anna.ID
		p, err := st.IssuePage(ctx, f.tenant.ID, fl)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	p := list(IssueFilter{})
	if p.Total != 250 || p.Pages != 10 || p.Page != 1 || len(p.Issues) != 25 || p.PerPage != 25 {
		t.Fatalf("first page: total %d pages %d page %d len %d", p.Total, p.Pages, p.Page, len(p.Issues))
	}
	// stable: pages do not overlap and together cover every issue exactly once
	seen := map[int64]bool{}
	for page := 1; page <= 10; page++ {
		for _, i := range list(IssueFilter{Page: page}).Issues {
			if seen[i.Number] {
				t.Fatalf("issue %d on two pages", i.Number)
			}
			seen[i.Number] = true
		}
	}
	if len(seen) != 250 {
		t.Fatalf("paging covers %d of 250", len(seen))
	}
	// the page is clamped, never empty because of a stale link
	if p := list(IssueFilter{Page: 99}); p.Page != 10 || len(p.Issues) != 25 {
		t.Fatalf("clamped page: %d / %d", p.Page, len(p.Issues))
	}
	if p := list(IssueFilter{Page: -3}); p.Page != 1 {
		t.Fatalf("negative page: %d", p.Page)
	}

	// the oldest one: by number (both spellings), by phrase
	for _, q := range []string{"1", "#1"} {
		got := list(IssueFilter{Query: q})
		if len(got.Issues) == 0 || got.Issues[0].Number != 1 {
			t.Fatalf("query %q does not put #1 first: %+v", q, got.Issues)
		}
	}
	if got := list(IssueFilter{Query: "#1"}); got.Total != 1 {
		t.Fatalf("#1 should return only the number, got %d", got.Total)
	}
	if got := list(IssueFilter{Query: "1"}); got.Total < 2 {
		t.Fatalf("plain 1 should also match text, got %d", got.Total)
	}
	if got := list(IssueFilter{Query: "zagadka"}); got.Total != 1 || got.Issues[0].Number != 1 {
		t.Fatalf("phrase: %+v", got)
	}
	if got := list(IssueFilter{Query: "#999"}); got.Total != 0 || got.Pages != 1 {
		t.Fatalf("missing number: %+v", got)
	}
	// LIKE wildcards are literal
	if got := list(IssueFilter{Query: "%"}); got.Total != 0 {
		t.Fatalf("percent matched %d", got.Total)
	}

	// category
	if got := list(IssueFilter{Category: "czystosc"}); got.Total != 50 {
		t.Fatalf("category total %d", got.Total)
	}
	if got := list(IssueFilter{Category: "nie-ma"}); got.Total != 250 {
		t.Fatalf("unknown category must be ignored, got %d", got.Total)
	}

	// default sort: latest activity first, ties by the newest number
	if p.Issues[0].Number != 250 {
		t.Fatalf("default order starts with #%d", p.Issues[0].Number)
	}
}

func TestIssueSortByAffectedAndWaitingAndUnread(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	f := community(t, st, "dom", map[string]string{"anna": "1", "jan": "2", "ola": "3"})
	anna, jan, ola := f.users["anna"], f.users["jan"], f.users["ola"]
	a, ea := f.issue(t, "anna", "all", time.Now().Add(time.Hour))
	b, _ := f.issue(t, "anna", "all", time.Now().Add(time.Hour))
	c, _ := f.issue(t, "anna", "all", time.Now().Add(time.Hour))
	for _, u := range []User{jan, ola} {
		if err := st.SetSupport(ctx, b.ID, u.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetSupport(ctx, c.ID, jan.ID, true); err != nil {
		t.Fatal(err)
	}
	p, err := st.IssuePage(ctx, f.tenant.ID, IssueFilter{Viewer: anna.ID, Sort: "affected"})
	if err != nil {
		t.Fatal(err)
	}
	// anna (the author) supports each one; b has two more flats, c one more, a none.
	if got := []int64{p.Issues[0].ID, p.Issues[1].ID, p.Issues[2].ID}; got[0] != b.ID || got[1] != c.ID || got[2] != a.ID {
		t.Fatalf("affected order %v, want %v", got, []int64{b.ID, c.ID, a.ID})
	}

	// waiting: only an issue whose message went out waits; the one waiting longest comes first
	sendAt := func(i Issue, e Entry, ago time.Duration) {
		t.Helper()
		st.Now = func() time.Time { return time.Now().UTC().Add(-ago) }
		f.release(t, i, e)
		m, err := st.ClaimMail(ctx, 1)
		if err != nil || len(m) != 1 {
			t.Fatalf("claim: %v %d", err, len(m))
		}
		if _, err := st.MarkSent(ctx, m[0].ID); err != nil {
			t.Fatal(err)
		}
		st.Now = func() time.Time { return time.Now().UTC() }
	}
	sendAt(a, ea, 48*time.Hour)
	var eb Entry
	{
		es, _ := st.Entries(ctx, f.tenant.ID, b.ID, anna.ID)
		for _, e := range es {
			if e.Kind == "to_manager" {
				eb = e
			}
		}
	}
	sendAt(b, eb, time.Hour)
	p, err = st.IssuePage(ctx, f.tenant.ID, IssueFilter{Viewer: anna.ID, Sort: "waiting"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Issues[0].ID != a.ID || p.Issues[1].ID != b.ID || p.Issues[2].ID != c.ID {
		t.Fatalf("waiting order: #%d #%d #%d", p.Issues[0].Number, p.Issues[1].Number, p.Issues[2].Number)
	}

	// unread notifications are per issue and per viewer
	if _, err := st.AddNotificationOnce(ctx, f.tenant.ID, anna.ID, b.ID, "comment", "x", "k1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddNotificationOnce(ctx, f.tenant.ID, anna.ID, b.ID, "comment", "y", "k2"); err != nil {
		t.Fatal(err)
	}
	p, _ = st.IssuePage(ctx, f.tenant.ID, IssueFilter{Viewer: anna.ID})
	for _, i := range p.Issues {
		want := 0
		if i.ID == b.ID {
			want = 2
		}
		if i.Unread != want {
			t.Fatalf("issue %d unread %d want %d", i.Number, i.Unread, want)
		}
	}
	p, _ = st.IssuePage(ctx, f.tenant.ID, IssueFilter{Viewer: jan.ID})
	for _, i := range p.Issues {
		if i.Unread != 0 {
			t.Fatalf("jan sees someone else's unread: %d", i.Unread)
		}
	}
}

func TestSearchNeverReturnsOthersPrivateIssuesAndCountsClosed(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	f := community(t, st, "dom", map[string]string{"anna": "1", "jan": "2"})
	anna, jan := f.users["anna"], f.users["jan"]
	priv, _ := f.issue(t, "jan", "private", time.Now().Add(time.Hour))
	pub, _ := f.issue(t, "anna", "all", time.Now().Add(time.Hour))
	closed, _ := f.issue(t, "anna", "all", time.Now().Add(time.Hour))
	if _, err := st.CloseIssue(ctx, f.tenant.ID, closed.ID, anna, true); err != nil {
		t.Fatal(err)
	}
	// the private number cannot be fished out by number, phrase or sorting
	for _, q := range []string{fmt.Sprint(priv.Number), "#" + fmt.Sprint(priv.Number), "Brama"} {
		p, err := st.IssuePage(ctx, f.tenant.ID, IssueFilter{Viewer: anna.ID, Query: q})
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range p.Issues {
			if i.ID == priv.ID {
				t.Fatalf("query %q leaked a private issue", q)
			}
		}
	}
	p, _ := st.IssuePage(ctx, f.tenant.ID, IssueFilter{Viewer: jan.ID, Query: "#" + fmt.Sprint(priv.Number)})
	if p.Total != 1 {
		t.Fatalf("author does not find own private issue: %d", p.Total)
	}
	// searching open issues reports matches among closed ones
	p, _ = st.IssuePage(ctx, f.tenant.ID, IssueFilter{Viewer: anna.ID, Query: "Brama"})
	if p.Total != 1 || p.Issues[0].ID != pub.ID || p.ClosedMatches != 1 {
		t.Fatalf("open %d (id %d) closed matches %d", p.Total, p.Issues[0].ID, p.ClosedMatches)
	}
}
