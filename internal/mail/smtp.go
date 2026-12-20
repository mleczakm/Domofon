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
	"net/textproto"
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

// SendError classifies a failed delivery so the sender knows whether to retry.
type SendError struct {
	Kind int // store.Transient, store.Permanent or store.Ambiguous
	Err  error
}

func (e *SendError) Error() string { return e.Err.Error() }
func (e *SendError) Unwrap() error { return e.Err }

// classify decides by the server's reply code: 5xx is final, 4xx and connection trouble before the data
// was completely handed over can be tried again.
func classify(err error) *SendError {
	var te *textproto.Error
	if errors.As(err, &te) {
		if te.Code >= 500 {
			return &SendError{Kind: store.Permanent, Err: err}
		}
		return &SendError{Kind: store.Transient, Err: err}
	}
	return &SendError{Kind: store.Transient, Err: err}
}

// Transport hands one message to a mail server. Tests and the demo mode replace it.
type Transport interface {
	Send(ctx context.Context, to string, msg []byte) error
}

// Send delivers one message. The returned error is a *SendError:
//   - a 5xx reply to the sender, recipient or data is permanent;
//   - a 4xx reply, a failed connection or a failed login is transient (a wrong password is a
//     configuration problem that retries make visible rather than hide);
//   - a connection that breaks after the data was written but before the final reply is ambiguous: the
//     server may have accepted the message, so it must not be sent again without a check.
func (c SMTPConfig) Send(ctx context.Context, to string, msg []byte) error {
	rcpt, err := mail.ParseAddress(to)
	if err != nil {
		return &SendError{Kind: store.Permanent, Err: fmt.Errorf("invalid recipient %q: %w", to, err)}
	}
	addr := net.JoinHostPort(c.Host, fmt.Sprint(c.Port))
	d := net.Dialer{Timeout: 20 * time.Second}
	var conn net.Conn
	if c.TLS == "implicit" {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return &SendError{Kind: store.Transient, Err: err}
	}
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	cl, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		_ = conn.Close()
		return &SendError{Kind: store.Transient, Err: err}
	}
	defer func() { _ = cl.Close() }()
	if c.TLS == "starttls" {
		if err := cl.StartTLS(&tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return &SendError{Kind: store.Transient, Err: err}
		}
	}
	if c.User != "" {
		if err := cl.Auth(smtp.PlainAuth("", c.User, c.Password, c.Host)); err != nil {
			return &SendError{Kind: store.Transient, Err: err}
		}
	}
	if err := cl.Mail(c.From); err != nil {
		return classify(err)
	}
	if err := cl.Rcpt(rcpt.Address); err != nil {
		return classify(err)
	}
	w, err := cl.Data()
	if err != nil {
		return classify(err)
	}
	if _, err := w.Write(msg); err != nil {
		return &SendError{Kind: store.Transient, Err: err} // the terminating dot was never sent: not accepted
	}
	if err := w.Close(); err != nil {
		var te *textproto.Error
		if errors.As(err, &te) {
			return classify(err)
		}
		return &SendError{Kind: store.Ambiguous, Err: err} // data sent, final reply lost
	}
	_ = cl.Quit() // the message is accepted; a failing QUIT must not cause a second copy
	return nil
}

// Sender empties the outbox: retries with backoff and respects the daily limit of the provider.
type Sender struct {
	Store      *store.Store
	SMTP       SMTPConfig
	Transport  Transport // nil: SMTP; without a configured server nothing is sent and delivery is only simulated
	DailyLimit int
	Log        *slog.Logger
	Wake       chan struct{}
	LastOK     func(time.Time)
	// OnResult is called after a delivery changed the state of a message to the manager.
	OnResult func(ctx context.Context, r store.DeliveryResult)
	// MaxAttempts and Backoff default to 8 and 1, 2, 4 … minutes.
	MaxAttempts int
	Backoff     func(attempts int) time.Duration
}

