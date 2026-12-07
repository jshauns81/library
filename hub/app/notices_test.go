package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/store"
)

var noticeTime = time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)

// noticeServer is a hub with Notices on. With a push service it also sends
// to devices, as a hub with HUB_PUSH_SUBJECT does.
func noticeServer(t *testing.T, service *pushService) *Server {
	t.Helper()
	h := familyServer(t)
	h.notices = &noticeHub{db: h.db, now: func() time.Time { return noticeTime }, wake: make(chan struct{}, 1)}
	if service != nil {
		h.notices.push = testPusher(t, service)
	}
	return h
}

// keepDevice makes a device and has the hub keep it for a Reader.
func keepDevice(t *testing.T, h *Server, reader string, admin bool, endpoint string) testDevice {
	t.Helper()
	device := newTestDevice(t, reader, endpoint)
	device.subscription.Admin, device.subscription.CreatedAt = admin, noticeTime
	if err := h.db.SavePushSubscription(t.Context(), device.subscription); err != nil {
		t.Fatal(err)
	}
	return device
}

func deviceCount(t *testing.T, h *Server, reader string) int {
	t.Helper()
	devices, err := h.db.PushSubscriptions(t.Context(), reader)
	if err != nil {
		t.Fatal(err)
	}
	return len(devices)
}

// read opens what a push service was handed, as the device it was for.
func (d testDevice) read(t *testing.T, request pushed) pushMessage {
	t.Helper()
	var message pushMessage
	if err := json.Unmarshal(decryptPush(t, request.body, d.key, d.auth), &message); err != nil {
		t.Fatal(err)
	}
	return message
}

func TestNotifyKeepsANoticeOnce(t *testing.T) {
	h := noticeServer(t, nil)
	ctx := t.Context()
	notice := store.Notice{Reader: "Reader-One ", Kind: "book_here", Subject: "h12:ebook", Title: "Ember Ledger is here",
		Body: "The ebook is on your bookcase.", CreatedAt: noticeTime}
	h.notify(ctx, notice)
	h.notify(ctx, notice)
	kept, err := h.db.Notices(ctx, "reader-one", false, 10)
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept %d Notices, error = %v", len(kept), err)
	}
	// The Reader is named as the hub's records name them, and a Notice with no address opens the bookcase.
	if got := kept[0]; got.Reader != "reader-one" || got.Title != notice.Title || got.Body != notice.Body || got.URL != "/" || !got.SeenAt.IsZero() {
		t.Errorf("kept %+v", got)
	}
	// The same news of another kind, or about another Book, is other news.
	other := notice
	other.Subject = "h13:ebook"
	h.notify(ctx, other)
	if unseen, err := h.db.UnseenNotices(ctx, "reader-one", false); err != nil || unseen != 2 {
		t.Errorf("unseen = %d, error = %v", unseen, err)
	}

	// A hub with no database, or with Notices off, does not fall over; the second still keeps the Notice.
	(&Server{}).notify(ctx, notice)
	off := familyServer(t)
	off.notify(ctx, notice)
	if kept, err := off.db.Notices(ctx, "reader-one", false, 10); err != nil || len(kept) != 1 {
		t.Errorf("a hub with Notices off kept %d, error = %v", len(kept), err)
	}
	// What says nothing is not kept.
	for _, empty := range []store.Notice{{Kind: "ready", Title: "Ready"}, {Reader: "reader-two", Title: "Ready"}, {Reader: "reader-two", Kind: "ready"}} {
		h.notify(ctx, empty)
	}
	if kept, err := h.db.Notices(ctx, "reader-two", false, 10); err != nil || len(kept) != 0 {
		t.Errorf("an empty Notice was kept: %+v, error = %v", kept, err)
	}
}

