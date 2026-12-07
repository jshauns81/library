package app

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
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
	// pushRetries is how many more times a Notice is sent to a device whose
	// push service did not take it, once another device has taken it.
	pushRetries = 3
	// noticeTestEvery is how often one Reader may send themselves a test.
	noticeTestEvery = time.Minute
)

// noticeAgain names the kinds of Notice that are news each time they
// happen. A Book a Reader asked for can arrive, be taken away and arrive
// again: once they have seen the first Notice, the second arrival is told.
// Every other kind is told once for its subject: a share has its own number,
// so Sharing a Book again is already other news, and a Series or a library
// that gains a Book is not Shared afresh.
var noticeAgain = map[string]bool{"book_here": true}

// noticeHub holds what Notices need. The Server's is nil while they are off.
type noticeHub struct {
	db  *store.Store
	now func() time.Time
	// push sends to devices; nil keeps Notices in the app only.
	push *pusher
	// wake asks for the Notices not yet sent to be sent now.
	wake chan struct{}
	// owed holds, for a Notice already recorded as sent, the devices whose
	// push service did not take it and how often each was tried again. Only
	// deliver touches it. It is not kept across a restart: the Notice itself
	// is in the app's list.
	owed map[int64]*owedNotice

	mutex sync.Mutex
	// tested is when each Reader last sent themselves a test.
	tested map[string]time.Time
}

type owedNotice struct {
	notice store.Notice
	tries  map[int64]int // by device
}

// mayTest reports whether a Reader may send themselves a test now, and
// counts it when they may: one every noticeTestEvery.
func (n *noticeHub) mayTest(reader string) bool {
	now := n.now()
	n.mutex.Lock()
	defer n.mutex.Unlock()
	if last, ok := n.tested[reader]; ok && now.Sub(last) >= 0 && now.Sub(last) < noticeTestEvery {
		return false
	}
	if n.tested == nil || len(n.tested) >= 1024 {
		n.tested = make(map[string]time.Time)
	}
	n.tested[reader] = now
	return true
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
// news, which is a kind and a subject, is kept once; a kind in noticeAgain
// is told again when the Reader has seen the earlier one. A caller tells of
// a thing when it happens, not on every pass. notify never fails its caller
// and never waits for a device: what goes wrong is logged.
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
	if err == nil && !added && noticeAgain[n.Kind] {
		added, err = h.db.RenewNotice(ctx, n)
	}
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

func noticeMessage(notice store.Notice) pushMessage {
	return pushMessage{Title: notice.Title, Body: notice.Body, URL: localPath(notice.URL), Tag: "notice-" + strconv.FormatInt(notice.ID, 10)}
}

// deliver sends each Notice not yet sent to the devices that asked for it.
//
// A Notice is recorded as sent once the push service of any one device has
// taken it, or when there is no device left that could take it: the Reader
// has none, or each is gone or refused it outright. Until then it stays to
// be sent, and is tried on every pass while it is fresh.
//
// A device whose push service says it no longer knows it (404, 410) is
// forgotten. One that gave no answer, or said to come back (429, 5xx), is
// owed the Notice: it is tried pushRetries more times on later passes and
// then let be. deliver reports an error while anything is still to be tried,
// so the next pass comes soon.
func (n *noticeHub) deliver(ctx context.Context) error {
	if n.push == nil {
		return nil
	}
	// what earlier passes left owed, before anything new joins it
	later := n.sendOwed(ctx)
	read, cancel := context.WithTimeout(ctx, store.Timeout)
	pending, err := n.db.NoticesToSend(read, n.now().Add(-noticeFresh), 50)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			poll.LogFailure("read the Notices to send", err)
		}
		return err
	}
	for _, notice := range pending {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		told, err := n.sendAll(ctx, notice.Reader, noticeMessage(notice), nil)
		if err != nil {
			later = err
			continue
		}
		if told.took == 0 && len(told.later) > 0 {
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
			continue
		}
		if len(told.later) > 0 {
			owed := &owedNotice{notice: notice, tries: make(map[int64]int, len(told.later))}
			for _, device := range told.later {
				owed.tries[device] = 0
			}
			if n.owed == nil {
				n.owed = make(map[int64]*owedNotice)
			}
			n.owed[notice.ID] = owed
			later = errUnreached
		}
	}
	return later
}

