package mail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decode ISO-8859-2, Windows-1250 and friends
	gomail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-msgauth/dkim"

	"github.com/mleczakm/domofon/internal/auth"
	"github.com/mleczakm/domofon/internal/store"
)

// Parsed is the part of a received e-mail Domofon cares about.
type Parsed struct {
	MessageID  string
	From       string
	FromName   string
	Subject    string
	InReplyTo  []string
	References []string
	Body       string // reply text without quoted history
}

// MaxRawSize is the largest e-mail accepted from the webhook.
const MaxRawSize = 15 << 20

// Parse reads a raw RFC 5322 message.
func Parse(raw []byte) (Parsed, error) {
	r, err := gomail.CreateReader(bytes.NewReader(raw))
	if err != nil && !message.IsUnknownCharset(err) {
		return Parsed{}, err
	}
	var p Parsed
	h := r.Header
	p.MessageID, _ = h.MessageID()
	if p.MessageID == "" {
		p.MessageID = "noid-" + auth.HashToken(string(raw))[:32]
	}
	if from, err := h.AddressList("From"); err == nil && len(from) > 0 {
		p.From, p.FromName = strings.ToLower(from[0].Address), from[0].Name
	}
	p.Subject, _ = h.Subject()
	p.InReplyTo, _ = h.MsgIDList("In-Reply-To")
	p.References, _ = h.MsgIDList("References")

	var plain, htmlBody string
	for {
		part, err := r.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if message.IsUnknownCharset(err) {
				continue
			}
			return p, err
		}
		ih, ok := part.Header.(*gomail.InlineHeader)
		if !ok {
			continue // attachments are not stored yet
		}
		ct, _, _ := ih.ContentType()
		b, _ := io.ReadAll(io.LimitReader(part.Body, 2<<20))
		switch {
		case ct == "text/plain" && plain == "":
			plain = string(b)
		case ct == "text/html" && htmlBody == "":
			htmlBody = string(b)
		}
	}
	if plain != "" {
		p.Body = StripQuoted(plain)
	} else {
		p.Body = StripQuoted(HTMLToText(htmlBody))
	}
	return p, nil
}

