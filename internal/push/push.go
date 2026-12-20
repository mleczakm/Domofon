// Package push sends Web Push messages (RFC 8030) with encrypted payloads (RFC 8291, aes128gcm)
// authenticated by VAPID (RFC 8292). It talks to whatever push service the browser gave in the
// subscription endpoint; nothing here knows about Domofon.
package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

var b64 = base64.RawURLEncoding

// Subscription is what a browser gives when a person agrees to notifications.
type Subscription struct {
	Endpoint string
	P256dh   string // the browser's public key, base64url, 65 bytes uncompressed
	Auth     string // the browser's auth secret, base64url, 16 bytes
}

// Config holds the VAPID identity of the application server.
type Config struct {
	Public  string // base64url, 65 bytes uncompressed P-256 point
	Private string // base64url, 32 bytes
	Subject string // mailto: or https: contact for the push service operators
}

// GenerateKeys makes a new VAPID key pair.
func GenerateKeys() (public, private string, err error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return b64.EncodeToString(k.PublicKey().Bytes()), b64.EncodeToString(k.Bytes()), nil
}

// Valid checks that the keys belong together.
func (c Config) Valid() error {
	priv, err := b64.DecodeString(c.Private)
	if err != nil {
		return errors.New("VAPID private key is not base64url")
	}
	k, err := ecdh.P256().NewPrivateKey(priv)
	if err != nil {
		return errors.New("VAPID private key is not a P-256 key")
	}
	if b64.EncodeToString(k.PublicKey().Bytes()) != c.Public {
		return errors.New("VAPID public key does not match the private key")
	}
	if u, err := url.Parse(c.Subject); err != nil || (u.Scheme != "mailto" && u.Scheme != "https") {
		return errors.New("VAPID subject must be a mailto: or https: address")
	}
	return nil
}

// Result of one delivery attempt.
type Result struct {
	Status int
	// Gone is true when the push service says the subscription no longer exists (404, 410): it is to be deleted.
	Gone bool
}

// Sender delivers messages.
type Sender struct {
	Config Config
	Client *http.Client
	Now    func() time.Time
}

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Send encrypts the payload for the subscription and posts it to the push service.
func (s *Sender) Send(ctx context.Context, sub Subscription, payload []byte, ttl time.Duration) (Result, error) {
	u, err := url.Parse(sub.Endpoint)
	if err != nil || u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) || u.Host == "" {
		return Result{}, errors.New("invalid push endpoint")
	}
	body, err := Encrypt(sub, payload)
	if err != nil {
		return Result{}, err
	}
	jwt, err := s.vapidJWT(u)
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", strconv.Itoa(int(ttl.Seconds())))
	req.Header.Set("Urgency", "normal")
	req.Header.Set("Authorization", "vapid t="+jwt+", k="+s.Config.Public)
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	r := Result{Status: resp.StatusCode, Gone: resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return r, fmt.Errorf("push service answered %d", resp.StatusCode)
	}
	return r, nil
}

func isLoopback(host string) bool { return host == "127.0.0.1" || host == "localhost" || host == "::1" }

func (s *Sender) vapidJWT(endpoint *url.URL) (string, error) {
	priv, err := b64.DecodeString(s.Config.Private)
	if err != nil {
		return "", err
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), priv)
	if err != nil {
		return "", err
	}
	header, _ := json.Marshal(map[string]string{"typ": "JWT", "alg": "ES256"})
	claims, _ := json.Marshal(map[string]any{"aud": endpoint.Scheme + "://" + endpoint.Host, "exp": s.now().Add(12 * time.Hour).Unix(), "sub": s.Config.Subject})
	signing := b64.EncodeToString(header) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	r, sg, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sg.FillBytes(sig[32:])
	return signing + "." + b64.EncodeToString(sig), nil
}

// MaxPayload is the largest plain payload that fits in one record (RFC 8291 allows 4096 octets of record,
// minus the header, the delimiter and the tag).
const MaxPayload = 3993

// Encrypt produces the body of a Web Push request (RFC 8291, aes128gcm, one record).
func Encrypt(sub Subscription, payload []byte) ([]byte, error) {
	if len(payload) > MaxPayload {
		return nil, errors.New("push payload too large")
	}
	uaPub, err := b64.DecodeString(sub.P256dh)
	if err != nil {
		return nil, errors.New("invalid p256dh")
	}
	auth, err := b64.DecodeString(sub.Auth)
	if err != nil || len(auth) != 16 {
		return nil, errors.New("invalid auth secret")
	}
	curve := ecdh.P256()
	uaKey, err := curve.NewPublicKey(uaPub)
	if err != nil {
		return nil, errors.New("invalid p256dh key")
	}
	asKey, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	secret, err := asKey.ECDH(uaKey)
	if err != nil {
		return nil, err
	}
	asPub := asKey.PublicKey().Bytes()
	keyInfo := append(append([]byte("WebPush: info\x00"), uaPub...), asPub...)
	ikm, err := hkdf.Key(sha256.New, secret, auth, string(keyInfo), 32)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain := append(append([]byte{}, payload...), 0x02) // last record
	var out bytes.Buffer
	out.Write(salt)
	_ = binary.Write(&out, binary.BigEndian, uint32(4096))
	out.WriteByte(byte(len(asPub)))
	out.Write(asPub)
	out.Write(gcm.Seal(nil, nonce, plain, nil))
	return out.Bytes(), nil
}
