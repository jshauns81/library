package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/store"
)

// What the hub asks of Grimmory the first time a Reader's last library is
// taken away: the library that holds nothing, which then takes its place.
const shareEmptyLibrary = `grimmory POST /api/v1/libraries {"icon":"book","iconType":"LUCIDE","name":"Book Hoard: nothing Shared","paths":[{"path":"/.book-hoard-nothing-shared"}],"watch":false}`

const shareLoneLibrary = `grimmory POST /api/v1/libraries {"icon":"book","iconType":"LUCIDE","name":"Share: Other / Lone","paths":[{"path":"/books/Other/Lone"}],"watch":false}`

// noticed reports whether a Reader was told something, by trying to tell it again.
func noticed(t *testing.T, db *store.Store, reader, kind, subject string) bool {
	t.Helper()
	added, err := db.AddNotice(t.Context(), store.Notice{Reader: reader, Kind: kind, Subject: subject, Title: "probe"})
	if err != nil {
		t.Fatal(err)
	}
	return !added
}

func TestFirstPassTagsEveryBookBeforeItChangesAUser(t *testing.T) {
	h, _, fake := shareFixture(t)
	s := h.sharing
	house, own := s.libraryTag("lib-house"), s.libraryTag("lib-one")
	equalCalls(t, "first pass", pass(t, h, fake), []string{
		// A Book's other tags are kept; every Book gains its library's.
		tagsCall(tagsOf("lone-audio", house), tagsOf("oz-audio", "Favourite", house), tagsOf("one-audio", own)),
		userCall("user-one", true, []string{"lib-one"}, []string{own, s.readerTag("reader-one")}),
		userCall("user-two", true, nil, []string{s.readerTag("reader-two")}),
		// Grimmory already agrees: reader-one holds their Personal library, reader-two nothing.
	})
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("a second pass wrote %v", again)
	}
	for _, call := range fake.list() {
		if strings.Contains(call, "root-user") || strings.Contains(call, "/api/v1/users/1 ") {
			t.Errorf("the hub changed an account that is not a Reader's: %s", call)
		}
	}
	if house == own || s.readerTag("reader-one") == s.readerTag("reader-two") || !ownTag(house) || !ownTag(s.readerTag("reader-one")) || ownTag("Favourite") {
		t.Error("the tags do not tell libraries and Readers apart")
	}
	if strings.Contains(s.readerTag("reader-one"), "reader-one") {
		t.Error("a Reader's tag names the Reader")
	}
}

func TestTagsAreWrittenBeforeAUserIsChanged(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h101"})

	// Audiobookshelf refuses the tags: no user is changed on tags that may not be there.
	fake.fail["abs POST /api/items/batch/update"] = http.StatusInternalServerError
	fake.writes()
	if err := h.runSharePass(t.Context()); err == nil {
		t.Fatal("a pass whose tags were refused reported nothing")
	}
	for _, call := range fake.writes() {
		if strings.Contains(call, "PATCH") {
			t.Errorf("a user was changed after the tags were refused: %s", call)
		}
	}
	if item := itemsOf(t, db, id)["abs oz-audio"]; item.State != store.ShareItemFailed || item.Detail != shareWhyService {
		t.Errorf("item = %+v", item)
	}
	if noticed(t, db, "reader-two", "shared", "share:1") {
		t.Error("the Reader was told of a share that is not there")
	}

	delete(fake.fail, "abs POST /api/items/batch/update")
	s := h.sharing
	equalCalls(t, "the pass after", pass(t, h, fake), []string{
		tagsCall(tagsOf("oz-audio", "Favourite", s.libraryTag("lib-house"), s.readerTag("reader-two"))),
		userCall("user-two", true, []string{"lib-house"}, []string{s.readerTag("reader-two")}),
	})
	if item := itemsOf(t, db, id)["abs oz-audio"]; item.State != store.ShareItemApplied || item.ReaderItem != "oz-audio" {
		t.Errorf("item = %+v", item)
	}
}

