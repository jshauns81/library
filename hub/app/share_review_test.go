package app

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/store"
)

// What the review of Sharing asked for: a Service that does not answer takes
// nothing away, a Reader is told once, only a marked library is the
// household's, and the hub changes only what is its own in a Service.

// failedPass runs a pass that a Service did not answer, and returns the calls that changed a Service.
func failedPass(t *testing.T, h *Server, fake *fakeServices) []string {
	t.Helper()
	fake.writes()
	if err := h.runSharePass(t.Context()); err == nil {
		t.Fatal("a pass a Service did not answer reported nothing")
	}
	return fake.writes()
}

func (f *fakeServices) refuse(call string, status int) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if status == 0 {
		delete(f.fail, call)
		return
	}
	f.fail[call] = status
}

func (f *fakeServices) later(by time.Duration) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.now = f.now.Add(by)
}

// told counts the Notices a Reader has of one kind about one subject, without adding one.
func told(t *testing.T, db *store.Store, reader, kind, subject string) int {
	t.Helper()
	notices, err := db.Notices(t.Context(), reader, false, 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, notice := range notices {
		if notice.Kind == kind && notice.Subject == subject {
			count++
		}
	}
	return count
}

func stateOf(t *testing.T, db *store.Store, share int64, copy string) string {
	t.Helper()
	item := itemsOf(t, db, share)[copy]
	return strings.TrimSpace(item.State + " " + item.Detail)
}

func audioHere(t *testing.T, h *Server, reader, item string) bool {
	t.Helper()
	return len(hereFor(t, h, reader, false, []store.BookMatch{{Source: absID, ItemID: item, Audiobook: "owned"}})) == 1
}

func ebookHere(t *testing.T, h *Server, reader, item string) bool {
	t.Helper()
	return len(hereFor(t, h, reader, false, []store.BookMatch{{Source: grimmoryID, ItemID: item, Ebook: "owned"}})) == 1
}

func sharingPageOf(t *testing.T, h *Server) string {
	t.Helper()
	response := caseRequest(t, h, http.MethodGet, "/share/", "test-admin", true, nil)
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("/share/ = %d %s", response.Code, response.Body)
	}
	body := response.Body.String()
	for _, secret := range []string{fakeABSKey, fakeAdminSecret, "synthetic-session", "hoard:", "/books/", "/personal/", "/audiobooks/"} {
		if strings.Contains(body, secret) {
			t.Errorf("the Sharing page carries %q", secret)
		}
	}
	return body
}

func readerSheet(t *testing.T, h *Server, reader string) sharePageView {
	t.Helper()
	response := caseRequest(t, h, http.MethodGet, "/api/share?reader="+reader, "test-admin", true, nil)
	var view sharePageView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || response.Code != http.StatusOK {
		t.Fatalf("/api/share?reader=%s = %d %s", reader, response.Code, response.Body)
	}
	return view
}

