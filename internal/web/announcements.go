package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/store"
)

type announcementJSON struct {
	ID          int64    `json:"id"`
	Title       string   `json:"title"`
	Body        string   `json:"body"`
	Audience    string   `json:"audience"`
	Units       []string `json:"units,omitempty"`
	Pinned      bool     `json:"pinned"`
	Deliver     string   `json:"deliver"`
	State       string   `json:"state"`
	PublishAt   string   `json:"publish_at,omitempty"`
	ExpiresAt   string   `json:"expires_at,omitempty"`
	PublishedAt string   `json:"published_at,omitempty"`
	Edited      bool     `json:"edited"`
}

func (s *Server) announcementView(a store.Announcement) announcementJSON {
	f := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	j := announcementJSON{ID: a.ID, Title: a.Title, Body: a.Body, Audience: a.Audience, Pinned: a.Pinned, Deliver: a.Deliver, State: a.State,
		PublishAt: f(a.PublishAt), ExpiresAt: f(a.ExpiresAt), PublishedAt: f(a.PublishedAt), Edited: !a.EditedAt.IsZero()}
	if a.Audience == "units" {
		j.Units = splitList(a.UnitsList)
	}
	return j
}

func splitList(v string) []string {
	return strings.FieldsFunc(v, func(c rune) bool { return c == ',' || c == ';' || c == ' ' || c == '\n' })
}

// parseWhen reads a moment given as RFC 3339 or as local Warsaw time ("2027-03-01T10:00" or a date).
func parseWhen(v string) (time.Time, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), nil
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, v, warsaw); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("bad date")
}

// readAnnouncement validates the form; present tells which fields the request carried.
func (s *Server) readAnnouncement(w http.ResponseWriter, r *http.Request, base store.Announcement) (store.Announcement, bool) {
	a := base
	has := func(k string) bool { _, ok := r.PostForm[k]; return ok }
	_ = r.ParseForm()
	if has("title") {
		a.Title = strings.TrimSpace(r.PostFormValue("title"))
	}
	if has("body") {
		a.Body = strings.TrimSpace(r.PostFormValue("body"))
	}
	if has("audience") {
		a.Audience = r.PostFormValue("audience")
	}
	if has("units_list") {
		a.UnitsList = strings.Join(splitList(r.PostFormValue("units_list")), ",")
	}
	if has("deliver") {
		a.Deliver = r.PostFormValue("deliver")
	}
	if has("pinned") {
		a.Pinned = r.PostFormValue("pinned") == "1"
	}
	var err error
	if has("publish_at") {
		if a.PublishAt, err = parseWhen(r.PostFormValue("publish_at")); err != nil {
			jsonError(w, http.StatusUnprocessableEntity, "publish_at", "Nieprawidłowa data publikacji.")
			return a, false
		}
	}
	if has("expires_at") {
		if a.ExpiresAt, err = parseWhen(r.PostFormValue("expires_at")); err != nil {
			jsonError(w, http.StatusUnprocessableEntity, "expires_at", "Nieprawidłowa data wygaśnięcia.")
			return a, false
		}
	}
	if a.Audience == "" {
		a.Audience = "all"
	}
	if a.Deliver == "" {
		a.Deliver = "app"
	}
	switch n := len([]rune(a.Title)); {
	case n < 5 || n > 140:
		jsonError(w, http.StatusUnprocessableEntity, "title", "Tytuł ma od 5 do 140 znaków.")
		return a, false
	case a.Body == "" || len([]rune(a.Body)) > 5000:
		jsonError(w, http.StatusUnprocessableEntity, "body", "Treść ma od 1 do 5000 znaków.")
		return a, false
	case a.Audience != "all" && a.Audience != "owners" && a.Audience != "residents" && a.Audience != "units":
		jsonError(w, http.StatusUnprocessableEntity, "audience", "Nieznana grupa odbiorców.")
		return a, false
	case a.Audience == "units" && a.UnitsList == "":
		jsonError(w, http.StatusUnprocessableEntity, "units_list", "Podaj numery lokali.")
		return a, false
	case a.Deliver != "app" && a.Deliver != "email":
		jsonError(w, http.StatusUnprocessableEntity, "deliver", "Dostarczenie to app albo email.")
		return a, false
	case !a.ExpiresAt.IsZero() && !a.PublishAt.IsZero() && !a.ExpiresAt.After(a.PublishAt):
		jsonError(w, http.StatusUnprocessableEntity, "expires_at", "Wygaśnięcie musi być po publikacji.")
		return a, false
	}
	return a, true
}

func (s *Server) createAnnouncement(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	a, ok := s.readAnnouncement(w, r, store.Announcement{TenantID: t.ID})
	if !ok {
		return
	}
	created, err := s.Store.CreateAnnouncement(ctx, a, *u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.announcementView(created))
}

