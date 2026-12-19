package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

// SMTPConfig describes the outgoing server (mikr.us Outsider: port 465, implicit TLS).
type SMTPConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	TLS      string // implicit, starttls, none
	From     string // envelope and header address, e.g. sprawy@domofon.mleczki.pl
}

// Enabled reports whether a server is configured; without it mail is only logged.
func (c SMTPConfig) Enabled() bool { return c.Host != "" }

// Compose renders an RFC 5322 message with a UTF-8 quoted-printable text body.
func Compose(from string, m store.OutMail, now time.Time) []byte {
	var b bytes.Buffer
	h := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	h("From", (&mail.Address{Name: m.FromName, Address: from}).String())
	h("To", m.To)
	h("Reply-To", m.ReplyTo)
	h("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	h("Date", now.Format(time.RFC1123Z))
	h("Message-ID", m.MessageID)
	h("In-Reply-To", m.InReplyTo)
	h("References", m.References)
	h("Auto-Submitted", autoSubmitted(m))
	h("MIME-Version", "1.0")
	h("Content-Type", "text/plain; charset=utf-8")
	h("Content-Transfer-Encoding", "quoted-printable")
	b.WriteString("\r\n")
	qp := quotedprintable.NewWriter(&b)
	_, _ = qp.Write([]byte(strings.ReplaceAll(strings.ReplaceAll(m.Body, "\r\n", "\n"), "\n", "\r\n")))
	_ = qp.Close()
	return b.Bytes()
}

// Messages to the manager are written by a person; notifications (Message-ID <n.…>) are automatic.
func autoSubmitted(m store.OutMail) string {
	if strings.HasPrefix(m.MessageID, "<n.") {
		return "auto-generated"
	}
	return ""
}

// Send delivers one message.
func (c SMTPConfig) Send(ctx context.Context, to string, msg []byte) error {
	addr := net.JoinHostPort(c.Host, fmt.Sprint(c.Port))
	d := net.Dialer{Timeout: 20 * time.Second}
	var conn net.Conn
	var err error
	if c.TLS == "implicit" {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = cl.Close() }()
	if c.TLS == "starttls" {
		if err := cl.StartTLS(&tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if c.User != "" {
		if err := cl.Auth(smtp.PlainAuth("", c.User, c.Password, c.Host)); err != nil {
			return err
		}
	}
	if err := cl.Mail(c.From); err != nil {
		return err
	}
	rcpt, err := mail.ParseAddress(to)
	if err != nil {
		return err
	}
	if err := cl.Rcpt(rcpt.Address); err != nil {
		return err
	}
	w, err := cl.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return cl.Quit()
}

// Sender empties the outbox: retries with backoff and respects the daily limit of the provider.
type Sender struct {
	Store      *store.Store
	SMTP       SMTPConfig
	DailyLimit int
	Log        *slog.Logger
	Wake       chan struct{}
	LastOK     func(time.Time)
}

const maxAttempts = 8

// Run sends due mail until ctx ends.
func (s *Sender) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		s.flush(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.Wake:
		}
	}
}

func (s *Sender) flush(ctx context.Context) {
	due, err := s.Store.DueMail(ctx, 20)
	if err != nil {
		s.Log.Error("outbox read", "err", err)
		return
	}
	for _, m := range due {
		if s.DailyLimit > 0 {
			n, err := s.Store.SentToday(ctx)
			if err == nil && n >= s.DailyLimit {
				s.Log.Warn("daily mail limit reached, waiting", "limit", s.DailyLimit)
				return
			}
		}
		err := s.deliver(ctx, m)
		if err == nil {
			if err := s.Store.MarkSent(ctx, m.ID); err != nil {
				s.Log.Error("outbox mark sent", "err", err)
			}
			if s.LastOK != nil {
				s.LastOK(time.Now())
			}
			continue
		}
		backoff := time.Duration(1<<min(m.Attempts, 7)) * time.Minute
		s.Log.Warn("mail not sent", "id", m.ID, "to", m.To, "attempt", m.Attempts+1, "err", err)
		if err := s.Store.MarkFailed(ctx, m.ID, m.Attempts, err.Error(), backoff, maxAttempts); err != nil {
			s.Log.Error("outbox mark failed", "err", err)
		}
	}
}

func (s *Sender) deliver(ctx context.Context, m store.OutMail) error {
	msg := Compose(s.SMTP.From, m, time.Now())
	if !s.SMTP.Enabled() {
		s.Log.Info("mail (SMTP not configured, logged only)", "to", m.To, "subject", m.Subject, "body", m.Body)
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("shutting down")
	}
	return s.SMTP.Send(ctx, m.To, msg)
}