// C1. Audiobookshelf not answering is no ruling on a Book that was applied.
func TestAnAppliedAudiobookStandsWhenAudiobookshelfDoesNotAnswer(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	first := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h900"})
	pass(t, h, fake)
	stands := func(when string) {
		t.Helper()
		if got := stateOf(t, db, first, "abs lone-audio"); got != store.ShareItemApplied {
			t.Errorf("%s: the audiobook that was applied is %q", when, got)
		}
		if !audioHere(t, h, "reader-two", "lone-audio") {
			t.Errorf("%s: the audiobook left the Reader's bookcase", when)
		}
	}
	stands("after the give")
	for _, call := range []string{"abs GET /api/users", "abs GET /api/libraries"} {
		fake.refuse(call, http.StatusServiceUnavailable)
		if wrote := failedPass(t, h, fake); len(wrote) != 0 {
			t.Errorf("a pass with no answer to %s wrote %v", call, wrote)
		}
		stands("no answer to " + call)
		fake.refuse(call, 0)
	}

	// The tags of a second Book cannot be written: the first stands, and the
	// second is said not to be Shared yet.
	second := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h101"})
	fake.refuse("abs POST /api/items/batch/update", http.StatusServiceUnavailable)
	failedPass(t, h, fake)
	stands("tags not written")
	if got := stateOf(t, db, second, "abs oz-audio"); got != store.ShareItemFailed+" "+shareWhyService {
		t.Errorf("a Book whose tags were not written is %q", got)
	}
	fake.refuse("abs POST /api/items/batch/update", 0)

	// Audiobookshelf refuses the change of the user: the same.
	saveReader(t, db, store.ReaderRecord{Reader: "reader-two", Name: "Reader Two", State: store.ReaderReady, Young: true,
		ABSAccount: "reader-two", GrimmoryAccount: "reader-two"})
	fake.refuse("abs PATCH /api/users/user-two", http.StatusServiceUnavailable)
	failedPass(t, h, fake)
	stands("user not changed")
	fake.refuse("abs PATCH /api/users/user-two", 0)

	pass(t, h, fake)
	stands("when it answers again")
	if got := stateOf(t, db, second, "abs oz-audio"); got != store.ShareItemApplied {
		t.Errorf("the second Book, once Audiobookshelf answers, is %q", got)
	}
}

// C1. The same for Grimmory.
func TestAnAppliedEbookStandsWhenGrimmoryDoesNotAnswer(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	first := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	pass(t, h, fake)
	pass(t, h, fake)
	stands := func(when string) {
		t.Helper()
		if item := itemsOf(t, db, first)["grimmory 13"]; item.State != store.ShareItemApplied || item.ReaderItem != "102" {
			t.Errorf("%s: the ebook that was applied is %+v", when, item)
		}
		if !ebookHere(t, h, "reader-two", "13") {
			t.Errorf("%s: the ebook left the Reader's bookcase", when)
		}
	}
	stands("after the give")
	for _, call := range []string{"grimmory GET /api/v1/users", "grimmory GET /api/v1/libraries"} {
		fake.refuse(call, http.StatusServiceUnavailable)
		if wrote := failedPass(t, h, fake); len(wrote) != 0 {
			t.Errorf("a pass with no answer to %s wrote %v", call, wrote)
		}
		stands("no answer to " + call)
		fake.refuse(call, 0)
	}

	// Grimmory refuses the Reader's libraries when a second Book is Shared.
	second := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h101"})
	fake.refuse("grimmory PUT /api/v1/users/6", http.StatusServiceUnavailable)
	failedPass(t, h, fake)
	failedPass(t, h, fake)
	stands("libraries not set")
	if got := itemsOf(t, db, second)["grimmory 11"].State; got == store.ShareItemApplied {
		t.Error("a Book in a library Grimmory would not assign is said to be applied")
	}
	fake.refuse("grimmory PUT /api/v1/users/6", 0)
	pass(t, h, fake)
	pass(t, h, fake)
	stands("when it answers again")
	if got := stateOf(t, db, second, "grimmory 11"); got != store.ShareItemApplied {
		t.Errorf("the second Book, once Grimmory answers, is %q", got)
	}
}

