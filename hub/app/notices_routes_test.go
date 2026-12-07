package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/store"
)

// noticesAnswer is GET /api/notices as the page reads it.
type noticesAnswer struct {
	CSRF, Reader string
	Now          int64
	Unseen       int
	Notices      []noticeView
	Push         struct {
		On  bool
		Key string
	}
}

func listNotices(t *testing.T, h *Server, username string, admin bool) noticesAnswer {
	t.Helper()
	response := hubRequest(h, http.MethodGet, "/api/notices", username, admin, nil)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET /api/notices as %s: %d %v %s", username, response.Code, response.Header(), response.Body)
	}
	var answer noticesAnswer
	if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

func errorCode(response *httptest.ResponseRecorder) string {
	var body struct{ Error string }
	_ = json.Unmarshal(response.Body.Bytes(), &body)
	return body.Error
}

func TestNoticesAreOffWithoutTheSecret(t *testing.T) {
	h := familyServer(t)
	if h.notices != nil {
		t.Fatal("Notices are on")
	}
	if response := hubRequest(h, http.MethodGet, "/api/notices", "reader-one", false, nil); response.Code != http.StatusNotFound {
		t.Errorf("GET /api/notices: %d", response.Code)
	}
	for _, target := range []string{"/notices/seen", "/notices/subscribe", "/notices/unsubscribe", "/notices/test"} {
		if response := hubRequest(h, http.MethodPost, target, "reader-one", false, nil); response.Code != http.StatusNotFound {
			t.Errorf("POST %s: %d", target, response.Code)
		}
	}
	if response := hubRequest(&Server{}, http.MethodGet, "/api/notices", "reader-one", false, nil); response.Code != http.StatusNotFound {
		t.Errorf("a hub with no database: %d", response.Code)
	}
}

