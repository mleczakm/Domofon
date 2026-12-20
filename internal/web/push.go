package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/push"
	"github.com/mleczakm/domofon/internal/store"
)

// pushKey tells whether Web Push is on and gives the application server key the browser subscribes with.
func (s *Server) pushKey(w http.ResponseWriter, r *http.Request) {
	if s.push == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "key": s.push.Config.Public})
}

// pushOff answers every other Web Push route while the feature is off.
func (s *Server) pushOff(w http.ResponseWriter) bool {
	if s.push != nil {
		return false
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "disabled"})
	return true
}

type pushDeviceJSON struct {
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	CreatedAt string `json:"created_at"`
	LastOKAt  string `json:"last_ok_at,omitempty"`
	Active    bool   `json:"active"`
	Endpoint  string `json:"endpoint"`
}

func deviceLabel(ua string) string {
	switch {
	case strings.Contains(ua, "Android"):
		return "Android"
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"):
		return "iPhone / iPad"
	case strings.Contains(ua, "Firefox"):
		return "Firefox"
	case strings.Contains(ua, "Edg"):
		return "Edge"
	case strings.Contains(ua, "Chrome"):
		return "Chrome"
	case strings.Contains(ua, "Safari"):
		return "Safari"
	}
	return "Urządzenie"
}

func (s *Server) listPush(w http.ResponseWriter, r *http.Request) {
	if s.pushOff(w) {
		return
	}
	devs, err := s.Store.PushDevices(r.Context(), userFrom(r.Context()).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := []pushDeviceJSON{}
	for _, d := range devs {
		j := pushDeviceJSON{ID: d.ID, Label: deviceLabel(d.UserAgent), CreatedAt: d.CreatedAt.UTC().Format(time.RFC3339), Active: d.Active(), Endpoint: d.Endpoint}
		if !d.LastOKAt.IsZero() {
			j.LastOKAt = d.LastOKAt.UTC().Format(time.RFC3339)
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

// registerPush stores the subscription of the browser the person is using.
func (s *Server) registerPush(w http.ResponseWriter, r *http.Request) {
	if s.pushOff(w) {
		return
	}
	u := userFrom(r.Context())
	endpoint, p256dh, auth := strings.TrimSpace(r.PostFormValue("endpoint")), strings.TrimSpace(r.PostFormValue("p256dh")), strings.TrimSpace(r.PostFormValue("auth"))
	if ep, err := url.Parse(endpoint); err != nil || ep.Scheme != "https" || ep.Host == "" || len(endpoint) > 1000 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "Nieprawidłowy adres subskrypcji."})
		return
	}
	if _, err := push.Encrypt(push.Subscription{Endpoint: endpoint, P256dh: p256dh, Auth: auth}, []byte("x")); err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "Nieprawidłowe klucze subskrypcji."})
		return
	}
	d, err := s.Store.SavePush(r.Context(), u.ID, endpoint, p256dh, auth, r.UserAgent())
	if err == store.ErrTooManyDevices {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "Masz już zbyt wiele urządzeń. Usuń nieużywane."})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": d.ID, "label": deviceLabel(d.UserAgent)})
}

// removePush switches a device off for good.
func (s *Server) removePush(w http.ResponseWriter, r *http.Request) {
	if s.pushOff(w) {
		return
	}
	key := strings.TrimSpace(r.PostFormValue("id"))
	if key == "" {
		key = strings.TrimSpace(r.PostFormValue("endpoint"))
	}
	ok, err := s.Store.DeletePush(r.Context(), userFrom(r.Context()).ID, key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": ok})
}

// serviceWorker serves static/sw.js with the whole application as its scope. The file belongs to the UI; when
// it is not there the answer is 404 and nothing registers.
func (s *Server) serviceWorker(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(staticFS, "static/sw.js")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Service-Worker-Allowed", "/")
	h.Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

// pushMessage is the generic text on a lock screen. A private issue never shows its title or number there.
func pushMessage(t store.Tenant, issue store.Issue, hasIssue bool) (title, body string) {
	title = "Domofon – " + t.Name
	if !hasIssue || issue.Visibility == "private" {
		return title, "Nowe powiadomienie w Domofonie"
	}
	name := issue.Title
	if r := []rune(name); len(r) > 60 {
		name = string(r[:60]) + "…"
	}
	return title, fmt.Sprintf("Sprawa #%d: %s", issue.Number, name)
}

// sendPush delivers the push message of one notification to the devices of its recipient.
func (s *Server) sendPush(ctx context.Context, notificationID int64) error {
	if s.push == nil {
		return nil
	}
	n, err := s.Store.NotificationByID(ctx, notificationID)
	if err != nil {
		return err
	}
	// the recipient must still belong to the community and (for an issue) may still see it
	mem, err := s.Store.Membership(ctx, n.TenantID, n.UserID)
	if err != nil || !mem.Approved() {
		return nil
	}
	t, err := s.Store.TenantByID(ctx, n.TenantID)
	if err != nil {
		return err
	}
	var issue store.Issue
	if n.IssueID > 0 {
		if issue, err = s.Store.IssueByID(ctx, n.TenantID, n.IssueID); err != nil {
			return err
		}
		if !mayHear(issue, n.UserID) {
			return nil
		}
	}
	title, body := pushMessage(t, issue, n.IssueID > 0)
	link := "/" + t.Slug + "/powiadomienia"
	if n.IssueID > 0 {
		link = fmt.Sprintf("/%s/sprawy/%d", t.Slug, issue.Number)
	} else if n.Kind == "announcement" {
		link = "/" + t.Slug + "/ogloszenia"
	}
	payload, _ := json.Marshal(map[string]string{"title": title, "body": body, "url": link, "tag": "n-" + strconv.FormatInt(n.ID, 10)})
	devs, err := s.Store.PushDevices(ctx, n.UserID)
	if err != nil {
		return err
	}
	for _, d := range devs {
		if !d.Active() {
			continue
		}
		res, err := s.push.Send(ctx, push.Subscription{Endpoint: d.Endpoint, P256dh: d.P256dh, Auth: d.Auth}, payload, 24*time.Hour)
		if err != nil {
			s.Log.Warn("push not delivered", "device", d.ID, "status", res.Status, "err", err)
			if ferr := s.Store.PushFailed(ctx, d.ID, res.Gone); ferr != nil {
				s.Log.Error("push: mark failed", "err", ferr)
			}
			continue
		}
		_ = s.Store.PushDelivered(ctx, d.ID)
	}
	return nil
}

// queuePush asks for a push message for a new notification (when Web Push is on).
func (s *Server) queuePush(ctx context.Context, tenantID, notificationID int64) {
	if s.push == nil || notificationID == 0 {
		return
	}
	if err := s.Store.QueuePush(ctx, tenantID, notificationID); err != nil {
		s.Log.Error("push: queue", "err", err)
		return
	}
	select {
	case s.wakeJobs <- struct{}{}:
	default:
	}
}
