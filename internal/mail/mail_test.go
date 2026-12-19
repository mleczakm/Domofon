package mail

import (
	"strings"
	"testing"
)

var addr = Addressing{Domain: "domofon.mleczki.pl", Secret: []byte("test-secret-test-secret-test-secret")}

func TestReplyAddressRoundTrip(t *testing.T) {
	a := addr.ReplyAddress("slowackiego2", 123)
	ref, ok := addr.ParseReplyAddress(strings.ToUpper(a))
	if !ok || ref.Slug != "slowackiego2" || ref.Number != 123 {
		t.Fatalf("got %+v %v for %s", ref, ok, a)
	}
	// a forged number with the token of another issue must fail
	forged := strings.Replace(a, ".123.", ".124.", 1)
	if _, ok := addr.ParseReplyAddress(forged); ok {
		t.Fatal("forged address accepted")
	}
	if _, ok := addr.ParseReplyAddress(strings.Replace(a, "domofon.mleczki.pl", "evil.example", 1)); ok {
		t.Fatal("foreign domain accepted")
	}
}

func TestMessageIDRoundTrip(t *testing.T) {
	id := addr.MessageID("slowackiego2", 7, 45)
	ref, ok := addr.ParseMessageID(id)
	if !ok || ref.Number != 7 {
		t.Fatalf("got %+v %v for %s", ref, ok, id)
	}
	other := Addressing{Domain: addr.Domain, Secret: []byte("another-secret-another-secret-xx")}
	if _, ok := other.ParseMessageID(id); ok {
		t.Fatal("token of another secret accepted")
	}
}

func TestSubjectTag(t *testing.T) {
	name, n, ok := ParseSubjectTag("RE: Odp: [Słowackiego 2 #123] Cieknący dach")
	if !ok || name != "Słowackiego 2" || n != 123 {
		t.Fatalf("got %q %d %v", name, n, ok)
	}
	if _, _, ok := ParseSubjectTag("Brama garażowa"); ok {
		t.Fatal("untagged subject matched")
	}
}

func TestStripQuoted(t *testing.T) {
	cases := map[string]string{
		"Dekarz będzie w poniedziałek.\n\nW dniu pon., 15 gru 2026 o 18:40 Jan K. <sprawy@domofon.mleczki.pl>\nnapisał(a):\n> Dzień dobry,\n> kapie woda": "Dekarz będzie w poniedziałek.",
		"Ok, zlecone.\r\n\r\nOn Mon, Dec 15, 2026 at 6:40 PM Jan K. wrote:\r\n> text":                                                                     "Ok, zlecone.",
		"Przyjąłem.\n\nOd: Jan K. – Domofon <sprawy@domofon.mleczki.pl>\nWysłano: poniedziałek\nTemat: [X #1]":                                            "Przyjąłem.",
		"Serwis w środę.\n-- \nRobert Gibała\nAdministrator24":                                                                                            "Serwis w środę.",
		"Pierwsza linia\n> cytat na końcu\n": "Pierwsza linia",
	}
	for in, want := range cases {
		if got := StripQuoted(in); got != want {
			t.Errorf("StripQuoted(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHTMLToText(t *testing.T) {
	in := `<html><head><style>p{}</style></head><body><p>Dzień dobry,</p><p>serwis&nbsp;w środę.<br>Pozdrawiam</p><div class="gmail_quote">W dniu … napisał</div></body></html>`
	got := HTMLToText(in)
	want := "Dzień dobry,\nserwis w środę.\nPozdrawiam"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestParseReply(t *testing.T) {
	raw := "From: =?UTF-8?Q?Robert_Giba=C5=82a?= <r.gibala@administrator24.pl>\r\n" +
		"To: s.slowackiego2.1.abcdefghij@domofon.mleczki.pl\r\n" +
		"Subject: =?UTF-8?Q?Re:_[S=C5=82owackiego_2_#1]_Dach?=\r\n" +
		"Message-ID: <reply-1@administrator24.pl>\r\n" +
		"In-Reply-To: <slowackiego2.1.m1.abcdefghij@domofon.mleczki.pl>\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=iso-8859-2\r\n" +
		"Content-Transfer-Encoding: quoted-printable\r\n\r\n" +
		"Dekarz b=EAdzie w poniedzia=B3ek.\r\n\r\n> stary tekst\r\n"
	p, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if p.From != "r.gibala@administrator24.pl" || p.FromName != "Robert Gibała" {
		t.Errorf("from %q %q", p.From, p.FromName)
	}
	if p.Body != "Dekarz będzie w poniedziałek." {
		t.Errorf("body %q", p.Body)
	}
	if len(p.InReplyTo) != 1 || p.MessageID != "reply-1@administrator24.pl" {
		t.Errorf("ids %v %q", p.InReplyTo, p.MessageID)
	}
	if !strings.Contains(p.Subject, "[Słowackiego 2 #1]") {
		t.Errorf("subject %q", p.Subject)
	}
}
