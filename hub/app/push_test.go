package app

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
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/store"
)

func unbase64(t *testing.T, text string) []byte {
	t.Helper()
	value, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// decryptPush opens a message the way the device it was sent to does: from
// the device's own key pair and secret, and what the record itself carries.
func decryptPush(t *testing.T, body []byte, device *ecdh.PrivateKey, auth []byte) []byte {
	t.Helper()
	if len(body) < 21 || len(body) < 21+int(body[20])+17 {
		t.Fatalf("a record of %d bytes is too short", len(body))
	}
	salt, size, named := body[:16], binary.BigEndian.Uint32(body[16:20]), int(body[20])
	if size != 4096 || len(body) > int(size) {
		t.Fatalf("record size %d for a body of %d bytes", size, len(body))
	}
	sender, err := ecdh.P256().NewPublicKey(body[21 : 21+named])
	if err != nil {
		t.Fatal(err)
	}
	shared, err := device.ECDH(sender)
	if err != nil {
		t.Fatal(err)
	}
	derive := func(secret, salt []byte, info string, size int) []byte {
		key, err := hkdf.Key(sha256.New, secret, salt, info, size)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	input := derive(shared, auth, "WebPush: info\x00"+string(device.PublicKey().Bytes())+string(sender.Bytes()), 32)
	block, err := aes.NewCipher(derive(input, salt, "Content-Encoding: aes128gcm\x00", 16))
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := aead.Open(nil, derive(input, salt, "Content-Encoding: nonce\x00", 12), body[21+named:], nil)
	if err != nil {
		t.Fatalf("the record does not open: %v", err)
	}
	plain = bytes.TrimRight(plain, "\x00")
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		t.Fatalf("the record does not end with the mark of a last record: %x", plain)
	}
	return plain[:len(plain)-1]
}

// The example of RFC 8291, appendix A: the same message, keys and salt give
// the same bytes.
func TestPushEncryptionMatchesRFC8291(t *testing.T) {
	const (
		plain         = "When I grow up, I want to be a watermelon"
		senderPrivate = "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"
		senderPublic  = "BP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A8"
		devicePrivate = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
		devicePublic  = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
		salt          = "DGv6ra1nlYgDCS1FRnbzlw"
		auth          = "BTBZMqHH6r4Tts7J_aSIgg"
		want          = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	)
	sender, err := ecdh.P256().NewPrivateKey(unbase64(t, senderPrivate))
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.RawURLEncoding.EncodeToString(sender.PublicKey().Bytes()); got != senderPublic {
		t.Fatalf("the example's sender key gives the public key %s", got)
	}
	device, secret, err := pushDevice(devicePublic, auth)
	if err != nil {
		t.Fatal(err)
	}
	body, err := encryptPush([]byte(plain), device, secret, sender, unbase64(t, salt))
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.RawURLEncoding.EncodeToString(body); got != want {
		t.Errorf("the record is\n%s\nand the RFC's is\n%s", got, want)
	}
	// And the device of the example opens it.
	theirs, err := ecdh.P256().NewPrivateKey(unbase64(t, devicePrivate))
	if err != nil {
		t.Fatal(err)
	}
	if got := decryptPush(t, body, theirs, secret); string(got) != plain {
		t.Errorf("the device reads %q", got)
	}
}

func TestPushEncryptionBounds(t *testing.T) {
	device, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth, salt := bytes.Repeat([]byte{7}, 16), bytes.Repeat([]byte{9}, 16)
	// The longest message fills one record exactly, and one byte more is refused.
	body, err := encryptPush(bytes.Repeat([]byte{'a'}, pushMostPlain), device.PublicKey(), auth, sender, salt)
	if err != nil || len(body) != pushRecordSize {
		t.Fatalf("the longest message gives %d bytes, error = %v", len(body), err)
	}
	if got := decryptPush(t, body, device, auth); len(got) != pushMostPlain {
		t.Errorf("the device reads %d bytes", len(got))
	}
	if _, err := encryptPush(bytes.Repeat([]byte{'a'}, pushMostPlain+1), device.PublicKey(), auth, sender, salt); !errors.Is(err, errPushTooLong) {
		t.Errorf("a message too long for one record answered %v", err)
	}
	for name, values := range map[string][2][]byte{"a short secret": {auth[:15], salt}, "a short salt": {auth, salt[:15]}} {
		if _, err := encryptPush([]byte("news"), device.PublicKey(), values[0], sender, values[1]); !errors.Is(err, errPushInvalid) {
			t.Errorf("%s answered %v", name, err)
		}
	}
}

func TestPushDeviceValues(t *testing.T) {
	device := newTestDevice(t, "reader-one", "https://fcm.googleapis.com/fcm/send/device-one")
	if _, _, err := pushDevice(device.subscription.P256DH, device.subscription.Auth); err != nil {
		t.Fatalf("a device's own values: %v", err)
	}
	// a browser may pad what it writes
	if _, _, err := pushDevice(device.subscription.P256DH+"=", device.subscription.Auth+"=="); err != nil {
		t.Errorf("padded values: %v", err)
	}
	offCurve := bytes.Repeat([]byte{1}, 65)
	offCurve[0] = 4
	for name, values := range map[string][2]string{
		"no key":                {"", device.subscription.Auth},
		"no secret":             {device.subscription.P256DH, ""},
		"a key of 64 bytes":     {base64.RawURLEncoding.EncodeToString(device.key.PublicKey().Bytes()[:64]), device.subscription.Auth},
		"a point off the curve": {base64.RawURLEncoding.EncodeToString(offCurve), device.subscription.Auth},
		"a secret of 15 bytes":  {device.subscription.P256DH, base64.RawURLEncoding.EncodeToString(device.auth[:15])},
		"not base64":            {"***", device.subscription.Auth},
	} {
		if _, _, err := pushDevice(values[0], values[1]); !errors.Is(err, errPushInvalid) {
			t.Errorf("%s answered %v", name, err)
		}
	}
}

func TestPushSigningKeyComesFromTheSecret(t *testing.T) {
	first, err := pushSigningKey(testSecret(1))
	if err != nil {
		t.Fatal(err)
	}
	again, err := pushSigningKey(" " + testSecret(1) + "\n")
	if err != nil || !first.Equal(again) {
		t.Errorf("the same secret gave another key, error = %v", err)
	}
	other, err := pushSigningKey(testSecret(2))
	if err != nil || first.Equal(other) {
		t.Errorf("another secret gave the same key, error = %v", err)
	}
	if first.Curve != elliptic.P256() {
		t.Error("the key is not on P-256")
	}
	// It is no key the vault uses: the secret itself and the key credentials are sealed with stay apart from it.
	raw, err := first.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	master, _ := base64.StdEncoding.DecodeString(testSecret(1))
	sealing, _ := hkdf.Key(sha256.New, master, nil, vaultCredentialInfo, 32)
	if bytes.Equal(raw, master) || bytes.Equal(raw, sealing) {
		t.Error("the signing key is the secret or the sealing key")
	}
	for _, bad := range []string{"", "short", base64.StdEncoding.EncodeToString(make([]byte, 31))} {
		if _, err := pushSigningKey(bad); !errors.Is(err, errVaultKey) {
			t.Errorf("secret %q answered %v", bad, err)
		}
	}
}

// What the hub tells a push service about itself is a token any holder of
// the public key can check.
func TestPushAuthorizationVerifies(t *testing.T) {
	key, err := pushSigningKey(testSecret(1))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	p, err := newPusher(key, "mailto:book-hoard@example.org", func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	header, err := p.authorization("https://fcm.googleapis.com")
	if err != nil {
		t.Fatal(err)
	}
	claims := checkVAPID(t, header)
	if claims.Audience != "https://fcm.googleapis.com" || claims.Subject != "mailto:book-hoard@example.org" || claims.Expires != now.Add(12*time.Hour).Unix() {
		t.Errorf("claims = %+v", claims)
	}
	if claims.key != p.public {
		t.Errorf("the key beside the token is not the one the page subscribes with")
	}
	// A token changed after signing does not verify.
	token := strings.TrimPrefix(strings.Split(header, ", k=")[0], "vapid t=")
	parts := strings.Split(token, ".")
	forged := base64.RawURLEncoding.EncodeToString([]byte(`{"aud":"https://push.example.org","exp":1,"sub":"mailto:other@example.org"}`))
	digest := sha256.Sum256([]byte(parts[0] + "." + forged))
	signature := unbase64(t, parts[2])
	if ecdsa.Verify(&key.PublicKey, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		t.Error("a changed token verifies")
	}
}

type vapidClaims struct {
	Audience string `json:"aud"`
	Expires  int64  `json:"exp"`
	Subject  string `json:"sub"`
	key      string
}

// checkVAPID reads an Authorization header as a push service does (RFC
// 8292): it takes the public key from k, and verifies the ES256 signature of
// the token in t with it.
func checkVAPID(t *testing.T, header string) vapidClaims {
	t.Helper()
	rest, ok := strings.CutPrefix(header, "vapid t=")
	token, public, found := strings.Cut(rest, ", k=")
	if !ok || !found {
		t.Fatalf("Authorization = %q", header)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("the token has %d parts", len(parts))
	}
	var head struct{ Typ, Alg string }
	if err := json.Unmarshal(unbase64(t, parts[0]), &head); err != nil || head.Typ != "JWT" || head.Alg != "ES256" {
		t.Fatalf("token header = %+v, error = %v", head, err)
	}
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), unbase64(t, public))
	if err != nil {
		t.Fatalf("k is no P-256 point: %v", err)
	}
	signature := unbase64(t, parts[2])
	if len(signature) != 64 {
		t.Fatalf("the signature is %d bytes, not r and s of 32 each", len(signature))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(key, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		t.Fatal("the token's signature does not verify with the key beside it")
	}
	claims := vapidClaims{key: public}
	if err := json.Unmarshal(unbase64(t, parts[1]), &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}

func TestPushEndpointAllowList(t *testing.T) {
	for _, address := range []string{
		"https://fcm.googleapis.com/fcm/send/abc:def-123",
		"https://fcm.googleapis.com/wp/abc",
		"https://jmt17.google.com/fcm/send/abc",
		"https://updates.push.services.mozilla.com/wpush/v2/abc",
		"https://web.push.apple.com/abc",
		"https://api.push.apple.com:443/3/device/abc",
		"https://wns2-par02p.notify.windows.com/w/?token=abc",
		"https://FCM.googleapis.com/fcm/send/abc",
	} {
		if _, err := pushEndpoint(address); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
	for address, want := range map[string]error{
		"":                                       errPushInvalid,
		"fcm.googleapis.com/fcm/send/abc":        errPushInvalid,
		"http://fcm.googleapis.com/fcm/send/abc": errPushInvalid, // not https
		"https://fcm.googleapis.com":             errPushInvalid, // no device named
		"https://fcm.googleapis.com/":            errPushInvalid,
		"https://reader@fcm.googleapis.com/fcm/send/abc":                 errPushInvalid,
		"https://fcm.googleapis.com/fcm/send/abc#part":                   errPushInvalid,
		"https://fcm.googleapis.com/fcm/send/a b":                        errPushInvalid,
		"https://fcm.googleapis.com/" + strings.Repeat("a", pushMostURL): errPushInvalid,
		// hosts the hub does not send to, however much they look like one it does
		"https://push.example.org/send/abc":                   errPushUnknown,
		"https://fcm.googleapis.com.example.org/fcm/send/abc": errPushUnknown,
		"https://examplefcm.googleapis.com/fcm/send/abc":      errPushUnknown,
		"https://push.apple.com/abc":                          errPushUnknown,
		"https://notpush.apple.com/abc":                       errPushUnknown,
		"https://fcm.googleapis.com:8443/fcm/send/abc":        errPushUnknown,
		"https://127.0.0.1/fcm/send/abc":                      errPushUnknown,
		"https://[::1]/fcm/send/abc":                          errPushUnknown,
		"https://localhost/fcm/send/abc":                      errPushUnknown,
		"https://grimmory:6060/api/v1/users":                  errPushUnknown,
	} {
		if _, err := pushEndpoint(address); !errors.Is(err, want) {
			t.Errorf("%.60s answered %v, want %v", address, err, want)
		}
	}
}

// testDevice is a browser that asked to be told: its key pair, its secret
// and what the hub keeps of them.
type testDevice struct {
	key          *ecdh.PrivateKey
	auth         []byte
	subscription store.PushSubscription
}

func newTestDevice(t *testing.T, reader, endpoint string) testDevice {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	return testDevice{key, auth, store.PushSubscription{Reader: reader, Endpoint: endpoint,
		P256DH: base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), Auth: base64.RawURLEncoding.EncodeToString(auth)}}
}

// pushed is one request a push service stand-in received.
type pushed struct {
	host, path string
	header     http.Header
	body       []byte
}

// pushService stands in for every push service: whatever host an address
// names, the hub's client reaches this one, over TLS.
type pushService struct {
	mutex  sync.Mutex
	got    []pushed
	answer func(pushed) (status int, location string)
	client *http.Client
}

// answers sets what the push service says from now on.
func (s *pushService) answers(answer func(pushed) (status int, location string)) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.answer = answer
}

func (s *pushService) requests() []pushed {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]pushed(nil), s.got...)
}

