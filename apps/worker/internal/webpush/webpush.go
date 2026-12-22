// Package webpush sends notifications to browsers and installed Vintrack apps
// through the Web Push protocol (RFC 8030) with VAPID authentication
// (RFC 8292) and aes128gcm message encryption (RFC 8291).
package webpush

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
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"vintrack-worker/internal/httpclient"
	"vintrack-worker/internal/publicurl"
)

const (
	recordSize = 4096
	// Push services accept at least 4096 bytes of encrypted payload. Staying
	// well below leaves room for the 86-byte header, padding delimiter and tag.
	MaxPayloadBytes = 3000
	jwtLifetime     = 12 * time.Hour
)

// VAPID holds the application server key pair used to authenticate pushes.
type VAPID struct {
	private   *ecdsa.PrivateKey
	publicKey string
	subject   string
}

// PublicKey is the base64url, uncompressed P-256 point browsers subscribe with.
func (v *VAPID) PublicKey() string { return v.publicKey }

var (
	defaultOnce  sync.Once
	defaultVAPID *VAPID
	defaultErr   error
)

// Default loads the VAPID configuration from the environment once. It returns
// nil without an error when push is not configured.
func Default() (*VAPID, error) {
	defaultOnce.Do(func() {
		privateKey := strings.TrimSpace(os.Getenv("VAPID_PRIVATE_KEY"))
		if privateKey == "" {
			return
		}
		subject := strings.TrimSpace(os.Getenv("VAPID_SUBJECT"))
		if subject == "" {
			subject = defaultSubject(publicurl.Resolve().Origin)
		}
		defaultVAPID, defaultErr = ParseVAPID(privateKey, strings.TrimSpace(os.Getenv("VAPID_PUBLIC_KEY")), subject)
	})
	return defaultVAPID, defaultErr
}

// projectURL is the contact push services see when the instance has no HTTPS
// origin yet, such as a local development stack.
const projectURL = "https://github.com/JakobAIOdev/Vintrack-Vinted-Monitor"

func defaultSubject(origin string) string {
	if strings.HasPrefix(origin, "https://") {
		return origin
	}
	return projectURL
}

// ParseVAPID validates a base64url private key and, when given, checks that
// the public key belongs to it.
func ParseVAPID(privateKey string, expectedPublicKey string, subject string) (*VAPID, error) {
	raw, err := decodeBase64URL(privateKey)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("VAPID_PRIVATE_KEY must be a base64url-encoded 32-byte P-256 key")
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, errors.New("VAPID_PRIVATE_KEY is not a valid P-256 key")
	}
	publicBytes, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, errors.New("VAPID_PRIVATE_KEY is not a valid P-256 key")
	}
	publicKey := base64.RawURLEncoding.EncodeToString(publicBytes)
	if expectedPublicKey != "" && strings.TrimRight(expectedPublicKey, "=") != publicKey {
		return nil, errors.New("VAPID_PUBLIC_KEY does not match VAPID_PRIVATE_KEY")
	}
	if !strings.HasPrefix(subject, "https://") && !strings.HasPrefix(subject, "mailto:") {
		return nil, errors.New("VAPID_SUBJECT must be an https: URL or mailto: address; set AUTH_URL or VAPID_SUBJECT")
	}
	return &VAPID{private: key, publicKey: publicKey, subject: subject}, nil
}

// Subscription is one browser's push endpoint and its encryption keys.
type Subscription struct {
	ID       int64
	Endpoint string
	P256dh   string
	Auth     string
}

