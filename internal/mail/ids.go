// Package mail builds and sends e-mails (SMTP via mikr.us Outsider) and reads
// replies delivered by the Cloudflare Email Worker webhook.
package mail

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Addressing makes and checks the Message-IDs that tie a reply to an issue.
//
//	Message-ID: <slowackiego2.123.m45.k7f2qa3b9x@domofon.mleczki.pl>
//
// Replies go to the one address sprawy@domofon.mleczki.pl (a single Cloudflare Email
// Routing rule, no zone-wide catch-all) and carry this ID in In-Reply-To/References.
// The token is an HMAC of slug and issue number, so nobody can forge an ID that lands
// in someone else's issue.
type Addressing struct {
	Domain string
	Secret []byte
}

var tokenEnc = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

func (a Addressing) token(slug string, number int64) string {
	m := hmac.New(sha256.New, a.Secret)
	fmt.Fprintf(m, "%s\x00%d", slug, number)
	return tokenEnc.EncodeToString(m.Sum(nil))[:10]
}

// MessageID returns a new Message-ID (with angle brackets) for an entry of an issue.
func (a Addressing) MessageID(slug string, number, entryID int64) string {
	return fmt.Sprintf("<%s.%d.m%d.%s@%s>", slug, number, entryID, a.token(slug, number), a.Domain)
}

// GenericMessageID returns a Message-ID for mail not tied to an issue.
func (a Addressing) GenericMessageID(kind, random string) string {
	return fmt.Sprintf("<%s.%s@%s>", kind, random, a.Domain)
}

var msgIDRe = regexp.MustCompile(`^([a-z0-9-]+)\.(\d+)\.m\d+\.([a-z2-7]{10})$`)

// Ref points at an issue of a community.
type Ref struct {
	Slug   string
	Number int64
}

// ParseMessageID checks one of our Message-IDs found in In-Reply-To or References.
func (a Addressing) ParseMessageID(id string) (Ref, bool) {
	id = strings.Trim(strings.TrimSpace(id), "<>")
	local, domain, ok := strings.Cut(strings.ToLower(id), "@")
	if !ok || domain != a.Domain {
		return Ref{}, false
	}
	return a.check(msgIDRe.FindStringSubmatch(local))
}

func (a Addressing) check(m []string) (Ref, bool) {
	if m == nil {
		return Ref{}, false
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return Ref{}, false
	}
	if !hmac.Equal([]byte(a.token(m[1], n)), []byte(m[3])) {
		return Ref{}, false
	}
	return Ref{Slug: m[1], Number: n}, true
}

// SubjectTag is the marker put in the subject: "[Słowackiego 2 #123]".
func SubjectTag(tenantName string, number int64) string {
	return fmt.Sprintf("[%s #%d]", tenantName, number)
}

var subjectRe = regexp.MustCompile(`\[([^\[\]#]{1,80}) #(\d{1,9})\]`)

// ParseSubjectTag finds "[Name #123]" in a subject.
func ParseSubjectTag(subject string) (name string, number int64, ok bool) {
	m := subjectRe.FindStringSubmatch(subject)
	if m == nil {
		return "", 0, false
	}
	n, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return "", 0, false
	}
	return strings.TrimSpace(m[1]), n, true
}
