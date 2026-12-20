package web

import (
	"net/http"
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
