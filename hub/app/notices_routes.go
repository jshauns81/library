package app

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// noticesShown is how many Notices the list holds, the newest first.
const noticesShown = 50

// noticeView is one Notice as the page lists it. At is in seconds.
type noticeView struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	At    int64  `json:"at"`
	Seen  bool   `json:"seen"`
}

// serveNotices answers /api/notices and the routes under /notices/. A
// Reader reaches only their own Notices and devices; an Admin also reaches
// the Notices the Admins share.
func (h *Server) serveNotices(w http.ResponseWriter, r *http.Request, who reader) {
	n, name := h.notices, readerName(who)
	if n == nil || name == "" {
		h.notFound(w, r, who)
		return
	}
	if crossSite(r) {
		apiError(w, http.StatusForbidden, "cross_site")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), store.Timeout)
	defer cancel()
	get := r.Method == http.MethodGet
	var err error
	switch path := r.URL.EscapedPath(); {
	case path == "/api/notices" && get:
		err = n.list(ctx, w, name, who.Admin, h.csrfToken(who))
	case path == "/notices/seen" && !get:
		ids, all, ok := seenForm(r)
		if !ok {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		if err = n.db.SeeNotices(ctx, name, who.Admin, ids, all, n.now()); err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
	case path == "/notices/subscribe" && !get:
		err = n.subscribe(ctx, w, r, name, who.Admin)
	case path == "/notices/unsubscribe" && !get:
		// A device the hub never kept is no error: what the Reader asked for holds either way.
		if err = n.db.DeleteReaderPushSubscription(ctx, name, r.PostForm.Get("endpoint")); err == nil {
			w.WriteHeader(http.StatusNoContent)
		}
	case path == "/notices/test" && !get:
		if n.push == nil {
			apiError(w, http.StatusServiceUnavailable, "off")
			return
		}
		// A test goes to every device the Reader has: one a minute is plenty to see it arrive.
		if !n.mayTest(name) {
			w.Header().Set("Retry-After", strconv.Itoa(int(noticeTestEvery/time.Second)))
			apiError(w, http.StatusTooManyRequests, "too_soon")
			return
		}
		h.background(func() {
			ctx, cancel := context.WithTimeout(h.runContext(), time.Minute)
			defer cancel()
			_, _ = n.sendAll(ctx, name, pushMessage{Title: "Book Hoard", Body: "Notices reach this phone.", URL: "/", Tag: "notice-test"}, nil)
		})
		w.WriteHeader(http.StatusAccepted)
	default:
		h.notFound(w, r, who)
	}
	if err != nil {
		if r.Context().Err() == nil {
			poll.LogFailure("notices", err)
		}
		apiError(w, http.StatusServiceUnavailable, "store")
	}
}

// list answers the page with the Reader's Notices, how many are unseen, and
// whether a device can be told and with which key.
func (n *noticeHub) list(ctx context.Context, w http.ResponseWriter, name string, admin bool, csrf string) error {
	notices, err := n.db.Notices(ctx, name, admin, noticesShown)
	if err != nil {
		return err
	}
	unseen, err := n.db.UnseenNotices(ctx, name, admin)
	if err != nil {
		return err
	}
	type push struct {
		On  bool   `json:"on"`
		Key string `json:"key,omitempty"`
	}
	answer := struct {
		CSRF    string       `json:"csrf"`
		Reader  string       `json:"reader"`
		Now     int64        `json:"now"`
		Unseen  int          `json:"unseen"`
		Notices []noticeView `json:"notices"`
		Push    push         `json:"push"`
	}{CSRF: csrf, Reader: name, Now: n.now().Unix(), Unseen: unseen, Notices: []noticeView{}}
	for _, notice := range notices {
		answer.Notices = append(answer.Notices, noticeView{ID: notice.ID, Kind: notice.Kind, Title: notice.Title, Body: notice.Body,
			URL: localPath(notice.URL), At: notice.CreatedAt.Unix(), Seen: !notice.SeenAt.IsZero()})
	}
	if n.push != nil {
		answer.Push = push{On: true, Key: n.push.public}
		// A Reader's devices hear the Admins' Notices only while that Reader is an Admin.
		if err := n.db.SetPushAdmin(ctx, name, admin); err != nil {
			return err
		}
	}
	sendJSON(w, answer)
	return nil
}

// seenForm reads which Notices a Reader has seen: all=1, or ids=1,2,3.
func seenForm(r *http.Request) (ids []int64, all, ok bool) {
	if r.PostForm.Get("all") == "1" {
		return nil, true, true
	}
	for text := range strings.SplitSeq(r.PostForm.Get("ids"), ",") {
		id, err := strconv.ParseInt(text, 10, 64)
		if err != nil || id <= 0 || len(ids) >= 2*noticesShown {
			return nil, false, false
		}
		ids = append(ids, id)
	}
	return ids, false, true
}

// subscribe keeps a device that asked to be told. The device's address is
// the Reader's to give, so it is kept only when it names a push service the
// hub sends to.
func (n *noticeHub) subscribe(ctx context.Context, w http.ResponseWriter, r *http.Request, name string, admin bool) error {
	if n.push == nil {
		apiError(w, http.StatusServiceUnavailable, "off")
		return nil
	}
	endpoint, p256dh, auth := r.PostForm.Get("endpoint"), r.PostForm.Get("p256dh"), r.PostForm.Get("auth")
	if _, err := pushEndpoint(endpoint); err != nil {
		if errors.Is(err, errPushUnknown) {
			apiError(w, http.StatusUnprocessableEntity, "unknown_service")
		} else {
			apiError(w, http.StatusBadRequest, "invalid")
		}
		return nil
	}
	if _, _, err := pushDevice(p256dh, auth); err != nil {
		apiError(w, http.StatusBadRequest, "invalid")
		return nil
	}
	err := n.db.SavePushSubscription(ctx, store.PushSubscription{Reader: name, Admin: admin, Endpoint: endpoint,
		P256DH: strings.TrimRight(p256dh, "="), Auth: strings.TrimRight(auth, "="), CreatedAt: n.now()})
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
	return err
}
