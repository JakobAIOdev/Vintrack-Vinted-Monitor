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
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Inputs and intermediate values from RFC 8291, Appendix A.
const (
	rfcPlaintext = "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24"
	rfcASPublic  = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
	rfcASPrivate = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
	rfcUAPublic  = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	rfcUAPrivate = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	rfcSalt      = "DGv6ra1nlYgDCS1FRnbzlw"
	rfcAuth      = "BTBZMqHH6r4Tts7J_aSIgg"
	rfcIKM       = "S4lYMb_L0FxCeq0WhDx813KgSYqU26kOyzWUdsXYyrg"
	rfcCEK       = "oIhVW04MRdy2XN9CiKLxTg"
	rfcNonce     = "4h_95klXJ5E_qnoN"
	rfcHeader    = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
)

func mustDecode(t *testing.T, value string) []byte {
	t.Helper()
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		t.Fatalf("decode %q: %v", value, err)
	}
	return decoded
}

func rfcServerKey(t *testing.T) *ecdh.PrivateKey {
	t.Helper()
	key, err := ecdh.P256().NewPrivateKey(mustDecode(t, rfcASPrivate))
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()); got != rfcASPublic {
		t.Fatalf("server public key = %s", got)
	}
	return key
}

func TestDeriveKeysMatchesRFC8291(t *testing.T) {
	keys, err := deriveKeys(mustDecode(t, rfcUAPublic), mustDecode(t, rfcAuth), mustDecode(t, rfcSalt), rfcServerKey(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, pair := range map[string][2]string{
		"IKM":   {base64.RawURLEncoding.EncodeToString(keys.ikm), rfcIKM},
		"CEK":   {base64.RawURLEncoding.EncodeToString(keys.cek), rfcCEK},
		"NONCE": {base64.RawURLEncoding.EncodeToString(keys.nonce), rfcNonce},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s = %s, want %s", name, pair[0], pair[1])
		}
	}
}

// decryptAsUserAgent follows RFC 8291 from the receiving browser's side,
// using the user agent's private key instead of the server's.
func decryptAsUserAgent(t *testing.T, body []byte, uaPrivateRaw []byte, auth []byte) []byte {
	t.Helper()
	if len(body) < 21 {
		t.Fatalf("body too short: %d", len(body))
	}
	salt := body[:16]
	if rs := binary.BigEndian.Uint32(body[16:20]); rs != 4096 {
		t.Fatalf("record size = %d", rs)
	}
	idLength := int(body[20])
	asPublic := body[21 : 21+idLength]
	ciphertext := body[21+idLength:]

	uaPrivate, err := ecdh.P256().NewPrivateKey(uaPrivateRaw)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := ecdh.P256().NewPublicKey(asPublic)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := uaPrivate.ECDH(remote)
	if err != nil {
		t.Fatal(err)
	}
	prkKey, _ := hkdf.Extract(sha256.New, shared, auth)
	ikm, _ := hkdf.Expand(sha256.New, prkKey, "WebPush: info\x00"+string(uaPrivate.PublicKey().Bytes())+string(asPublic), 32)
	prk, _ := hkdf.Extract(sha256.New, ikm, salt)
	cek, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	record, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if record[len(record)-1] != 0x02 {
		t.Fatalf("missing last-record delimiter")
	}
	return record[:len(record)-1]
}

func TestEncryptMatchesRFC8291Header(t *testing.T) {
	plaintext := mustDecode(t, rfcPlaintext)
	body, err := encrypt(plaintext, mustDecode(t, rfcUAPublic), mustDecode(t, rfcAuth), mustDecode(t, rfcSalt), rfcServerKey(t))
	if err != nil {
		t.Fatal(err)
	}
	header := mustDecode(t, rfcHeader)
	if !bytes.Equal(body[:len(header)], header) {
		t.Fatalf("header = %s", base64.RawURLEncoding.EncodeToString(body[:len(header)]))
	}
	// Plaintext + delimiter + 16-byte tag.
	if got, want := len(body)-len(header), len(plaintext)+1+16; got != want {
		t.Fatalf("ciphertext length = %d, want %d", got, want)
	}
	if got := decryptAsUserAgent(t, body, mustDecode(t, rfcUAPrivate), mustDecode(t, rfcAuth)); string(got) != string(plaintext) {
		t.Fatalf("round trip = %q", got)
	}
}

func TestEncryptUsesFreshKeysAndRoundTrips(t *testing.T) {
	first, err := Encrypt([]byte(`{"title":"hi"}`), rfcUAPublic, rfcAuth)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Encrypt([]byte(`{"title":"hi"}`), rfcUAPublic, rfcAuth)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first[:16], second[:16]) || bytes.Equal(first[21:86], second[21:86]) {
		t.Fatal("salt and server key must differ per message")
	}
	if got := decryptAsUserAgent(t, first, mustDecode(t, rfcUAPrivate), mustDecode(t, rfcAuth)); string(got) != `{"title":"hi"}` {
		t.Fatalf("round trip = %q", got)
	}
}

func TestEncryptRejectsInvalidKeys(t *testing.T) {
	if _, err := Encrypt([]byte("x"), "not-a-key", rfcAuth); err == nil {
		t.Fatal("expected invalid p256dh to fail")
	}
	if _, err := Encrypt([]byte("x"), rfcUAPublic, "c2hvcnQ"); err == nil {
		t.Fatal("expected short auth secret to fail")
	}
}

func testVAPID(t *testing.T) (*VAPID, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := key.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	vapid, err := ParseVAPID(base64.RawURLEncoding.EncodeToString(raw), "", "https://vintrack.example.com")
	if err != nil {
		t.Fatal(err)
	}
	return vapid, key
}