// A Notice is a title and a line. Whatever a caller hands over is cut to
// that, and it opens a page of the hub or the bookcase.
func TestNotifyBoundsWhatANoticeCarries(t *testing.T) {
	h := noticeServer(t, nil)
	ctx := t.Context()
	h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "shared", Subject: "long", Title: strings.Repeat("é", 400),
		Body: strings.Repeat("a whole chapter ", 400), URL: "/readers"})
	for subject, address := range map[string]string{"site": "https://elsewhere.example.org/", "scheme": "//elsewhere.example.org/", "script": "javascript:alert(1)",
		"slash": "/\\elsewhere.example.org", "space": "/a b"} {
		h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "shared", Subject: subject, Title: "Shared", URL: address})
	}
	kept, err := h.db.Notices(ctx, "reader-one", false, 10)
	if err != nil || len(kept) != 6 {
		t.Fatalf("kept %d, error = %v", len(kept), err)
	}
	for _, notice := range kept {
		if notice.Subject == "long" {
			if title, body := []rune(notice.Title), []rune(notice.Body); len(title) != noticeMostTitle || len(body) != noticeMostBody ||
				title[len(title)-1] != '…' || notice.URL != "/readers" {
				t.Errorf("a long Notice was kept as %d and %d characters, opening %s", len(title), len(body), notice.URL)
			}
		} else if notice.URL != "/" {
			t.Errorf("%s: the Notice opens %q", notice.Subject, notice.URL)
		}
	}
}

func TestNoticeReachesTheReadersDevices(t *testing.T) {
	service := newPushService(t)
	h := noticeServer(t, service)
	ctx := t.Context()
	phone := keepDevice(t, h, "reader-one", false, "https://fcm.googleapis.com/fcm/send/reader-one-phone")
	tablet := keepDevice(t, h, "reader-one", false, "https://web.push.apple.com/reader-one-tablet")
	keepDevice(t, h, "reader-two", false, "https://fcm.googleapis.com/fcm/send/reader-two-phone")
	keepDevice(t, h, "admin-reader", true, "https://fcm.googleapis.com/fcm/send/admin-phone")

	h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "book_here", Subject: "h12:ebook", Title: "Ember Ledger is here",
		Body: "The ebook is on your bookcase.", CreatedAt: noticeTime})
	// notify asked for the sending and did not wait for it
	select {
	case <-h.notices.wake:
	default:
		t.Fatal("notify did not ask for the Notice to be sent")
	}
	if len(service.requests()) != 0 {
		t.Fatal("notify sent to a device itself")
	}
	if err := h.notices.deliver(ctx); err != nil {
		t.Fatal(err)
	}
	got := service.requests()
	if len(got) != 2 || got[0].path != "/fcm/send/reader-one-phone" || got[1].path != "/reader-one-tablet" || got[1].host != "web.push.apple.com" {
		t.Fatalf("the push services were asked %d times: %+v", len(got), got)
	}
	for i, device := range []testDevice{phone, tablet} {
		message := device.read(t, got[i])
		if message.Title != "Ember Ledger is here" || message.Body != "The ebook is on your bookcase." || message.URL != "/" ||
			!strings.HasPrefix(message.Tag, "notice-") || message.For != "reader-one" {
			t.Errorf("device %d reads %+v", i, message)
		}
		if len(got[i].body) > 512 {
			t.Errorf("a push of %d bytes is not small", len(got[i].body))
		}
	}
	// Sent once: looking again sends nothing, and each device is recorded as reached.
	if err := h.notices.deliver(ctx); err != nil || len(service.requests()) != 2 {
		t.Errorf("a second look sent again: %d requests, error = %v", len(service.requests()), err)
	}
	devices, err := h.db.PushSubscriptions(ctx, "reader-one")
	if err != nil || len(devices) != 2 || !devices[0].LastOK.Equal(noticeTime) || !devices[1].LastOK.Equal(noticeTime) {
		t.Errorf("devices = %+v, error = %v", devices, err)
	}
}