func TestGiveAndTakeAnAudiobook(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	s := h.sharing
	house, two := s.libraryTag("lib-house"), s.readerTag("reader-two")

	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h101"})
	equalCalls(t, "give", pass(t, h, fake), []string{
		tagsCall(tagsOf("oz-audio", "Favourite", house, two)),
		userCall("user-two", true, []string{"lib-house"}, []string{two}),
	})
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("a second pass wrote %v", again)
	}
	if item := itemsOf(t, db, id)["abs oz-audio"]; item.State != store.ShareItemApplied || item.ReaderItem != "oz-audio" {
		t.Errorf("item = %+v", item)
	}
	if got, err := db.ReaderItem(t.Context(), "reader-two", absID, "oz-audio"); err != nil || got != "oz-audio" {
		t.Errorf("the Reader's item = %q, %v", got, err)
	}
	if !noticed(t, db, "reader-two", "shared", "share:1") {
		t.Error("the Reader was not told")
	}
	// Giving what is given already makes no second share.
	if again := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h101"}); again != id {
		t.Errorf("a second share %d was made beside %d", again, id)
	}

	take(t, h, id)
	equalCalls(t, "take", pass(t, h, fake), []string{
		// The tag goes; the Book and its other tags stay.
		tagsCall(tagsOf("oz-audio", "Favourite", house)),
		userCall("user-two", true, nil, []string{two}),
	})
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("a pass after the take wrote %v", again)
	}
	// Nothing of an ended share is left for the Services to be told.
	if items := itemsOf(t, db, id); len(items) != 0 {
		t.Errorf("items after take = %+v", items)
	}
	if _, err := db.ReaderItem(t.Context(), "reader-two", absID, "oz-audio"); err == nil {
		t.Error("the Book is still the Reader's after the take")
	}
}

func TestGiveAndTakeAnEbookPairsTheRecordsByFile(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	equalCalls(t, "give", pass(t, h, fake), []string{shareLoneLibrary, assignCall(6, "reader-two", 101)})
	// Grimmory has made the library; the hub has yet to see its record.
	if item := itemsOf(t, db, id)["grimmory 13"]; item.State != store.ShareItemPending || item.ReaderItem != "" {
		t.Errorf("item before the scan is seen = %+v", item)
	}
	if noticed(t, db, "reader-two", "shared", "share:1") {
		t.Error("the Reader was told before the Book could be opened")
	}
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("the pass that sees the scan wrote %v", again)
	}
	// 102 is the Share library's record of the same file as the household's 13.
	if item := itemsOf(t, db, id)["grimmory 13"]; item.State != store.ShareItemApplied || item.ReaderItem != "102" {
		t.Errorf("item = %+v", item)
	}
	if !noticed(t, db, "reader-two", "shared", "share:1") {
		t.Error("the Reader was not told")
	}

	take(t, h, id)
	// Grimmory never leaves a user with no library, so the one that holds nothing takes the Share library's place.
	equalCalls(t, "take", pass(t, h, fake), []string{shareEmptyLibrary, assignCall(6, "reader-two", 103)})
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("a pass after the take wrote %v", again)
	}
	if ebookHere(t, h, "reader-two", "13") {
		t.Error("the Book is still here for the Reader after it was taken away")
	}
	// The Share library and both records are still there: deleting the library
	// would delete every Reader's place in its Book.
	if len(fake.grimLibraries) != 4 || len(fake.grimBooks) != 7 {
		t.Errorf("Grimmory holds %d libraries and %d records", len(fake.grimLibraries), len(fake.grimBooks))
	}
	libraries, err := db.ShareLibraries(t.Context())
	if err != nil || len(libraries) != 2 || libraries[1].Kind != shareEmpty || libraries[0].Library != "101" || libraries[0].Folder != "/books/Other/Lone" || libraries[0].Parent != "1" {
		t.Errorf("Share libraries = %+v, %v", libraries, err)
	}

	// Sharing it again uses the library that is there.
	again := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	equalCalls(t, "give again", pass(t, h, fake), []string{assignCall(6, "reader-two", 101)})
	if item := itemsOf(t, db, again)["grimmory 13"]; item.State != store.ShareItemApplied || item.ReaderItem != "102" {
		t.Errorf("item of the second share = %+v", item)
	}
	// A second Reader is given the same library, not one of their own.
	saveReader(t, db, store.ReaderRecord{Reader: "reader-three", State: store.ReaderReady, GrimmoryAccount: "7"})
	fake.grimUsers = append(fake.grimUsers, &fakeGrimUser{id: 7, username: "reader-three"})
	give(t, h, map[string]string{"reader": "reader-three", "kind": "book", "format": "ebook", "book": "h900"})
	equalCalls(t, "a second Reader", pass(t, h, fake), []string{assignCall(7, "reader-three", 101)})
}

