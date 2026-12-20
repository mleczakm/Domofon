package mail

import (
	"html"
	"regexp"
	"strings"
)

// Every e-mail Domofon sends has the same frame: a header with the community, the message itself, and a
// footer with what the message is about, a link to the community and the author's credit. The plain text
// and an HTML version are made from the same words, so both say exactly the same thing.

// AuthorCredit and AuthorURL are the credit in every footer.
const (
	AuthorCredit = "Aplikacja autorstwa Michała Mleczki.pl"
	AuthorName   = "Michała Mleczki.pl"
	AuthorURL    = "https://mleczakm.github.io"
)

// Frame describes where a message comes from.
type Frame struct {
	Community    string // name of the community; empty for mail that is not about one community
	CommunityURL string // its address, e.g. https://domofon.mleczki.pl/slowackiego2/
}

const textRule = "────────────────────────────────"

// Layout puts a message body into the frame. The body may end with its own footer after a "-- " line (what
// the message is, how to answer, how to stop it); that part goes into the footer, above the link and the
// credit. It returns the plain text and the HTML version.
func Layout(f Frame, body string) (text, htmlDoc string) {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	content, own := body, ""
	if i := strings.Index(body, "\n-- \n"); i >= 0 {
		content, own = body[:i], body[i+len("\n-- \n"):]
	} else if strings.HasPrefix(body, "-- \n") {
		content, own = "", body[len("-- \n"):]
	}
	content = strings.Trim(content, "\n")
	footer := nonEmptyLines(own)
	if f.CommunityURL != "" && !strings.Contains(own, f.CommunityURL) {
		footer = append(footer, "Domofon wspólnoty "+f.Community+": "+f.CommunityURL)
	}
	title := "Domofon"
	if f.Community != "" {
		title += " · " + f.Community
	}

	var t strings.Builder
	t.WriteString(title + "\n" + textRule + "\n\n")
	t.WriteString(content)
	t.WriteString("\n\n-- \n")
	for _, l := range footer {
		t.WriteString(l + "\n")
	}
	t.WriteString(AuthorCredit + ": " + AuthorURL + "\n")
	return t.String(), renderHTML(f, title, content, footer)
}

// IsFramed reports whether a text already has the frame (so it is not put in twice).
func IsFramed(text string) bool {
	first, rest, _ := strings.Cut(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	return strings.HasPrefix(first, "Domofon") && strings.HasPrefix(rest, textRule)
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimRight(l, " "); strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

var ctaRe = regexp.MustCompile(`^(Zobacz sprawę|Zobacz ogłoszenie|Otwórz sprawę|Ustaw hasło|Potwierdź adres):\s+(https?://\S+)$`)

var linkRe = regexp.MustCompile(`https?://[^\s<>"„”]+[^\s<>"„”.,;:!?)\]]`)

// inline escapes a line and turns addresses into links.
func inline(s, color string) string {
	var b strings.Builder
	last := 0
	for _, m := range linkRe.FindAllStringIndex(s, -1) {
		b.WriteString(html.EscapeString(s[last:m[0]]))
		u := html.EscapeString(s[m[0]:m[1]])
		b.WriteString(`<a href="` + u + `" style="color:` + color + `;text-decoration:underline">` + u + `</a>`)
		last = m[1]
	}
	b.WriteString(html.EscapeString(s[last:]))
	return b.String()
}

const (
	brand  = "#0f6e66"
	ink    = "#0f1513"
	muted  = "#47524e"
	paper  = "#f3f6f5"
	line   = "#e0e6e4"
	family = `-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,'Helvetica Neue',Arial,sans-serif`
)

func renderHTML(f Frame, title, content string, footer []string) string {
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="pl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light"><title>`)
	b.WriteString(html.EscapeString(title))
	b.WriteString(`</title></head><body style="margin:0;padding:0;background:` + paper + `;font-family:` + family + `;">`)
	b.WriteString(`<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="background:` + paper + `;"><tr><td align="center" style="padding:24px 12px;">`)
	b.WriteString(`<table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="max-width:600px;background:#ffffff;border:1px solid ` + line + `;border-radius:16px;">`)
	// header
	b.WriteString(`<tr><td style="background:` + brand + `;border-radius:15px 15px 0 0;padding:18px 24px;color:#ffffff;font-size:18px;line-height:1.3;">`)
	b.WriteString(`<strong style="font-weight:700;">Domofon</strong>`)
	if f.Community != "" {
		b.WriteString(`<span style="opacity:.9;"> · ` + html.EscapeString(f.Community) + `</span>`)
	}
	b.WriteString(`</td></tr>`)
	// message
	b.WriteString(`<tr><td style="padding:24px;color:` + ink + `;font-size:16px;line-height:1.6;">`)
	for _, para := range strings.Split(content, "\n\n") {
		para = strings.Trim(para, "\n")
		if para == "" {
			continue
		}
		lines := strings.Split(para, "\n")
		// "Zobacz sprawę: https://…" alone in a paragraph becomes a button
		if m := ctaRe.FindStringSubmatch(para); m != nil && len(lines) == 1 {
			b.WriteString(`<p style="margin:6px 0 18px;"><a href="` + html.EscapeString(m[2]) + `" style="display:inline-block;background:` + brand + `;color:#ffffff;text-decoration:none;font-weight:600;padding:12px 20px;border-radius:10px;">` + html.EscapeString(m[1]) + `</a></p>`)
			continue
		}
		quote := true
		for _, l := range lines {
			if !strings.HasPrefix(l, ">") {
				quote = false
			}
		}
		for i, l := range lines {
			if quote {
				l = strings.TrimPrefix(strings.TrimPrefix(l, ">"), " ")
			}
			lines[i] = inline(l, brand)
		}
		if quote { // a quoted message (e.g. the manager's answer) stands out
			b.WriteString(`<blockquote style="margin:0 0 14px;padding:10px 14px;border-left:4px solid ` + brand + `;background:#eef5f3;border-radius:0 10px 10px 0;color:` + ink + `;">` + strings.Join(lines, "<br>") + `</blockquote>`)
			continue
		}
		b.WriteString(`<p style="margin:0 0 14px;">` + strings.Join(lines, "<br>") + `</p>`)
	}
	b.WriteString(`</td></tr>`)
	// footer
	b.WriteString(`<tr><td style="padding:16px 24px 20px;border-top:1px solid ` + line + `;color:` + muted + `;font-size:13px;line-height:1.55;">`)
	for _, l := range footer {
		b.WriteString(inline(l, brand) + `<br>`)
	}
	b.WriteString(`<span style="display:inline-block;margin-top:8px;">Aplikacja autorstwa <a href="` + AuthorURL + `" style="color:` + brand + `;font-weight:600;text-decoration:underline">` + html.EscapeString(AuthorName) + `</a></span>`)
	b.WriteString(`</td></tr></table></td></tr></table></body></html>`)
	return b.String()
}
