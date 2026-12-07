package store

import (
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestNoticesListSeenAndSent(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	for i, notice := range []Notice{
		{Reader: "reader-one", Kind: "ready", Subject: "reader-one", Title: "Your library is ready", CreatedAt: at},
		{Reader: "reader-one", Kind: "shared", Subject: "h12:ebook", Title: "Ember Ledger is Shared with you", URL: "/", CreatedAt: at.Add(time.Minute)},
		{Reader: "reader-two", Kind: "ready", Subject: "reader-two", Title: "Your library is ready", CreatedAt: at.Add(2 * time.Minute)},
		{Reader: NoticeAdmins, Kind: "join_request", Subject: "new-reader", Title: "new-reader asks to join", URL: "/readers", CreatedAt: at.Add(3 * time.Minute)},
	} {
		if added, err := db.AddNotice(ctx, notice); err != nil || !added {
			t.Fatalf("notice %d: added = %v, error = %v", i, added, err)
		}
	}
	// A Notice added twice is one row.
	if added, err := db.AddNotice(ctx, Notice{Reader: "reader-one", Kind: "ready", Subject: "reader-one", Title: "Your library is ready again"}); err != nil || added {
		t.Fatalf("the same news again: added = %v, error = %v", added, err)
	}

	mine, err := db.Notices(ctx, "reader-one", false, 10)
	if err != nil || len(mine) != 2 || mine[0].Kind != "shared" || mine[1].Kind != "ready" || mine[1].Title != "Your library is ready" ||
		!mine[0].CreatedAt.Equal(at.Add(time.Minute)) || !mine[0].SeenAt.IsZero() || mine[0].ID == 0 {
		t.Fatalf("reader-one's Notices = %+v, error = %v", mine, err)
	}
	if one, err := db.Notices(ctx, "reader-one", false, 1); err != nil || len(one) != 1 || one[0].ID != mine[0].ID {
		t.Errorf("the newest one = %+v, error = %v", one, err)
	}
	admins, err := db.Notices(ctx, "reader-one", true, 10)
	if err != nil || len(admins) != 3 || admins[0].Reader != NoticeAdmins {
		t.Fatalf("an Admin's Notices = %+v, error = %v", admins, err)
	}
	count := func(reader string, admin bool) int {
		t.Helper()
		unseen, err := db.UnseenNotices(ctx, reader, admin)
		if err != nil {
			t.Fatal(err)
		}
		return unseen
	}
	if count("reader-one", false) != 2 || count("reader-one", true) != 3 || count("reader-two", false) != 1 || count("young-reader", false) != 0 {
		t.Errorf("unseen = %d %d %d %d", count("reader-one", false), count("reader-one", true), count("reader-two", false), count("young-reader", false))
	}

	// Seeing touches only what that Reader sees, and keeps the first time a Notice was seen.
	seen := at.Add(time.Hour)
	everyID := []int64{admins[0].ID, admins[1].ID, admins[2].ID}
	if err := db.SeeNotices(ctx, "reader-two", false, everyID, false, seen); err != nil {
		t.Fatal(err)
	}
	if count("reader-one", true) != 3 {
		t.Fatal("one Reader marked another's Notices as seen")
	}
	if err := db.SeeNotices(ctx, "reader-one", false, nil, false, seen); err != nil || count("reader-one", false) != 2 {
		t.Fatalf("seeing none changed something, error = %v", err)
	}
	if err := db.SeeNotices(ctx, "reader-one", false, []int64{mine[0].ID}, false, seen); err != nil || count("reader-one", false) != 1 {
		t.Fatalf("seeing one: unseen = %d, error = %v", count("reader-one", false), err)
	}
	if err := db.SeeNotices(ctx, "reader-one", true, nil, true, seen.Add(time.Hour)); err != nil || count("reader-one", true) != 0 || count("reader-two", false) != 1 {
		t.Fatalf("seeing all: error = %v", err)
	}
	if after, err := db.Notices(ctx, "reader-one", false, 10); err != nil || !after[0].SeenAt.Equal(seen) || !after[1].SeenAt.Equal(seen.Add(time.Hour)) {
		t.Errorf("seen at %+v, error = %v", after, err)
	}

	// What is still to send: unseen, not yet sent, and fresh, the oldest first.
	waiting, err := db.NoticesToSend(ctx, at, 10)
	if err != nil || len(waiting) != 1 || waiting[0].Reader != "reader-two" {
		t.Fatalf("waiting = %+v, error = %v", waiting, err)
	}
	if later, err := db.NoticesToSend(ctx, at.Add(3*time.Minute), 10); err != nil || len(later) != 0 {
		t.Errorf("a Notice older than asked for is waiting: %+v, error = %v", later, err)
	}
	if err := db.MarkNoticeSent(ctx, waiting[0].ID, seen); err != nil {
		t.Fatal(err)
	}
	if waiting, err = db.NoticesToSend(ctx, at, 10); err != nil || len(waiting) != 0 {
		t.Errorf("a sent Notice is waiting: %+v, error = %v", waiting, err)
	}
	// Sending is not seeing.
	if count("reader-two", false) != 1 {
		t.Error("a Notice sent to a device counts as seen")
	}
}

func TestPushSubscriptions(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	device := func(reader string, admin bool, name string) PushSubscription {
		return PushSubscription{Reader: reader, Admin: admin, Endpoint: "https://fcm.googleapis.com/fcm/send/" + name,
			P256DH: "point-" + name, Auth: "secret-" + name, CreatedAt: at}
	}
	list := func(reader string) []PushSubscription {
		t.Helper()
		all, err := db.PushSubscriptions(ctx, reader)
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	for _, p := range []PushSubscription{device("reader-one", false, "phone"), device("reader-one", false, "tablet"),
		device("admin-reader", true, "admin-phone"), device("reader-two", false, "other")} {
		if err := db.SavePushSubscription(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	mine := list("reader-one")
	want := device("reader-one", false, "phone")
	want.ID = mine[0].ID
	if len(mine) != 2 || mine[0] != want || mine[1].Endpoint != "https://fcm.googleapis.com/fcm/send/tablet" {
		t.Fatalf("reader-one's devices = %+v", mine)
	}
	if admins := list(NoticeAdmins); len(admins) != 1 || admins[0].Reader != "admin-reader" {
		t.Fatalf("the Admins' devices = %+v", admins)
	}

	// What a push service said about a device.
	if refusals, err := db.PushRefused(ctx, mine[0].ID); err != nil || refusals != 1 {
		t.Fatalf("refusals = %d, error = %v", refusals, err)
	}
	if refusals, err := db.PushRefused(ctx, mine[0].ID); err != nil || refusals != 2 {
		t.Fatalf("refusals = %d, error = %v", refusals, err)
	}
	if err := db.PushSent(ctx, mine[0].ID, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if after := list("reader-one")[0]; after.Failures != 0 || !after.LastOK.Equal(at.Add(time.Hour)) {
		t.Errorf("after a message got through: %+v", after)
	}
	if _, err := db.PushRefused(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("a refusal for no device answered %v", err)
	}

	// The same device again is the same row, with what the browser now says; from another Reader it becomes theirs.
	again := device("reader-one", false, "phone")
	again.P256DH, again.CreatedAt = "point-renewed", at.Add(24*time.Hour)
	if _, err := db.PushRefused(ctx, mine[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePushSubscription(ctx, again); err != nil {
		t.Fatal(err)
	}
	if after := list("reader-one"); len(after) != 2 || after[0].ID != mine[0].ID || after[0].P256DH != "point-renewed" || after[0].Failures != 0 ||
		!after[0].CreatedAt.Equal(at) {
		t.Fatalf("after subscribing again: %+v", after)
	}
	if err := db.SavePushSubscription(ctx, device("reader-two", false, "phone")); err != nil {
		t.Fatal(err)
	}
	if len(list("reader-one")) != 1 || len(list("reader-two")) != 2 {
		t.Fatalf("a device taken over is kept for reader-one %d times, reader-two %d", len(list("reader-one")), len(list("reader-two")))
	}

	// Forgetting: a Reader's own device by its address, any device by its row.
	if err := db.DeleteReaderPushSubscription(ctx, "reader-one", "https://fcm.googleapis.com/fcm/send/phone"); err != nil || len(list("reader-two")) != 2 {
		t.Fatalf("one Reader forgot another's device, error = %v", err)
	}
	if err := db.DeleteReaderPushSubscription(ctx, "reader-two", "https://fcm.googleapis.com/fcm/send/phone"); err != nil || len(list("reader-two")) != 1 {
		t.Fatalf("forgetting a device: error = %v", err)
	}
	if err := db.DeletePushSubscription(ctx, list("reader-two")[0].ID); err != nil || len(list("reader-two")) != 0 {
		t.Fatalf("forgetting a device by its row: error = %v", err)
	}

	// Who is an Admin follows what the hub last saw.
	if err := db.SetPushAdmin(ctx, "admin-reader", false); err != nil || len(list(NoticeAdmins)) != 0 {
		t.Fatalf("an Admin who stepped down is still told, error = %v", err)
	}
	if err := db.SetPushAdmin(ctx, "reader-one", true); err != nil || len(list(NoticeAdmins)) != 1 {
		t.Fatalf("a new Admin is not told, error = %v", err)
	}

	// A Reader's devices are bounded: the oldest makes room.
	for i := range mostPushSubscriptions + 2 {
		if err := db.SavePushSubscription(ctx, device("young-reader", false, "device-"+strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	if kept := list("young-reader"); len(kept) != mostPushSubscriptions || kept[0].Endpoint != "https://fcm.googleapis.com/fcm/send/device-2" {
		t.Errorf("young-reader has %d devices, the oldest %s", len(kept), kept[0].Endpoint)
	}
	if len(list("reader-one")) != 1 {
		t.Error("one Reader's devices made room for another's")
	}
}

func TestRenewNoticeTellsAgainOnlyWhatWasSeen(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	notice := Notice{Reader: "reader-one", Kind: "book_here", Subject: "h12:ebook", Title: "Ember Ledger is here", CreatedAt: at}
	// nothing to renew, and news still unread stays as it is
	if renewed, err := db.RenewNotice(ctx, notice); err != nil || renewed {
		t.Fatalf("renewed a Notice that was never kept: %v, %v", renewed, err)
	}
	if _, err := db.AddNotice(ctx, notice); err != nil {
		t.Fatal(err)
	}
	if renewed, err := db.RenewNotice(ctx, notice); err != nil || renewed {
		t.Fatalf("renewed a Notice nobody has seen: %v, %v", renewed, err)
	}
	kept, _ := db.Notices(ctx, "reader-one", false, 10)
	if err := db.MarkNoticeSent(ctx, kept[0].ID, at); err != nil {
		t.Fatal(err)
	}
	if err := db.SeeNotices(ctx, "reader-one", false, nil, true, at); err != nil {
		t.Fatal(err)
	}
	// another Reader's, and another subject, are not this news
	for _, other := range []Notice{{Reader: "reader-two", Kind: notice.Kind, Subject: notice.Subject, Title: "x"}, {Reader: notice.Reader, Kind: notice.Kind, Subject: "h13:ebook", Title: "x"}} {
		if renewed, err := db.RenewNotice(ctx, other); err != nil || renewed {
			t.Fatalf("renewed %+v: %v, %v", other, renewed, err)
		}
	}
	again := notice
	again.Title, again.CreatedAt = "Ember Ledger is here again", at.Add(time.Hour)
	if renewed, err := db.RenewNotice(ctx, again); err != nil || !renewed {
		t.Fatalf("a seen Notice was not renewed: %v, %v", renewed, err)
	}
	kept, err := db.Notices(ctx, "reader-one", false, 10)
	if err != nil || len(kept) != 1 || kept[0].Title != again.Title || !kept[0].CreatedAt.Equal(again.CreatedAt) || !kept[0].SeenAt.IsZero() || kept[0].URL != "/" {
		t.Fatalf("after renewing: %+v, error = %v", kept, err)
	}
	// it is to be sent to the Reader's devices once more
	if waiting, err := db.NoticesToSend(ctx, at, 10); err != nil || len(waiting) != 1 {
		t.Errorf("waiting to be sent: %+v, error = %v", waiting, err)
	}
}

func TestADeviceComesToAnotherReaderAsNew(t *testing.T) {
	db := testDB(t, filepath.Join(t.TempDir(), "hub.db"))
	ctx := t.Context()
	at := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	device := PushSubscription{Reader: "admin-reader", Admin: true, Endpoint: "https://fcm.googleapis.com/fcm/send/shared-phone", P256DH: "point", Auth: "secret", CreatedAt: at}
	if err := db.SavePushSubscription(ctx, device); err != nil {
		t.Fatal(err)
	}
	first, _ := db.PushSubscriptions(ctx, "admin-reader")
	if err := db.PushSent(ctx, first[0].ID, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	// the same Reader asks again, as the app does each time it opens: the device is as it was
	device.CreatedAt = at.Add(time.Hour)
	if err := db.SavePushSubscription(ctx, device); err != nil {
		t.Fatal(err)
	}
	if same, _ := db.PushSubscriptions(ctx, "admin-reader"); len(same) != 1 || !same[0].CreatedAt.Equal(at) || !same[0].LastOK.Equal(at.Add(time.Minute)) {
		t.Fatalf("after the same Reader asked again: %+v", same)
	}
	// another Reader asks on the same phone
	device.Reader, device.Admin, device.CreatedAt = "reader-two", false, at.Add(2*time.Hour)
	if err := db.SavePushSubscription(ctx, device); err != nil {
		t.Fatal(err)
	}
	old, _ := db.PushSubscriptions(ctx, "admin-reader")
	admins, _ := db.PushSubscriptions(ctx, NoticeAdmins)
	now, err := db.PushSubscriptions(ctx, "reader-two")
	if err != nil || len(old) != 0 || len(admins) != 0 || len(now) != 1 {
		t.Fatalf("the earlier Reader keeps %d, the Admins %d, the new Reader %d, error = %v", len(old), len(admins), len(now), err)
	}
	if got := now[0]; got.ID != first[0].ID || got.Admin || !got.CreatedAt.Equal(device.CreatedAt) || !got.LastOK.IsZero() {
		t.Errorf("the device came to its new Reader as %+v", got)
	}
}
