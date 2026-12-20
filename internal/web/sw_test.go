package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestServiceWorkerIsServedWithRootScope(t *testing.T) {
	e := newEnv(t)
	res, err := http.Get(e.ts.URL + "/sw.js")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.Header.Get("Service-Worker-Allowed") != "/" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") {
		t.Fatalf("sw.js: %d %v", res.StatusCode, res.Header)
	}
}

func TestLandingOffersTheDemoOnlyWhenEnabled(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	if code, body := b.get("/"); code != http.StatusOK || strings.Contains(body, "/demo/start") {
		t.Fatalf("demo offered while disabled: %d", code)
	}
	e.srv.Cfg.Demo = true
	if code, body := b.get("/"); code != http.StatusOK || !strings.Contains(body, `action="/demo/start"`) || !strings.Contains(body, "_csrf") {
		t.Fatalf("demo not offered: %d", code)
	}
	if code, _ := b.post("/demo/start", url.Values{}); code != http.StatusOK { // follows the redirect to the demonstration
		t.Fatalf("start demo: %d", code)
	}
}
