package web

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/store"
)

type ctxKey int

const (
	ctxUser ctxKey = iota
	ctxTenant
	ctxMember
	ctxCSRF
)

const (
	sessionCookie = "domofon_session"
	csrfCookie    = "domofon_csrf"
	flashCookie   = "domofon_flash"
	sessionTTL    = 30 * 24 * time.Hour
)

func userFrom(ctx context.Context) *store.User {
	u, _ := ctx.Value(ctxUser).(*store.User)
	return u
}

func tenantFrom(ctx context.Context) *store.Tenant {
	t, _ := ctx.Value(ctxTenant).(*store.Tenant)
	return t
}

func memberFrom(ctx context.Context) *store.Membership {
	m, _ := ctx.Value(ctxMember).(*store.Membership)
	return m
}

// isAdmin reports whether the current user administers the current community.
func isAdmin(ctx context.Context) bool {
	u := userFrom(ctx)
	if u == nil {
		return false
	}
	if u.IsSuperadmin {
		return true
	}
	m := memberFrom(ctx)
	return m != nil && m.Approved() && m.IsAdmin
}

func (s *Server) session(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
			if u, err := s.Store.SessionUser(r.Context(), auth.HashToken(c.Value)); err == nil {
				r = r.WithContext(context.WithValue(r.Context(), ctxUser, &u))
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	token := auth.RandomToken(32)
	if err := s.Store.CreateSession(r.Context(), auth.HashToken(token), userID, sessionTTL); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: int(sessionTTL.Seconds()),
		HttpOnly: true, Secure: s.Cfg.SecureCookies(), SameSite: http.SameSiteLaxMode})
	return nil
}

// csrf uses a double-submit cookie: every form carries the cookie's value in _csrf.
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := ""
		if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) >= 32 {
			token = c.Value
		} else {
			token = auth.RandomToken(32)
			http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: token, Path: "/", HttpOnly: true,
				Secure: s.Cfg.SecureCookies(), SameSite: http.SameSiteLaxMode})
		}
		r = r.WithContext(context.WithValue(r.Context(), ctxCSRF, token))
		if r.Method == http.MethodPost && r.URL.Path != "/hooks/email" {
			if origin := r.Header.Get("Origin"); origin != "" && origin != "null" {
				if u, err := url.Parse(origin); err != nil || u.Host != r.Host && u.Host != s.Cfg.BaseURL.Host {
					http.Error(w, "Nieprawidłowe źródło żądania.", http.StatusForbidden)
					return
				}
			}
			sent := r.PostFormValue("_csrf")
			if sent == "" {
				sent = r.Header.Get("X-CSRF-Token")
			}
			if subtle.ConstantTimeCompare([]byte(sent), []byte(token)) != 1 {
				http.Error(w, "Formularz wygasł. Wróć, odśwież stronę i spróbuj ponownie.", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) loadTenant(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug := chi.URLParam(r, "tenant")
		t, err := s.Store.TenantBySlug(r.Context(), slug)
		if err != nil {
			s.notFound(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), ctxTenant, &t)
		if u := userFrom(ctx); u != nil {
			if m, err := s.Store.Membership(ctx, t.ID, u.ID); err == nil {
				ctx = context.WithValue(ctx, ctxMember, &m)
			}
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireMember lets in approved members (and superadmins).
func (s *Server) requireMember(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t := tenantFrom(r.Context())
		u := userFrom(r.Context())
		if u == nil {
			http.Redirect(w, r, "/logowanie?dalej="+url.QueryEscape(r.URL.Path), http.StatusSeeOther)
			return
		}
		if u.IsSuperadmin {
			next.ServeHTTP(w, r)
			return
		}
		m := memberFrom(r.Context())
		switch {
		case m == nil:
			http.Redirect(w, r, "/"+t.Slug+"/rejestracja", http.StatusSeeOther)
		case !m.Approved():
			http.Redirect(w, r, "/"+t.Slug+"/oczekiwanie", http.StatusSeeOther)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAdmin(r.Context()) {
			http.Error(w, "Ta część jest tylko dla administratora wspólnoty.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) setFlash(w http.ResponseWriter, msg string) {
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Value: base64.RawURLEncoding.EncodeToString([]byte(msg)), Path: "/",
		MaxAge: 60, HttpOnly: true, Secure: s.Cfg.SecureCookies(), SameSite: http.SameSiteLaxMode})
}

func (s *Server) takeFlash(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(flashCookie)
	if err != nil {
		return ""
	}
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Path: "/", MaxAge: -1})
	b, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return ""
	}
	return string(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// limiter allows a burst of attempts per key and then one per interval.
type limiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter() *limiter { return &limiter{buckets: map[string]*bucket{}} }

// Allow takes one token for key; burst tokens refill at one per per.
func (l *limiter) Allow(key string, burst int, per time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) > 10000 {
			l.buckets = map[string]*bucket{}
		}
		b = &bucket{tokens: float64(burst), last: now}
		l.buckets[key] = b
	}
	b.tokens = min(float64(burst), b.tokens+now.Sub(b.last).Seconds()/per.Seconds())
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (s *Server) allow(w http.ResponseWriter, r *http.Request, action string, burst int, per time.Duration) bool {
	if s.limiter.Allow(action+"|"+clientIP(r), burst, per) {
		return true
	}
	http.Error(w, "Za dużo prób. Odczekaj chwilę i spróbuj ponownie.", http.StatusTooManyRequests)
	return false
}

// safeNext keeps redirects on this site.
// safeNextIn is safeNext limited to the pages of one community: "/slug" or "/slug/…".
func safeNextIn(slug, v string) string {
	v = safeNext(v)
	if v == "" {
		return ""
	}
	prefix := "/" + slug
	if v == prefix || strings.HasPrefix(v, prefix+"/") || strings.HasPrefix(v, prefix+"?") {
		return v
	}
	return ""
}

func safeNext(v string) string {
	if strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//") && !strings.HasPrefix(v, "/\\") {
		return v
	}
	return ""
}