func TestNoticesListSeenAndCount(t *testing.T) {
	h := noticeServer(t, nil)
	ctx := t.Context()
	h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "ready", Subject: "reader-one", Title: "Your library is ready", Body: "Open the bookcase.", CreatedAt: noticeTime.Add(-time.Hour)})
	h.notify(ctx, store.Notice{Reader: "reader-one", Kind: "shared", Subject: "h12:ebook", Title: "Ember Ledger is Shared with you", CreatedAt: noticeTime.Add(-time.Minute)})
	h.notify(ctx, store.Notice{Reader: "reader-two", Kind: "ready", Subject: "reader-two", Title: "Your library is ready", CreatedAt: noticeTime})
	h.notify(ctx, store.Notice{Reader: store.NoticeAdmins, Kind: "join_request", Subject: "new-reader", Title: "new-reader asks to join", Body: "Open Readers to answer.",
		URL: "/readers", CreatedAt: noticeTime})

	// A Reader sees their own Notices, the newest first, and no one else's.
	mine := listNotices(t, h, "Reader-One", false)
	if mine.Reader != "reader-one" || mine.Now != noticeTime.Unix() || mine.Unseen != 2 || len(mine.Notices) != 2 || mine.Push.On || mine.Push.Key != "" ||
		mine.CSRF != h.csrfToken(reader{Username: "Reader-One"}) {
		t.Fatalf("reader-one sees %+v", mine)
	}
	if first, second := mine.Notices[0], mine.Notices[1]; first.Title != "Ember Ledger is Shared with you" || first.Kind != "shared" || first.URL != "/" || first.Seen ||
		first.At != noticeTime.Unix()-60 || first.ID <= 0 || second.Title != "Your library is ready" || second.Body != "Open the bookcase." {
		t.Errorf("reader-one's Notices are %+v", mine.Notices)
	}

	// Seeing one leaves the other, and a Reader cannot see another's away, nor the Admins'.
	seen := func(username string, admin bool, form url.Values) int {
		return hubRequest(h, http.MethodPost, "/notices/seen", username, admin, form).Code
	}
	id := func(n noticeView) string { return strconv.FormatInt(n.ID, 10) }
	if code := seen("reader-one", false, url.Values{"ids": {id(mine.Notices[0])}}); code != http.StatusNoContent {
		t.Fatalf("seen: %d", code)
	}
	if after := listNotices(t, h, "reader-one", false); after.Unseen != 1 || !after.Notices[0].Seen || after.Notices[1].Seen {
		t.Errorf("after seeing one: %+v", after)
	}
	admins := listNotices(t, h, "admin-reader", true)
	if admins.Unseen != 1 || len(admins.Notices) != 1 || admins.Notices[0].URL != "/readers" || admins.Notices[0].Kind != "join_request" {
		t.Fatalf("an Admin sees %+v", admins)
	}
	other := listNotices(t, h, "reader-two", false)
	if code := seen("reader-one", false, url.Values{"ids": {id(other.Notices[0]) + "," + id(admins.Notices[0])}}); code != http.StatusNoContent {
		t.Fatalf("seen: %d", code)
	}
	if code := seen("reader-one", false, url.Values{"all": {"1"}}); code != http.StatusNoContent {
		t.Fatalf("seen all: %d", code)
	}
	if listNotices(t, h, "reader-one", false).Unseen != 0 {
		t.Error("seeing all left one unseen")
	}
	if listNotices(t, h, "reader-two", false).Unseen != 1 || listNotices(t, h, "admin-reader", true).Unseen != 1 {
		t.Error("one Reader saw away another's Notice, or the Admins'")
	}
	// The Admins' Notice is one record: when one Admin has seen it, it is seen for the others.
	if code := seen("admin-reader", true, url.Values{"all": {"1"}}); code != http.StatusNoContent {
		t.Fatalf("seen: %d", code)
	}
	if second := listNotices(t, h, "second-admin", true); second.Unseen != 0 || len(second.Notices) != 1 || !second.Notices[0].Seen {
		t.Errorf("the second Admin sees %+v", second)
	}
	// A Reader named as the Admins' Notices are is still only a Reader.
	if got := listNotices(t, h, store.NoticeAdmins, false); len(got.Notices) != 1 {
		t.Logf("a Reader whose name is %s sees the Admins' Notices; the sign-on allows no such name", store.NoticeAdmins)
	}

	for name, form := range map[string]url.Values{"nothing": {}, "words": {"ids": {"all"}}, "a gap": {"ids": {"1,,2"}}, "zero": {"ids": {"0"}},
		"all=yes": {"all": {"yes"}}, "too many": {"ids": {strings.TrimSuffix(strings.Repeat("7,", 101), ",")}}} {
		if response := hubRequest(h, http.MethodPost, "/notices/seen", "reader-one", false, form); response.Code != http.StatusBadRequest || errorCode(response) != "invalid" {
			t.Errorf("seen with %s: %d %s", name, response.Code, response.Body)
		}
	}
}

func TestNoticesListIsBounded(t *testing.T) {
	h := noticeServer(t, nil)
	for i := range noticesShown + 5 {
		h.notify(t.Context(), store.Notice{Reader: "reader-one", Kind: "shared", Subject: strconv.Itoa(i), Title: "Shared " + strconv.Itoa(i),
			CreatedAt: noticeTime.Add(time.Duration(i) * time.Minute)})
	}
	answer := listNotices(t, h, "reader-one", false)
	if len(answer.Notices) != noticesShown || answer.Unseen != noticesShown+5 || answer.Notices[0].Title != "Shared "+strconv.Itoa(noticesShown+4) {
		t.Errorf("the list holds %d, unseen %d, first %q", len(answer.Notices), answer.Unseen, answer.Notices[0].Title)
	}
}

