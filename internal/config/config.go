// Package config reads settings from environment variables.
package config

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/mail"
)

// Config holds every runtime setting.
type Config struct {
	Addr         string
	DatabasePath string
	// FilesDir keeps attachments; by default the "files" folder next to the database.
	FilesDir   string
	BaseURL    *url.URL
	Secret     []byte
	Production bool

	MailDomain     string
	MailFromName   string
	SMTP           mail.SMTPConfig
	MailDailyLimit int

	// WebhookSecret signs requests of the Cloudflare Email Worker.
	WebhookSecret string

	ContactFormEndpoint string
	TurnstileSiteKey    string
	TurnstileSecret     string

	// SuperadminEmail (and its owner's name) gets an account managing every community at start.
	SuperadminEmail string
	SuperadminName  string

	// WebPush turns on Web Push; it needs the VAPID keys (see `domofon vapid-keys`).
	WebPush      bool
	VAPIDPublic  string
	VAPIDPrivate string
	VAPIDSubject string

	// RawMailRetentionDays: raw inbound messages older than this are emptied (0 keeps them).
	RawMailRetentionDays int

	// Demo turns on the isolated demonstration community (B19).
	Demo bool
	// ExtsysEnabled turns on the admin pages of the local external-system simulator (B25). Off by default; only
	// the simulator exists, no real provider is contacted.
	ExtsysEnabled bool

	// Version is reported by /healthz so a deploy can check that the new release serves traffic.
	Version string

	ShutdownTimeout time.Duration
}

// Load reads the environment. In production (APP_ENV=production) secrets are required.
func Load() (Config, error) {
	c := Config{
		Addr:                 env("ADDR", ":8080"),
		DatabasePath:         env("DATABASE_PATH", "data/domofon.db"),
		FilesDir:             os.Getenv("FILES_DIR"),
		Production:           env("APP_ENV", "development") == "production",
		MailFromName:         env("MAIL_FROM_NAME", "Domofon"),
		MailDailyLimit:       envInt("MAIL_DAILY_LIMIT", 300),
		WebhookSecret:        os.Getenv("EMAIL_WEBHOOK_SECRET"),
		ContactFormEndpoint:  env("CONTACT_FORM_ENDPOINT", "https://formspree.io/f/xwlppzoj"),
		TurnstileSiteKey:     os.Getenv("TURNSTILE_SITE_KEY"),
		TurnstileSecret:      os.Getenv("TURNSTILE_SECRET_KEY"),
		ShutdownTimeout:      15 * time.Second,
		Version:              env("APP_VERSION", "dev"),
		SuperadminEmail:      os.Getenv("SUPERADMIN_EMAIL"),
		SuperadminName:       os.Getenv("SUPERADMIN_NAME"),
		WebPush:              os.Getenv("WEBPUSH_ENABLED") == "1",
		VAPIDPublic:          strings.TrimSpace(os.Getenv("VAPID_PUBLIC_KEY")),
		VAPIDPrivate:         strings.TrimSpace(os.Getenv("VAPID_PRIVATE_KEY")),
		VAPIDSubject:         strings.TrimSpace(os.Getenv("VAPID_SUBJECT")),
		Demo:                 os.Getenv("DEMO_ENABLED") == "1",
		ExtsysEnabled:        os.Getenv("EXTSYS_ENABLED") == "1",
		RawMailRetentionDays: envInt("RAW_MAIL_RETENTION_DAYS", 90),
	}
	base, err := url.Parse(strings.TrimRight(env("BASE_URL", "http://localhost:8080"), "/"))
	if err != nil || base.Host == "" {
		return c, errors.New("BASE_URL must be an absolute URL")
	}
	c.BaseURL = base
	c.MailDomain = env("MAIL_DOMAIN", base.Hostname())
	from := env("MAIL_FROM", "sprawy@"+c.MailDomain)
	c.SMTP = mail.SMTPConfig{
		Host:     os.Getenv("SMTP_HOST"),
		Port:     envInt("SMTP_PORT", 465),
		User:     env("SMTP_USER", from),
		Password: os.Getenv("SMTP_PASSWORD"),
		TLS:      env("SMTP_TLS", "implicit"),
		From:     from,
	}
	secret := os.Getenv("APP_SECRET")
	if len(secret) < 32 {
		if c.Production {
			return c, errors.New("APP_SECRET must be at least 32 characters in production")
		}
		secret = "development-only-secret-change-me-0123456789"
	}
	c.Secret = []byte(secret)
	if c.Production {
		switch {
		case c.SMTP.Host == "":
			return c, errors.New("SMTP_HOST is required in production")
		case len(c.WebhookSecret) < 32:
			return c, errors.New("EMAIL_WEBHOOK_SECRET must be at least 32 characters in production")
		}
	}
	return c, nil
}

// SecureCookies reports whether cookies get the Secure flag.
func (c Config) SecureCookies() bool { return c.BaseURL.Scheme == "https" }

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return def
}