func TestParseVAPIDValidatesKeysAndSubject(t *testing.T) {
	vapid, key := testVAPID(t)
	publicBytes, _ := key.PublicKey.Bytes()
	if vapid.PublicKey() != base64.RawURLEncoding.EncodeToString(publicBytes) {
		t.Fatal("public key must be derived from the private key")
	}
	raw, _ := key.Bytes()
	private := base64.RawURLEncoding.EncodeToString(raw)
	if _, err := ParseVAPID(private, rfcASPublic, "https://vintrack.example.com"); err == nil {
		t.Fatal("expected a mismatched public key to fail")
	}
	if _, err := ParseVAPID(private, vapid.PublicKey(), "http://localhost:3000"); err == nil {
		t.Fatal("expected a non-https subject to fail")
	}
	if _, err := ParseVAPID(private, vapid.PublicKey(), "mailto:ops@example.com"); err != nil {
		t.Fatalf("mailto subject: %v", err)
	}
	if _, err := ParseVAPID("short", "", "https://vintrack.example.com"); err == nil {
		t.Fatal("expected a short key to fail")
	}
}

func TestAuthorizationIsAValidES256Token(t *testing.T) {
	vapid, key := testVAPID(t)
	now := time.Unix(1_800_000_000, 0)
	header, err := vapid.authorization("https://web.push.apple.com/QGuQyavXutnMH", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(header, "vapid t=") || !strings.HasSuffix(header, ", k="+vapid.PublicKey()) {
		t.Fatalf("header = %s", header)
	}
	token := strings.TrimSuffix(strings.TrimPrefix(header, "vapid t="), ", k="+vapid.PublicKey())
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token parts = %d", len(parts))
	}
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(mustDecode(t, parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Aud != "https://web.push.apple.com" || claims.Sub != "https://vintrack.example.com" || claims.Exp != now.Add(12*time.Hour).Unix() {
		t.Fatalf("claims = %+v", claims)
	}
	signature := mustDecode(t, parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(signature[:32])
	s := new(big.Int).SetBytes(signature[32:])
	if !ecdsa.Verify(&key.PublicKey, digest[:], r, s) {
		t.Fatal("signature does not verify")
	}
}

func TestAllowedEndpoint(t *testing.T) {
	for endpoint, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/abc":                 true,
		"https://web.push.apple.com/QGuQyavXutnMH":                true,
		"https://updates.push.services.mozilla.com/wpush/v2/abc":  true,
		"https://db5p.notify.windows.com/w/?token=abc":            true,
		"http://fcm.googleapis.com/fcm/send/abc":                  false,
		"https://fcm.googleapis.com:8443/fcm/send/abc":            false,
		"https://user@fcm.googleapis.com/fcm/send/abc":            false,
		"https://evil.example.com/push.apple.com":                 false,
		"https://push.apple.com.evil.example/x":                   false,
		"https://127.0.0.1/x":                                     false,
		"https://localhost/x":                                     false,
		"https://fcm.googleapis.com.evil.example/fcm/send/abc":    false,
		"https://notify.windows.com.attacker.example/w/?token=ab": false,
	} {
		if got := AllowedEndpoint(endpoint); got != want {
			t.Errorf("AllowedEndpoint(%q) = %v, want %v", endpoint, got, want)
		}
	}
}

func TestSendRefusesEndpointsOutsideTheAllowlist(t *testing.T) {
	called := false
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer server.Close()
	vapid, _ := testVAPID(t)
	result := Send(context.Background(), vapid, Subscription{Endpoint: server.URL, P256dh: rfcUAPublic, Auth: rfcAuth}, []byte("{}"), time.Minute, "high")
	if called || result.Success || !result.Gone {
		t.Fatalf("result = %+v, called = %v", result, called)
	}
}

func TestClassifyResponses(t *testing.T) {
	cases := []struct {
		status    int
		header    string
		body      string
		success   bool
		gone      bool
		retryable bool
		after     time.Duration
		detail    string
	}{
		{status: 201, success: true},
		{status: 404, gone: true},
		{status: 410, gone: true},
		{status: 429, header: "12", retryable: true, after: 12 * time.Second},
		{status: 503, header: "9999", retryable: true, after: 300 * time.Second},
		{status: 403, body: `{"reason":"BadJwtToken"}`, detail: "push service rejected the message (HTTP 403): BadJwtToken"},
		{status: 400, body: `{"reason":"<script>"}`, detail: "push service rejected the message (HTTP 400)"},
		{status: 413},
	}
	for _, tc := range cases {
		response := &http.Response{StatusCode: tc.status, Header: http.Header{}, Body: http.NoBody}
		if tc.header != "" {
			response.Header.Set("Retry-After", tc.header)
		}
		if tc.body != "" {
			response.Body = ioNopCloser(tc.body)
		}
		got := classify(response)
		if got.Success != tc.success || got.Gone != tc.gone || got.Retryable != tc.retryable || got.RetryAfter != tc.after {
			t.Errorf("HTTP %d: %+v", tc.status, got)
		}
		if tc.detail != "" && got.Detail != tc.detail {
			t.Errorf("HTTP %d detail = %q", tc.status, got.Detail)
		}
	}
}

type readCloser struct{ *strings.Reader }

func (readCloser) Close() error { return nil }

func ioNopCloser(value string) readCloser { return readCloser{strings.NewReader(value)} }

func TestDefaultSubjectNeedsHTTPS(t *testing.T) {
	if got := defaultSubject("https://vintrack.example.com"); got != "https://vintrack.example.com" {
		t.Fatalf("https origin = %q", got)
	}
	if got := defaultSubject("http://localhost:3000"); got != projectURL {
		t.Fatalf("local origin = %q", got)
	}
	if got := defaultSubject(""); got != projectURL {
		t.Fatalf("missing origin = %q", got)
	}
}
