package web

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/mleczakm/domofon/internal/push"
	"github.com/mleczakm/domofon/internal/store"
)

var pb64 = base64.RawURLEncoding

// pushPhone is a browser that agreed to notifications; it decrypts what the fake push service receives.
type pushPhone struct {
	priv *ecdh.PrivateKey
	auth []byte
}

func newPhone(t *testing.T) *pushPhone {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a := make([]byte, 16)
	_, _ = rand.Read(a)
	return &pushPhone{priv: k, auth: a}
}

func (p *pushPhone) keys() (p256dh, auth string) {
	return pb64.EncodeToString(p.priv.PublicKey().Bytes()), pb64.EncodeToString(p.auth)
}

func (p *pushPhone) decrypt(t *testing.T, body []byte) map[string]string {
	t.Helper()
	salt, asPub, ct := body[:16], body[21:86], body[86:]
	as, err := ecdh.P256().NewPublicKey(asPub)
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := p.priv.ECDH(as)
	info := append(append([]byte("WebPush: info\x00"), p.priv.PublicKey().Bytes()...), asPub...)
	ikm, _ := hkdf.Key(sha256.New, secret, p.auth, string(info), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	blk, _ := aes.NewCipher(cek)
	g, _ := cipher.NewGCM(blk)
	plain, err := g.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(plain[:len(plain)-1], &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// pushService records the messages and answers with a chosen status.
type pushService struct {
	*httptest.Server
	mu     sync.Mutex
	bodies map[string][][]byte
	status int
}

func newPushService() *pushService {
	ps := &pushService{bodies: map[string][][]byte{}, status: http.StatusCreated}
	ps.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ps.mu.Lock()
		defer ps.mu.Unlock()
		ps.bodies[r.URL.Path] = append(ps.bodies[r.URL.Path], b)
		w.WriteHeader(ps.status)
	}))
	return ps
}

func (ps *pushService) got(path string) [][]byte {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.bodies[path]
}

func (ps *pushService) setStatus(code int) { ps.mu.Lock(); ps.status = code; ps.mu.Unlock() }

func enablePush(t *testing.T, e *env) {
	t.Helper()
	pub, priv, err := push.GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	e.srv.push = &push.Sender{Config: push.Config{Public: pub, Private: priv, Subject: "mailto:admin@example.com"}}
}

func TestPushIsOffByDefault(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	var k struct{ Enabled bool }
	if code := tw.jan.getJSON("/push/klucz", &k); code != http.StatusOK || k.Enabled {
		t.Fatalf("key: %d %+v", code, k)
	}
	if code, _ := tw.jan.post("/dom/push", url.Values{"endpoint": {"https://push.example/x"}}); code != http.StatusNotFound {
		t.Fatalf("register while off: %d", code)
	}
}