// C2. The Reader is told once of what did arrive, and is not kept waiting
// for a copy that cannot be applied.
func TestTheReaderIsToldOnceOfAShareOneCopyOfWhichCannotBeApplied(t *testing.T) {
	h, db, fake := shareFixture(t)
	// A stray Book in the Series' folder has the Series Shared Book by Book,
	// and another in the Wizard's own folder keeps that one from being Shared.
	fake.grimBooks = append(fake.grimBooks, &fakeGrimBook{16, 1, "/books/Quill/Oz/Stray/stray.epub"},
		&fakeGrimBook{18, 1, "/books/Quill/Oz/Wizard/another.epub"})
	settle(t, h, fake)
	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "series", "format": "ebook", "series": "17"})
	pass(t, h, fake)
	pass(t, h, fake)
	if got := stateOf(t, db, id, "grimmory 11"); got != store.ShareItemFailed+" "+shareWhyFolder {
		t.Fatalf("the Book that cannot be Shared is %q", got)
	}
	if got := stateOf(t, db, id, "grimmory 12"); got != store.ShareItemApplied {
		t.Fatalf("the Book that can be Shared is %q", got)
	}
	if got := told(t, db, "reader-two", "shared", "share:1"); got != 1 {
		t.Fatalf("the Reader was told %d times of the Book that arrived, want once", got)
	}
	// The other Book can be Shared later: the Reader is not told again.
	fake.mutex.Lock()
	fake.grimBooks = slices.DeleteFunc(fake.grimBooks, func(book *fakeGrimBook) bool { return book.id == 18 })
	fake.mutex.Unlock()
	fake.later(time.Hour)
	for range 3 {
		pass(t, h, fake)
	}
	if got := stateOf(t, db, id, "grimmory 11"); got != store.ShareItemApplied {
		t.Fatalf("the Book, once it can be Shared, is %q", got)
	}
	if got := told(t, db, "reader-two", "shared", "share:1"); got != 1 {
		t.Errorf("the Reader was told %d times, want once", got)
	}
}

// C3. A Book Shared by itself stays Shared when another Book lands in its folder.
func TestASharedBookStaysSharedWhenAnotherBookLandsInItsFolder(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	pass(t, h, fake)
	pass(t, h, fake)
	if !ebookHere(t, h, "reader-two", "13") {
		t.Fatal("the ebook is not here before the other Book lands")
	}
	fake.mutex.Lock()
	fake.grimBooks = append(fake.grimBooks, &fakeGrimBook{19, 1, "/books/Other/Lone/second.epub"})
	fake.mutex.Unlock()
	fake.later(time.Hour)
	for range 2 {
		if wrote := pass(t, h, fake); len(wrote) != 0 {
			t.Errorf("a pass after another Book landed in the folder wrote %v", wrote)
		}
	}
	if item := itemsOf(t, db, id)["grimmory 13"]; item.State != store.ShareItemApplied || item.ReaderItem != "102" {
		t.Errorf("the Shared Book is %+v", item)
	}
	if !ebookHere(t, h, "reader-two", "13") {
		t.Error("the Shared Book left the Reader's bookcase")
	}
	if user := fake.grimUsers[2]; !slices.Equal(user.libraries, []int{101}) {
		t.Errorf("the Reader's libraries in Grimmory = %v", user.libraries)
	}
	// Nothing new is Shared from a folder that holds two Books.
	if _, code, body := tryGive(t, h, map[string]string{"reader": "reader-one", "kind": "book", "format": "ebook", "book": "h900"}); code != http.StatusConflict || !strings.Contains(body, shareWhyFolder) {
		t.Errorf("a new share from the folder = %d %s", code, body)
	}
}

