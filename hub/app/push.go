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
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/store"
)

// Web Push with the standard library alone: a message to a device is
// encrypted to the two public values its browser gave (RFC 8291, aes128gcm)
// and sent to the browser's push service with a signed statement of who the
// hub is (RFC 8292, VAPID).
//
// The address of a device is given by a Reader, so the hub sends only to the
// push services named here, over https, follows no redirect, and waits a
// bounded time for a bounded answer. An address and a key are never logged.

const (
	// pushKeyInfo names the signing key among what HUB_SECRET_KEY gives. The
	// key is never stored: changing the secret ends every device's
	// subscription, and the app makes a new one the next time it opens.
	pushKeyInfo = "book-hoard vapid v1"

	pushTimeout = 10 * time.Second
	// pushLife is how long a push service keeps a message for a device that
	// is out of reach, and how long the hub's statement of who it is holds.
	pushLife       = 24 * time.Hour
	pushSignedFor  = 12 * time.Hour
	pushRecordSize = 4096
	// pushMostPlain is the longest message one record holds: the record less
	// its header (salt, record size, key length, key), the padding mark and
	// the tag.
	pushMostPlain = pushRecordSize - (16 + 4 + 1 + 65) - 1 - 16
	// pushMostAnswer is how much of a push service's answer is read.
	pushMostAnswer = 4 << 10
	pushMostURL    = 2048
)

// pushServices are the hosts a device's address may name: the push services
// of the browsers a Reader can install the app in. A name that starts with a
// dot stands for every host under it.
var pushServices = []string{
	"fcm.googleapis.com",                // Chrome, Edge and other Chromium browsers
	"jmt17.google.com",                  // Chrome
	"updates.push.services.mozilla.com", // Firefox
	".push.apple.com",                   // Safari, and an app on an iPhone's home screen
	".notify.windows.com",               // Edge on Windows
}

var (
	errPushInvalid = errors.New("not a device a push service knows")
	errPushUnknown = errors.New("not a push service the hub sends to")
	errPushTooLong = errors.New("the message is too long for one push")
)

// pushEndpoint reads the address a device gave. It answers errPushInvalid
// for what is no https address, and errPushUnknown for an address at a host
// the hub does not send to.
func pushEndpoint(text string) (*url.URL, error) {
	if text == "" || len(text) > pushMostURL || strings.ContainsFunc(text, func(c rune) bool { return c <= ' ' || c > '~' }) {
		return nil, errPushInvalid
	}
	address, err := url.Parse(text)
	if err != nil || address.Scheme != "https" || address.User != nil || address.Opaque != "" || address.Fragment != "" ||
		address.Hostname() == "" || address.Path == "" || address.Path == "/" {
		return nil, errPushInvalid
	}
	if port := address.Port(); port != "" && port != "443" {
		return nil, errPushUnknown
	}
	host := strings.ToLower(address.Hostname())
	for _, service := range pushServices {
		if host == service || (strings.HasPrefix(service, ".") && strings.HasSuffix(host, service) && len(host) > len(service)) {
			return address, nil
		}
	}
	return nil, errPushUnknown
}

// pushValue reads a value a browser writes in base64url, with or without padding.
func pushValue(text string, size int) ([]byte, bool) {
	value, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(text, "="))
	return value, err == nil && len(value) == size
}

// pushDevice reads the two public values of a device: its P-256 point and
// its 16 byte secret.
func pushDevice(p256dh, auth string) (*ecdh.PublicKey, []byte, error) {
	point, ok := pushValue(p256dh, 65)
	secret, okSecret := pushValue(auth, 16)
	if !ok || !okSecret {
		return nil, nil, errPushInvalid
	}
	key, err := ecdh.P256().NewPublicKey(point)
	if err != nil {
		return nil, nil, errPushInvalid
	}
	return key, secret, nil
}

// pushSigningKey derives the hub's signing key from HUB_SECRET_KEY.
func pushSigningKey(secret string) (*ecdsa.PrivateKey, error) {
	secret = strings.TrimSpace(secret)
	master, err := base64.StdEncoding.DecodeString(secret)
	if err != nil {
		master, err = base64.RawStdEncoding.DecodeString(secret)
	}
	if err != nil || len(master) != vaultKeyBytes {
		return nil, errVaultKey
	}
	// Almost every 32 bytes are a key on this curve. For the few that are
	// not, the next derivation is taken.
	for attempt := 1; attempt <= 8; attempt++ {
		info := pushKeyInfo
		if attempt > 1 {
			info += " " + strconv.Itoa(attempt)
		}
		raw, err := hkdf.Key(sha256.New, master, nil, info, 32)
		if err != nil {
			return nil, err
		}
		if key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw); err == nil {
			return key, nil
		}
	}
	return nil, errVaultKey
}