func TestAdminNoticeReachesOnlyAdminDevices(t *testing.T) {
	service := newPushService(t)
	h := noticeServer(t, service)
	ctx := t.Context()
	keepDevice(t, h, "reader-one", false, "https://fcm.googleapis.com/fcm/send/reader-one-phone")
	first := keepDevice(t, h, "admin-reader", true, "https://fcm.googleapis.com/fcm/send/admin-phone")
	second := keepDevice(t, h, "second-admin", true, "https://updates.push.services.mozilla.com/wpush/v2/second-admin")

	h.notify(ctx, store.Notice{Reader: store.NoticeAdmins, Kind: "join_request", Subject: "new-reader", Title: "new-reader asks to join",
		Body: "Open Readers to answer.", URL: "/readers", CreatedAt: noticeTime})
	if err := h.notices.deliver(ctx); err != nil {
		t.Fatal(err)
	}
	got := service.requests()
	if len(got) != 2 || got[0].path != "/fcm/send/admin-phone" || got[1].path != "/wpush/v2/second-admin" {
		t.Fatalf("the push services were asked %+v", got)
	}
	// each Admin's device is told whose device the hub took it to be
	if message := first.read(t, got[0]); message.Title != "new-reader asks to join" || message.URL != "/readers" || message.For != "admin-reader" {
		t.Errorf("the first Admin reads %+v", message)
	}
	if message := second.read(t, got[1]); message.For != "second-admin" {
		t.Errorf("the second Admin reads %+v", message)
	}

	// An Admin who is one no longer stops hearing the Admins' Notices once the hub has seen them as a Reader.
	if response := hubRequest(h, http.MethodGet, "/api/notices", "second-admin", false, nil); response.Code != http.StatusOK {
		t.Fatalf("GET /api/notices: %d", response.Code)
	}
	h.notify(ctx, store.Notice{Reader: store.NoticeAdmins, Kind: "join_request", Subject: "young-reader", Title: "young-reader asks to join", CreatedAt: noticeTime})
	if err := h.notices.deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if got := service.requests(); len(got) != 3 || got[2].path != "/fcm/send/admin-phone" {
		t.Errorf("after one Admin stepped down the push services were asked %d times", len(got))
	}
}

func TestPushServiceAnswersDecideWhatBecomesOfADevice(t *testing.T) {
	service := newPushService(t)
	h := noticeServer(t, service)
	ctx := t.Context()
	logged := captureLog(t)

	keepDevice(t, h, "reader-one", false, "https://fcm.googleapis.com/fcm/send/gone-410")
	keepDevice(t, h, "reader-one", false, "https://fcm.googleapis.com/fcm/send/gone-404")
	keepDevice(t, h, "reader-one", false, "https://fcm.googleapis.com/fcm/send/refusing")
	keepDevice(t, h, "reader-one", false, "https://fcm.googleapis.com/fcm/send/working")
	service.answers(func(request pushed) (int, string) {
		switch request.path {
		case "/fcm/send/gone-410":
			return http.StatusGone, ""
		case "/fcm/send/gone-404":
			return http.StatusNotFound, ""
		case "/fcm/send/refusing":
			return http.StatusForbidden, ""
		}
		return http.StatusCreated, ""
	})
	send := func(subject string) {
		t.Helper()
		h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "shared", Subject: subject, Title: "Glass Tide is Shared with you", CreatedAt: noticeTime})
		if err := h.notices.deliver(ctx); err != nil {
			t.Fatal(err)
		}
	}
	send("first")
	// 410 and 404 remove the subscription; a refusal does not, yet.
	devices, err := h.db.PushSubscriptions(ctx, "reader-one")
	if err != nil || len(devices) != 2 || devices[0].Endpoint != "https://fcm.googleapis.com/fcm/send/refusing" || devices[0].Failures != 1 ||
		devices[1].Endpoint != "https://fcm.googleapis.com/fcm/send/working" || devices[1].Failures != 0 {
		t.Fatalf("after one Notice the devices are %+v, error = %v", devices, err)
	}
	if len(service.requests()) != 4 {
		t.Fatalf("the push services were asked %d times", len(service.requests()))
	}
	// A device refused time after time is forgotten, and one refusal is forgotten when a message gets through.
	for _, subject := range []string{"second", "third", "fourth"} {
		send(subject)
	}
	if deviceCount(t, h, "reader-one") != 2 {
		t.Fatal("a device was forgotten before its fifth refusal")
	}
	send("fifth")
	if devices, err = h.db.PushSubscriptions(ctx, "reader-one"); err != nil || len(devices) != 1 || devices[0].Endpoint != "https://fcm.googleapis.com/fcm/send/working" {
		t.Fatalf("after five refusals the devices are %+v, error = %v", devices, err)
	}
	// What was logged names a device by its row and never by its address or its keys.
	text := logged.String()
	if !strings.Contains(text, "status=403") {
		t.Errorf("a refusal was not logged: %q", text)
	}
	for _, secret := range []string{"fcm.googleapis.com", "refusing", "gone-410", "https://"} {
		if strings.Contains(text, secret) {
			t.Errorf("the log names an address: %q", text)
		}
	}
}

