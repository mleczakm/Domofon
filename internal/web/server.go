// Package web serves the Domofon site: the landing page, and per community
// (domofon.mleczki.pl/<slug>) registration, issues, notifications and the admin panel.
package web

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/mleczakm/domofon/internal/config"
	"github.com/mleczakm/domofon/internal/extsys"
	"github.com/mleczakm/domofon/internal/mail"
	"github.com/mleczakm/domofon/internal/push"
	"github.com/mleczakm/domofon/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Server holds the dependencies of the HTTP handlers.
type Server struct {
	Cfg      config.Config
	Store    *store.Store
	Addr     mail.Addressing
	Receiver *mail.Receiver
	Log      *slog.Logger
	Hub      *Hub
	WakeMail chan struct{}

	wakeDispatch chan struct{}
	ext          *extsys.Adapter // nil unless EXTSYS_ENABLED: the local simulator
	sim          *extsys.Simulator
	previews     sync.Map // previewKey -> previewNote: attaching an e-mail needs a fresh preview
	wakeJobs     chan struct{}

	push      *push.Sender // nil when Web Push is off
	tpl       *templates
	limiter   *limiter
	lastMail  atomic.Int64
	startedAt time.Time
}

// New prepares a server; call Handler to get the router.
func New(cfg config.Config, st *store.Store, log *slog.Logger) (*Server, error) {
	tpl, err := loadTemplates()
	if err != nil {
		return nil, err
	}
	s := &Server{
		Cfg:      cfg,
		Store:    st,
		Addr:     mail.Addressing{Domain: cfg.MailDomain, Secret: cfg.Secret},
		Log:      log,
		Hub:      NewHub(),
		WakeMail: make(chan struct{}, 1),

		wakeDispatch: make(chan struct{}, 1),
		wakeJobs:     make(chan struct{}, 1),
		tpl:          tpl,
		limiter:      newLimiter(),
		startedAt:    time.Now(),
	}
	s.Receiver = &mail.Receiver{Store: st, Addr: s.Addr, DKIM: mail.VerifyDKIM, Log: log}
	if cfg.WebPush {
		pc := push.Config{Public: cfg.VAPIDPublic, Private: cfg.VAPIDPrivate, Subject: cfg.VAPIDSubject}
		if err := pc.Valid(); err != nil {
			return nil, fmt.Errorf("WEBPUSH_ENABLED is set but: %w", err)
		}
		s.push = &push.Sender{Config: pc}
	}
	if cfg.ExtsysEnabled && !cfg.Production {
		s.sim = &extsys.Simulator{}
		s.ext = &extsys.Adapter{Store: st, Provider: s.sim}
	}
	return s, nil
}

// MailSent is called by the sender loop after a successful delivery (for /healthz).
func (s *Server) MailSent(t time.Time) { s.lastMail.Store(t.Unix()) }

// reserved slugs cannot be community names because they are routes or files.
var reserved = map[string]bool{
	"static": true, "healthz": true, "hooks": true, "logowanie": true, "weryfikacja": true, "wyloguj": true, "konto": true,
	"potwierdz": true, "sitemap.xml": true, "push": true, "demo": true, "superadmin": true, "haslo": true, "admin": true, "api": true, "sw.js": true, "manifest.webmanifest": true,
	"favicon.ico": true, "robots.txt": true, "polityka-prywatnosci": true, "regulamin": true,
}