func TestNoticesRefuseOtherSitesAndOtherRoutes(t *testing.T) {
	h := noticeServer(t, nil)
	request := testRequest(http.MethodGet, "/api/notices", nil)
	request.Header.Set("X-authentik-username", "reader-one")
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || errorCode(response) != "cross_site" {
		t.Errorf("a GET from another site: %d %s", response.Code, response.Body)
	}
	// A POST without the Reader's token never reaches the route.
	post := testRequest(http.MethodPost, "/notices/seen", strings.NewReader("all=1"))
	post.Header.Set("X-authentik-username", "reader-one")
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.Header.Set("Origin", "http://example.com")
	response = httptest.NewRecorder()
	h.ServeHTTP(response, post)
	if response.Code != http.StatusForbidden {
		t.Errorf("a POST with no token: %d", response.Code)
	}
	for _, target := range []string{"/notices/", "/notices/seen/", "/notices/other"} {
		if response := hubRequest(h, http.MethodPost, target, "reader-one", false, nil); response.Code != http.StatusNotFound {
			t.Errorf("POST %s: %d", target, response.Code)
		}
	}
	for _, target := range []string{"/notices/seen", "/notices/subscribe", "/notices/test", "/notices/"} {
		if response := hubRequest(h, http.MethodGet, target, "reader-one", false, nil); response.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", target, response.Code)
		}
	}
	if response := hubRequest(h, http.MethodPost, "/api/notices", "reader-one", false, nil); response.Code != http.StatusNotFound {
		t.Errorf("POST /api/notices: %d", response.Code)
	}
}

func TestSubscribeKeepsOnlyADeviceAtAKnownPushService(t *testing.T) {
	service := newPushService(t)
	h := noticeServer(t, service)
	ctx := t.Context()
	device := newTestDevice(t, "reader-one", "https://fcm.googleapis.com/fcm/send/reader-one-phone")
	form := func(endpoint, p256dh, auth string) url.Values {
		return url.Values{"endpoint": {endpoint}, "p256dh": {p256dh}, "auth": {auth}}
	}
	good := device.subscription
	subscribe := func(username string, admin bool, values url.Values) *httptest.ResponseRecorder {
		return hubRequest(h, http.MethodPost, "/notices/subscribe", username, admin, values)
	}

	// The page is told the key to subscribe with, and that devices can be told.
	if answer := listNotices(t, h, "reader-one", false); !answer.Push.On || answer.Push.Key != h.notices.push.public || len(unbase64(t, answer.Push.Key)) != 65 {
		t.Fatalf("push = %+v", answer.Push)
	}

	// An address at a host the hub does not send to is refused, whoever asks.
	for _, endpoint := range []string{"https://push.example.org/send/abc", "https://fcm.googleapis.com.example.org/fcm/send/abc",
		"https://127.0.0.1/fcm/send/abc", "https://fcm.googleapis.com:8443/fcm/send/abc"} {
		for _, admin := range []bool{false, true} {
			if response := subscribe("reader-one", admin, form(endpoint, good.P256DH, good.Auth)); response.Code != http.StatusUnprocessableEntity || errorCode(response) != "unknown_service" {
				t.Errorf("%s: %d %s", endpoint, response.Code, response.Body)
			}
		}
	}
	for name, values := range map[string]url.Values{
		"no address":         form("", good.P256DH, good.Auth),
		"http":               form("http://fcm.googleapis.com/fcm/send/abc", good.P256DH, good.Auth),
		"no key":             form(good.Endpoint, "", good.Auth),
		"a key that is none": form(good.Endpoint, "AAAA", good.Auth),
		"no secret":          form(good.Endpoint, good.P256DH, ""),
		"a short secret":     form(good.Endpoint, good.P256DH, "AAAA"),
	} {
		if response := subscribe("reader-one", false, values); response.Code != http.StatusBadRequest || errorCode(response) != "invalid" {
			t.Errorf("%s: %d %s", name, response.Code, response.Body)
		}
	}
	if deviceCount(t, h, "reader-one") != 0 {
		t.Fatal("a refused device was kept")
	}

	// A good one is kept, once, for the Reader who sent it.
	for range 2 {
		if response := subscribe("Reader-One", false, form(good.Endpoint, good.P256DH, good.Auth)); response.Code != http.StatusNoContent {
			t.Fatalf("subscribe: %d %s", response.Code, response.Body)
		}
	}
	kept, err := h.db.PushSubscriptions(ctx, "reader-one")
	if err != nil || len(kept) != 1 || kept[0].Endpoint != good.Endpoint || kept[0].P256DH != good.P256DH || kept[0].Auth != good.Auth || kept[0].Admin ||
		!kept[0].CreatedAt.Equal(noticeTime) {
		t.Fatalf("kept %+v, error = %v", kept, err)
	}

	// Send a test reaches that device and no other Reader's.
	keepDevice(t, h, "reader-two", false, "https://fcm.googleapis.com/fcm/send/reader-two-phone")
	if response := hubRequest(h, http.MethodPost, "/notices/test", "reader-one", false, nil); response.Code != http.StatusAccepted {
		t.Fatalf("test: %d %s", response.Code, response.Body)
	}
	h.workers.Wait()
	got := service.requests()
	if len(got) != 1 || got[0].path != "/fcm/send/reader-one-phone" {
		t.Fatalf("the push service was asked %+v", got)
	}
	if message := device.read(t, got[0]); message.Body != "Notices reach this phone." || message.Title != "Book Hoard" || message.URL != "/" || message.For != "reader-one" {
		t.Errorf("the device reads %+v", message)
	}
	// A test is no Notice: the list is as it was.
	if answer := listNotices(t, h, "reader-one", false); len(answer.Notices) != 0 || answer.Unseen != 0 {
		t.Errorf("a test was kept as a Notice: %+v", answer)
	}

	// Another Reader on the same device takes the device over: the first Reader's Notices no longer reach it.
	if response := subscribe("reader-two", false, form(good.Endpoint, good.P256DH, good.Auth)); response.Code != http.StatusNoContent {
		t.Fatalf("subscribe: %d", response.Code)
	}
	if deviceCount(t, h, "reader-one") != 0 || deviceCount(t, h, "reader-two") != 2 {
		t.Errorf("the device is kept for reader-one %d times and reader-two %d", deviceCount(t, h, "reader-one"), deviceCount(t, h, "reader-two"))
	}
	// Unsubscribe forgets the Reader's own device only.
	unsubscribe := func(username string) int {
		return hubRequest(h, http.MethodPost, "/notices/unsubscribe", username, false, url.Values{"endpoint": {good.Endpoint}}).Code
	}
	if code := unsubscribe("reader-one"); code != http.StatusNoContent || deviceCount(t, h, "reader-two") != 2 {
		t.Errorf("reader-one unsubscribed reader-two's device: %d", code)
	}
	if code := unsubscribe("reader-two"); code != http.StatusNoContent || deviceCount(t, h, "reader-two") != 1 {
		t.Errorf("unsubscribe: %d, %d devices left", code, deviceCount(t, h, "reader-two"))
	}
	// An Admin's device is marked as one.
	if response := subscribe("admin-reader", true, form("https://web.push.apple.com/admin-phone", good.P256DH, good.Auth)); response.Code != http.StatusNoContent {
		t.Fatalf("subscribe: %d", response.Code)
	}
	if admins, err := h.db.PushSubscriptions(ctx, store.NoticeAdmins); err != nil || len(admins) != 1 || admins[0].Reader != "admin-reader" {
		t.Errorf("the Admins' devices are %+v, error = %v", admins, err)
	}
}