func TestNoticeWaitsForAPushServiceThatDoesNotAnswer(t *testing.T) {
	service := newPushService(t)
	h := noticeServer(t, service)
	ctx := t.Context()
	logged := captureLog(t)
	device := keepDevice(t, h, "reader-one", false, "https://fcm.googleapis.com/fcm/send/device-secret-address")
	reach := h.notices.push.client.Transport
	h.notices.push.client.Transport = &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("no route")
	}}

	h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "ready", Subject: "reader-one", Title: "Your library is ready", CreatedAt: noticeTime})
	if err := h.notices.deliver(ctx); err == nil {
		t.Fatal("a Notice no push service took was reported as sent")
	}
	if deviceCount(t, h, "reader-one") != 1 {
		t.Fatal("a device was forgotten because the hub could not reach its push service")
	}
	if text := logged.String(); strings.Contains(text, "device-secret-address") || strings.Contains(text, "googleapis") || !strings.Contains(text, "send a Notice to a device") {
		t.Errorf("the log of a push with no answer: %q", text)
	}
	// Once the push service answers, the same Notice goes out, once.
	h.notices.push.client.Transport = reach
	if err := h.notices.deliver(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.notices.deliver(ctx); err != nil {
		t.Fatal(err)
	}
	got := service.requests()
	if len(got) != 1 {
		t.Fatalf("the push service was asked %d times", len(got))
	}
	if message := device.read(t, got[0]); message.Title != "Your library is ready" {
		t.Errorf("the device reads %+v", message)
	}
}