// ValidSlug reports whether slug can name a community.
func ValidSlug(slug string) bool {
	if len(slug) < 2 || len(slug) > 40 || reserved[slug] {
		return false
	}
	for _, r := range slug {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return slug[0] != '-' && slug[len(slug)-1] != '-'
}

// Handler returns the router.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RealIP, middleware.Recoverer, s.securityHeaders, s.session, s.csrf)

	static, _ := fs.Sub(staticFS, "static")
	r.Handle("/static/*", http.StripPrefix("/static/", cacheStatic(http.FileServer(http.FS(static)))))
	r.Get("/robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		// only the public pages of Domofon itself; communities and accounts stay out of search engines
		base := strings.TrimSuffix(s.Cfg.BaseURL.String(), "/")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("User-agent: *\nAllow: /$\nAllow: /polityka-prywatnosci$\nAllow: /static/\nDisallow: /\n\nSitemap: " + base + "/sitemap.xml\n"))
	})
	r.Get("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
		base := strings.TrimSuffix(s.Cfg.BaseURL.String(), "/")
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` +
			`<url><loc>` + base + `/</loc><changefreq>monthly</changefreq><priority>1.0</priority></url>` +
			`<url><loc>` + base + `/polityka-prywatnosci</loc><changefreq>yearly</changefreq><priority>0.3</priority></url></urlset>` + "\n"))
	})
	r.Get("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/static/favicon-32.png", http.StatusMovedPermanently)
	})
	r.Get("/healthz", s.health)
	r.Get("/", s.landing)
	r.Get("/polityka-prywatnosci", s.privacy)
	r.Get("/logowanie", s.loginForm)
	r.Post("/logowanie", s.login)
	r.Post("/wyloguj", s.logout)
	r.Get("/konto", s.account)
	r.Post("/konto/wspolnoty", s.createTenant)
	r.Get("/konto/poczta", s.ambiguousMail)
	r.Get("/konto/poczta/{id}/podglad", s.previewAmbiguousMail)
	r.Post("/konto/poczta/{id}", s.resolveAmbiguousMail)
	r.Get("/konto/dane", s.exportData)
	r.Post("/konto/usun", s.deleteAccount)
	r.Get("/konto/haslo", s.passwordForm)
	r.Post("/konto/haslo", s.changePassword)
	r.Get("/potwierdz/{token}", s.verifyEmail)
	r.Post("/weryfikacja/ponow", s.resendByEmail)
	r.Get("/haslo", s.resetRequestForm)
	r.Post("/haslo", s.resetRequest)
	r.Get("/haslo/{token}", s.resetForm)
	r.Post("/haslo/{token}", s.reset)
	r.Post("/hooks/email", s.emailWebhook)
	r.Get("/push/klucz", s.pushKey)
	r.Post("/demo/start", s.startDemo)
	r.Post("/superadmin/demo/reset", s.resetDemo)
	r.Get("/sw.js", s.serviceWorker)

	r.Route("/{tenant}", func(r chi.Router) {
		r.Use(s.loadTenant)
		r.Get("/", s.tenantHome)
		r.Get("/okladka/{file}", s.coverImage)
		r.Get("/dolacz/{kod}", s.joinInvite)
		r.Get("/rejestracja", s.registerForm)
		r.Post("/rejestracja", s.register)
		r.Get("/oczekiwanie", s.pending)
		r.Post("/oczekiwanie/popraw", s.correctMembership)
		r.Post("/oczekiwanie/kontakt", s.contactAdmins)
		r.Post("/weryfikacja/ponow", s.resendOwn)
		r.Group(func(r chi.Router) {
			r.Use(s.requireMember)
			r.Get("/sprawy/nowa", s.newIssueForm)
			r.Post("/sprawy/nowa", s.createIssue)
			r.Post("/sprawy/podglad", s.previewNewIssue)
			r.Get("/sprawy/podobne", s.similarIssues)
			r.Get("/push", s.listPush)
			r.Post("/push", s.registerPush)
			r.Post("/push/usun", s.removePush)
			r.Get("/ogloszenia", s.listAnnouncements)
			r.Get("/ogloszenia/{id}", s.showAnnouncement)
			r.Get("/szkice", s.listDrafts)
			r.Get("/szkice/{scope}", s.getDraft)
			r.Post("/szkice/{scope}", s.saveDraft)
			r.Post("/szkice/{scope}/usun", s.deleteDraft)
			r.Post("/zalaczniki", s.uploadAttachment)
			r.Post("/zalaczniki/{id}/usun", s.removeAttachment)
			r.Get("/zalaczniki/{id}", s.downloadAttachment)
			r.Get("/sprawy/{n}", s.showIssue)
			r.Post("/sprawy/{n}/wpisy", s.addEntry)
			r.Post("/sprawy/{n}/podglad", s.previewEntry)
			r.Post("/sprawy/{n}/obserwuj", s.toggleFollow)
			r.Post("/sprawy/{n}/popieram", s.toggleSupport)
			r.Post("/sprawy/{n}/status", s.setStatus)
			r.Get("/sprawy/{n}/przypomnienia", s.reminders)
			r.Post("/sprawy/{n}/ponaglenie", s.nudge)
			r.Post("/sprawy/{n}/ponaglenie/podglad", s.nudge)
			r.Post("/sprawy/{n}/eskalacja", s.escalate)
			r.Post("/sprawy/{n}/eskalacja/podglad", s.escalate)
			r.Post("/sprawy/{n}/wiadomosci/{id}/reakcja", s.react)
			r.Post("/sprawy/{n}/wiadomosci/{id}/wyslij", s.sendNow)
			r.Post("/sprawy/{n}/wiadomosci/{id}/wycofaj", s.withdraw)
			r.Post("/sprawy/{n}/wiadomosci/{id}/ponow", s.retryMessage)
			r.Get("/ustawienia", s.settings)
			r.Post("/ustawienia", s.saveSettings)
			r.Get("/ustawienia/skrot", s.digestPreview)
			r.Get("/powiadomienia", s.notifications)
			r.Post("/powiadomienia/przeczytane", s.markRead)
			r.Get("/zdarzenia", s.events)
			r.Group(func(r chi.Router) {
				r.Use(s.requireAdmin)
				r.Get("/admin", s.adminHome)
				r.Get("/admin/czlonkowie", s.memberList)
				r.Get("/admin/oczekujace", s.waitingList)
				r.Post("/admin/czlonkowie/{id}", s.decideMember)
				r.Get("/admin/czlonkowie/{id}/skutki", s.memberConsequences)
				r.Get("/admin/dziennik", s.adminLog)
				r.Get("/admin/kolejka", s.queueJSON)
				r.Post("/admin/kolejka/{entryID}/ponow", s.retryFromQueue)
				r.Get("/admin/gotowosc", s.readinessJSON)
				r.Post("/admin/poczta/{id}", s.resolveMail)
				r.Get("/admin/poczta", s.mailLog)
				r.Get("/admin/poczta/{id}/podglad", s.previewMail)
				r.Post("/admin/ustawienia", s.saveTenantSettings)
				r.Post("/admin/wyglad", s.saveCover)
				r.Post("/admin/wyglad/kolor", s.pickColor)
				r.Post("/admin/wyglad/usun", s.removeCover)
				r.Get("/admin/integracja", s.extState)
				r.Post("/admin/integracja/wyslij", s.extPush)
				r.Post("/admin/integracja/importuj", s.extImport)
				r.Post("/admin/integracja/symuluj", s.extSimulate)
				r.Post("/admin/ogloszenia", s.createAnnouncement)
				r.Post("/admin/ogloszenia/{id}", s.editAnnouncement)
				r.Post("/admin/ogloszenia/{id}/podglad", s.previewAnnouncement)
				r.Post("/admin/ogloszenia/{id}/publikuj", s.publishAnnouncement)
				r.Post("/admin/ogloszenia/{id}/przypnij", s.pinAnnouncement)
				r.Post("/admin/ogloszenia/{id}/archiwizuj", s.archiveAnnouncement)
				r.Post("/admin/czlonkowie/{id}/anonimizuj", s.anonymizeMember)
				r.Get("/admin/statystyki", s.statistics)
				r.Get("/admin/diagnostyka", s.diagnostics)
				r.Get("/admin/start", s.adminStart)
				r.Get("/admin/test-poczty", s.mailTestState)
				r.Post("/admin/test-poczty", s.startMailTest)
				r.Get("/admin/zaproszenia", s.listInvites)
				r.Post("/admin/zaproszenia", s.createInvite)
				r.Post("/admin/zaproszenia/{id}/uniewaznij", s.revokeInvite)
				r.Get("/admin/lokale", s.listUnits)
				r.Post("/admin/lokale/import", s.importUnits)
				r.Post("/admin/lokale/{lokal}/najemca", s.changeTenant)
			})
		})
	})
	r.NotFound(s.notFound)
	return r
}

func cacheStatic(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("v") == assetVersion { // fingerprinted address: the content never changes under it
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' https://challenges.cloudflare.com; frame-src https://challenges.cloudflare.com; connect-src 'self' https://formspree.io; form-action 'self' https://formspree.io; base-uri 'none'; frame-ancestors 'none'")
		if s.Cfg.SecureCookies() {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// clientIP prefers Cloudflare's header; RealIP already handled X-Forwarded-For.
func clientIP(r *http.Request) string {
	if v := r.Header.Get("CF-Connecting-IP"); v != "" {
		return v
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	status := http.StatusOK
	body := map[string]any{"status": "ok", "version": s.Cfg.Version, "uptime_s": int(time.Since(s.startedAt).Seconds())}
	if err := s.Store.Ping(ctx); err != nil {
		status = http.StatusServiceUnavailable
		body["status"], body["db"] = "error", err.Error()
	}
	if t := s.lastMail.Load(); t > 0 {
		body["last_mail_sent"] = time.Unix(t, 0).UTC().Format(time.RFC3339)
	}
	if t, err := s.Store.LastInboundAt(ctx); err == nil && !t.IsZero() {
		body["last_mail_received"] = t.Format(time.RFC3339)
	}
	writeJSON(w, status, body)
}

func (s *Server) wakeSender() {
	select {
	case s.WakeMail <- struct{}{}:
	default:
	}
}

func isNotFound(err error) bool { return errors.Is(err, store.ErrNotFound) }

func trimForm(r *http.Request, k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