// sendOwed tries each Notice again for the devices that did not get it. It
// reports errUnreached while any device is still owed one.
func (n *noticeHub) sendOwed(ctx context.Context) error {
	for id, owed := range n.owed {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if n.now().Sub(owed.notice.CreatedAt) > noticeFresh {
			delete(n.owed, id)
			continue
		}
		// Only a device still kept for this Reader is sent it: one that has
		// since become another Reader's is owed nothing of theirs.
		told, err := n.sendAll(ctx, owed.notice.Reader, noticeMessage(owed.notice), owed.tries)
		if err != nil {
			continue
		}
		still := make(map[int64]int, len(told.later))
		for _, device := range told.later {
			if tries := owed.tries[device] + 1; tries < pushRetries {
				still[device] = tries
			}
		}
		if owed.tries = still; len(still) == 0 {
			delete(n.owed, id)
		}
	}
	if len(n.owed) > 0 {
		return errUnreached
	}
	return nil
}

// pushTold is what became of one message: how many devices it was for, how
// many push services took it, and the devices to try again later.
type pushTold struct {
	devices, took int
	later         []int64
}

// sendAll sends one message to every device of a Reader, or of the Admins.
// With only set, it sends to those of them that only names and no other.
func (n *noticeHub) sendAll(ctx context.Context, reader string, message pushMessage, only map[int64]int) (pushTold, error) {
	read, cancel := context.WithTimeout(ctx, store.Timeout)
	subscriptions, err := n.db.PushSubscriptions(read, reader)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			poll.LogFailure("read the devices to tell", err)
		}
		return pushTold{}, err
	}
	var told pushTold
	for _, device := range subscriptions {
		if _, wanted := only[device.ID]; only != nil && !wanted {
			continue
		}
		told.devices++
		if ctx.Err() != nil {
			return told, ctx.Err()
		}
		// the device shows the Notice only while it is still kept for this Reader
		message.For = device.Reader
		body, err := json.Marshal(message)
		if err != nil {
			return told, err
		}
		switch n.sendOne(ctx, device, body) {
		case pushTook:
			told.took++
		case pushLater:
			told.later = append(told.later, device.ID)
		}
	}
	return told, nil
}

// pushResult is what a device made of one message.
type pushResult int

const (
	// pushTook: its push service took the message.
	pushTook pushResult = iota
	// pushDropped: the device is gone, or its push service refused the
	// message in a way that sending it again would not change.
	pushDropped
	// pushLater: no answer, or an answer that says to come back.
	pushLater
)

// sendOne sends to one device and keeps what its push service said: a device
// it no longer knows is forgotten, and so is one it keeps refusing. A push
// service that is itself in trouble (429, 5xx) is not held against the
// device.
func (n *noticeHub) sendOne(ctx context.Context, device store.PushSubscription, body []byte) pushResult {
	outcome, status, err := n.push.send(ctx, device, body)
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), store.Timeout)
	defer cancel()
	result := pushDropped
	switch outcome {
	case pushSent:
		result, err = pushTook, n.db.PushSent(write, device.ID, n.now())
	case pushGone:
		err = n.db.DeletePushSubscription(write, device.ID)
	case pushRefused:
		// the device is named by its row, never by its address
		log.Printf("send a Notice to a device: refused device=%d status=%d", device.ID, status)
		if status == http.StatusTooManyRequests || status >= http.StatusInternalServerError {
			return pushLater
		}
		var refusals int
		if refusals, err = n.db.PushRefused(write, device.ID); err == nil && refusals >= pushGiveUp {
			err = n.db.DeletePushSubscription(write, device.ID)
		}
	default:
		if ctx.Err() == nil {
			poll.LogFailure("send a Notice to a device", err)
		}
		return pushLater
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		poll.LogFailure("record what a push service said", err)
	}
	return result
}