// C4. A library that held Books and lists none is not believed on one sighting.
func TestAnEmptyListingIsNotBelievedAtOnce(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	ebook := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "both", "book": "h900"})
	audio := ebook + 1
	pass(t, h, fake)
	pass(t, h, fake)
	stands := func(when string) {
		t.Helper()
		if got := stateOf(t, db, audio, "abs lone-audio"); got != store.ShareItemApplied {
			t.Errorf("%s: the audiobook is %q", when, got)
		}
		if got := stateOf(t, db, ebook, "grimmory 13"); got != store.ShareItemApplied {
			t.Errorf("%s: the ebook is %q", when, got)
		}
		if !audioHere(t, h, "reader-two", "lone-audio") || !ebookHere(t, h, "reader-two", "13") {
			t.Errorf("%s: a Shared Book left the Reader's bookcase", when)
		}
	}
	stands("before")

	// Audiobookshelf is starting and lists every library as empty; Grimmory
	// is scanning the Share library again and lists none of its records.
	fake.mutex.Lock()
	audiobooks, records := fake.absItems, fake.grimBooks
	fake.absItems = nil
	fake.grimBooks = slices.DeleteFunc(slices.Clone(records), func(book *fakeGrimBook) bool { return book.library == 101 })
	fake.mutex.Unlock()
	for range 2 {
		if wrote := pass(t, h, fake); len(wrote) != 0 {
			t.Errorf("a pass over an empty listing wrote %v", wrote)
		}
		stands("one empty listing")
		fake.later(shareEmptyAfter / 4)
	}
	fake.mutex.Lock()
	fake.absItems, fake.grimBooks = audiobooks, records
	fake.mutex.Unlock()
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("the pass that lists the Books again wrote %v", wrote)
	}
	stands("listed again")

	// A library that goes on listing none holds none: only then is the Book taken away.
	fake.mutex.Lock()
	fake.absItems = nil
	fake.mutex.Unlock()
	pass(t, h, fake)
	stands("empty again, first sighting")
	fake.later(shareEmptyAfter + time.Second)
	pass(t, h, fake)
	if audioHere(t, h, "reader-two", "lone-audio") {
		t.Error("a Book of a library that has listed none for a while is still here")
	}
	if !ebookHere(t, h, "reader-two", "13") {
		t.Error("the ebook, whose library still lists it, left the bookcase")
	}
}

// A Book the hub only remembers, from a library that lists none, is not
// written to: Audiobookshelf refuses a whole write that names a Book it does
// not have, and the rest of the pass would be lost with it.
func TestABookOfALibraryThatListsNoneIsNotWrittenTo(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	audio := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h900"})
	pass(t, h, fake)
	pass(t, h, fake)
	if got := stateOf(t, db, audio, "abs lone-audio"); got != store.ShareItemApplied {
		t.Fatalf("the audiobook is %q", got)
	}

	// The Book is deleted, and its library lists none. The share is taken
	// away while the hub still remembers the Book.
	fake.mutex.Lock()
	audiobooks := fake.absItems
	fake.absItems = nil
	fake.mutex.Unlock()
	take(t, h, audio)
	for _, call := range pass(t, h, fake) {
		if strings.Contains(call, "/api/items/batch/update") {
			t.Errorf("a pass over an empty listing wrote to a Book it only remembers: %s", call)
		}
	}

	// Listed again, the Book loses the tag that opened it to the Reader.
	fake.mutex.Lock()
	fake.absItems = audiobooks
	fake.mutex.Unlock()
	wrote := strings.Join(pass(t, h, fake), "\n")
	if !strings.Contains(wrote, "/api/items/batch/update") || !strings.Contains(wrote, "lone-audio") {
		t.Errorf("the pass that lists the Book again wrote %q, want its tags set", wrote)
	}
	for _, item := range audiobooks {
		if item.id == "lone-audio" && slices.ContainsFunc(item.tags, func(tag string) bool { return strings.HasPrefix(tag, "hoard:to:") }) {
			t.Errorf("the Book still carries a Reader's tag: %v", item.tags)
		}
	}
}

// C5. A library an Admin assigned by hand in Grimmory is kept.
func TestALibraryAssignedByHandInGrimmoryIsKept(t *testing.T) {
	h, _, fake := shareFixture(t)
	fake.grimLibraries = append(fake.grimLibraries, &fakeGrimLibrary{3, "Comics", "/comics"})
	fake.grimBooks = append(fake.grimBooks, &fakeGrimBook{31, 3, "/comics/One/one.cbz"})
	two := fake.grimUsers[2]
	two.libraries = []int{3}
	settle(t, h, fake)
	if !slices.Equal(two.libraries, []int{3}) {
		t.Fatalf("the first pass left the Reader %v, want the library assigned by hand", two.libraries)
	}
	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	equalCalls(t, "give a Book", pass(t, h, fake), []string{shareLoneLibrary, assignCall(6, "reader-two", 3, 101)})
	pass(t, h, fake)
	take(t, h, id)
	equalCalls(t, "take the Book", pass(t, h, fake), []string{assignCall(6, "reader-two", 3)})

	// The household library is the hub's to give and to take away again.
	id = give(t, h, map[string]string{"reader": "reader-two", "kind": "library", "source": grimmoryID, "library": "1"})
	equalCalls(t, "give the library", pass(t, h, fake), []string{assignCall(6, "reader-two", 1, 3)})
	take(t, h, id)
	equalCalls(t, "take the library", pass(t, h, fake), []string{assignCall(6, "reader-two", 3)})
	if one := fake.grimUsers[1]; !slices.Equal(one.libraries, []int{2}) {
		t.Errorf("another Reader's libraries = %v", one.libraries)
	}
}