// encryptPush seals one message for a device as a single aes128gcm record
// (RFC 8291 section 3.4 and RFC 8188). sender is a key pair used for this
// message alone, and salt 16 random bytes.
func encryptPush(plain []byte, device *ecdh.PublicKey, auth []byte, sender *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(plain) > pushMostPlain {
		return nil, errPushTooLong
	}
	if len(salt) != 16 || len(auth) != 16 {
		return nil, errPushInvalid
	}
	shared, err := sender.ECDH(device)
	if err != nil {
		return nil, err
	}
	ours := sender.PublicKey().Bytes()
	input, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(device.Bytes())+string(ours), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, input, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, input, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	record := make([]byte, 0, 16+4+1+len(ours)+len(plain)+1+aead.Overhead())
	record = append(record, salt...)
	record = binary.BigEndian.AppendUint32(record, pushRecordSize)
	record = append(record, byte(len(ours)))
	record = append(record, ours...)
	// 0x02 marks the last record; no padding follows it.
	return aead.Seal(record, nonce, append(bytes.Clone(plain), 0x02), nil), nil
}

// pusher sends messages to devices as this hub.
type pusher struct {
	key     *ecdsa.PrivateKey
	public  string // the signing key's public point, as a browser subscribes with it
	subject string
	client  *http.Client
	now     func() time.Time
}

func newPusher(key *ecdsa.PrivateKey, subject string, now func() time.Time) (*pusher, error) {
	public, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = pushTimeout
	transport.MaxResponseHeaderBytes = 16 << 10
	client := &http.Client{Timeout: pushTimeout, Transport: transport,
		// a push service that sends the hub elsewhere is not followed there
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &pusher{key: key, public: base64.RawURLEncoding.EncodeToString(public), subject: subject, client: client, now: now}, nil
}

// authorization states who the hub is to one push service: a token signed
// with the hub's key (ES256) that names the service, the hub's contact
// address and when the statement ends, beside the key to check it with.
func (p *pusher) authorization(audience string) (string, error) {
	claims, err := json.Marshal(struct {
		Audience string `json:"aud"`
		Expires  int64  `json:"exp"`
		Subject  string `json:"sub"`
	}{audience, p.now().Add(pushSignedFor).Unix(), p.subject})
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	signed := encode([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + encode(claims)
	digest := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, p.key, digest[:])
	if err != nil {
		return "", err
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return "vapid t=" + signed + "." + encode(signature) + ", k=" + p.public, nil
}

// pushOutcome is what became of one message to one device.
type pushOutcome int

const (
	pushSent      pushOutcome = iota // the push service took it
	pushGone                         // the push service no longer knows the device, or the hub cannot use what it kept
	pushRefused                      // the push service answered and did not take it
	pushUnreached                    // no answer
)

// send encrypts a message for one device and hands it to the device's push
// service. status is the service's answer, or 0 when there was none.
func (p *pusher) send(ctx context.Context, device store.PushSubscription, message []byte) (outcome pushOutcome, status int, err error) {
	address, err := pushEndpoint(device.Endpoint)
	if err != nil {
		return pushGone, 0, err
	}
	theirs, auth, err := pushDevice(device.P256DH, device.Auth)
	if err != nil {
		return pushGone, 0, err
	}
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return pushUnreached, 0, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return pushUnreached, 0, err
	}
	body, err := encryptPush(message, theirs, auth, sender, salt)
	if err != nil {
		return pushUnreached, 0, err
	}
	authorization, err := p.authorization("https://" + address.Host)
	if err != nil {
		return pushUnreached, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address.String(), bytes.NewReader(body))
	if err != nil {
		return pushGone, 0, errPushInvalid
	}
	request.Header.Set("Authorization", authorization)
	request.Header.Set("Content-Encoding", "aes128gcm")
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("TTL", strconv.Itoa(int(pushLife/time.Second)))
	request.Header.Set("Urgency", "normal")
	response, err := p.client.Do(request)
	if err != nil {
		// What went wrong, without the address the client puts in its error.
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			err = wrapped.Err
		}
		return pushUnreached, 0, err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, pushMostAnswer))
	switch response.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusNoContent:
		return pushSent, response.StatusCode, nil
	case http.StatusNotFound, http.StatusGone:
		return pushGone, response.StatusCode, nil
	default:
		return pushRefused, response.StatusCode, nil
	}
}