var (
	quoteStarts = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^\s*-{2,}\s*(original message|wiadomość oryginalna|oryginalna wiadomość|forwarded message|wiadomość przekazana)`),
		regexp.MustCompile(`(?i)^\s*on .{4,200}wrote:\s*$`),
		regexp.MustCompile(`(?i)^\s*w dniu .{4,200}napisał`),
		regexp.MustCompile(`^\s*_{8,}\s*$`),
	}
	polishWDniu    = regexp.MustCompile(`(?i)^\s*w dniu `)
	headerBlockRe  = regexp.MustCompile(`(?i)^\s*\*?(od|from):\*?\s+\S`)
	headerBlockRe2 = regexp.MustCompile(`(?i)^\s*\*?(wysłano|wysłane|sent|data|date|do|to|temat|subject):\*?\s`)
)

// StripQuoted removes quoted history and signatures from a reply.
func StripQuoted(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	cut := len(lines)
	for i, l := range lines {
		if l == "-- " {
			cut = i
			break
		}
		matched := false
		for _, re := range quoteStarts {
			if re.MatchString(l) {
				matched = true
				break
			}
		}
		// "W dniu pon., 15 gru 2026 o 18:40 Jan Kowalski <...>" + "napisał(a):" on the next line
		if !matched && polishWDniu.MatchString(l) && i+1 < len(lines) && strings.Contains(strings.ToLower(lines[i+1]), "napisał") {
			matched = true
		}
		// Outlook: "Od: ..." followed by "Wysłano: ..." / "Sent: ..."
		if !matched && headerBlockRe.MatchString(l) && i+1 < len(lines) && headerBlockRe2.MatchString(lines[i+1]) {
			matched = true
		}
		if matched {
			cut = i
			break
		}
	}
	lines = lines[:cut]
	// drop trailing quoted lines and blank lines
	for len(lines) > 0 {
		last := strings.TrimSpace(lines[len(lines)-1])
		if last == "" || strings.HasPrefix(last, ">") {
			lines = lines[:len(lines)-1]
			continue
		}
		break
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

var (
	htmlCutRe   = regexp.MustCompile(`(?is)(<div[^>]+(gmail_quote|divRplyFwdMsg|moz-cite-prefix)|<blockquote|<hr[^>]*id="?stopSpelling)`)
	htmlDropRe  = regexp.MustCompile(`(?is)<(style|script|head)[^>]*>.*?</(style|script|head)>`)
	htmlBreakRe = regexp.MustCompile(`(?i)<br\s*/?>|</(p|div|li|tr|h[1-6])>`)
	htmlTagRe   = regexp.MustCompile(`(?s)<[^>]*>`)
	blankRunsRe = regexp.MustCompile(`\n{3,}`)
)

// HTMLToText turns an HTML e-mail into plain text, dropping quoted history.
func HTMLToText(s string) string {
	if loc := htmlCutRe.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	s = htmlDropRe.ReplaceAllString(s, "")
	s = htmlBreakRe.ReplaceAllString(s, "\n")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, " ", " ")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return strings.TrimSpace(blankRunsRe.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// DKIMAligned reports whether the message carries a valid DKIM signature of the From domain.
type DKIMVerifier func(raw []byte, fromDomain string) bool

// VerifyDKIM checks signatures with DNS lookups.
func VerifyDKIM(raw []byte, fromDomain string) bool {
	vs, err := dkim.Verify(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	for _, v := range vs {
		if v.Err != nil {
			continue
		}
		d := strings.ToLower(v.Domain)
		if d == fromDomain || strings.HasSuffix(fromDomain, "."+d) {
			return true
		}
	}
	return false
}

// Delivery is one e-mail handed over by the Cloudflare Email Worker.
type Delivery struct {
	EnvelopeFrom string
	EnvelopeTo   string
	Raw          []byte
}

// Result says what happened to a delivered e-mail.
type Result struct {
	Status     string // matched, unmatched, ignored, duplicate
	Tenant     store.Tenant
	Issue      store.Issue
	Entry      store.Entry
	Note       string
	InboundID  int64
	Late       bool    // a reply to a closed issue
	Restricted bool    // concerns a private issue: administrators do not see the text
	Candidates []int64 // communities an ambiguous mail could belong to
}

// Receiver attaches manager replies to issues.
type Receiver struct {
	Store *store.Store
	Addr  Addressing
	DKIM  DKIMVerifier
	Log   *slog.Logger
}

// Handle processes one delivery. It is idempotent per Message-ID: the de-duplication row, the reply
// entry, the issue status and the notification job are written in one transaction. Whoever calls it
// then runs the pending jobs; a mail delivered again after a crash finds them still waiting.
func (rc *Receiver) Handle(ctx context.Context, d Delivery) (Result, error) {
	p, err := Parse(d.Raw)
	if err != nil {
		return Result{}, fmt.Errorf("parse: %w", err)
	}
	res := rc.match(ctx, d, p)
	in := store.InMail{
		MessageID: p.MessageID, EnvelopeTo: d.EnvelopeTo, From: p.From, Subject: p.Subject, Body: p.Body, Raw: d.Raw,
		TenantID: res.Tenant.ID, IssueID: res.Issue.ID, Status: res.Status, Note: res.Note,
		Restricted: res.Restricted, Candidates: joinIDs(res.Candidates),
	}
	out, err := rc.Store.RecordInbound(ctx, in, managerLabel(p))
	if err != nil {
		return Result{}, err
	}
	if !out.Fresh {
		return Result{Status: "duplicate"}, nil
	}
	res.Entry, res.Late, res.InboundID = out.Entry, out.Late, out.ID
	rc.Log.Info("inbound mail", "status", res.Status, "from", p.From, "tenant", res.Tenant.Slug, "issue", res.Issue.Number, "note", res.Note)
	return res, nil
}

func joinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}

func managerLabel(p Parsed) string {
	name := strings.TrimSpace(p.FromName)
	if name == "" {
		name = p.From
	}
	return name + " (zarządca)"
}

func (rc *Receiver) match(ctx context.Context, d Delivery, p Parsed) Result {
	var ref Ref
	ok := false
	for _, id := range append(append([]string{}, p.InReplyTo...), p.References...) {
		if ref, ok = rc.Addr.ParseMessageID(id); ok {
			break
		}
	}
	var tenant store.Tenant
	if ok {
		t, err := rc.Store.TenantBySlug(ctx, ref.Slug)
		if err != nil {
			return Result{Status: "ignored", Note: "nieznana wspólnota " + ref.Slug}
		}
		tenant = t
	} else {
		var candidates []store.Tenant
		tenant, ref, ok, candidates = rc.matchBySubject(ctx, p)
		if len(candidates) > 1 {
			// several communities of this manager fit: no community's administrator may read it
			ids := make([]int64, len(candidates))
			for i, c := range candidates {
				ids[i] = c.ID
			}
			return Result{Status: "unmatched", Note: "e-mail pasuje do kilku wspólnot; wymaga ręcznej weryfikacji", Candidates: ids}
		}
		if tenant.ID == 0 {
			return Result{Status: "ignored", Note: "nadawca nie jest zarządcą żadnej wspólnoty"}
		}
	}
	if !tenant.AcceptsSender(p.From) {
		return Result{Status: "ignored", Tenant: tenant, Note: "nadawca " + p.From + " nie jest na liście zarządcy"}
	}
	if !ok {
		return Result{Status: "unmatched", Tenant: tenant, Note: "brak numeru sprawy w wątku i w temacie"}
	}
	domain := p.From[strings.LastIndexByte(p.From, '@')+1:]
	issue, err := rc.Store.IssueByNumber(ctx, tenant.ID, ref.Number)
	if err != nil {
		if rc.DKIM != nil && !rc.DKIM(d.Raw, domain) {
			return Result{Status: "unmatched", Tenant: tenant, Note: "brak ważnego podpisu DKIM domeny " + domain + "; sprawdź, czy list naprawdę jest od zarządcy"}
		}
		return Result{Status: "unmatched", Tenant: tenant, Note: fmt.Sprintf("nie ma sprawy #%d", ref.Number)}
	}
	if rc.DKIM != nil && !rc.DKIM(d.Raw, domain) {
		if issue.Visibility == "private" {
			return Result{Status: "unmatched", Tenant: tenant, Restricted: true, Note: "brak ważnego podpisu DKIM domeny " + domain + "; treść ukryta"}
		}
		return Result{Status: "unmatched", Tenant: tenant, Note: "brak ważnego podpisu DKIM domeny " + domain + "; sprawdź, czy list naprawdę jest od zarządcy"}
	}
	return Result{Status: "matched", Tenant: tenant, Issue: issue}
}

// matchBySubject finds the community among those accepting the sender, using "[Name #123]".
// When several communities fit and the subject does not tell them apart, it returns all of them as
// candidates instead of choosing the first.
func (rc *Receiver) matchBySubject(ctx context.Context, p Parsed) (store.Tenant, Ref, bool, []store.Tenant) {
	tenants, err := rc.Store.Tenants(ctx)
	if err != nil {
		return store.Tenant{}, Ref{}, false, nil
	}
	var accepting []store.Tenant
	for _, t := range tenants {
		if t.AcceptsSender(p.From) {
			accepting = append(accepting, t)
		}
	}
	if len(accepting) == 0 {
		return store.Tenant{}, Ref{}, false, nil
	}
	name, number, tagged := ParseSubjectTag(p.Subject)
	if tagged {
		var named []store.Tenant
		for _, t := range accepting {
			if strings.EqualFold(t.Name, name) {
				named = append(named, t)
			}
		}
		switch {
		case len(named) == 1:
			return named[0], Ref{Slug: named[0].Slug, Number: number}, true, nil
		case len(named) > 1:
			return store.Tenant{}, Ref{}, false, named
		case len(accepting) == 1:
			return accepting[0], Ref{Slug: accepting[0].Slug, Number: number}, true, nil
		}
		return store.Tenant{}, Ref{}, false, accepting
	}
	if len(accepting) == 1 {
		return accepting[0], Ref{}, false, nil
	}
	return store.Tenant{}, Ref{}, false, accepting
}