func TestPushRegistrationAndGenericPayloadForPrivateIssues(t *testing.T) {
	e := newEnv(t)
	enablePush(t, e)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	ctx := context.Background()
	svc := newPushService()
	defer svc.Close()

	var k struct {
		Enabled bool
		Key     string
	}
	if code := tw.jan.getJSON("/push/klucz", &k); code != http.StatusOK || !k.Enabled || k.Key != e.srv.push.Config.Public {
		t.Fatalf("key: %d %+v", code, k)
	}
	phone := newPhone(t)
	p256, auth := phone.keys()
	// validation: https only, real keys
	if code, _ := tw.jan.post("/dom/push", url.Values{"endpoint": {"http://push.example/x"}, "p256dh": {p256}, "auth": {auth}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("http endpoint: %d", code)
	}
	if code, _ := tw.jan.post("/dom/push", url.Values{"endpoint": {"https://push.example/x"}, "p256dh": {"zly"}, "auth": {auth}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("bad key: %d", code)
	}
	if code, _ := tw.jan.post("/dom/push", url.Values{"endpoint": {"https://push.example/jan"}, "p256dh": {p256}, "auth": {auth}}); code != http.StatusCreated {
		t.Fatalf("register: %d", code)
	}
	var list struct{ Devices []pushDeviceJSON }
	if code := tw.jan.getJSON("/dom/push", &list); code != http.StatusOK || len(list.Devices) != 1 || !list.Devices[0].Active {
		t.Fatalf("list: %d %+v", code, list)
	}
	// the endpoint of the fake service is plain http on loopback: register straight in the store
	jan := mustUser(t, e, tw.janEmail)
	if _, err := e.st.SavePush(ctx, jan.ID, svc.URL+"/jan", p256, auth, "Mozilla/5.0 (Android 14) Chrome"); err != nil {
		t.Fatal(err)
	}
	// somebody else's device list is not visible
	var other struct{ Devices []pushDeviceJSON }
	tw.marta.getJSON("/dom/push", &other)
	if len(other.Devices) != 0 {
		t.Fatal("devices of another account listed")
	}

	// a private issue of Jan, answered by the manager: the push must not carry the title
	tw.newIssue(tw.jan, "Wilgoć w piwnicy lokalu 12", "private", "now")
	e.flush()
	e.managerReply("Re: [Dom #1] Wilgoć w piwnicy lokalu 12", "Przyjedziemy we wtorek.", "p1")
	e.srv.ProcessJobs(ctx)
	msgs := svc.got("/jan")
	if len(msgs) == 0 {
		t.Fatal("no push messages")
	}
	for _, raw := range msgs {
		m := phone.decrypt(t, raw)
		if strings.Contains(m["body"], "Wilgoć") || strings.Contains(m["body"], "#1") || strings.Contains(m["title"], "Wilgoć") {
			t.Fatalf("private issue leaked into the push: %v", m)
		}
		if m["url"] != "/dom/sprawy/1" || m["body"] == "" {
			t.Fatalf("payload: %v", m)
		}
	}

	// a public issue shows its number and title
	before := len(svc.got("/jan"))
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	tw.piotr.post("/dom/sprawy/2/wpisy", url.Values{"kind": {"comment"}, "body": {"U mnie też."}})
	e.srv.ProcessJobs(ctx)
	msgs = svc.got("/jan")
	if len(msgs) <= before {
		t.Fatalf("push messages: %d", len(msgs))
	}
	if m := phone.decrypt(t, msgs[len(msgs)-1]); !strings.Contains(m["body"], "#2") || !strings.Contains(m["body"], "Brama garażowa") {
		t.Fatalf("public push: %v", m)
	}

	// running the jobs again sends nothing twice
	n := len(svc.got("/jan"))
	e.srv.ProcessJobs(ctx)
	if len(svc.got("/jan")) != n {
		t.Fatal("push repeated")
	}

	// removal by the owner only
	if code, _ := tw.marta.post("/dom/push/usun", url.Values{"endpoint": {svc.URL + "/jan"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if devs, _ := e.st.PushDevices(ctx, jan.ID); len(devs) != 2 {
		t.Fatalf("a stranger removed a device: %d", len(devs))
	}
	if code, _ := tw.jan.post("/dom/push/usun", url.Values{"endpoint": {svc.URL + "/jan"}}); code != http.StatusOK {
		t.Fatal(code)
	}
	if devs, _ := e.st.PushDevices(ctx, jan.ID); len(devs) != 1 {
		t.Fatalf("devices after removal: %d", len(devs))
	}
}

func TestPushGoneRemovesDeviceAndRepeatedFailuresSwitchItOff(t *testing.T) {
	e := newEnv(t)
	enablePush(t, e)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	ctx := context.Background()
	svc := newPushService()
	defer svc.Close()
	phone := newPhone(t)
	p256, auth := phone.keys()
	marta := mustUser(t, e, tw.janEmail) // the author of the issue is told about every comment
	if _, err := e.st.SavePush(ctx, marta.ID, svc.URL+"/m", p256, auth, "Firefox"); err != nil {
		t.Fatal(err)
	}
	tw.newIssue(tw.jan, "Winda", "all", "1h")
	e.srv.ProcessJobs(ctx)
	svc.mu.Lock()
	svc.bodies = map[string][][]byte{}
	svc.mu.Unlock()

	comment := func(i int) {
		tw.piotr.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"comment"}, "body": {"Komentarz " + strings.Repeat("x", i+1)}})
		e.srv.ProcessJobs(ctx)
	}
	svc.setStatus(http.StatusInternalServerError)
	for i := 0; i < store.MaxPushFailures; i++ {
		comment(i)
	}
	devs, _ := e.st.PushDevices(ctx, marta.ID)
	if len(devs) != 1 || devs[0].Active() || devs[0].FailCount != store.MaxPushFailures {
		t.Fatalf("after failures: %+v", devs)
	}
	before := len(svc.got("/m"))
	comment(9)
	if len(svc.got("/m")) != before {
		t.Fatal("a switched-off device still gets messages")
	}
	// registering the same endpoint again switches it back on, then 410 deletes it
	if _, err := e.st.SavePush(ctx, marta.ID, svc.URL+"/m", p256, auth, "Firefox"); err != nil {
		t.Fatal(err)
	}
	svc.setStatus(http.StatusGone)
	comment(10)
	if devs, _ := e.st.PushDevices(ctx, marta.ID); len(devs) != 0 {
		t.Fatalf("gone device kept: %+v", devs)
	}
}

func TestPushNotSentWhenAccessIsWithdrawn(t *testing.T) {
	e := newEnv(t)
	enablePush(t, e)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	ctx := context.Background()
	svc := newPushService()
	defer svc.Close()
	phone := newPhone(t)
	p256, auth := phone.keys()
	piotr := mustUser(t, e, tw.janEmail)
	_, _ = e.st.SavePush(ctx, piotr.ID, svc.URL+"/p", p256, auth, "Chrome")
	tw.newIssue(tw.jan, "Winda", "all", "1h")
	tw.marta.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"comment"}, "body": {"Komentarz Marty."}})
	var queued int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = 'push'`).Scan(&queued)
	if queued == 0 {
		t.Fatal("no push job was queued")
	}
	// access is withdrawn before the job runs
	mem, _ := e.st.Membership(ctx, tw.tenant.ID, piotr.ID)
	if _, err := e.st.DecideMember(ctx, tw.tenant.ID, mem.ID, store.User{}, "blocked", ""); err != nil {
		t.Fatal(err)
	}
	e.srv.ProcessJobs(ctx)
	if n := len(svc.got("/p")); n != 0 {
		t.Fatalf("a blocked member got %d push messages", n)
	}
}

func TestLogoutRemovesTheDevice(t *testing.T) {
	e := newEnv(t)
	enablePush(t, e)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	ctx := context.Background()
	phone := newPhone(t)
	p256, auth := phone.keys()
	jan := mustUser(t, e, tw.janEmail)
	_, _ = e.st.SavePush(ctx, jan.ID, "https://push.example/jan", p256, auth, "Chrome")
	tw.jan.post("/wyloguj", url.Values{"push_endpoint": {"https://push.example/jan"}})
	if devs, _ := e.st.PushDevices(ctx, jan.ID); len(devs) != 0 {
		t.Fatalf("device survived logout: %+v", devs)
	}
}

func TestDeviceLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	u, err := e.st.CreateUser(ctx, store.User{Email: "a@example.com", FirstName: "Ala", LastName: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < store.MaxPushDevices; i++ {
		if _, err := e.st.SavePush(ctx, u.ID, "https://push.example/"+strings.Repeat("a", i+1), "k", "a", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.SavePush(ctx, u.ID, "https://push.example/ostatnie", "k", "a", ""); err != store.ErrTooManyDevices {
		t.Fatalf("limit: %v", err)
	}
}

func TestWebPushNeedsValidKeysAndServiceWorkerIsUIOwned(t *testing.T) {
	e := newEnv(t)
	cfg := e.srv.Cfg
	cfg.WebPush = true
	if _, err := New(cfg, e.st, e.srv.Log); err == nil {
		t.Fatal("Web Push started without VAPID keys")
	}
	pub, priv, _ := push.GenerateKeys()
	cfg.VAPIDPublic, cfg.VAPIDPrivate, cfg.VAPIDSubject = pub, priv, "mailto:admin@example.com"
	if _, err := New(cfg, e.st, e.srv.Log); err != nil {
		t.Fatal(err)
	}
	// static/sw.js is delivered by the UI; until then the route answers 404 and nothing can register
	resp, err := http.Get(e.ts.URL + "/sw.js")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound && resp.Header.Get("Service-Worker-Allowed") != "/" {
		t.Fatalf("sw.js: %d %v", resp.StatusCode, resp.Header)
	}
}