func TestOnlyFreshUnseenNoticesAreSent(t *testing.T) {
	service := newPushService(t)
	h := noticeServer(t, service)
	ctx := t.Context()
	device := keepDevice(t, h, "reader-one", false, "https://fcm.googleapis.com/fcm/send/reader-one-phone")
	h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "shared", Subject: "old", Title: "Shared two days ago", CreatedAt: noticeTime.Add(-48 * time.Hour)})
	h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "shared", Subject: "seen", Title: "Already seen in the app", CreatedAt: noticeTime})
	h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "shared", Subject: "new", Title: "Shared just now", CreatedAt: noticeTime})
	// the Reader with no device at all: nothing to send, and nothing left waiting
	h.notify(ctx, store.Notice{Reader: "reader-two", Kind: "shared", Subject: "new", Title: "Shared just now", CreatedAt: noticeTime})
	kept, err := h.db.Notices(ctx, "reader-one", false, 10)
	if err != nil || len(kept) != 3 {
		t.Fatalf("kept %d, error = %v", len(kept), err)
	}
	for _, notice := range kept {
		if notice.Subject == "seen" {
			if err := h.db.SeeNotices(ctx, "reader-one", false, []int64{notice.ID}, false, noticeTime); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := h.notices.deliver(ctx); err != nil {
		t.Fatal(err)
	}
	got := service.requests()
	if len(got) != 1 {
		t.Fatalf("the push service was asked %d times", len(got))
	}
	if message := device.read(t, got[0]); message.Title != "Shared just now" {
		t.Errorf("the device reads %+v", message)
	}
	if waiting, err := h.db.NoticesToSend(ctx, noticeTime.Add(-noticeFresh), 10); err != nil || len(waiting) != 0 {
		t.Errorf("still waiting: %+v, error = %v", waiting, err)
	}
}

// With the secret a hub keeps Notices; with the address it names itself by
// it also sends them, and its worker stops when the hub closes.
func TestNoticesStartFromTheirSettings(t *testing.T) {
	for name, subject := range map[string]string{"in the app only": "", "to devices": "mailto:book-hoard@example.org"} {
		h, err := Open(t.Context(), Options{ConfigPath: writeConfig(t, config{Services: []service{}}), DBPath: filepath.Join(t.TempDir(), "hub.db"),
			AdminGroup: familyAdminGroup, SecretKey: testSecret(3), PushSubject: subject})
		if err != nil {
			t.Fatal(err)
		}
		if h.notices == nil || !h.Parts()[2].On || h.Parts()[2].Name != "Notices" {
			t.Errorf("%s: Notices are off", name)
		} else if (h.notices.push != nil) != (subject != "") {
			t.Errorf("%s: sending to devices is %v", name, h.notices.push != nil)
		}
		if subject != "" {
			// the key the page subscribes with is the one the secret gives
			key, err := pushSigningKey(testSecret(3))
			if err != nil {
				t.Fatal(err)
			}
			want, err := newPusher(key, subject, time.Now)
			if err != nil || h.notices.push.public != want.public || h.notices.push.subject != subject {
				t.Errorf("the hub signs as %q with another key, error = %v", h.notices.push.subject, err)
			}
			// a Notice kept while the hub runs wakes the worker and does not block the caller
			for i := range 3 {
				h.notify(t.Context(), store.Notice{Reader: "reader-one", Kind: "shared", Subject: string(rune('a' + i)), Title: "Shared"})
			}
		}
		closed := make(chan error, 1)
		go func() { closed <- h.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the hub did not stop", name)
		}
	}
}

func TestTheLibraryRefreshExpiresNoticesSeenLongAgo(t *testing.T) {
	h, db := setupSeries(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	old := now.Add(-store.NoticeRetention - time.Hour)
	for _, subject := range []string{"seen-long-ago", "seen-lately", "never-seen"} {
		if _, err := db.AddNotice(t.Context(), store.Notice{Reader: "reader-one", Kind: "shared", Subject: subject, Title: subject, Body: "A synthetic Notice.", CreatedAt: old}); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := db.Notices(t.Context(), "reader-one", false, 10)
	if err != nil || len(listed) != 3 {
		t.Fatalf("notices = %+v, error = %v", listed, err)
	}
	for _, notice := range listed {
		at := old
		switch notice.Subject {
		case "never-seen":
			continue
		case "seen-lately":
			at = now.Add(-store.NoticeRetention + time.Hour)
		}
		if err := db.SeeNotices(t.Context(), "reader-one", false, []int64{notice.ID}, false, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.series.refresh(t.Context(), func() time.Time { return now }, make(map[int]time.Time)); err != nil {
		t.Fatal(err)
	}
	listed, err = db.Notices(t.Context(), "reader-one", false, 10)
	if err != nil || len(listed) != 2 {
		t.Fatalf("after the refresh: %+v, error = %v", listed, err)
	}
	for _, notice := range listed {
		if notice.Subject == "seen-long-ago" {
			t.Error("a Notice seen more than 90 days ago was kept")
		}
	}
	// A Notice is told once: the one that was deleted may be told again.
	if added, err := db.AddNotice(t.Context(), store.Notice{Reader: "reader-one", Kind: "shared", Subject: "seen-lately", Title: "again", Body: "A synthetic Notice."}); err != nil || added {
		t.Errorf("a kept Notice was added again: %v, %v", added, err)
	}
}
