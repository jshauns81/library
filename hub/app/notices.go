package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// A Notice is one thing the hub tells a Reader: a Book they asked for is
// here, something was Shared with them, their library is ready, or, for the
// Admins, a Join request arrived. Every Notice is kept in the list the app
// shows. When HUB_PUSH_SUBJECT is set, a Notice is also sent to each device
// whose Reader asked to be told there.
//
// A Notice says what happened in a few words. It never carries a Book's text
// or a secret, and the hub cuts what it is given to a title and a line.

const (
	noticeMostTitle = 120
	noticeMostBody  = 300
	noticeMostURL   = 200
	// noticeFresh is how old a Notice may be and still be sent to a device.
	// It is also how long a push service holds one for a device out of reach.
	noticeFresh = pushLife
	// noticeSweep is how often the hub looks for a Notice it could not send.
	noticeSweep = 10 * time.Minute
	// pushGiveUp is how many refusals in a row end a device's subscription.
	pushGiveUp = 5
)

// noticeHub holds what Notices need. The Server's is nil while they are off.
type noticeHub struct {
	db  *store.Store
	now func() time.Time
	// push sends to devices; nil keeps Notices in the app only.
	push *pusher
	// wake asks for the Notices not yet sent to be sent now.
	wake chan struct{}
}

// startNotices switches Notices on when the hub has its secret, and sending
// to devices when it also has the address it names itself by.
func (h *Server) startNotices(opts Options, clock poll.Clock) {
	if h.vault == nil || h.db == nil {
		return
	}
	n := &noticeHub{db: h.db, now: func() time.Time { return poll.NowUTC(clock) }, wake: make(chan struct{}, 1)}
	h.notices = n
	if opts.PushSubject == "" {
		return
	}
	key, err := pushSigningKey(opts.SecretKey)
	if err == nil {
		n.push, err = newPusher(key, opts.PushSubject, n.now)
	}
	if err != nil {
		poll.LogFailure("make the key Notices are signed with", err)
		return
	}
	h.workers.Go(func() { poll.Schedule(h.runContext(), clock, noticeSweep, n.wake, n.deliver) })
}

// clip cuts text to at most a number of characters, at a character.
func clip(text string, most int) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= most {
		return text
	}
	runes := []rune(text)
	return strings.TrimSpace(string(runes[:most-1])) + "…"
}

// localPath returns an address when it is a page of the hub, and the
// bookcase otherwise: a Notice never opens another site.
func localPath(address string) string {
	if !strings.HasPrefix(address, "/") || strings.HasPrefix(address, "//") || len(address) > noticeMostURL ||
		strings.ContainsFunc(address, func(c rune) bool { return c <= ' ' || c == '\\' || c > '~' }) {
		return "/"
	}
	return address
}

// notify keeps a Notice for a Reader, or for the Admins when its Reader is
// store.NoticeAdmins, and sends it to their devices soon after. The same
// news is kept once. It never fails its caller and never waits for a device:
// what goes wrong is logged.
func (h *Server) notify(ctx context.Context, n store.Notice) {
	if h.db == nil {
		return
	}
	if n.Reader != store.NoticeAdmins {
		n.Reader = strings.ToLower(strings.TrimSpace(n.Reader))
	}
	n.Title, n.Body, n.URL = clip(n.Title, noticeMostTitle), clip(n.Body, noticeMostBody), localPath(n.URL)
	if n.Reader == "" || n.Kind == "" || n.Title == "" {
		log.Printf("keep a Notice: one with no Reader, kind or title was not kept")
		return
	}
	added, err := h.db.AddNotice(ctx, n)
	if err != nil {
		poll.LogFailure("keep a Notice", err)
		return
	}
	if added && h.notices != nil {
		h.notices.sendSoon()
	}
}

func (n *noticeHub) sendSoon() {
	if n.push == nil {
		return
	}
	select {
	case n.wake <- struct{}{}:
	default: // already asked for
	}
}

// pushMessage is what a device is sent. It is small: what the list shows,
// where a tap goes, and whose device the hub took this to be.
type pushMessage struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag"`
	For   string `json:"for"`
}

var errUnreached = errors.New("no push service answered")

// deliver sends each Notice not yet sent to the devices that asked for it.
// A Notice no push service could be reached for is tried again later.
func (n *noticeHub) deliver(ctx context.Context) error {
	if n.push == nil {
		return nil
	}
	read, cancel := context.WithTimeout(ctx, store.Timeout)
	pending, err := n.db.NoticesToSend(read, n.now().Add(-noticeFresh), 50)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			poll.LogFailure("read the Notices to send", err)
		}
		return err
	}
	var later error
	for _, notice := range pending {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		message := pushMessage{Title: notice.Title, Body: notice.Body, URL: localPath(notice.URL), Tag: "notice-" + strconv.FormatInt(notice.ID, 10)}
		devices, reached, err := n.sendAll(ctx, notice.Reader, message)
		if err != nil {
			later = err
			continue
		}
		if devices > 0 && reached == 0 {
			later = errUnreached
			continue
		}
		// recorded even while the hub is stopping, so it is not sent again when the hub starts
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), store.Timeout)
		err = n.db.MarkNoticeSent(write, notice.ID, n.now())
		cancel()
		if err != nil {
			poll.LogFailure("record a Notice as sent", err)
			later = err
		}
	}
	return later
}

// sendAll sends one message to every device of a Reader, or of the Admins.
// It reports how many devices there were and how many of their push services
// answered at all.
func (n *noticeHub) sendAll(ctx context.Context, reader string, message pushMessage) (devices, reached int, err error) {
	read, cancel := context.WithTimeout(ctx, store.Timeout)
	subscriptions, err := n.db.PushSubscriptions(read, reader)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			poll.LogFailure("read the devices to tell", err)
		}
		return 0, 0, err
	}
	for _, device := range subscriptions {
		if ctx.Err() != nil {
			return len(subscriptions), reached, ctx.Err()
		}
		// the device shows the Notice only while it is still kept for this Reader
		message.For = device.Reader
		body, err := json.Marshal(message)
		if err != nil {
			return len(subscriptions), reached, err
		}
		if n.sendOne(ctx, device, body) {
			reached++
		}
	}
	return len(subscriptions), reached, nil
}

// sendOne sends to one device and keeps what its push service said: a device
// it no longer knows is forgotten, and so is one it keeps refusing. It
// reports whether the push service answered.
func (n *noticeHub) sendOne(ctx context.Context, device store.PushSubscription, body []byte) bool {
	outcome, status, err := n.push.send(ctx, device, body)
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), store.Timeout)
	defer cancel()
	switch outcome {
	case pushSent:
		err = n.db.PushSent(write, device.ID, n.now())
	case pushGone:
		err = n.db.DeletePushSubscription(write, device.ID)
	case pushRefused:
		// the device is named by its row, never by its address
		log.Printf("send a Notice to a device: refused device=%d status=%d", device.ID, status)
		var refusals int
		if refusals, err = n.db.PushRefused(write, device.ID); err == nil && refusals >= pushGiveUp {
			err = n.db.DeletePushSubscription(write, device.ID)
		}
	default:
		if ctx.Err() == nil {
			poll.LogFailure("send a Notice to a device", err)
		}
		return false
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		poll.LogFailure("record what a push service said", err)
	}
	return true
}