// S4. A Reader's allow-list is exactly the hub's own tags.
func TestAReadersAllowListHoldsOnlyTheHubsTags(t *testing.T) {
	h, _, fake := shareFixture(t)
	two := fake.absUsers[2]
	// A tag put on the user by hand, which a household Book also carries.
	two.tags = []string{"Favourite"}
	settle(t, h, fake)
	if want := []string{h.sharing.readerTag("reader-two")}; !slices.Equal(two.tags, want) {
		t.Errorf("the Reader's allow-list = %v, want %v", two.tags, want)
	}
	// The tag on the Book itself is the household's own and stays.
	if tags := fake.absItems[0].tags; !slices.Contains(tags, "Favourite") {
		t.Errorf("the Book's tags = %v", tags)
	}
}

// S4. A Reader linked to a user the hub does not narrow is said to be so.
func TestAReaderLinkedToAnAdministratorIsSaidNotToBeNarrowed(t *testing.T) {
	h, db, fake := shareFixture(t)
	saveReader(t, db, store.ReaderRecord{Reader: "reader-three", Name: "Reader Three", State: store.ReaderReady, ABSAccount: "root-user", GrimmoryAccount: "7"})
	fake.grimUsers = append(fake.grimUsers, &fakeGrimUser{id: 7, username: "reader-three"})
	settle(t, h, fake)
	id := give(t, h, map[string]string{"reader": "reader-three", "kind": "book", "format": "audiobook", "book": "h900"})
	for _, call := range pass(t, h, fake) {
		if strings.Contains(call, "root-user") {
			t.Errorf("the hub changed an administrator: %s", call)
		}
	}
	if got := stateOf(t, db, id, "abs lone-audio"); got != store.ShareItemFailed+" "+shareWhyWide {
		t.Errorf("the share = %q", got)
	}
	view := readerSheet(t, h, "reader-three")
	if len(view.Problems) != 1 || !strings.Contains(view.Problems[0], "Reader Three") || !strings.Contains(view.Problems[0], "administrator") {
		t.Errorf("problems = %v", view.Problems)
	}
	if len(view.Shares) != 1 || view.Shares[0].State != store.ShareItemFailed || !strings.Contains(view.Shares[0].Say, "not an ordinary user") {
		t.Errorf("the share as the page lists it = %+v", view.Shares)
	}
	if other := readerSheet(t, h, "reader-two"); len(other.Problems) != 0 {
		t.Errorf("another Reader's problems = %v", other.Problems)
	}
	if page := sharingPageOf(t, h); !strings.Contains(page, "Not narrowed") || !strings.Contains(page, "Reader Three: their Audiobookshelf user is an administrator there") {
		t.Error("the Sharing page does not say the Reader is not narrowed")
	}
}

