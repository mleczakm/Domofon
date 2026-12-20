package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mleczakm/domofon/internal/extsys"
)

func TestExternalSystemSimulatorIsOffByDefaultAndIdempotentWhenOn(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	tw.newIssue(tw.marta, "Prywatna sprawa", "private", "now")
	var out map[string]any
	if code := tw.admin.getJSON("/dom/admin/integracja", &out); code != http.StatusNotFound {
		t.Fatalf("off by default: %d", code)
	}
	e.srv.sim = &extsys.Simulator{}
	e.srv.ext = &extsys.Adapter{Store: e.st, Provider: e.srv.sim}
	if code, _ := tw.jan.get("/dom/admin/integracja"); code != http.StatusForbidden {
		t.Fatalf("a resident: %d", code)
	}
	post := func(path string, f url.Values) (int, map[string]any) {
		var m map[string]any
		code := tw.admin.postJSON("/dom/admin/integracja/"+path, f, &m)
		return code, m
	}
	post("symuluj", url.Values{"fail": {"temporary"}})
	if code, m := post("wyslij", url.Values{"issue": {"1"}}); code != http.StatusBadGateway || m["state"] != "retry" {
		t.Fatalf("temporary failure: %d %v", code, m)
	}
	post("symuluj", url.Values{"fail": {"lost"}})
	if code, _ := post("wyslij", url.Values{"issue": {"1"}}); code != http.StatusBadGateway {
		t.Fatalf("lost answer: %d", code)
	}
	code, m := post("wyslij", url.Values{"issue": {"1"}})
	if code != http.StatusOK || m["ext_id"] != "SIM-0001" {
		t.Fatalf("push: %d %v", code, m)
	}
	post("wyslij", url.Values{"issue": {"1"}})
	if e.srv.sim.Created != 1 {
		t.Fatalf("duplicates at the provider: %d", e.srv.sim.Created)
	}
	if code, m := post("wyslij", url.Values{"issue": {"2"}}); code != http.StatusUnprocessableEntity || m["state"] != "fail" {
		t.Fatalf("a private issue: %d %v", code, m)
	}
	post("symuluj", url.Values{"ext_id": {"SIM-0001"}, "event_id": {"e1"}, "note": {"Serwis w piątek."}})
	for i := 0; i < 3; i++ {
		_, m := post("importuj", url.Values{})
		want := float64(0)
		if i == 0 {
			want = 1
		}
		if m["imported"] != want {
			t.Fatalf("import %d: %v", i, m)
		}
	}
	if _, page := tw.jan.get("/dom/sprawy/1"); strings.Count(page, "Serwis w piątek.") != 1 {
		t.Fatalf("the answer is not once on the page")
	}
	var st struct {
		Links     []struct{ Issue int }
		Simulator bool
	}
	tw.admin.getJSON("/dom/admin/integracja", &st)
	if !st.Simulator || len(st.Links) != 1 || st.Links[0].Issue != 1 {
		t.Fatalf("state: %+v", st)
	}
}