func TestAShareLibraryNotYetScannedIsAskedToScanAgain(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	fake.scans = false
	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	equalCalls(t, "give", pass(t, h, fake), []string{shareLoneLibrary, assignCall(6, "reader-two", 101)})
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("a pass straight after wrote %v", again)
	}
	fake.now = fake.now.Add(shareRescanAfter + time.Second)
	equalCalls(t, "after a while", pass(t, h, fake), []string{"grimmory PUT /api/v1/libraries/101/refresh"})
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("the pass that sees the scan wrote %v", again)
	}
	if item := itemsOf(t, db, id)["grimmory 13"]; item.State != store.ShareItemApplied || item.ReaderItem != "102" {
		t.Errorf("item = %+v", item)
	}
}

func TestGiveAndTakeASeries(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	s := h.sharing
	response := caseRequest(t, h, http.MethodPost, "/share/give", "test-admin", true,
		map[string][]string{"reader": {"reader-two"}, "kind": {"series"}, "format": {"both"}, "series": {"17"}})
	if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"ids":[1,2]`) {
		t.Fatalf("give = %d %s", response.Code, response.Body)
	}
	equalCalls(t, "give", pass(t, h, fake), []string{
		tagsCall(tagsOf("oz-audio", "Favourite", s.libraryTag("lib-house"), s.readerTag("reader-two"))),
		userCall("user-two", true, []string{"lib-house"}, []string{s.readerTag("reader-two")}),
		// The Series' folder holds only the Series, so it is one Share library.
		`grimmory POST /api/v1/libraries {"icon":"book","iconType":"LUCIDE","name":"Share: Quill / Oz","paths":[{"path":"/books/Quill/Oz"}],"watch":false}`,
		assignCall(6, "reader-two", 101),
	})
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("a second pass wrote %v", again)
	}
	items := itemsOf(t, db, 1)
	if len(items) != 2 || items["grimmory 11"].ReaderItem != "103" || items["grimmory 12"].ReaderItem != "102" ||
		items["grimmory 11"].State != store.ShareItemApplied || items["grimmory 12"].State != store.ShareItemApplied {
		t.Errorf("ebooks of the Series = %+v", items)
	}
	if audio := itemsOf(t, db, 2); len(audio) != 1 || audio["abs oz-audio"].State != store.ShareItemApplied {
		t.Errorf("audiobooks of the Series = %+v", audio)
	}

	// A Book of the Series that arrives later is Shared by the pass that finds it.
	fake.grimBooks = append(fake.grimBooks, &fakeGrimBook{16, 1, "/books/Quill/Oz/Lion/lion.epub"})
	matches := []store.BookMatch{
		{BookID: 101, ItemID: "11", Ebook: "owned", Provenance: "isbn_asin"}, {BookID: 104, ItemID: "12", Ebook: "owned", Provenance: "isbn_asin"},
		{BookID: 102, ItemID: "16", Ebook: "owned", Provenance: "isbn_asin"},
	}
	if err := db.ReplaceMatchResults(t.Context(), grimmoryID, matches, nil, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	fake.now = fake.now.Add(time.Hour)
	equalCalls(t, "a Book arrives", pass(t, h, fake), []string{"grimmory PUT /api/v1/libraries/101/refresh"})
	pass(t, h, fake)
	if item := itemsOf(t, db, 1)["grimmory 16"]; item.State != store.ShareItemApplied || item.ReaderItem != "104" {
		t.Errorf("the Book that arrived = %+v", item)
	}

	take(t, h, 1)
	take(t, h, 2)
	equalCalls(t, "take", pass(t, h, fake), []string{
		tagsCall(tagsOf("oz-audio", "Favourite", s.libraryTag("lib-house"))),
		userCall("user-two", true, nil, []string{s.readerTag("reader-two")}),
		shareEmptyLibrary,
		assignCall(6, "reader-two", 105),
	})
	if len(fake.grimLibraries) != 4 {
		t.Errorf("Grimmory holds %d libraries", len(fake.grimLibraries))
	}
}

func TestASeriesWhoseFolderHoldsAnotherBookIsSharedBookByBook(t *testing.T) {
	h, db, fake := shareFixture(t)
	fake.grimBooks = append(fake.grimBooks, &fakeGrimBook{16, 1, "/books/Quill/Oz/Stray/stray.epub"})
	settle(t, h, fake)
	give(t, h, map[string]string{"reader": "reader-two", "kind": "series", "format": "ebook", "series": "17"})
	equalCalls(t, "give", pass(t, h, fake), []string{
		`grimmory POST /api/v1/libraries {"icon":"book","iconType":"LUCIDE","name":"Share: Oz / Wizard","paths":[{"path":"/books/Quill/Oz/Wizard"}],"watch":false}`,
		`grimmory POST /api/v1/libraries {"icon":"book","iconType":"LUCIDE","name":"Share: Oz / Third","paths":[{"path":"/books/Quill/Oz/Third"}],"watch":false}`,
		assignCall(6, "reader-two", 101, 103),
	})
	pass(t, h, fake)
	for id, item := range itemsOf(t, db, 1) {
		if item.State != store.ShareItemApplied || item.ReaderItem == "" || item.ReaderItem == item.ItemID {
			t.Errorf("%s = %+v", id, item)
		}
	}
}

func TestGiveAndTakeAWholeLibrary(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	s := h.sharing
	house, two := s.libraryTag("lib-house"), s.readerTag("reader-two")

	audio := give(t, h, map[string]string{"reader": "reader-two", "kind": "library", "source": absID, "library": "lib-house"})
	// No Book's tags change: every Book carries its library's already.
	equalCalls(t, "give the audiobooks", pass(t, h, fake), []string{userCall("user-two", true, []string{"lib-house"}, []string{house, two})})
	ebooks := give(t, h, map[string]string{"reader": "reader-two", "kind": "library", "source": grimmoryID, "library": "1"})
	equalCalls(t, "give the ebooks", pass(t, h, fake), []string{assignCall(6, "reader-two", 1)})
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("a second pass wrote %v", again)
	}
	if items := itemsOf(t, db, ebooks); len(items) != 5 || items["grimmory 13"].State != store.ShareItemApplied || items["grimmory 13"].ReaderItem != "13" {
		t.Errorf("ebooks = %+v", items)
	}
	if items := itemsOf(t, db, audio); len(items) != 2 || items["abs oz-audio"].ReaderItem != "oz-audio" {
		t.Errorf("audiobooks = %+v", items)
	}
	// A Personal library is not the household's to give, and a library twice is refused.
	for form, want := range map[*map[string]string]int{
		{"reader": "reader-two", "kind": "library", "source": absID, "library": "lib-one"}:     http.StatusNotFound,
		{"reader": "reader-two", "kind": "library", "source": grimmoryID, "library": "2"}:      http.StatusNotFound,
		{"reader": "reader-two", "kind": "library", "source": grimmoryID, "library": "1"}:      http.StatusConflict,
		{"reader": "reader-two", "kind": "library", "source": "lazylibrarian", "library": "1"}: http.StatusBadRequest,
	} {
		if _, code, body := tryGive(t, h, *form); code != want {
			t.Errorf("give %v = %d %s", *form, code, body)
		}
	}

	take(t, h, audio)
	take(t, h, ebooks)
	equalCalls(t, "take", pass(t, h, fake), []string{userCall("user-two", true, nil, []string{two}), shareEmptyLibrary, assignCall(6, "reader-two", 101)})
}

func TestAReaderWithTheWholeLibraryIsNeverAssignedItsShareLibrary(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	book := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	pass(t, h, fake)
	pass(t, h, fake)
	if got := fake.grimUsers[2].libraries; !slices.Equal(got, []int{101}) {
		t.Fatalf("libraries with the Book Shared = %v", got)
	}

	give(t, h, map[string]string{"reader": "reader-two", "kind": "library", "source": grimmoryID, "library": "1"})
	// The Share library goes as the whole library comes: a Reader with both
	// would see the Book twice.
	equalCalls(t, "give the library", pass(t, h, fake), []string{assignCall(6, "reader-two", 1)})
	if item := itemsOf(t, db, book)["grimmory 13"]; item.State != store.ShareItemApplied || item.ReaderItem != "13" {
		t.Errorf("the Book's share = %+v", item)
	}
	// A Series Shared on top makes no library and assigns none.
	give(t, h, map[string]string{"reader": "reader-two", "kind": "series", "format": "ebook", "series": "17"})
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("a Series on top of the whole library wrote %v", wrote)
	}
	// And one Book of it is refused outright.
	if _, code, body := tryGive(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h101"}); code != http.StatusConflict || !strings.Contains(body, "has_library") {
		t.Errorf("give a Book of a library the Reader has = %d %s", code, body)
	}
	for _, user := range fake.grimUsers {
		for _, id := range user.libraries {
			if id > 100 && slices.Contains(user.libraries, 1) {
				t.Errorf("%s holds library 1 and its Share library %d", user.username, id)
			}
		}
	}
}

func TestGiveAndTakeEverything(t *testing.T) {
	h, db, fake := shareFixture(t)
	saveReader(t, db, store.ReaderRecord{Reader: "reader-two", State: store.ReaderReady, Young: true, ABSAccount: "reader-two", GrimmoryAccount: "reader-two"})
	s := h.sharing
	house, two := s.libraryTag("lib-house"), s.readerTag("reader-two")
	first := pass(t, h, fake)
	// A young Reader's user does not open explicit Books.
	if want := userCall("user-two", false, nil, []string{two}); !slices.Contains(first, want) {
		t.Errorf("the first pass did not set a young Reader's user: %v", first)
	}
	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "all"})
	equalCalls(t, "give", pass(t, h, fake), []string{
		// The household's libraries, never another Reader's Personal library.
		userCall("user-two", false, []string{"lib-house"}, []string{house, two}),
		assignCall(6, "reader-two", 1),
	})
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("a second pass wrote %v", again)
	}
	if items := itemsOf(t, db, id); len(items) != 7 {
		t.Errorf("everything = %d copies: %+v", len(items), items)
	}
	take(t, h, id)
	equalCalls(t, "take", pass(t, h, fake), []string{userCall("user-two", false, nil, []string{two}), shareEmptyLibrary, assignCall(6, "reader-two", 101)})
}

func TestABookWhoseFolderHoldsAnotherIsNotSharedByItself(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	if _, code, body := tryGive(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h901"}); code != http.StatusConflict || !strings.Contains(body, shareWhyFolder) {
		t.Fatalf("give = %d %s", code, body)
	}
	// A share that stands all the same (its folder gained a Book since) opens nothing.
	id, _, err := db.AddShare(t.Context(), store.Share{Reader: "reader-two", Kind: store.ShareBook, Format: formatEbook, BookID: 901,
		GivenBy: "test-admin", Reason: store.ShareByAdmin, CreatedAt: fake.now})
	if err != nil {
		t.Fatal(err)
	}
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("the pass wrote %v", wrote)
	}
	if item := itemsOf(t, db, id)["grimmory 14"]; item.State != store.ShareItemFailed || item.Detail != shareWhyFolder {
		t.Errorf("item = %+v", item)
	}
	response := caseRequest(t, h, http.MethodGet, "/api/share?reader=reader-two", "test-admin", true, nil)
	if !strings.Contains(response.Body.String(), "Not Shared: its folder holds another Book") {
		t.Errorf("the sheet says %s", response.Body)
	}
}

func TestAReaderWithNoUserInAServiceIsLeftAlone(t *testing.T) {
	h, db, fake := shareFixture(t)
	saveReader(t, db, store.ReaderRecord{Reader: "reader-four", State: store.ReaderReady})
	// A record that is not ready opens nothing, whatever it is given.
	saveReader(t, db, store.ReaderRecord{Reader: "reader-five", State: store.ReaderApproving, ABSAccount: "user-two"})
	settle(t, h, fake)
	id := give(t, h, map[string]string{"reader": "reader-four", "kind": "book", "format": "both", "book": "h900"})
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("the pass wrote %v", wrote)
	}
	if item := itemsOf(t, db, id)["grimmory 13"]; item.State != store.ShareItemFailed || item.Detail != shareWhyAccount {
		t.Errorf("item = %+v", item)
	}
	if _, code, body := tryGive(t, h, map[string]string{"reader": "reader-five", "kind": "all"}); code != http.StatusConflict || !strings.Contains(body, "not_ready") {
		t.Errorf("give to a Reader being set up = %d %s", code, body)
	}
}

func TestAServiceThatDoesNotAnswerLeavesTheOtherItsShares(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "both", "book": "h900"})
	fake.fail["grimmory GET /api/v1/libraries"] = http.StatusBadGateway
	fake.writes()
	if err := h.runSharePass(t.Context()); err == nil {
		t.Fatal("a pass Grimmory did not answer reported nothing")
	}
	wrote := fake.writes()
	if len(wrote) != 2 || !strings.HasPrefix(wrote[0], "abs POST") || !strings.HasPrefix(wrote[1], "abs PATCH") {
		t.Errorf("the pass wrote %v", wrote)
	}
	if item := itemsOf(t, db, 2)["abs lone-audio"]; item.State != store.ShareItemApplied {
		t.Errorf("audiobook = %+v", item)
	}
	if item := itemsOf(t, db, 1)["grimmory 13"]; item.State != store.ShareItemPending {
		t.Errorf("ebook = %+v", item)
	}
}

func TestABookTheHubHasNotMatchedIsSharedByItsCopy(t *testing.T) {
	h, db, fake := shareFixture(t)
	// The household holds an audiobook the hub has tied to no Hardcover
	// Book, under the title Grimmory gives ebook 13.
	fake.absItems = append(fake.absItems, &fakeABSItem{id: "loose-audio", library: "lib-house", folder: "Other/Loose", title: "Ebook 13"})
	settle(t, h, fake)

	var view sharePageView
	response := caseRequest(t, h, http.MethodGet, "/api/share?book=cabs:loose-audio", "test-admin", true, nil)
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || response.Code != http.StatusOK {
		t.Fatalf("the Share sheet of a copy = %d %s", response.Code, response.Body)
	}
	if view.Title != "Ebook 13" || view.Can == nil || view.Can.Audiobook != "book" || view.Can.Ebook != "book" {
		t.Errorf("the Share sheet of a copy: %+v %+v", view, view.Can)
	}
	for _, id := range []string{"cabs:nothing", "clazylibrarian:1", "cabs:", "c:13"} {
		if _, code, _ := tryGive(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": id}); code != http.StatusConflict && code != http.StatusBadRequest {
			t.Errorf("give %q = %d", id, code)
		}
	}
	// reader-one's own copy is not the household's to share.
	if _, code, why := tryGive(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "cabs:one-audio"}); code != http.StatusConflict || !strings.Contains(why, "no_copy") {
		t.Errorf("give a Personal copy = %d %s", code, why)
	}

	// Both Formats, named by the audiobook: its copy, and the ebook that carries its title.
	audio := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "both", "book": "cabs:loose-audio"})
	shares, err := db.Shares(t.Context())
	if err != nil || len(shares) != 2 || shares[0].ItemID != "13" || shares[0].Source != grimmoryID || shares[0].BookID != 0 ||
		shares[1].ItemID != "loose-audio" || shares[1].Source != absID || shares[1].ID != audio+1 && shares[0].ID != audio {
		t.Fatalf("shares = %+v, error = %v", shares, err)
	}
	if again := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "cgrimmory:13"}); again != shares[0].ID {
		t.Errorf("the same copy Shared twice made share %d beside %d", again, shares[0].ID)
	}
	for range 3 {
		pass(t, h, fake)
	}
	if again := pass(t, h, fake); len(again) != 0 {
		t.Errorf("a pass with nothing new wrote %v", again)
	}
	if items := itemsOf(t, db, shares[1].ID); items["abs loose-audio"].State != store.ShareItemApplied {
		t.Errorf("the audiobook's copy: %+v", items)
	}
	ebook := itemsOf(t, db, shares[0].ID)["grimmory 13"]
	if ebook.State != store.ShareItemApplied || ebook.ReaderItem == "" || ebook.ReaderItem == "13" {
		t.Errorf("the ebook's copy: %+v", ebook)
	}
	if !noticed(t, db, "reader-two", "shared", "share:"+strconv.FormatInt(shares[1].ID, 10)) {
		t.Error("the Reader was not told")
	}
	notices, err := db.Notices(t.Context(), "reader-two", false, 10)
	if err != nil || len(notices) == 0 || !strings.HasPrefix(notices[0].Title, "Ebook 13 was Shared") {
		t.Errorf("notices = %+v, error = %v", notices, err)
	}

	// The audiobook stands on the Reader's case under its copy; the ebook is
	// a Book the hub knows, and stands as that.
	if got := shelvesOf(caseModel(t, h, "reader-two", false)); !slices.Equal(got, []string{"loose: h900 cabs:loose-audio"}) && !slices.Equal(got, []string{"loose: cabs:loose-audio h900"}) {
		t.Errorf("shelves = %q", got)
	}
	response = caseRequest(t, h, http.MethodGet, "/api/share?book=cgrimmory:13", "test-admin", true, nil)
	view = sharePageView{}
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || len(view.Shares) != 2 || view.Shares[0].Title != "Ebook 13" || view.Shares[0].State != store.ShareItemApplied {
		t.Errorf("the Share sheet afterwards = %s", response.Body)
	}
	take(t, h, shares[0].ID)
	take(t, h, shares[1].ID)
	if got := shelvesOf(caseModel(t, h, "reader-two", false)); len(got) != 0 {
		t.Errorf("shelves after the take = %q", got)
	}
}

func TestAnExplicitAudiobookIsNeverHereForAYoungReader(t *testing.T) {
	h, db, fake := shareFixture(t)
	saveReader(t, db, store.ReaderRecord{Reader: "reader-two", State: store.ReaderReady, Young: true, ABSAccount: "reader-two", GrimmoryAccount: "reader-two"})
	fake.absItems = append(fake.absItems, &fakeABSItem{id: "loud-audio", library: "lib-house", folder: "Other/Loud", explicit: true})
	settle(t, h, fake)
	s := h.sharing
	house, two := s.libraryTag("lib-house"), s.readerTag("reader-two")
	says := func(id int64) (string, string) {
		t.Helper()
		var view sharePageView
		response := caseRequest(t, h, http.MethodGet, "/api/share?reader=reader-two", "test-admin", true, nil)
		if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || response.Code != http.StatusOK {
			t.Fatalf("the Reader's shares = %d %s", response.Code, response.Body)
		}
		for _, share := range view.Shares {
			if share.ID == id {
				return share.State, share.Say
			}
		}
		t.Fatalf("share %d is not listed: %s", id, response.Body)
		return "", ""
	}
	here := func() bool {
		t.Helper()
		copies, err := db.ReaderCopies(t.Context(), "reader-two", "", "")
		if err != nil {
			t.Fatal(err)
		}
		return copies[[2]string{absID, "loud-audio"}]
	}

	// Shared by itself: Audiobookshelf would hide it, so it gets no tag, and nothing says it is here.
	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "cabs:loud-audio"})
	if wrote := pass(t, h, fake); len(wrote) != 0 {
		t.Errorf("sharing an explicit Book with a young Reader wrote %v", wrote)
	}
	if item := itemsOf(t, db, id)["abs loud-audio"]; item.State != store.ShareItemFailed || item.Detail != shareWhyExplicit || item.ReaderItem != "" {
		t.Errorf("item = %+v", item)
	}
	if state, say := says(id); state != store.ShareItemFailed || !strings.Contains(say, "young Reader") {
		t.Errorf("the share says %q %q", state, say)
	}
	if here() || noticed(t, db, "reader-two", "shared", "share:"+strconv.FormatInt(id, 10)) {
		t.Error("an explicit Book is here for a young Reader, or they were told it is")
	}

	// In a library Shared whole it stays hidden, and the rest is theirs and they are told.
	take(t, h, id)
	pass(t, h, fake)
	whole := give(t, h, map[string]string{"reader": "reader-two", "kind": "library", "source": "abs", "library": "lib-house"})
	equalCalls(t, "give the library", pass(t, h, fake), []string{userCall("user-two", false, []string{"lib-house"}, []string{house, two})})
	items := itemsOf(t, db, whole)
	if items["abs loud-audio"].Detail != shareWhyExplicit || items["abs oz-audio"].State != store.ShareItemApplied {
		t.Errorf("the library's copies: %+v", items)
	}
	if state, say := says(whole); state != store.ShareItemApplied || say != "" {
		t.Errorf("the library's share says %q %q", state, say)
	}
	if here() || !noticed(t, db, "reader-two", "shared", "share:"+strconv.FormatInt(whole, 10)) {
		t.Error("the explicit Book is here, or the Reader was not told of the library")
	}
	take(t, h, whole)
	pass(t, h, fake)

	// No longer young: the same share opens the Book.
	saveReader(t, db, store.ReaderRecord{Reader: "reader-two", State: store.ReaderReady, ABSAccount: "reader-two", GrimmoryAccount: "reader-two"})
	id = give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "cabs:loud-audio"})
	equalCalls(t, "give when no longer young", pass(t, h, fake), []string{
		tagsCall(tagsOf("loud-audio", house, two)),
		userCall("user-two", true, []string{"lib-house"}, []string{two}),
	})
	if item := itemsOf(t, db, id)["abs loud-audio"]; item.State != store.ShareItemApplied || !here() {
		t.Errorf("item = %+v, here = %v", item, here())
	}
}