// S4. A user that still opens everything is narrowed even when the tags cannot be written.
func TestAWideUserIsNarrowedEvenWhenTheTagsCannotBeWritten(t *testing.T) {
	h, db, fake := shareFixture(t)
	two := fake.absUsers[2]
	two.allLibraries, two.allTags = true, true
	// A third Reader's user opens the household library, which nothing Shares with them.
	saveReader(t, db, store.ReaderRecord{Reader: "reader-three", State: store.ReaderReady, ABSAccount: "user-three"})
	three := &fakeABSUser{id: "user-three", username: "reader-three", kind: "user", libraries: []string{"lib-house"}, tags: []string{"Favourite"}}
	fake.absUsers = append(fake.absUsers, three)
	fake.refuse("abs POST /api/items/batch/update", http.StatusServiceUnavailable)
	wrote := failedPass(t, h, fake)
	if two.allLibraries || two.allTags || len(two.libraries) != 0 || !slices.Equal(two.tags, []string{h.sharing.readerTag("reader-two")}) {
		t.Errorf("the user that opened everything = %+v", *two)
	}
	if len(three.libraries) != 0 || !slices.Equal(three.tags, []string{h.sharing.readerTag("reader-three")}) {
		t.Errorf("the user that opened a library nothing Shares with it = %+v", *three)
	}
	for _, call := range wrote {
		if strings.Contains(call, "/api/users/user-one") {
			t.Errorf("a user that was narrow already was changed before its tags were written: %s", call)
		}
	}
}

// S5. Only a library an Admin marked is the household's.
func TestOnlyAMarkedLibraryIsTheHouseholds(t *testing.T) {
	h, db, fake := shareFixture(t)
	for _, key := range [][2]string{{absID, "lib-house"}, {grimmoryID, "1"}} {
		if err := db.MarkHousehold(t.Context(), key[0], key[1], false, "", time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	// Libraries the hub did not make and keeps no record of: another
	// Reader's own, made by hand in each Service.
	fake.absLibraries = append(fake.absLibraries, "lib-hand")
	fake.absItems = append(fake.absItems, &fakeABSItem{id: "hand-audio", library: "lib-hand", folder: "Hand"})
	fake.grimLibraries = append(fake.grimLibraries, &fakeGrimLibrary{3, "By hand", "/hand"})
	fake.grimBooks = append(fake.grimBooks, &fakeGrimBook{31, 3, "/hand/One/one.epub"})
	settle(t, h, fake)

	// With nothing marked the page is told so, and can send the Admin to the Sharing page.
	if view := readerSheet(t, h, "reader-two"); len(view.Libraries) != 0 || view.Household == nil || *view.Household != 0 {
		t.Fatalf("with nothing marked the page offers %+v, household %v", view.Libraries, view.Household)
	}
	for _, form := range []map[string]string{
		{"reader": "reader-two", "kind": "library", "source": absID, "library": "lib-hand"},
		{"reader": "reader-two", "kind": "library", "source": grimmoryID, "library": "3"},
		{"reader": "reader-two", "kind": "library", "source": absID, "library": "lib-house"},
	} {
		if _, code, body := tryGive(t, h, form); code != http.StatusNotFound {
			t.Errorf("give of a library that is not marked = %d %s", code, body)
		}
	}
	if _, code, body := tryGive(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "both", "book": "h900"}); code != http.StatusConflict || !strings.Contains(body, "no_copy") {
		t.Errorf("give of a Book in a library that is not marked = %d %s", code, body)
	}
	// Everything, with nothing marked, is nothing.
	all := give(t, h, map[string]string{"reader": "reader-two", "kind": "all"})
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("everything, with nothing marked, wrote %v", wrote)
	}
	if items := itemsOf(t, db, all); len(items) != 0 {
		t.Errorf("everything, with nothing marked, holds %+v", items)
	}
	if audioHere(t, h, "reader-two", "hand-audio") || audioHere(t, h, "reader-two", "lone-audio") || ebookHere(t, h, "reader-two", "31") {
		t.Error("a Book of a library that is not marked is here")
	}

	// An Admin marks the household's own library: that one, and no other, is offered and included.
	mark := func(source, library, on string) *http.Response {
		t.Helper()
		response := caseRequest(t, h, http.MethodPost, "/share/household", "test-admin", true,
			url.Values{"source": {source}, "library": {library}, "household": {on}})
		select {
		case <-h.sharing.wake:
		default:
		}
		return response.Result()
	}
	if response := mark(absID, "lib-house", "1"); response.StatusCode != http.StatusNoContent {
		t.Fatalf("mark = %d", response.StatusCode)
	}
	if view := readerSheet(t, h, "reader-two"); len(view.Libraries) != 0 {
		// they hold it through "everything" already
		t.Errorf("libraries offered to a Reader who has everything = %+v", view.Libraries)
	}
	if view := readerSheet(t, h, "reader-one"); len(view.Libraries) != 1 || view.Libraries[0] != (shareLibraryView{absID, "lib-house", "Library lib-house"}) {
		t.Errorf("libraries offered = %+v", view.Libraries)
	}
	pass(t, h, fake)
	if two := fake.absUsers[2]; !slices.Equal(two.libraries, []string{"lib-house"}) {
		t.Errorf("everything gave the Reader %v", two.libraries)
	}
	if !audioHere(t, h, "reader-two", "lone-audio") || audioHere(t, h, "reader-two", "hand-audio") || ebookHere(t, h, "reader-two", "13") {
		t.Error("everything is not exactly the marked library")
	}
	// Taking the mark away takes the library out of everything.
	if response := mark(absID, "lib-house", "0"); response.StatusCode != http.StatusNoContent {
		t.Fatalf("unmark = %d", response.StatusCode)
	}
	pass(t, h, fake)
	if two := fake.absUsers[2]; len(two.libraries) != 0 || audioHere(t, h, "reader-two", "lone-audio") {
		t.Errorf("after the mark is gone the Reader holds %v", two.libraries)
	}
	// Marking is an Admin's alone.
	response := caseRequest(t, h, http.MethodPost, "/share/household", "reader-one", false, url.Values{"source": {absID}, "library": {"lib-house"}, "household": {"1"}})
	if marked, _ := db.HouseholdLibraries(t.Context()); response.Code != http.StatusNotFound || len(marked) != 0 {
		t.Errorf("a Reader's mark = %d, marked %v", response.Code, marked)
	}
}

