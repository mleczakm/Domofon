package mail

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

func TestLayoutFramesEveryMessageTheSameWay(t *testing.T) {
	f := Frame{Community: "Słowackiego 2", CommunityURL: "https://domofon.mleczki.pl/slowackiego2/"}
	text, page := Layout(f, "Dzień dobry,\n\nBrama <nie> działa: https://domofon.mleczki.pl/slowackiego2/sprawy/2.\n\n-- \nDostajesz tę wiadomość, bo obserwujesz sprawę.\n")
	if !strings.HasPrefix(text, "Domofon · Słowackiego 2\n────") || !IsFramed(text) {
		t.Fatalf("header: %q", text)
	}
	for _, want := range []string{"\n-- \nDostajesz tę wiadomość", "Domofon wspólnoty Słowackiego 2: https://domofon.mleczki.pl/slowackiego2/", "Aplikacja autorstwa Michała Mleczki.pl: https://mleczakm.github.io"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q", want)
		}
	}
	for _, want := range []string{"Brama &lt;nie&gt; działa", `<a href="https://domofon.mleczki.pl/slowackiego2/sprawy/2"`, `href="https://mleczakm.github.io"`, "Michała Mleczki.pl</a>", "· Słowackiego 2"} {
		if !strings.Contains(page, want) {
			t.Errorf("html lacks %q", want)
		}
	}
	if strings.Contains(page, "<nie>") {
		t.Fatal("text not escaped")
	}
	// a footer that already links the community does not get the link twice
	text, _ = Layout(f, "Treść\n\n-- \nWiadomość wysłana przez Domofon wspólnoty Słowackiego 2 (https://domofon.mleczki.pl/slowackiego2/).")
	if strings.Count(text, "https://domofon.mleczki.pl/slowackiego2/") != 1 {
		t.Fatalf("community link twice: %s", text)
	}
	// mail about no community
	if text, _ := Layout(Frame{}, "Ustaw hasło."); !strings.HasPrefix(text, "Domofon\n") || strings.Contains(text, "wspólnoty") {
		t.Fatalf("no community: %s", text)
	}
}

func TestComposeSendsTextAndHTMLAndFiles(t *testing.T) {
	m := store.OutMail{To: "z@example.com", Subject: "Temat", Body: "Treść", MessageID: "<a@b>"}
	text, page := Layout(Frame{Community: "Dom"}, m.Body)
	m.Body = text
	for _, files := range [][]File{nil, {{Name: "a.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4")}}} {
		raw := ComposeAlt("sprawy@example.com", m, page, files, time.Now())
		msg, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		types := map[string]string{}
		var walk func(ct string, r io.Reader)
		walk = func(ct string, r io.Reader) {
			mt, params, _ := mime.ParseMediaType(ct)
			if !strings.HasPrefix(mt, "multipart/") {
				b, _ := io.ReadAll(r)
				types[mt] = string(b)
				return
			}
			mr := multipart.NewReader(r, params["boundary"])
			for {
				p, err := mr.NextPart()
				if err != nil {
					return
				}
				walk(p.Header.Get("Content-Type"), p)
			}
		}
		walk(msg.Header.Get("Content-Type"), msg.Body)
		if !strings.Contains(types["text/plain"], "Domofon · Dom") || !strings.Contains(types["text/html"], "Michała Mleczki.pl") {
			t.Fatalf("parts: %v", types)
		}
		if len(files) > 0 && types["application/pdf"] == "" {
			t.Fatal("attachment lost")
		}
	}
}
