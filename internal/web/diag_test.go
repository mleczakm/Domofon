package web

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestDiagnosticsDetectBlockedQueueAndStayInsideTheCommunity(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	other := e.town("inna", "zarzadca@administrator24.pl", "", "admin@inna.example.com")
	type diag struct {
		Queue struct {
			Pending, Failed int
			Blocked         bool
		}
		Backup struct{ State string }
		Checks []diagCheck
		Mail   struct{ Sent_today, Daily_limit int }
	}
	var d diag
	if code := tw.admin.getJSON("/dom/admin/diagnostyka", &d); code != http.StatusOK || d.Queue.Blocked || d.Backup.State != "unknown" {
		t.Fatalf("healthy start: %d %+v", code, d)
	}
	// the page works (healthz is fine) but a message has been waiting for an hour
	tw.newIssue(tw.jan, "Winda", "all", "now")
	other.newIssue(other.jan, "Brama", "all", "now")
	_, _ = e.st.DB.Exec(`UPDATE outbox SET next_attempt_at = ? WHERE kind = 'manager'`, time.Now().Add(-time.Hour).UTC().Format("2006-01-02T15:04:05.000000Z07:00"))
	tw.admin.getJSON("/dom/admin/diagnostyka", &d)
	if !d.Queue.Blocked {
		t.Fatalf("blocked queue not detected: %+v", d)
	}
	var queueOK = true
	for _, c := range d.Checks {
		if c.Key == "queue" {
			queueOK = c.OK
		}
	}
	if queueOK {
		t.Fatal("the queue check passes although the queue is stuck")
	}
	// only this community's numbers: the other one has its own message
	var o diag
	other.admin.getJSON("/inna/admin/diagnostyka", &o)
	before := d.Queue.Pending
	other.newIssue(other.marta, "Domofon", "all", "now")
	tw.admin.getJSON("/dom/admin/diagnostyka", &d)
	var o2 diag
	other.admin.getJSON("/inna/admin/diagnostyka", &o2)
	if d.Queue.Pending != before || o2.Queue.Pending != o.Queue.Pending+1 {
		t.Fatalf("pending leaks between communities: dom %d->%d, inna %d->%d", before, d.Queue.Pending, o.Queue.Pending, o2.Queue.Pending)
	}
	if code, _ := tw.jan.get("/dom/admin/diagnostyka"); code == http.StatusOK {
		t.Fatal("a resident reads the diagnostics")
	}
	// backup state follows the records
	if err := e.st.RecordBackup(ctx, 10, 0); err != nil {
		t.Fatal(err)
	}
	tw.admin.getJSON("/dom/admin/diagnostyka", &d)
	if d.Backup.State != "ok" {
		t.Fatalf("backup: %+v", d.Backup)
	}
	e.st.Now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	defer func() { e.st.Now = nil }()
	tw.admin.getJSON("/dom/admin/diagnostyka", &d)
	if d.Backup.State != "stale" {
		t.Fatalf("stale backup: %+v", d.Backup)
	}
}