// S5. Some libraries can never be the household's, whatever is marked.
func TestALibraryThatCanNeverBeTheHouseholds(t *testing.T) {
	h, db, fake := shareFixture(t)
	h.sharing.roots = map[string]string{absID: "/audiobooks/readers", grimmoryID: "/personal/"}
	// A legacy Reader's library, made by hand in the folder of the Personal
	// libraries: the hub keeps no record of whose it is.
	fake.grimLibraries = append(fake.grimLibraries, &fakeGrimLibrary{4, "Legacy reader", "/personal/legacy-reader"})
	fake.grimBooks = append(fake.grimBooks, &fakeGrimBook{41, 4, "/personal/legacy-reader/One/one.epub"})
	settle(t, h, fake)
	give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	pass(t, h, fake) // makes Share library 101
	pass(t, h, fake)
	mark := func(source, library string) (int, string) {
		t.Helper()
		response := caseRequest(t, h, http.MethodPost, "/share/household", "test-admin", true,
			url.Values{"source": {source}, "library": {library}, "household": {"1"}})
		select {
		case <-h.sharing.wake:
		default:
		}
		return response.Code, strings.TrimSpace(response.Body.String())
	}
	for library, why := range map[string]string{"2": shareNotPersonal, "4": shareNotRoot, "101": shareNotShare, "99": shareNotKnown} {
		if code, body := mark(grimmoryID, library); code != http.StatusConflict || !strings.Contains(body, `"`+why+`"`) {
			t.Errorf("mark Grimmory library %s = %d %s, want %s", library, code, body, why)
		}
	}
	if code, body := mark(absID, "lib-one"); code != http.StatusConflict || !strings.Contains(body, shareNotPersonal) {
		t.Errorf("mark a Reader's Personal library in Audiobookshelf = %d %s", code, body)
	}
	if code, _ := mark("elsewhere", "1"); code != http.StatusBadRequest {
		t.Errorf("mark in no Service = %d", code)
	}
	// A mark that got in some other way still makes none of them the household's.
	for _, library := range []string{"2", "4", "101"} {
		markHousehold(t, db, grimmoryID, library)
	}
	if view := readerSheet(t, h, "reader-two"); len(view.Libraries) != 2 || view.Libraries[0].ID != "lib-house" || view.Libraries[1].ID != "1" {
		t.Errorf("libraries offered = %+v", view.Libraries)
	}
	give(t, h, map[string]string{"reader": "reader-two", "kind": "all"})
	pass(t, h, fake)
	pass(t, h, fake)
	if two := fake.grimUsers[2]; !slices.Equal(two.libraries, []int{1}) {
		t.Errorf("everything gave the Reader %v in Grimmory, want the household's library alone", two.libraries)
	}
	if ebookHere(t, h, "reader-two", "41") || ebookHere(t, h, "reader-two", "21") {
		t.Error("a Book of a library that can never be the household's is here")
	}
}