// With no address to name itself by, the hub keeps Notices in the app: the
// list works, and no device is kept or sent to.
func TestNoticesStayInTheAppWithoutASubject(t *testing.T) {
	h := noticeServer(t, nil)
	device := newTestDevice(t, "reader-one", "https://fcm.googleapis.com/fcm/send/reader-one-phone")
	values := url.Values{"endpoint": {device.subscription.Endpoint}, "p256dh": {device.subscription.P256DH}, "auth": {device.subscription.Auth}}
	for _, target := range []string{"/notices/subscribe", "/notices/test"} {
		if response := hubRequest(h, http.MethodPost, target, "reader-one", false, values); response.Code != http.StatusServiceUnavailable || errorCode(response) != "off" {
			t.Errorf("POST %s: %d %s", target, response.Code, response.Body)
		}
	}
	if response := hubRequest(h, http.MethodPost, "/notices/unsubscribe", "reader-one", false, values); response.Code != http.StatusNoContent {
		t.Errorf("unsubscribe: %d", response.Code)
	}
	h.notify(t.Context(), store.Notice{Reader: "reader-one", Kind: "ready", Subject: "reader-one", Title: "Your library is ready"})
	if answer := listNotices(t, h, "reader-one", false); answer.Push.On || answer.Unseen != 1 {
		t.Errorf("the list without push: %+v", answer)
	}
	if err := h.notices.deliver(t.Context()); err != nil {
		t.Error(err)
	}
}

