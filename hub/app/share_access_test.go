package app

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// accessFixture adds a copy of Book 104 in reader-one's Personal library of
// each Service to the household of shareFixture, and returns every Match.
func accessFixture(t *testing.T) (*Server, *store.Store, *fakeServices, []store.BookMatch) {
	t.Helper()
	h, db, fake := shareFixture(t)
	for source, matches := range map[string][]store.BookMatch{
		absID: {
			{BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: "isbn_asin"},
			{BookID: 900, ItemID: "lone-audio", Audiobook: "owned", Provenance: "isbn_asin"},
			{BookID: 104, ItemID: "one-audio", Audiobook: "owned", Provenance: "isbn_asin"},
		},
		grimmoryID: {
			{BookID: 101, ItemID: "11", Ebook: "owned", Provenance: "isbn_asin"},
			{BookID: 104, ItemID: "12", Ebook: "owned", Provenance: "isbn_asin"},
			{BookID: 900, ItemID: "13", Ebook: "owned", Provenance: "isbn_asin"},
			{BookID: 901, ItemID: "14", Ebook: "owned", Provenance: "isbn_asin"},
			{BookID: 902, ItemID: "15", Ebook: "owned", Provenance: "isbn_asin"},
			{BookID: 104, ItemID: "21", Ebook: "owned", Provenance: "isbn_asin"},
		},
	} {
		if err := db.ReplaceMatchResults(t.Context(), source, matches, nil, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	byBook, err := db.Matches(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var all []store.BookMatch
	for _, matches := range byBook {
		all = append(all, matches...)
	}
	slices.SortFunc(all, func(a, b store.BookMatch) int { return strings.Compare(a.Source+" "+a.ItemID, b.Source+" "+b.ItemID) })
	settle(t, h, fake)
	return h, db, fake, all
}

// hereFor lists the copies that are here for a Reader, as "service id".
func hereFor(t *testing.T, h *Server, username string, admin bool, all []store.BookMatch) []string {
	t.Helper()
	before := slices.Clone(all)
	access := h.accessFor(t.Context(), config{}, reader{Username: username, Admin: admin})
	kept := access.here(all)
	if !reflect.DeepEqual(all, before) {
		t.Fatal("here changed the list it was given")
	}
	if again := access.here(kept); !reflect.DeepEqual(again, kept) {
		t.Errorf("here asked about its own answer gave %+v, not %+v", again, kept)
	}
	names := []string{}
	for _, item := range kept {
		state := ""
		if !libraryCopy(item.Source) {
			state = " " + item.Ebook + "/" + item.Audiobook
		}
		names = append(names, item.Source+" "+item.ItemID+state)
	}
	return names
}

func TestHereHoldsOnlyAReadersLibrariesAndShares(t *testing.T) {
	h, db, fake, all := accessFixture(t)
	household := []string{"abs lone-audio", "abs oz-audio", "grimmory 11", "grimmory 12", "grimmory 13", "grimmory 14", "grimmory 15"}
	everything := []string{"abs lone-audio", "abs one-audio", "abs oz-audio", "grimmory 11", "grimmory 12", "grimmory 13", "grimmory 14", "grimmory 15", "grimmory 21",
		"lazylibrarian lazy-102 transit/", "lazylibrarian lazy-105 wanted/"}
	check := func(what, username string, admin bool, want []string) {
		t.Helper()
		if got := hereFor(t, h, username, admin, all); !slices.Equal(got, want) {
			t.Errorf("%s: here = %v, want %v", what, got, want)
		}
	}
	// Today's Readers, whom the hub never set up, and Admins see what they saw.
	check("a Reader with no record", "reader-nine", false, everything)
	check("an Admin", "test-admin", true, everything)
	check("an Admin with a record", "reader-one", true, everything)
	if zero := (readerAccess{}).here(all); !reflect.DeepEqual(zero, all) {
		t.Errorf("the zero access = %+v", zero)
	}
	if access := h.accessFor(t.Context(), config{}, reader{}); access.limited {
		t.Error("nobody is a Reader with limits")
	}

	check("a Personal library", "reader-one", false, []string{"abs one-audio", "grimmory 21"})
	check("nothing Shared", "reader-two", false, []string{})

	audio := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h101"})
	check("a share the Services have not applied", "reader-two", false, []string{})
	pass(t, h, fake)
	check("one audiobook", "reader-two", false, []string{"abs oz-audio"})
	check("another Reader's share", "reader-one", false, []string{"abs one-audio", "grimmory 21"})
	ebook := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	pass(t, h, fake)
	check("an ebook Grimmory has not scanned", "reader-two", false, []string{"abs oz-audio"})
	pass(t, h, fake)
	check("one audiobook and one ebook", "reader-two", false, []string{"abs oz-audio", "grimmory 13"})

	// A Book leaves the bookcase with the take, before any pass.
	take(t, h, audio)
	take(t, h, ebook)
	check("after the take", "reader-two", false, []string{})
	pass(t, h, fake)

	library := give(t, h, map[string]string{"reader": "reader-two", "kind": "library", "source": grimmoryID, "library": "1"})
	pass(t, h, fake)
	check("the whole ebook library", "reader-two", false, []string{"grimmory 11", "grimmory 12", "grimmory 13", "grimmory 14", "grimmory 15"})
	take(t, h, library)
	give(t, h, map[string]string{"reader": "reader-two", "kind": "all"})
	pass(t, h, fake)
	// Everything is the household's, never another Reader's Personal library.
	check("everything", "reader-two", false, household)

	// A young Reader is held to the same list, and does not ask for Books.
	lazyFixture(t, h)
	if !h.canAsk(reader{Username: "reader-two"}) {
		t.Error("a Reader the hub set up may not ask for Books")
	}
	saveReader(t, db, store.ReaderRecord{Reader: "reader-two", State: store.ReaderReady, Young: true, ABSAccount: "reader-two", GrimmoryAccount: "reader-two"})
	check("young, with everything", "reader-two", false, household)
	for _, who := range []reader{{Username: "reader-two"}, {Username: "reader-nine"}, {Username: "reader-one", Admin: true}, {}} {
		if h.canAsk(who) {
			t.Errorf("%+v may ask for Books", who)
		}
	}

	// A Reader who asked to join, or is being set up, has nothing yet.
	for _, state := range []string{store.ReaderAsked, store.ReaderApproving, store.ReaderDeclined} {
		saveReader(t, db, store.ReaderRecord{Reader: "reader-two", State: state})
		check(state, "reader-two", false, []string{})
	}
}

func TestHereShowsTheSearchOnlyForBooksTheReaderAskedFor(t *testing.T) {
	h, db, _, all := accessFixture(t)
	if err := db.AddBookAsk(t.Context(), store.BookAsk{Reader: "reader-two", BookID: 105, SeriesID: 17, AskedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got := hereFor(t, h, "reader-two", false, all); !slices.Equal(got, []string{"lazylibrarian lazy-105 wanted/"}) {
		t.Errorf("here = %v", got)
	}
	// LazyLibrarian holding the Book says nothing about the Reader: only a copy in a library is here.
	owned := []store.BookMatch{{BookID: 105, Source: lazyLibrarianID, ItemID: "lazy-105", Ebook: "owned", Audiobook: "owned"}}
	access := h.accessFor(t.Context(), config{}, reader{Username: "reader-two"})
	if got := access.here(owned); len(got) != 1 || got[0].Ebook != "" || got[0].Audiobook != "" || owned[0].Ebook != "owned" {
		t.Errorf("here = %+v of %+v", got, owned)
	}
}

func TestAShelfStandsForWhatIsHereOrFollowed(t *testing.T) {
	h, db, _, _ := accessFixture(t)
	if err := db.FollowAsReader(t.Context(), "reader-two", 17, time.Now()); err != nil {
		t.Fatal(err)
	}
	two := h.accessFor(t.Context(), config{}, reader{Username: "reader-two"})
	one := h.accessFor(t.Context(), config{}, reader{Username: "reader-one"})
	if !two.shelf(17, false) || two.shelf(18, false) || !two.shelf(18, true) {
		t.Error("a Reader's shelves are not the Series they follow and the ones they hold a Book of")
	}
	if one.shelf(17, false) || !one.shelf(17, true) {
		t.Error("another Reader's follow stood a shelf")
	}
	if zero := (readerAccess{}); !zero.shelf(17, false) {
		t.Error("the zero access hides a shelf")
	}

	// A Reader's place in a Book is not enough to keep the Book on the case.
	copies := []readingCopy{{Key: copyKey{source: absID, id: "one-audio"}}, {Key: copyKey{source: absID, id: "oz-audio"}}, {Key: copyKey{source: grimmoryID, id: "13"}}}
	if kept := one.mine(copies); len(kept) != 1 || kept[0].Key.id != "one-audio" {
		t.Errorf("mine = %+v", kept)
	}
	if kept := (readerAccess{}).mine(copies); len(kept) != 3 {
		t.Errorf("the zero access kept %+v", kept)
	}
}

func TestAReadersCaseHoldsNoBookOutsideTheirLibrariesAndShares(t *testing.T) {
	h, db, fake, _ := accessFixture(t)
	// What the case is today, for an Admin and for a Reader the hub never set up.
	admin := caseModel(t, h, "test-admin", true)
	unmanaged := caseModel(t, h, "reader-nine", false)
	if len(admin.Books) != 4 || !reflect.DeepEqual(unmanaged.Books, admin.Books) || admin.Books["h104"].Ebook != caseHave || !admin.Share || unmanaged.Share {
		t.Fatalf("today's case: admin %+v, Reader %+v", admin.Books, unmanaged.Books)
	}

	// reader-two follows the Series and asked for one Book of it.
	if err := db.FollowAsReader(t.Context(), "reader-two", 17, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.AddBookAsk(t.Context(), store.BookAsk{Reader: "reader-two", BookID: 105, SeriesID: 17, AskedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	expect := func(what string, here map[string][2]string) {
		t.Helper()
		view := caseModel(t, h, "reader-two", false)
		if view.Admin || view.Share {
			t.Errorf("%s: the case offers a Reader what is an Admin's", what)
		}
		for id, book := range view.Books {
			want, found := here[id]
			if !found {
				want = [2]string{caseNone, caseNone}
			}
			if book.Ebook != want[0] || book.Audio != want[1] {
				t.Errorf("%s: %s is ebook %q audiobook %q, want %v", what, id, book.Ebook, book.Audio, want)
			}
			if !found && (book.Listen != "" || book.Read != "" || book.Play != "" || book.Open != "" || book.Stage != 0) {
				t.Errorf("%s: %s opens for a Reader it is not here for: %+v", what, id, book)
			}
		}
		for id := range here {
			if view.Books[id] == nil {
				t.Errorf("%s: %s is not on the case", what, id)
			}
		}
	}
	// The household holds 101 in both Formats, 104 as an ebook, and is
	// fetching 102; none of that is this Reader's.
	expect("nothing Shared", map[string][2]string{"h105": {caseLook, caseNone}})

	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h101"})
	pass(t, h, fake)
	expect("the audiobook Shared", map[string][2]string{"h105": {caseLook, caseNone}, "h101": {caseNone, caseHave}})
	if listen := caseModel(t, h, "reader-two", false).Books["h101"].Listen; listen == "" {
		t.Error("the Shared audiobook does not open")
	}

	take(t, h, id)
	expect("after the take", map[string][2]string{"h105": {caseLook, caseNone}})

	// reader-one holds a copy of 104 in their Personal library, and nothing of the household's.
	if view := caseModel(t, h, "reader-one", false); len(view.Books) != 0 {
		for id, book := range view.Books {
			if id != "h104" && (book.Ebook != caseNone || book.Audio != caseNone) {
				t.Errorf("reader-one: %s is %q/%q", id, book.Ebook, book.Audio)
			}
		}
	}
	response := caseRequest(t, h, http.MethodGet, "/api/case", "reader-two", false, nil)
	for _, secret := range []string{fakeABSKey, fakeAdminSecret, "hoard:"} {
		if strings.Contains(response.Body.String(), secret) {
			t.Errorf("the case carries %q", secret)
		}
	}
}

func TestAPartReadBookLeavesTheCaseWhenItIsUnShared(t *testing.T) {
	h, _, fake, _ := accessFixture(t)
	id := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h101"})
	pass(t, h, fake)
	// Audiobookshelf lists reader-two's place in the Book, and goes on
	// listing it after the Book is un-shared.
	now, fraction := time.Now(), 0.4
	h.poller.Seed(absID, poll.Snapshot{UpdatedAt: now, Data: adapters.Data{Readers: []adapters.Reader{
		{Username: "reader-two", Items: []adapters.Item{{ID: "oz-audio", Title: "The Wonderful Wizard of Oz", Kind: "Audiobook", Time: now, Progress: &fraction}}},
	}}})
	book := caseModel(t, h, "reader-two", false).Books["h101"]
	if book == nil || book.Reading == 0 || book.Audio != caseHave || book.Listen == "" {
		t.Fatalf("the Shared Book being read: %+v", book)
	}
	take(t, h, id)
	view := caseModel(t, h, "reader-two", false)
	for id, book := range view.Books {
		if book.Reading != 0 || book.Audio != caseNone || book.Listen != "" || book.Play != "" {
			t.Errorf("%s still stands as being read after the take: %+v", id, book)
		}
	}
	if view.Current != "" {
		t.Errorf("the Reader is still in %s", view.Current)
	}
	// An Admin and a Reader the hub never set up keep every place they have.
	h.poller.Seed(absID, poll.Snapshot{UpdatedAt: now, Data: adapters.Data{Readers: []adapters.Reader{
		{Username: "reader-nine", Items: []adapters.Item{{ID: "oz-audio", Title: "The Wonderful Wizard of Oz", Kind: "Audiobook", Time: now, Progress: &fraction}}},
	}}})
	if book := caseModel(t, h, "reader-nine", false).Books["h101"]; book == nil || book.Reading == 0 {
		t.Errorf("a Reader the hub never set up lost their place: %+v", book)
	}
}

// shelvesOf lists a case's shelves as "id: book book".
func shelvesOf(view caseView) []string {
	var shelves []string
	for _, shelf := range view.Shelves {
		shelves = append(shelves, shelf.ID+": "+strings.Join(shelf.Books, " "))
	}
	slices.Sort(shelves)
	return shelves
}

func TestWhatIsHereForAReaderStandsOnTheirCase(t *testing.T) {
	h, _, fake, _ := accessFixture(t)
	adminBefore, unmanagedBefore := caseModel(t, h, "test-admin", true), caseModel(t, h, "reader-nine", false)
	expect := func(what, username string, want ...string) caseView {
		t.Helper()
		view := caseModel(t, h, username, false)
		if got := shelvesOf(view); !slices.Equal(got, want) {
			t.Errorf("%s: shelves = %q, want %q", what, got, want)
		}
		return view
	}
	// reader-two follows nothing, has opened nothing and holds nothing: the
	// Series the household follows is idle for them.
	expect("nothing Shared", "reader-two")

	// One Book of that Series, unopened: its shelf stands with that Book and
	// none of the Series' other titles.
	audio := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h101"})
	pass(t, h, fake)
	view := expect("an unstarted Book of an idle Series", "reader-two", "17: h101")
	if book := view.Books["h101"]; book.Audio != caseHave || book.Ebook != caseNone || book.Reading != 0 || book.Listen == "" {
		t.Errorf("the Shared Book: %+v", book)
	}
	if len(view.Books) != 1 {
		t.Errorf("the case holds %d Books, one is Shared", len(view.Books))
	}

	// A Book outside every Series stands on the shelf of loose Books.
	ebook := give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "h900"})
	pass(t, h, fake)
	pass(t, h, fake)
	view = expect("a Book outside any Series", "reader-two", "17: h101", "loose: h900")
	if book := view.Books["h900"]; book.Ebook != caseHave || book.Audio != caseNone || book.Title != "Ebook 13" {
		t.Errorf("the Shared Book outside a Series: %+v", book)
	}

	// Un-sharing takes each off the case at once.
	take(t, h, audio)
	expect("the Series Book un-shared", "reader-two", "loose: h900")
	take(t, h, ebook)
	expect("both un-shared", "reader-two")
	pass(t, h, fake)

	// A whole Series: every Book of it the household holds, and no other.
	series := give(t, h, map[string]string{"reader": "reader-two", "kind": "series", "format": "both", "series": "17"})
	for range 3 {
		pass(t, h, fake)
	}
	view = expect("a whole Series", "reader-two", "17: h101 h104")
	if book := view.Books["h101"]; book.Ebook != caseHave || book.Audio != caseHave {
		t.Errorf("the first Book of the Shared Series: %+v", book)
	}
	if book := view.Books["h104"]; book.Ebook != caseHave || book.Audio != caseNone {
		t.Errorf("the Book held only as an ebook: %+v", book)
	}
	shares, err := h.db.Shares(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, share := range shares {
		if share.ID >= series && share.EndedAt.IsZero() {
			take(t, h, share.ID)
		}
	}
	expect("the Series un-shared", "reader-two")

	// A Personal library stands too. The hub ties reader-one's two copies to
	// one Book of the Series.
	expect("a Personal library", "reader-one", "17: h104")

	// A whole library is not listed Book by Book: the case never lists a library.
	give(t, h, map[string]string{"reader": "reader-two", "kind": "library", "source": grimmoryID, "library": "1"})
	pass(t, h, fake)
	expect("a whole library", "reader-two")

	// An Admin's case and that of a Reader the hub never set up are as they were.
	if after := caseModel(t, h, "test-admin", true); !reflect.DeepEqual(after, adminBefore) {
		t.Errorf("an Admin's case changed: %+v, was %+v", after, adminBefore)
	}
	if after := caseModel(t, h, "reader-nine", false); !reflect.DeepEqual(after, unmanagedBefore) {
		t.Errorf("the case of a Reader the hub never set up changed")
	}
}

func TestACopyTheHubHasNotMatchedStandsByItsOwnTitle(t *testing.T) {
	// In shareFixture no copy in reader-one's Personal library is tied to a Hardcover Book.
	h, _, fake := shareFixture(t)
	settle(t, h, fake)
	view := caseModel(t, h, "reader-one", false)
	if got := shelvesOf(view); !slices.Equal(got, []string{"loose: cabs:one-audio cgrimmory:21"}) {
		t.Fatalf("shelves = %q", got)
	}
	audio, ebook := view.Books["cabs:one-audio"], view.Books["cgrimmory:21"]
	if audio.Title != "Audiobook one-audio" || audio.Audio != caseHave || audio.Ebook != caseNone || audio.Listen == "" || audio.Cover != "/covers/cabs:one-audio" {
		t.Errorf("the audiobook: %+v", audio)
	}
	if ebook.Title != "Ebook 21" || ebook.Ebook != caseHave || ebook.Audio != caseNone {
		t.Errorf("the ebook: %+v", ebook)
	}
	if cover := caseRequest(t, h, http.MethodGet, "/covers/cabs:one-audio", "reader-one", false, nil); cover.Code == http.StatusBadRequest {
		t.Errorf("the cover of a standing copy = %d", cover.Code)
	}
}