// S5. The Sharing page lists the libraries with what an Admin may do with each.
func TestTheSharingPageMarksHouseholdLibraries(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	page := sharingPageOf(t, h)
	for _, want := range []string{"<h1>Sharing</h1>", "Household libraries", "<b>Books</b>", "<b>Library lib-house</b>", "Marked as the household's",
		`aria-label="Unmark Books"`, "The Personal library of Reader One: never the household&#39;s", "Nothing is waiting.",
		`name="csrf" value="` + h.csrfToken(reader{Username: "test-admin"}) + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the Sharing page lacks %q", want)
		}
	}
	if strings.Contains(page, `aria-label="Mark reader-one`) || strings.Contains(page, "Not narrowed") {
		t.Error("the Sharing page offers what it may not, or says a Reader is not narrowed")
	}
	// Its own form unmarks a library and comes back to the page.
	response := caseRequest(t, h, http.MethodPost, "/share/household", "test-admin", true,
		url.Values{"source": {grimmoryID}, "library": {"1"}, "household": {"0"}, "back": {"1"}})
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/share/" {
		t.Fatalf("the page's form = %d to %q", response.Code, response.Header().Get("Location"))
	}
	if marked, _ := db.HouseholdLibraries(t.Context()); marked[[2]string{grimmoryID, "1"}] || !marked[[2]string{absID, "lib-house"}] {
		t.Errorf("marked = %v", marked)
	}
	if page = sharingPageOf(t, h); !strings.Contains(page, `aria-label="Mark Books as the household's"`) {
		t.Error("the page does not offer to mark the library again")
	}
	// A refusal comes back in words.
	response = caseRequest(t, h, http.MethodPost, "/share/household", "test-admin", true,
		url.Values{"source": {grimmoryID}, "library": {"2"}, "household": {"1"}, "back": {"1"}})
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/share/?said="+shareNotPersonal {
		t.Fatalf("a refused form = %d to %q", response.Code, response.Header().Get("Location"))
	}
	said := caseRequest(t, h, http.MethodGet, "/share/?said="+shareNotPersonal, "test-admin", true, nil).Body.String()
	if !strings.Contains(said, "Not marked: that is a Reader&#39;s Personal library.") {
		t.Error("the page does not say why the library was not marked")
	}
	if echoed := caseRequest(t, h, http.MethodGet, "/share/?said=%3Cb%3Ehello", "test-admin", true, nil).Body.String(); strings.Contains(echoed, "hello") {
		t.Error("the page prints what its address says")
	}
	// The page is an Admin's alone.
	for _, who := range []string{"reader-one", "reader-nine"} {
		if response := caseRequest(t, h, http.MethodGet, "/share/", who, false, nil); response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), "Household") {
			t.Errorf("%s GET /share/ = %d", who, response.Code)
		}
	}
}