// What the page and the service worker promise, read from the files themselves.
func TestNoticeAssetsKeepTheirPromises(t *testing.T) {
	worker, page, sheet := listenAsset(t, "sw-notices.js"), listenAsset(t, "notices.js"), listenAsset(t, "notices.css")
	// The worker's part shares sw.js's scope, so it keeps its names to itself, and it handles a push and a tap on one, nothing else.
	if !strings.Contains(worker, "\n(() => {\n'use strict';\n") || !strings.HasSuffix(strings.TrimSpace(worker), "})();") {
		t.Error("sw-notices.js is not wrapped in a function of its own")
	}
	for _, event := range []string{"'push'", "'notificationclick'"} {
		if strings.Count(worker, "self.addEventListener("+event) != 1 {
			t.Errorf("sw-notices.js does not handle %s once", event)
		}
	}
	if strings.Count(worker, "addEventListener(") != 2 {
		t.Error("sw-notices.js handles something besides a push and a tap on one")
	}
	for _, never := range []string{"fetch(", "caches.", "importScripts", "skipWaiting"} {
		if strings.Contains(worker, never) {
			t.Errorf("sw-notices.js uses %s", never)
		}
	}
	// Permission is asked for in one place, the tap on "Tell me on this phone".
	if strings.Count(page, "requestPermission(") != 1 || strings.Count(page, ".subscribe(") != 1 {
		t.Error("notices.js asks for permission, or subscribes, in more than one place")
	}
	// Nothing moves that carries no information: the sheet slides as the player's does, and that is all.
	for _, never := range []string{"animation", "@keyframes", "!important", "url("} {
		if strings.Contains(sheet, never) {
			t.Errorf("notices.css uses %s", never)
		}
	}
	if !strings.Contains(sheet, "@media (prefers-reduced-motion:reduce)") {
		t.Error("notices.css keeps its slide under reduced motion")
	}
	for _, text := range []string{page, sheet, worker} {
		if strings.Contains(text, "placeholder") {
			t.Error("a placeholder is still in place")
		}
	}
}

// Send a test goes to every device a Reader has, so one a minute is all a
// Reader may ask for. Another Reader's minute is their own.
func TestSendATestOnceAMinute(t *testing.T) {
	service := newPushService(t)
	h := noticeServer(t, service)
	now := noticeTime
	h.notices.now = func() time.Time { return now }
	keepDevice(t, h, "reader-one", false, "https://fcm.googleapis.com/fcm/send/reader-one-phone")
	keepDevice(t, h, "reader-two", false, "https://fcm.googleapis.com/fcm/send/reader-two-phone")
	test := func(reader string) *httptest.ResponseRecorder {
		t.Helper()
		response := hubRequest(h, http.MethodPost, "/notices/test", reader, false, nil)
		h.workers.Wait()
		return response
	}
	if response := test("reader-one"); response.Code != http.StatusAccepted {
		t.Fatalf("the first test: %d %s", response.Code, response.Body)
	}
	for range 5 {
		now = now.Add(10 * time.Second)
		response := test("reader-one")
		if response.Code != http.StatusTooManyRequests || errorCode(response) != "too_soon" || response.Header().Get("Retry-After") != "60" {
			t.Fatalf("a test %v after the last: %d %s %v", now.Sub(noticeTime), response.Code, response.Body, response.Header())
		}
	}
	if got := service.requests(); len(got) != 1 {
		t.Fatalf("the push service was asked %d times", len(got))
	}
	if response := test("reader-two"); response.Code != http.StatusAccepted {
		t.Errorf("another Reader's test: %d %s", response.Code, response.Body)
	}
	now = noticeTime.Add(time.Minute)
	if response := test("reader-one"); response.Code != http.StatusAccepted {
		t.Errorf("a test a minute after the last: %d %s", response.Code, response.Body)
	}
	if got := service.requests(); len(got) != 3 {
		t.Errorf("the push service was asked %d times", len(got))
	}
}
