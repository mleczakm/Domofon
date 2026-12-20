package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

type inviteReply struct {
	ID        int64
	URL, Code string
}

func (tw town) invite(form url.Values) inviteReply {
	tw.e.t.Helper()
	var r inviteReply
	if code := tw.admin.postJSON("/"+tw.slug+"/admin/zaproszenia", form, &r); code != http.StatusCreated {
		tw.e.t.Fatalf("invite: %d", code)
	}
	return r
}

// registerWith signs up with an invitation code and confirms the address; it returns the membership.
func (e *env) registerWith(slug, email, unit, invite string) (store.Membership, int) {
	e.t.Helper()
	e.srv.limiter = newLimiter()
	b := e.browser()
	form := url.Values{"email": {email}, "first_name": {"Nowy"}, "last_name": {"Lokator"}, "unit": {unit}, "role": {"resident"}, "password": {"bardzo-dlugie-haslo"}, "consent": {"1"}}
	if invite != "" {
		form.Set("invite", invite)
	}
	code, body := b.post("/"+slug+"/rejestracja", form)
	if code != http.StatusOK {
		return store.Membership{}, code
	}
	m := linkRe.FindStringSubmatch(e.lastMailTo(email).Body)
	if m == nil {
		e.t.Fatalf("no verification link: %s", body)
	}
	if code, _ := b.get(m[1]); code != http.StatusOK {
		e.t.Fatalf("verify: %d", code)
	}
	ctx := context.Background()
	tn, _ := e.st.TenantBySlug(ctx, slug)
	u, err := e.st.UserByEmail(ctx, email)
	if err != nil {
		e.t.Fatal(err)
	}
	mem, err := e.st.Membership(ctx, tn.ID, u.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return mem, http.StatusOK
}

func TestInvitationLifecycleAndCodeIsOnlyHashed(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	other := e.town("inna", "zarzadca@administrator24.pl", "", "admin@inna.example.com")
	ctx := context.Background()

	// only an administrator creates invitations
	if code, _ := tw.jan.post("/dom/admin/zaproszenia", url.Values{}); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("a resident created an invitation: %d", code)
	}
	for name, form := range map[string]url.Values{
		"bad ttl":   {"ttl_days": {"91"}},
		"zero ttl":  {"ttl_days": {"0"}},
		"bad uses":  {"max_uses": {"501"}},
		"bad email": {"email": {"nie-adres"}},
		"send only": {"send": {"1"}},
	} {
		if code := tw.admin.postJSON("/dom/admin/zaproszenia", form, nil); code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", name, code)
		}
	}
	general := tw.invite(url.Values{"note": {"plakat na klatce"}})
	if len(general.Code) != 20 || !strings.HasSuffix(general.URL, "/dom/dolacz/"+general.Code) {
		t.Fatalf("invitation: %+v", general)
	}
	var stored int
	if err := e.st.DB.QueryRow(`SELECT COUNT(*) FROM invitations WHERE code_hash = ? OR note LIKE ?`, general.Code, "%"+general.Code+"%").Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("the code itself is stored: %d %v", stored, err)
	}
	var list struct{ Invitations []inviteJSON }
	if code := tw.admin.getJSON("/dom/admin/zaproszenia", &list); code != http.StatusOK || len(list.Invitations) != 1 ||
		list.Invitations[0].State != "active" || list.Invitations[0].MaxUses != store.InviteGenericUses || list.Invitations[0].Targeted {
		t.Fatalf("list: %d %+v", code, list)
	}
	if strings.Contains(mustJSON(list), general.Code) {
		t.Fatal("the list shows the code")
	}

	// the link: valid leads to registration, anything else is the same 410
	nf := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string) (int, string) {
		resp, err := nf.Get(e.ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Location")
	}
	if code, loc := get("/dom/dolacz/" + general.Code); code != http.StatusSeeOther || loc != "/dom/rejestracja?zaproszenie="+general.Code {
		t.Fatalf("join: %d %s", code, loc)
	}
	if code, _ := get("/dom/dolacz/" + strings.ToUpper(general.Code)); code != http.StatusSeeOther {
		t.Fatalf("a code typed in capitals: %d", code)
	}
	for _, c := range []string{"zzzzzzzzzzzzzzzzzzzz", "krotki", general.Code[:19]} {
		if code, _ := get("/dom/dolacz/" + c); code != http.StatusGone {
			t.Errorf("code %q: %d", c, code)
		}
	}
	if code, _ := get("/inna/dolacz/" + general.Code); code != http.StatusGone {
		t.Fatalf("a code of another community works: %d", code)
	}
	_ = other

	// a general code gives no rights: the member waits for the administrator
	m, code := e.registerWith("dom", "nowa@example.com", "30", general.Code)
	if code != http.StatusOK || m.Status != "pending" {
		t.Fatalf("general invitation: %d %+v", code, m)
	}
	if n := invUses(t, e, general.ID); n != 1 {
		t.Fatalf("uses: %d", n)
	}
	// a made-up code is a field error and no account is created
	if _, code := e.registerWith("dom", "falszywa@example.com", "31", "aaaaaaaaaaaaaaaaaaaa"); code != http.StatusUnprocessableEntity {
		t.Fatalf("made-up code: %d", code)
	}
	if _, err := e.st.UserByEmail(ctx, "falszywa@example.com"); err == nil {
		t.Fatal("an account was created with a made-up code")
	}

	// revoking needs confirmation; the link stops working, the member who came keeps the place
	var conf struct{ Error string }
	if code := tw.admin.postJSON("/dom/admin/zaproszenia/1/uniewaznij", url.Values{}, &conf); code != http.StatusConflict || conf.Error != "confirm_required" {
		t.Fatalf("revoke without confirm: %d %+v", code, conf)
	}
	if code := tw.admin.postJSON("/dom/admin/zaproszenia/1/uniewaznij", url.Values{"confirm": {"1"}}, nil); code != http.StatusOK {
		t.Fatalf("revoke: %d", code)
	}
	if code, _ := get("/dom/dolacz/" + general.Code); code != http.StatusGone {
		t.Fatalf("revoked link: %d", code)
	}
	if _, code := e.registerWith("dom", "spoznione@example.com", "32", general.Code); code != http.StatusUnprocessableEntity {
		t.Fatalf("registration with a revoked code: %d", code)
	}
	if mem, _ := e.st.Membership(ctx, tw.tenant.ID, mustUser(t, e, "nowa@example.com").ID); mem.Status != "pending" {
		t.Fatalf("member after revocation: %+v", mem)
	}
	page, _ := e.st.AdminLog(ctx, tw.tenant.ID, store.AdminLogFilter{PerPage: 50})
	var seen = map[string]bool{}
	for _, r := range page.Rows {
		seen[r.Action] = true
	}
	if !seen[store.ActInvite] || !seen[store.ActInviteRevoke] {
		t.Fatalf("the change log misses the invitation: %v", seen)
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func invUses(t *testing.T, e *env, id int64) int {
	t.Helper()
	var n int
	if err := e.st.DB.QueryRow(`SELECT uses FROM invitations WHERE id = ?`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTargetedInvitationApprovesOnlyAVerifiedMatchingAddress(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")

	// right address and flat: approved once the address is confirmed
	inv := tw.invite(url.Values{"email": {"anna@example.com"}, "unit": {"40"}})
	if m, code := e.registerWith("dom", "Anna@Example.com", "40", inv.Code); code != http.StatusOK || m.Status != "approved" {
		t.Fatalf("matching: %d %+v", code, m)
	}
	// the single use is gone
	if _, code := e.registerWith("dom", "druga@example.com", "40", inv.Code); code != http.StatusUnprocessableEntity {
		t.Fatalf("second use: %d", code)
	}
	// another address with the same code: pending, not approved
	inv2 := tw.invite(url.Values{"email": {"ewa@example.com"}, "unit": {"41"}, "max_uses": {"3"}})
	if m, code := e.registerWith("dom", "ktos-inny@example.com", "41", inv2.Code); code != http.StatusOK || m.Status != "pending" {
		t.Fatalf("other address: %d %+v", code, m)
	}
	// right address, other flat: pending
	if m, code := e.registerWith("dom", "ewa@example.com", "99", inv2.Code); code != http.StatusOK || m.Status != "pending" {
		t.Fatalf("other flat: %d %+v", code, m)
	}
	// an invitation without a flat accepts any flat for the right address
	inv3 := tw.invite(url.Values{"email": {"basia@example.com"}})
	if m, code := e.registerWith("dom", "basia@example.com", "77", inv3.Code); code != http.StatusOK || m.Status != "approved" {
		t.Fatalf("no flat in the invitation: %d %+v", code, m)
	}
	// not verified yet: the membership stays pending (register without clicking the link)
	inv4 := tw.invite(url.Values{"email": {"celina@example.com"}})
	e.srv.limiter = newLimiter()
	b := e.browser()
	if code, _ := b.post("/dom/rejestracja", url.Values{"email": {"celina@example.com"}, "first_name": {"C"}, "last_name": {"L"}, "unit": {"50"}, "role": {"resident"},
		"password": {"bardzo-dlugie-haslo"}, "consent": {"1"}, "invite": {inv4.Code}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if mem, _ := e.st.Membership(context.Background(), tw.tenant.ID, mustUser(t, e, "celina@example.com").ID); mem.Status != "pending" {
		t.Fatalf("approved before the address was confirmed: %+v", mem)
	}
}

func TestInvitationExpiresAndCreatingSendsMail(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	now := time.Now()
	inv := tw.invite(url.Values{"email": {"adresat@example.com"}, "ttl_days": {"2"}, "send": {"1"}})
	m := e.lastMailTo("adresat@example.com")
	if !strings.Contains(m.Body, inv.URL) || m.Priority != store.PrioAccount {
		t.Fatalf("invitation mail: %+v", m)
	}
	e.st.Now = func() time.Time { return now.Add(3 * 24 * time.Hour) }
	defer func() { e.st.Now = nil }()
	if _, code := e.registerWith("dom", "adresat@example.com", "10", inv.Code); code != http.StatusUnprocessableEntity {
		t.Fatalf("expired: %d", code)
	}
	var list struct{ Invitations []inviteJSON }
	tw.admin.getJSON("/dom/admin/zaproszenia", &list)
	if list.Invitations[0].State != "expired" {
		t.Fatalf("state: %+v", list.Invitations[0])
	}
}

func TestUnitsImportPreviewConfirmAndRemovalWithMembers(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	ctx := context.Background()
	if err := e.st.SetUnits(ctx, tw.tenant.ID, []string{"12", "15", "99"}); err != nil {
		t.Fatal(err)
	}
	type preview struct {
		Error   string
		Preview store.ImportPreview
		Applied bool
		Removes int `json:"removes_with_members"`
	}
	imp := func(form url.Values) (int, preview) {
		var p preview
		return tw.admin.postJSON("/dom/admin/lokale/import", form, &p), p
	}
	list := "12;parter\n15\n 16 ;róg\n\n17\n17\nza-długi-numer-lokalu-123456\n;bez numeru\n"
	code, p := imp(url.Values{"list": {list}, "mode": {"replace"}})
	if code != http.StatusOK || p.Applied || len(p.Preview.Valid) != 4 || len(p.Preview.Errors) != 3 || p.Preview.CanApply {
		t.Fatalf("preview: %d %+v", code, p)
	}
	if p.Preview.Errors[0].Line != 6 || !strings.Contains(p.Preview.Errors[0].Reason, "Powtórzony") {
		t.Fatalf("errors: %+v", p.Preview.Errors)
	}
	if len(p.Preview.Add) != 2 || p.Preview.Unchanged != 2 || len(p.Preview.Remove) != 1 || p.Preview.Remove[0].Unit != "99" {
		t.Fatalf("diff: %+v", p.Preview)
	}
	// nothing changed by a preview
	if us, _ := e.st.Units(ctx, tw.tenant.ID); strings.Join(us, ",") != "12,15,99" {
		t.Fatalf("preview changed the list: %v", us)
	}
	// errors block the import unless the person decides to skip them
	if code, p := imp(url.Values{"list": {list}, "mode": {"replace"}, "confirm": {"1"}}); code != http.StatusUnprocessableEntity || p.Error != "errors_in_list" {
		t.Fatalf("confirm with errors: %d %+v", code, p)
	}
	// flat 99 has a member: removing it needs its own decision
	mu := mustUser(t, e, tw.email("jan"))
	_, _ = e.st.DB.Exec(`UPDATE memberships SET unit = '99' WHERE user_id = ? AND tenant_id = ?`, mu.ID, tw.tenant.ID)
	if code, p := imp(url.Values{"list": {list}, "mode": {"replace"}, "confirm": {"1"}, "skip_errors": {"1"}}); code != http.StatusConflict || p.Error != "remove_with_members_required" {
		t.Fatalf("removal with members: %d %+v", code, p)
	}
	if us, _ := e.st.Units(ctx, tw.tenant.ID); strings.Join(us, ",") != "12,15,99" {
		t.Fatalf("a refused import changed the list: %v", us)
	}
	if code, p := imp(url.Values{"list": {list}, "mode": {"replace"}, "confirm": {"1"}, "skip_errors": {"1"}, "remove_with_members": {"1"}}); code != http.StatusOK || !p.Applied {
		t.Fatalf("apply: %d %+v", code, p)
	}
	if us, _ := e.st.Units(ctx, tw.tenant.ID); strings.Join(us, ",") != "12,15,16,17" {
		t.Fatalf("list after import: %v", us)
	}
	// add mode keeps what is there and keeps descriptions
	if code, _ := imp(url.Values{"list": {"20\n12"}, "confirm": {"1"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	var info struct{ Units []store.UnitInfo }
	tw.admin.getJSON("/dom/admin/lokale", &info)
	var got []string
	for _, u := range info.Units {
		got = append(got, u.Unit+":"+u.Label)
	}
	if strings.Join(got, ",") != "12:parter,15:,16:róg,17:,20:" {
		t.Fatalf("units: %v", got)
	}
	// an empty list is refused, not applied as "remove everything"
	if code, p := imp(url.Values{"list": {"\n \n"}, "mode": {"replace"}, "confirm": {"1"}}); code != http.StatusUnprocessableEntity || p.Error != "empty_list" {
		t.Fatalf("empty: %d %+v", code, p)
	}
	if code, _ := tw.jan.post("/dom/admin/lokale/import", url.Values{"list": {"1"}}); code == http.StatusOK {
		t.Fatal("a resident imported units")
	}
	page, _ := e.st.AdminLog(ctx, tw.tenant.ID, store.AdminLogFilter{Action: store.ActUnitsImport, PerPage: 10})
	if len(page.Rows) != 2 {
		t.Fatalf("log rows: %d", len(page.Rows))
	}
}

func TestTenantChangeRejectsResidentsAndKeepsOwners(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	ctx := context.Background()
	// Jan lives in 12 as owner+resident ("both"); a tenant joins the same flat
	tenant, err := e.st.CreateUser(ctx, store.User{Email: "najemca@example.com", FirstName: "Nina", LastName: "Najemca", PasswordHash: "x"})
	if err != nil {
		t.Fatal(err)
	}
	_ = e.st.MarkVerified(ctx, tenant.ID)
	mem, _ := e.st.CreateMembership(ctx, tw.tenant.ID, tenant.ID, "12", "resident")
	if _, err := e.st.DecideMember(ctx, tw.tenant.ID, mem.ID, store.User{}, "approved", ""); err != nil {
		t.Fatal(err)
	}
	tw.newIssue(tenant2browser(e, tw, "najemca@example.com"), "Cieknący kran", "all", "1h")

	var imp struct {
		Error        string
		Token        string
		Leaving      []memberImpactJSON
		Staying      []memberImpactJSON
		Consequences []string
		Removed      int
		Kept         int
		InvitationID int64 `json:"invitation_id"`
	}
	if code := tw.admin.postJSON("/dom/admin/lokale/12/najemca", url.Values{"invite_email": {"nowy@example.com"}}, &imp); code != http.StatusConflict || imp.Error != "confirm_required" {
		t.Fatalf("preview: %d %+v", code, imp)
	}
	if len(imp.Leaving) != 1 || imp.Leaving[0].Name != "Nina Najemca" || len(imp.Staying) != 1 || imp.Staying[0].Name != "Jan Test" && !strings.HasPrefix(imp.Staying[0].Name, "Jan") {
		t.Fatalf("impact: %+v", imp)
	}
	if m, _ := e.st.Membership(ctx, tw.tenant.ID, tenant.ID); m.Status != "approved" {
		t.Fatal("preview changed the membership")
	}
	// a confirmation without the token of the preview, or after the list changed, is refused
	token := imp.Token
	if token == "" {
		t.Fatal("no token in the preview")
	}
	var stale struct{ Error string }
	if code := tw.admin.postJSON("/dom/admin/lokale/12/najemca", url.Values{"confirm": {"1"}, "invite_email": {"nowy@example.com"}}, &stale); code != http.StatusConflict || stale.Error != "preview_changed" {
		t.Fatalf("no token: %d %+v", code, stale)
	}
	later, _ := e.st.CreateUser(ctx, store.User{Email: "pozniej@example.com", FirstName: "Pola", LastName: "Później", PasswordHash: "x"})
	lm, _ := e.st.CreateMembership(ctx, tw.tenant.ID, later.ID, "12", "resident")
	if _, err := e.st.DecideMember(ctx, tw.tenant.ID, lm.ID, store.User{}, "approved", ""); err != nil {
		t.Fatal(err)
	}
	if code := tw.admin.postJSON("/dom/admin/lokale/12/najemca", url.Values{"confirm": {"1"}, "token": {token}, "invite_email": {"nowy@example.com"}}, &stale); code != http.StatusConflict || stale.Error != "preview_changed" {
		t.Fatalf("stale token: %d %+v", code, stale)
	}
	if m, _ := e.st.Membership(ctx, tw.tenant.ID, later.ID); m.Status != "approved" {
		t.Fatal("a stale confirmation removed somebody")
	}
	if _, err := e.st.DB.Exec(`DELETE FROM memberships WHERE id = ?`, lm.ID); err != nil {
		t.Fatal(err)
	}
	if code := tw.admin.postJSON("/dom/admin/lokale/12/najemca", url.Values{"confirm": {"1"}, "token": {token}, "invite_email": {"nowy@example.com"}}, &imp); code != http.StatusOK || imp.Removed != 1 || imp.Kept != 1 || imp.InvitationID == 0 {
		t.Fatalf("apply: %d %+v", code, imp)
	}
	if m, _ := e.st.Membership(ctx, tw.tenant.ID, tenant.ID); m.Status != "rejected" || m.RejectReason != store.ReasonTenantChanged {
		t.Fatalf("tenant: %+v", m)
	}
	if m, _ := e.st.Membership(ctx, tw.tenant.ID, mustUser(t, e, tw.janEmail).ID); m.Status != "approved" {
		t.Fatalf("the owner lost access: %+v", m)
	}
	// the issue of the former tenant stays in history
	if i := tw.issue(1); i.Title != "Cieknący kran" {
		t.Fatalf("issue: %+v", i)
	}
	if m := e.lastMailTo("nowy@example.com"); !strings.Contains(m.Subject, "Zaproszenie") {
		t.Fatalf("invitation mail: %+v", m)
	}
	var list struct{ Invitations []inviteJSON }
	tw.admin.getJSON("/dom/admin/zaproszenia", &list)
	if len(list.Invitations) != 1 || list.Invitations[0].Email != "nowy@example.com" || list.Invitations[0].Unit != "12" || !list.Invitations[0].Targeted {
		t.Fatalf("invitations: %+v", list)
	}
	if code := tw.admin.postJSON("/dom/admin/lokale/12/najemca", url.Values{"confirm": {"1"}, "token": {token}, "invite_email": {"zly"}}, nil); code != http.StatusUnprocessableEntity {
		t.Fatalf("bad e-mail: %d", code)
	}
	if err := e.st.SetUnits(ctx, tw.tenant.ID, []string{"12", "15"}); err != nil {
		t.Fatal(err)
	}
	if code := tw.admin.postJSON("/dom/admin/lokale/404/najemca", url.Values{"confirm": {"1"}}, nil); code != http.StatusNotFound {
		t.Fatalf("unknown flat: %d", code)
	}
}

// tenant2browser signs in as a user created directly in the store.
func tenant2browser(e *env, tw town, email string) *browser {
	e.t.Helper()
	ctx := context.Background()
	u, _ := e.st.UserByEmail(ctx, email)
	hash, _ := authHash("haslo-najemcy-123")
	_, _ = e.st.DB.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, hash, u.ID)
	b := e.browser()
	if code, body := b.post("/logowanie", url.Values{"email": {email}, "password": {"haslo-najemcy-123"}}); code != http.StatusOK {
		e.t.Fatalf("login: %d %s", code, body)
	}
	return b
}