const defaultMaxAttempts = 8

// Run sends due mail until ctx ends. On start it holds back mail left 'sending' by a process that died.
func (s *Sender) Run(ctx context.Context) {
	if n, err := s.Store.RecoverSending(ctx); err != nil {
		s.Log.Error("outbox recovery", "err", err)
	} else if n > 0 {
		s.Log.Warn("mails interrupted by a restart wait for verification", "count", n)
	}
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		s.Flush(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.Wake:
		}
	}
}

// Flush sends what is due once. It is safe to call from several goroutines: each mail is claimed by one.
func (s *Sender) Flush(ctx context.Context) {
	for {
		room := 20
		if s.DailyLimit > 0 {
			n, err := s.Store.SentToday(ctx)
			if err != nil {
				s.Log.Error("outbox read", "err", err)
				return
			}
			if n >= s.DailyLimit {
				s.Log.Warn("daily mail limit reached, waiting", "limit", s.DailyLimit)
				return
			}
			room = min(room, s.DailyLimit-n)
		}
		due, err := s.Store.ClaimMail(ctx, room)
		if err != nil {
			s.Log.Error("outbox read", "err", err)
			return
		}
		if len(due) == 0 {
			return
		}
		for _, m := range due {
			s.deliverOne(ctx, m)
		}
	}
}

func (s *Sender) report(ctx context.Context, r store.DeliveryResult) {
	if s.OnResult != nil && r.Transitions {
		s.OnResult(ctx, r)
	}
}

func (s *Sender) deliverOne(ctx context.Context, m store.OutMail) {
	err := s.deliver(ctx, m)
	switch {
	case err == nil && !s.enabled():
		r, err := s.Store.MarkSimulated(ctx, m.ID)
		if err != nil {
			s.Log.Error("outbox mark simulated", "err", err)
			return
		}
		s.Log.Info("mail not sent: SMTP not configured, delivery only simulated", "to", m.To, "subject", m.Subject)
		s.report(ctx, r)
	case err == nil:
		r, err := s.Store.MarkSent(ctx, m.ID)
		if err != nil {
			s.Log.Error("outbox mark sent", "err", err)
			return
		}
		if s.LastOK != nil {
			s.LastOK(time.Now())
		}
		s.report(ctx, r)
	default:
		kind := store.Transient
		var se *SendError
		if errors.As(err, &se) {
			kind = se.Kind
		}
		max := s.MaxAttempts
		if max == 0 {
			max = defaultMaxAttempts
		}
		backoff := time.Duration(1<<min(m.Attempts, 7)) * time.Minute
		if s.Backoff != nil {
			backoff = s.Backoff(m.Attempts)
		}
		s.Log.Warn("mail not sent", "id", m.ID, "to", m.To, "attempt", m.Attempts+1, "kind", kind, "err", err)
		r, ferr := s.Store.MarkAttemptFailed(ctx, m.ID, kind, err.Error(), backoff, max)
		if ferr != nil {
			s.Log.Error("outbox mark failed", "err", ferr)
			return
		}
		s.report(ctx, r)
	}
}

func (s *Sender) enabled() bool { return s.Transport != nil || s.SMTP.Enabled() }

func (s *Sender) deliver(ctx context.Context, m store.OutMail) error {
	if !s.enabled() {
		return nil
	}
	if ctx.Err() != nil {
		return &SendError{Kind: store.Transient, Err: errors.New("shutting down")}
	}
	if _, err := mail.ParseAddress(m.To); err != nil {
		return &SendError{Kind: store.Permanent, Err: fmt.Errorf("invalid recipient %q: %w", m.To, err)}
	}
	msg := Compose(s.SMTP.From, m, time.Now())
	if s.Transport != nil {
		return s.Transport.Send(ctx, m.To, msg)
	}
	return s.SMTP.Send(ctx, m.To, msg)
}