func (s *Server) announcementOf(w http.ResponseWriter, r *http.Request) (store.Announcement, bool) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	a, err := s.Store.AnnouncementByID(r.Context(), tenantFrom(r.Context()).ID, id)
	if err != nil {
		s.notFound(w, r)
		return a, false
	}
	return a, true
}

func (s *Server) editAnnouncement(w http.ResponseWriter, r *http.Request) {
	cur, ok := s.announcementOf(w, r)
	if !ok {
		return
	}
	if cur.State == "archived" {
		jsonError(w, http.StatusConflict, "archived", "Archiwalnego ogłoszenia nie edytujemy.")
		return
	}
	a, ok := s.readAnnouncement(w, r, cur)
	if !ok {
		return
	}
	if cur.State == "published" { // who gets it and when is settled after publication
		a.Audience, a.UnitsList, a.Deliver, a.PublishAt = cur.Audience, cur.UnitsList, cur.Deliver, cur.PublishAt
	}
	if err := s.Store.UpdateAnnouncement(r.Context(), a); err != nil {
		s.fail(w, r, err)
		return
	}
	upd, _ := s.Store.AnnouncementByID(r.Context(), a.TenantID, a.ID)
	writeJSON(w, http.StatusOK, s.announcementView(upd))
}

// announcementPreview describes who would get an announcement.
func (s *Server) announcementPreview(ctx context.Context, a store.Announcement) (map[string]any, error) {
	ms, users, err := s.Store.AnnouncementRecipients(ctx, a)
	if err != nil {
		return nil, err
	}
	sample := []string{}
	for i, m := range ms {
		if i == 5 {
			break
		}
		sample = append(sample, fmt.Sprintf("%s (lokal %s)", users[m.UserID].FullName(), m.Unit))
	}
	when := "od razu"
	if !a.PublishAt.IsZero() && a.PublishAt.After(s.Store.Now()) {
		when = "w terminie " + a.PublishAt.In(warsaw).Format("2006-01-02 15:04")
	}
	return map[string]any{"recipients": len(ms), "sample": sample, "deliver": a.Deliver, "audience": a.Audience, "when": when, "announcement": s.announcementView(a)}, nil
}

func (s *Server) previewAnnouncement(w http.ResponseWriter, r *http.Request) {
	a, ok := s.announcementOf(w, r)
	if !ok {
		return
	}
	p, err := s.announcementPreview(r.Context(), a)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) publishAnnouncement(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	a, ok := s.announcementOf(w, r)
	if !ok {
		return
	}
	if a.State != "draft" && a.State != "scheduled" {
		jsonError(w, http.StatusConflict, "state", "To ogłoszenie jest już opublikowane albo zarchiwizowane.")
		return
	}
	if r.PostFormValue("confirm") != "1" {
		p, err := s.announcementPreview(ctx, a)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		p["error"] = "confirm_required"
		writeJSON(w, http.StatusConflict, p)
		return
	}
	state, err := s.Store.MarkPublished(ctx, t.ID, a.ID)
	if errors.Is(err, store.ErrAnnouncementState) {
		jsonError(w, http.StatusConflict, "state", "To ogłoszenie zmieniło stan.")
		return
	}
	if err != nil {
		jsonError(w, http.StatusUnprocessableEntity, "expires_at", "Ogłoszenie już wygasło. Zmień datę wygaśnięcia.")
		return
	}
	n := 0
	if state == "published" {
		n = s.deliverAnnouncement(ctx, t, a)
	}
	_ = s.Store.LogAdmin(ctx, t.ID, *u, store.ActSettings, store.User{}, "ogłoszenie: "+state)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": state, "delivered": n})
}

// deliverAnnouncement tells the recipients: a notification (and push), and e-mail when asked for, which
// respects the daily digest. Nothing goes to the manager. It returns the number of recipients.
func (s *Server) deliverAnnouncement(ctx context.Context, t *store.Tenant, a store.Announcement) int {
	ms, users, err := s.Store.AnnouncementRecipients(ctx, a)
	if err != nil {
		s.Log.Error("announcement: recipients", "err", err)
		return 0
	}
	text := "Ogłoszenie: " + a.Title
	key := fmt.Sprintf("announcement:%d", a.ID)
	for _, m := range ms {
		u := users[m.UserID]
		if id, fresh, err := s.Store.AddNotificationOnceID(ctx, t.ID, u.ID, 0, "announcement", text, key); err != nil {
			s.Log.Error("announcement: notify", "err", err)
		} else if fresh {
			s.queuePush(ctx, t.ID, id)
			s.Hub.Send(t.ID, u.ID, "notify", map[string]any{"text": text, "url": "/" + t.Slug + "/ogloszenia"})
		}
		if a.Deliver != "email" {
			continue
		}
		if m.Digest == "daily" {
			_, _ = s.Store.AddDigestItem(ctx, t.ID, u.ID, 0, "announcement", text, key)
			continue
		}
		body := fmt.Sprintf("%s\n\n%s\n\nOgłoszenia wspólnoty: %s/%s/ogloszenia\n", a.Title, a.Body, s.Cfg.BaseURL, t.Slug)
		_ = s.enqueueNotice(ctx, t.ID, u.Email, "Ogłoszenie – "+t.Name+": "+a.Title, body, fmt.Sprintf("%s:%d", key, u.ID), false)
	}
	s.wakeSender()
	return len(ms)
}