// AllowedEndpoint reports whether an endpoint belongs to a known browser push
// service. The endpoint comes from the member's browser, so anything else
// could point the worker at internal hosts.
func AllowedEndpoint(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil {
		return false
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	switch {
	case host == "fcm.googleapis.com",
		host == "updates.push.services.mozilla.com",
		host == "push.apple.com" || strings.HasSuffix(host, ".push.apple.com"),
		strings.HasSuffix(host, ".notify.windows.com"):
		return true
	}
	return false
}

// Result is the outcome of one push to one device.
type Result struct {
	Success    bool
	Gone       bool
	Retryable  bool
	RetryAfter time.Duration
	Status     int
	Detail     string
}

var client = httpclient.New(6 * time.Second)

// Send encrypts payload for the subscription and posts it to its push service.
func Send(ctx context.Context, vapid *VAPID, subscription Subscription, payload []byte, ttl time.Duration, urgency string) Result {
	if !AllowedEndpoint(subscription.Endpoint) {
		return Result{Gone: true, Detail: "push endpoint is not an allowed push service"}
	}
	if len(payload) > MaxPayloadBytes {
		return Result{Detail: "push payload is too large"}
	}
	body, err := Encrypt(payload, subscription.P256dh, subscription.Auth)
	if err != nil {
		// Keys that cannot be used now never become usable.
		return Result{Gone: true, Detail: "push subscription keys are invalid"}
	}
	authorization, err := vapid.authorization(subscription.Endpoint, time.Now())
	if err != nil {
		return Result{Detail: "push authorization could not be signed"}
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, subscription.Endpoint, bytes.NewReader(body))
	if err != nil {
		return Result{Gone: true, Detail: "push endpoint is invalid"}
	}
	seconds := int(ttl.Seconds())
	if seconds < 0 {
		seconds = 0
	}
	request.Header.Set("TTL", strconv.Itoa(seconds))
	request.Header.Set("Content-Encoding", "aes128gcm")
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("Authorization", authorization)
	if urgency != "" {
		request.Header.Set("Urgency", urgency)
	}

	response, err := client.Do(request)
	if err != nil {
		detail := "push request failed"
		if errors.Is(err, context.DeadlineExceeded) {
			detail = "push request timed out"
		}
		return Result{Retryable: true, Detail: detail}
	}
	defer httpclient.DrainAndClose(response.Body)
	return classify(response)
}

func classify(response *http.Response) Result {
	status := response.StatusCode
	switch {
	case status >= 200 && status < 300:
		return Result{Success: true, Status: status}
	case status == http.StatusNotFound || status == http.StatusGone:
		return Result{Gone: true, Status: status, Detail: fmt.Sprintf("push subscription expired (HTTP %d)", status)}
	case status == http.StatusTooManyRequests:
		return Result{Retryable: true, Status: status, RetryAfter: retryAfter(response.Header.Get("Retry-After")), Detail: "push service rate limited"}
	case status >= 500:
		return Result{Retryable: true, Status: status, RetryAfter: retryAfter(response.Header.Get("Retry-After")), Detail: fmt.Sprintf("push service error (HTTP %d)", status)}
	}
	detail := fmt.Sprintf("push service rejected the message (HTTP %d)", status)
	if reason := providerReason(response.Body); reason != "" {
		detail += ": " + reason
	}
	return Result{Status: status, Detail: detail}
}

// providerReason reads the short reason code Apple and others return, such
// as BadJwtToken. It never echoes arbitrary body text.
func providerReason(body io.Reader) string {
	var parsed struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 1024)).Decode(&parsed); err != nil {
		return ""
	}
	reason := parsed.Reason
	if len(reason) > 64 {
		return ""
	}
	for _, r := range reason {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return ""
		}
	}
	return reason
}

func retryAfter(value string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || seconds <= 0 {
		return 0
	}
	if seconds > 300 {
		seconds = 300
	}
	return time.Duration(seconds) * time.Second
}

func (v *VAPID) authorization(endpoint string, now time.Time) (string, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, err := json.Marshal(map[string]any{
		"aud": parsed.Scheme + "://" + parsed.Host,
		"exp": now.Add(jwtLifetime).Unix(),
		"sub": v.subject,
	})
	if err != nil {
		return "", err
	}
	signingInput := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, v.private, digest[:])
	if err != nil {
		return "", err
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	token := signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
	return "vapid t=" + token + ", k=" + v.publicKey, nil
}

// Encrypt produces an aes128gcm message body for a subscription's keys.
func Encrypt(plaintext []byte, userAgentPublicKey string, authSecret string) ([]byte, error) {
	uaPublic, err := decodeBase64URL(userAgentPublicKey)
	if err != nil {
		return nil, errors.New("invalid p256dh key")
	}
	auth, err := decodeBase64URL(authSecret)
	if err != nil || len(auth) != 16 {
		return nil, errors.New("invalid auth secret")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	asPrivate, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return encrypt(plaintext, uaPublic, auth, salt, asPrivate)
}

type derivedKeys struct {
	ikm   []byte
	cek   []byte
	nonce []byte
}

func deriveKeys(uaPublic []byte, auth []byte, salt []byte, asPrivate *ecdh.PrivateKey) (derivedKeys, error) {
	remote, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return derivedKeys{}, errors.New("invalid p256dh key")
	}
	sharedSecret, err := asPrivate.ECDH(remote)
	if err != nil {
		return derivedKeys{}, err
	}
	asPublic := asPrivate.PublicKey().Bytes()

	prkKey, err := hkdf.Extract(sha256.New, sharedSecret, auth)
	if err != nil {
		return derivedKeys{}, err
	}
	keyInfo := "WebPush: info\x00" + string(uaPublic) + string(asPublic)
	ikm, err := hkdf.Expand(sha256.New, prkKey, keyInfo, 32)
	if err != nil {
		return derivedKeys{}, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return derivedKeys{}, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return derivedKeys{}, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return derivedKeys{}, err
	}
	return derivedKeys{ikm: ikm, cek: cek, nonce: nonce}, nil
}

func encrypt(plaintext []byte, uaPublic []byte, auth []byte, salt []byte, asPrivate *ecdh.PrivateKey) ([]byte, error) {
	keys, err := deriveKeys(uaPublic, auth, salt, asPrivate)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(keys.cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// A single record: the plaintext followed by the 0x02 last-record delimiter.
	record := append(append([]byte{}, plaintext...), 0x02)
	if len(record)+gcm.Overhead() > recordSize {
		return nil, errors.New("push payload exceeds one record")
	}
	asPublic := asPrivate.PublicKey().Bytes()

	header := make([]byte, 0, 16+4+1+len(asPublic))
	header = append(header, salt...)
	header = binary.BigEndian.AppendUint32(header, recordSize)
	header = append(header, byte(len(asPublic)))
	header = append(header, asPublic...)
	return gcm.Seal(header, keys.nonce, record, nil), nil
}

func decodeBase64URL(value string) ([]byte, error) {
	value = strings.TrimRight(strings.TrimSpace(value), "=")
	value = strings.NewReplacer("+", "-", "/", "_").Replace(value)
	return base64.RawURLEncoding.DecodeString(value)
}