func newPushService(t *testing.T) *pushService {
	t.Helper()
	service := &pushService{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(http.MaxBytesReader(w, r.Body, 1<<20))
		request := pushed{r.Host, r.URL.RequestURI(), r.Header.Clone(), body.Bytes()}
		service.mutex.Lock()
		service.got = append(service.got, request)
		answer := service.answer
		service.mutex.Unlock()
		status, location := http.StatusCreated, ""
		if answer != nil {
			status, location = answer(request)
		}
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.WriteHeader(status)
		// more than the hub reads of an answer
		_, _ = w.Write(bytes.Repeat([]byte("x"), 4*pushMostAnswer))
	}))
	t.Cleanup(server.Close)
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	transport.TLSClientConfig.ServerName = "example.com" // the name httptest's certificate is for
	service.client = &http.Client{Transport: transport}
	return service
}

// testPusher is the hub's sender with its real key and rules, reaching the stand-in.
func testPusher(t *testing.T, service *pushService) *pusher {
	t.Helper()
	key, err := pushSigningKey(testSecret(1))
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPusher(key, "mailto:book-hoard@example.org", func() time.Time { return time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	// the hub's own client, with only the way it reaches a host replaced
	if p.client.Timeout != pushTimeout || p.client.CheckRedirect == nil {
		t.Fatalf("the hub's client has no time limit or follows redirects: %+v", p.client)
	}
	p.client.Transport = service.client.Transport
	return p
}

func TestPushSend(t *testing.T) {
	service := newPushService(t)
	p := testPusher(t, service)
	device := newTestDevice(t, "reader-one", "https://fcm.googleapis.com/fcm/send/device-one")
	message := []byte(`{"title":"Ember Ledger is here","body":"Open the bookcase to read it.","url":"/"}`)

	outcome, status, err := p.send(t.Context(), device.subscription, message)
	if outcome != pushSent || status != http.StatusCreated || err != nil {
		t.Fatalf("send = %v %d %v", outcome, status, err)
	}
	got := service.requests()
	if len(got) != 1 || got[0].host != "fcm.googleapis.com" || got[0].path != "/fcm/send/device-one" {
		t.Fatalf("the push service was asked %+v", got)
	}
	header := got[0].header
	if header.Get("Content-Encoding") != "aes128gcm" || header.Get("TTL") != "86400" || header.Get("Content-Type") != "application/octet-stream" ||
		header.Get("Urgency") != "normal" {
		t.Errorf("headers = %v", header)
	}
	if claims := checkVAPID(t, header.Get("Authorization")); claims.Audience != "https://fcm.googleapis.com" || claims.Subject != "mailto:book-hoard@example.org" {
		t.Errorf("claims = %+v", claims)
	}
	if bytes.Contains(got[0].body, []byte("Ember")) {
		t.Error("the message went out in the clear")
	}
	if plain := decryptPush(t, got[0].body, device.key, device.auth); !bytes.Equal(plain, message) {
		t.Errorf("the device reads %q", plain)
	}
	// Each message has its own key pair and salt.
	if _, _, err := p.send(t.Context(), device.subscription, message); err != nil {
		t.Fatal(err)
	}
	if again := service.requests()[1].body; bytes.Equal(again[:86], got[0].body[:86]) {
		t.Error("two messages share a salt and a sender key")
	}

	// What the push service answers decides what becomes of the device.
	for status, want := range map[int]pushOutcome{
		http.StatusOK: pushSent, http.StatusAccepted: pushSent, http.StatusNoContent: pushSent,
		http.StatusNotFound: pushGone, http.StatusGone: pushGone,
		http.StatusBadRequest: pushRefused, http.StatusForbidden: pushRefused, http.StatusRequestEntityTooLarge: pushRefused,
		http.StatusTooManyRequests: pushRefused, http.StatusInternalServerError: pushRefused,
	} {
		service.answers(func(pushed) (int, string) { return status, "" })
		if outcome, got, err := p.send(t.Context(), device.subscription, message); outcome != want || got != status || err != nil {
			t.Errorf("an answer of %d gave %v %d %v", status, outcome, got, err)
		}
	}

	// A redirect is not followed: the message goes to the address the device gave and nowhere else.
	before := len(service.requests())
	service.answers(func(pushed) (int, string) {
		return http.StatusTemporaryRedirect, "https://fcm.googleapis.com/elsewhere"
	})
	if outcome, status, err := p.send(t.Context(), device.subscription, message); outcome != pushRefused || status != http.StatusTemporaryRedirect || err != nil {
		t.Errorf("a redirect gave %v %d %v", outcome, status, err)
	}
	if after := service.requests(); len(after) != before+1 || after[len(after)-1].path != "/fcm/send/device-one" {
		t.Errorf("the hub followed a redirect: %d requests", len(after)-before)
	}

	// What the hub kept that it cannot use is sent nowhere.
	before = len(service.requests())
	elsewhere := device.subscription
	elsewhere.Endpoint = "https://push.example.org/send/device-one"
	if outcome, _, err := p.send(t.Context(), elsewhere, message); outcome != pushGone || !errors.Is(err, errPushUnknown) {
		t.Errorf("an address at another host gave %v %v", outcome, err)
	}
	broken := device.subscription
	broken.P256DH = "AAAA"
	if outcome, _, err := p.send(t.Context(), broken, message); outcome != pushGone || !errors.Is(err, errPushInvalid) {
		t.Errorf("a key that is none gave %v %v", outcome, err)
	}
	if len(service.requests()) != before {
		t.Error("a device the hub cannot use was sent to")
	}
}

func TestPushSendWithNoAnswer(t *testing.T) {
	service := newPushService(t)
	p := testPusher(t, service)
	// nothing listens where the client is sent
	p.client.Transport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("no route")
	}}
	device := newTestDevice(t, "reader-one", "https://updates.push.services.mozilla.com/wpush/v2/device-secret-address")
	outcome, status, err := p.send(t.Context(), device.subscription, []byte("news"))
	if outcome != pushUnreached || status != 0 || err == nil {
		t.Fatalf("send = %v %d %v", outcome, status, err)
	}
	// The error is logged, so it must not name the device's address.
	if text := err.Error(); strings.Contains(text, "device-secret-address") || strings.Contains(text, "mozilla") {
		t.Errorf("the error names the address: %s", text)
	}
}
