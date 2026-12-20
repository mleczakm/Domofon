package push

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"crypto/hkdf"
)

// browser plays the receiving side: it has its own key pair and auth secret and decrypts like a user agent.
type browser struct {
	priv *ecdh.PrivateKey
	auth []byte
}

func newBrowser(t *testing.T) (*browser, Subscription) {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	return &browser{priv: k, auth: auth}, Subscription{P256dh: b64.EncodeToString(k.PublicKey().Bytes()), Auth: b64.EncodeToString(auth)}
}

// decrypt follows RFC 8291 section 3.4 and RFC 8188 on the receiving side.
func (b *browser) decrypt(t *testing.T, body []byte) []byte {
	t.Helper()
	if len(body) < 16+4+1+65+17 {
		t.Fatalf("body too short: %d", len(body))
	}
	salt, rs, idlen := body[:16], binary.BigEndian.Uint32(body[16:20]), int(body[20])
	if rs < 18 || idlen != 65 {
		t.Fatalf("header: rs=%d idlen=%d", rs, idlen)
	}
	asPub, ct := body[21:21+idlen], body[21+idlen:]
	as, err := ecdh.P256().NewPublicKey(asPub)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := b.priv.ECDH(as)
	if err != nil {
		t.Fatal(err)
	}
	info := append(append([]byte("WebPush: info\x00"), b.priv.PublicKey().Bytes()...), asPub...)
	ikm, _ := hkdf.Key(sha256.New, secret, b.auth, string(info), 32)
	cek, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if plain[len(plain)-1] != 0x02 {
		t.Fatalf("last record delimiter: %x", plain[len(plain)-1])
	}
	return plain[:len(plain)-1]
}

func TestEncryptedPayloadIsReadableOnlyByTheSubscriber(t *testing.T) {
	br, sub := newBrowser(t)
	body, err := Encrypt(sub, []byte(`{"title":"Domofon"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := br.decrypt(t, body); string(got) != `{"title":"Domofon"}` {
		t.Fatalf("payload: %s", got)
	}
	if strings.Contains(string(body), "Domofon") {
		t.Fatal("payload visible in the body")
	}
	// two messages never share a salt or an ephemeral key
	body2, _ := Encrypt(sub, []byte(`{"title":"Domofon"}`))
	if string(body[:16]) == string(body2[:16]) || string(body[21:86]) == string(body2[21:86]) {
		t.Fatal("salt or ephemeral key reused")
	}
	if _, err := Encrypt(sub, make([]byte, MaxPayload+1)); err == nil {
		t.Fatal("oversized payload accepted")
	}
	if _, err := Encrypt(Subscription{P256dh: "zly", Auth: sub.Auth}, []byte("x")); err == nil {
		t.Fatal("bad key accepted")
	}
	if _, err := Encrypt(Subscription{P256dh: sub.P256dh, Auth: "krotki"}, []byte("x")); err == nil {
		t.Fatal("bad auth secret accepted")
	}
}

func TestSendSignsWithVAPIDAndInterpretsTheAnswer(t *testing.T) {
	pub, priv, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Public: pub, Private: priv, Subject: "mailto:admin@example.com"}
	if err := cfg.Valid(); err != nil {
		t.Fatal(err)
	}
	br, sub := newBrowser(t)
	status := http.StatusCreated
	var got struct {
		auth, enc, ttl string
		body           []byte
	}
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.auth, got.enc, got.ttl = r.Header.Get("Authorization"), r.Header.Get("Content-Encoding"), r.Header.Get("TTL")
		got.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
	}))
	defer svc.Close()
	sub.Endpoint = svc.URL + "/push/abc"
	now := time.Date(2027, 3, 1, 10, 0, 0, 0, time.UTC)
	s := &Sender{Config: cfg, Now: func() time.Time { return now }}
	res, err := s.Send(context.Background(), sub, []byte("tajne? nie"), 24*time.Hour)
	if err != nil || res.Status != http.StatusCreated || res.Gone {
		t.Fatalf("send: %+v %v", res, err)
	}
	if got.enc != "aes128gcm" || got.ttl != "86400" || string(br.decrypt(t, got.body)) != "tajne? nie" {
		t.Fatalf("request: %+v", got)
	}
	// the Authorization header carries a JWT signed by the VAPID key, for the endpoint's origin
	if !strings.HasPrefix(got.auth, "vapid t=") || !strings.HasSuffix(got.auth, ", k="+pub) {
		t.Fatalf("authorization: %s", got.auth)
	}
	jwt := strings.TrimSuffix(strings.TrimPrefix(got.auth, "vapid t="), ", k="+pub)
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt: %s", jwt)
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	raw, _ := b64.DecodeString(parts[1])
	_ = json.Unmarshal(raw, &claims)
	if claims.Aud != svc.URL || claims.Sub != "mailto:admin@example.com" || claims.Exp != now.Add(12*time.Hour).Unix() {
		t.Fatalf("claims: %+v", claims)
	}
	sig, _ := b64.DecodeString(parts[2])
	pubBytes, _ := b64.DecodeString(pub)
	px, py := elliptic.Unmarshal(elliptic.P256(), pubBytes)
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(&ecdsa.PublicKey{Curve: elliptic.P256(), X: px, Y: py}, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("VAPID signature does not verify")
	}
	// 410 and 404 mean the subscription is gone; 500 is an error but not gone
	for code, gone := range map[int]bool{http.StatusGone: true, http.StatusNotFound: true, http.StatusInternalServerError: false, http.StatusBadRequest: false} {
		status = code
		res, err := s.Send(context.Background(), sub, []byte("x"), time.Hour)
		if err == nil || res.Gone != gone || res.Status != code {
			t.Errorf("%d: %+v %v", code, res, err)
		}
	}
	// only https endpoints (and loopback for tests) are used
	for _, ep := range []string{"http://push.example.com/x", "ftp://x/y", "https://", "://nie"} {
		sub.Endpoint = ep
		if _, err := s.Send(context.Background(), sub, []byte("x"), time.Hour); err == nil {
			t.Errorf("endpoint %q accepted", ep)
		}
	}
}

func TestConfigValidation(t *testing.T) {
	pub, priv, _ := GenerateKeys()
	pub2, _, _ := GenerateKeys()
	for name, c := range map[string]Config{
		"mismatch":   {Public: pub2, Private: priv, Subject: "mailto:a@b.pl"},
		"bad priv":   {Public: pub, Private: "x", Subject: "mailto:a@b.pl"},
		"no subject": {Public: pub, Private: priv},
		"http":       {Public: pub, Private: priv, Subject: "http://x"},
	} {
		if err := c.Valid(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := (Config{Public: pub, Private: priv, Subject: "https://domofon.mleczki.pl"}).Valid(); err != nil {
		t.Fatal(err)
	}
}