func (s *Server) pinAnnouncement(w http.ResponseWriter, r *http.Request) {
	a, ok := s.announcementOf(w, r)
	if !ok {
		return
	}
	if err := s.Store.SetPinned(r.Context(), a.TenantID, a.ID, r.PostFormValue("pinned") != "0"); err != nil {
		jsonError(w, http.StatusConflict, "state", "Archiwalnego ogłoszenia nie przypinamy.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pinned": r.PostFormValue("pinned") != "0"})
}

func (s *Server) archiveAnnouncement(w http.ResponseWriter, r *http.Request) {
	a, ok := s.announcementOf(w, r)
	if !ok {
		return
	}
	if err := s.Store.ArchiveAnnouncement(r.Context(), a.TenantID, a.ID); err != nil {
		jsonError(w, http.StatusConflict, "state", "Ogłoszenie jest już w archiwum.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": "archived"})
}

// listAnnouncements shows the announcements meant for the member; an administrator sees drafts too.
func (s *Server) listAnnouncements(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, m := tenantFrom(ctx), memberFrom(ctx)
	admin := m != nil && m.IsAdmin || userFrom(ctx).IsSuperadmin
	if m == nil { // a superadministrator who does not live here
		m = &store.Membership{}
	}
	list, err := s.Store.Announcements(ctx, t.ID, *m, admin, r.URL.Query().Get("tab") == "archiwum")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !wantsJSON(r) { // a link from a notification or an e-mail: a readable page that needs no script
		v := s.view(w, r, "Ogłoszenia", announcementsPage{Items: list, Archive: r.URL.Query().Get("tab") == "archiwum", CanManage: admin})
		v.Nav = "announcements"
		s.render(w, r, http.StatusOK, "announcements.html", v)
		return
	}
	out := []announcementJSON{}
	for _, a := range list {
		out = append(out, s.announcementView(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"announcements": out, "can_manage": admin})
}

func (s *Server) showAnnouncement(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	m := memberFrom(ctx)
	admin := m != nil && m.IsAdmin || userFrom(ctx).IsSuperadmin
	a, ok := s.announcementOf(w, r)
	if !ok {
		return
	}
	visible := a.State == "published" || a.State == "archived"
	if !admin && (!visible || !a.Reaches(*m)) {
		s.notFound(w, r)
		return
	}
	if !admin && a.State == "archived" && a.PublishedAt.IsZero() {
		s.notFound(w, r)
		return
	}
	if !wantsJSON(r) {
		v := s.view(w, r, a.Title, announcementsPage{Items: []store.Announcement{a}, One: true, CanManage: admin})
		v.Nav = "announcements"
		s.render(w, r, http.StatusOK, "announcements.html", v)
		return
	}
	writeJSON(w, http.StatusOK, s.announcementView(a))
}

// announcementsPage is the data of announcements.html: the list (current or archive) or one announcement.
type announcementsPage struct {
	Items     []store.Announcement
	Archive   bool
	One       bool
	CanManage bool
}

// RunAnnouncements publishes the scheduled and archives the expired announcements, once a minute.
func (s *Server) RunAnnouncements(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		s.ProcessAnnouncements(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// ProcessAnnouncements does one round of RunAnnouncements.
func (s *Server) ProcessAnnouncements(ctx context.Context) {
	publish, expire, err := s.Store.DueAnnouncements(ctx)
	if err != nil {
		s.Log.Error("announcements: due", "err", err)
		return
	}
	for _, a := range publish {
		t, err := s.Store.TenantByID(ctx, a.TenantID)
		if err != nil {
			continue
		}
		if state, err := s.Store.MarkPublished(ctx, a.TenantID, a.ID); err == nil && state == "published" {
			s.deliverAnnouncement(ctx, &t, a)
		}
	}
	for _, a := range expire {
		if err := s.Store.ArchiveExpired(ctx, a); err != nil {
			s.Log.Error("announcements: archive", "err", err)
		}
	}
}
