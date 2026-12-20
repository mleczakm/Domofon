package web

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// postNoFollow posts a form and returns the status and Location without following the redirect.
func (b *browser) postNoFollow(path string, form url.Values) (int, string) {
	b.e.t.Helper()
	form.Set("_csrf", b.csrf())
	c := &http.Client{Jar: b.jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.PostForm(b.e.ts.URL+path, form)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header.Get("Location")
}

func TestListParametersAreSafeAndPreserved(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	for i := 0; i < 30; i++ {
		tw.newIssue(tw.jan, "Sprawa testowa "+string(rune('A'+i%26)), "all", "1h")
	}
	// anything in the parameters is accepted without an error page
	for _, q := range []string{
		"", "?page=2", "?page=0", "?page=-5", "?page=abc", "?page=99999999999999999999",
		"?sort=zly", "?sort=waiting", "?sort=affected", "?kategoria=nie-ma", "?kategoria=usterka",
		"?q=%23" + "12", "?q=12", "?q=%25", "?q=" + strings.Repeat("x", 500), "?widok=closed&page=3", "?widok=%3Cscript%3E",
	} {
		if code, body := tw.marta.get("/dom/" + q); code != http.StatusOK || !strings.Contains(body, "Sprawy") {
			t.Fatalf("GET /dom/%s: %d", q, code)
		}
	}
	// page 2 shows other issues than page 1, both 25 at most
	_, p1 := tw.marta.get("/dom/")
	_, p2 := tw.marta.get("/dom/?page=2")
	if p1 == p2 {
		t.Fatal("page 2 equals page 1")
	}
	if n := strings.Count(p1, `class="card issue`); n > 25 {
		t.Fatalf("page 1 has %d cards", n)
	}
}

func TestListURLKeepsOnlyNonDefaults(t *testing.T) {
	for _, c := range []struct {
		got, want string
	}{
		{listURL("dom", "all", "", "", "activity", 1), "/dom/"},
		{listURL("dom", "mine", "brama", "usterka", "waiting", 3), "/dom/?kategoria=usterka&page=3&q=brama&sort=waiting&widok=mine"},
		{listURL("dom", "all", "#24", "", "", 0), "/dom/?q=%2324"},
	} {
		if c.got != c.want {
			t.Fatalf("got %s want %s", c.got, c.want)
		}
	}
}

func TestReturnAddressStaysInTheCommunity(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzad@example.com", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "1h")
	for _, c := range []struct{ dalej, want string }{
		{"/dom/?widok=mine&q=brama&page=2", "/dom/?widok=mine&q=brama&page=2"},
		{"/dom/sprawy/1", "/dom/sprawy/1"},
		{"//evil.example.com/", "/dom/sprawy/1"},
		{"https://evil.example.com/", "/dom/sprawy/1"},
		{"/innadom/", "/dom/sprawy/1"},
		{"/domek/", "/dom/sprawy/1"},
		{"/\\evil.example.com", "/dom/sprawy/1"},
		{"", "/dom/sprawy/1"},
	} {
		code, loc := tw.marta.postNoFollow("/dom/sprawy/1/obserwuj", url.Values{"dalej": {c.dalej}})
		if code != http.StatusSeeOther || loc != c.want {
			t.Fatalf("dalej %q: %d %q, want %q", c.dalej, code, loc, c.want)
		}
	}
}
