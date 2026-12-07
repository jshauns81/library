package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

func TestSharingIsOffWithoutItsSettings(t *testing.T) {
	h := familyServer(t)
	h.startSharing(Options{}, upstreamClients{}, poll.WallClock{})
	if h.sharing != nil {
		t.Fatal("Sharing is on with none of its settings")
	}
	for _, server := range []*Server{h, {}} {
		for _, target := range []string{"/api/share", "/api/share?book=h12"} {
			if response := hubRequest(server, http.MethodGet, target, "admin-reader", true, nil); response.Code != http.StatusNotFound {
				t.Errorf("GET %s: %d", target, response.Code)
			}
		}
		for _, target := range []string{"/share/give", "/share/take", "/case/ask", "/case/ask-series"} {
			if response := hubRequest(server, http.MethodPost, target, "admin-reader", true, nil); response.Code != http.StatusNotFound {
				t.Errorf("POST %s: %d", target, response.Code)
			}
		}
		server.sharePass() // asks for nothing, and does not wait
		if err := server.runSharePass(t.Context()); err != nil {
			t.Errorf("a pass with Sharing off: %v", err)
		}
		// With Sharing off nobody asks for Books, and everything is here for everyone.
		who := reader{Username: "reader-one"}
		if server.canAsk(who) {
			t.Error("a Reader may ask for Books")
		}
		matches := []store.BookMatch{{Source: grimmoryID, ItemID: "12", Ebook: "owned"}, {Source: absID, ItemID: "item-1", Audiobook: "owned"}}
		access := server.accessFor(t.Context(), config{}, who)
		if got := access.here(matches); !reflect.DeepEqual(got, matches) {
			t.Errorf("here = %+v", got)
		}
		if !access.shelf(45, false) || !access.shelf(45, true) {
			t.Error("a shelf is hidden")
		}
	}
	var nobody *Server
	nobody.sharePass()
}

func TestShareRoutesAreAnAdminsAlone(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	give := url.Values{"reader": {"reader-two"}, "kind": {"all"}}
	for _, who := range []string{"reader-one", "reader-nine"} {
		for _, target := range []string{"/api/share?book=h101", "/api/share?reader=reader-two", "/api/share?series=17"} {
			if response := caseRequest(t, h, http.MethodGet, target, who, false, nil); response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), "csrf") {
				t.Errorf("%q GET %s = %d %s", who, target, response.Code, response.Body)
			}
		}
		for target, form := range map[string]url.Values{"/share/give": give, "/share/take": {"share": {"1"}}} {
			if response := caseRequest(t, h, http.MethodPost, target, who, false, form); response.Code != http.StatusNotFound {
				t.Errorf("%q POST %s = %d", who, target, response.Code)
			}
		}
	}

	// An Admin's change must come from the hub's own page, with the Admin's token.
	send := func(what string, change func(*http.Request, url.Values)) int {
		t.Helper()
		form := url.Values{"reader": {"reader-two"}, "kind": {"all"}, "csrf": {h.csrfToken(reader{Username: "test-admin"})}}
		request := httptest.NewRequest(http.MethodPost, "https://hub.example.org/share/give", nil)
		request.RemoteAddr = "127.0.0.1:41000"
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", "https://hub.example.org")
		request.Header.Set("X-Forwarded-Proto", "https")
		request.Header.Set("X-authentik-username", "test-admin")
		request.Header.Set("X-authentik-groups", "test-admins")
		change(request, form)
		request.Body = http.NoBody
		if encoded := form.Encode(); encoded != "" {
			request = requestWithBody(request, encoded)
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		return response.Code
	}
	for what, change := range map[string]func(*http.Request, url.Values){
		"no token":         func(_ *http.Request, form url.Values) { form.Del("csrf") },
		"a Reader's token": func(_ *http.Request, form url.Values) { form.Set("csrf", h.csrfToken(reader{Username: "reader-one"})) },
		"another origin":   func(r *http.Request, _ url.Values) { r.Header.Set("Origin", "https://elsewhere.example.net") },
	} {
		if code := send(what, change); code != http.StatusForbidden {
			t.Errorf("give with %s = %d", what, code)
		}
	}
	shares, err := db.Shares(t.Context())
	if err != nil || len(shares) != 0 {
		t.Fatalf("a refused request Shared something: %+v, %v", shares, err)
	}
	if code := send("nothing wrong", func(*http.Request, url.Values) {}); code != http.StatusAccepted {
		t.Errorf("an Admin's give = %d", code)
	}

	request := testRequest(http.MethodGet, "https://hub.example.org/api/share?book=h101", nil)
	request.Header.Set("X-authentik-username", "test-admin")
	request.Header.Set("X-authentik-groups", "test-admins")
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "cross_site") {
		t.Errorf("a cross-site read = %d %s", response.Code, response.Body)
	}
}

func requestWithBody(r *http.Request, body string) *http.Request {
	next := httptest.NewRequest(r.Method, r.URL.String(), strings.NewReader(body))
	next.RemoteAddr = r.RemoteAddr
	next.Header = r.Header
	return next
}

func shareSheet(t *testing.T, h *Server, query string) sharePageView {
	t.Helper()
	response := caseRequest(t, h, http.MethodGet, "/api/share?"+query, "test-admin", true, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("/api/share?%s = %d %s", query, response.Code, response.Body)
	}
	for _, secret := range []string{fakeABSKey, fakeAdminSecret, "synthetic-session", "hoard:", "/books/"} {
		if strings.Contains(response.Body.String(), secret) {
			t.Errorf("the sheet carries %q: %s", secret, response.Body)
		}
	}
	var view sharePageView
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	return view
}

func TestShareSheetSaysWhatIsSharedInWords(t *testing.T) {
	h, _, fake := shareFixture(t)
	settle(t, h, fake)
	view := shareSheet(t, h, "book=h101")
	readers := []shareReaderView{{"reader-one", "Reader One"}, {"reader-two", "Reader Two"}}
	if view.CSRF != h.csrfToken(reader{Username: "test-admin"}) || view.Title != "The Wonderful Wizard of Oz" || !reflect.DeepEqual(view.Readers, readers) ||
		len(view.Shares) != 0 || view.Can == nil || *view.Can != (shareCanView{Ebook: "book", Audiobook: "book"}) {
		t.Errorf("the sheet of a Book = %+v, can %+v", view, view.Can)
	}
	if can := shareSheet(t, h, "book=h901").Can; can.Ebook != "series_only" || can.Audiobook != "none" || !strings.Contains(can.Why, "shares its folder") {
		t.Errorf("a Book in a folder with another = %+v", can)
	}
	if can := shareSheet(t, h, "book=h105").Can; can.Ebook != "none" || can.Audiobook != "none" || !strings.Contains(can.Why, "not in a library marked as the household") {
		t.Errorf("a Book the household does not hold = %+v", can)
	}
	if view := shareSheet(t, h, "series=17"); view.Title != "Oz" || *view.Can != (shareCanView{Ebook: "series", Audiobook: "series"}) {
		t.Errorf("the sheet of a Series = %+v, can %+v", view, view.Can)
	}

	give(t, h, map[string]string{"reader": "reader-two", "kind": "book", "format": "both", "book": "h101"})
	said := func(query string) map[string]string {
		words := make(map[string]string)
		for _, share := range shareSheet(t, h, query).Shares {
			words[share.Reader+" "+share.Kind+" "+share.Format+" "+share.Title] = share.State + ": " + share.Say
		}
		return words
	}
	book := "reader-two book ebook The Wonderful Wizard of Oz"
	audio := "reader-two book audiobook The Wonderful Wizard of Oz"
	if got := said("book=h101"); !reflect.DeepEqual(got, map[string]string{book: "pending: Being Shared", audio: "pending: Being Shared"}) {
		t.Errorf("before the pass: %v", got)
	}
	pass(t, h, fake)
	if got := said("book=h101"); !reflect.DeepEqual(got, map[string]string{book: "pending: Being Shared", audio: "applied: "}) {
		t.Errorf("while Grimmory scans: %v", got)
	}
	pass(t, h, fake)
	if got := said("reader=reader-two"); !reflect.DeepEqual(got, map[string]string{book: "applied: ", audio: "applied: "}) {
		t.Errorf("after the pass: %v", got)
	}
	if got := said("reader=reader-one"); len(got) != 0 {
		t.Errorf("another Reader's shares: %v", got)
	}
	give(t, h, map[string]string{"reader": "reader-one", "kind": "series", "format": "audiobook", "series": "17"})
	give(t, h, map[string]string{"reader": "reader-one", "kind": "all"})
	pass(t, h, fake)
	// The sheet of a Book lists every share that opens it.
	if got := said("book=h101"); len(got) != 4 || got["reader-one series audiobook Oz"] != "applied: " || got["reader-one all  Everything"] != "applied: " {
		t.Errorf("every share of the Book: %v", got)
	}
	if got := said("series=17"); len(got) != 2 {
		t.Errorf("the shares of the Series: %v", got)
	}

	for target, want := range map[string]int{
		"/api/share": http.StatusBadRequest, "/api/share?book=17": http.StatusBadRequest, "/api/share?book=h0": http.StatusBadRequest,
		"/api/share?series=x": http.StatusBadRequest, "/api/share?series=99": http.StatusNotFound, "/api/share?reader=reader-nine": http.StatusNotFound,
	} {
		if response := caseRequest(t, h, http.MethodGet, target, "test-admin", true, nil); response.Code != want {
			t.Errorf("GET %s = %d", target, response.Code)
		}
	}
}

func TestGiveAndTakeRefuseWhatTheyCannotDo(t *testing.T) {
	h, db, fake := shareFixture(t)
	settle(t, h, fake)
	for _, test := range []struct {
		form map[string]string
		code int
		say  string
	}{
		{map[string]string{"reader": "reader-two", "kind": "shelf"}, http.StatusBadRequest, "invalid"},
		{map[string]string{"reader": "reader-two", "kind": "book", "format": "paper", "book": "h101"}, http.StatusBadRequest, "invalid"},
		{map[string]string{"reader": "reader-two", "kind": "book", "format": "ebook", "book": "101"}, http.StatusBadRequest, "invalid"},
		{map[string]string{"reader": "reader-two", "kind": "series", "format": "ebook", "series": "99"}, http.StatusNotFound, "not_found"},
		{map[string]string{"reader": "reader-two", "kind": "book", "format": "both", "book": "h105"}, http.StatusConflict, "no_copy"},
		{map[string]string{"reader": "reader-two", "kind": "book", "format": "audiobook", "book": "h104"}, http.StatusConflict, "no_copy"},
		{map[string]string{"reader": "reader-nine", "kind": "all"}, http.StatusConflict, "not_ready"},
		{map[string]string{"reader": "", "kind": "all"}, http.StatusConflict, "not_ready"},
		{map[string]string{"reader": "reader-two", "kind": "library", "source": grimmoryID, "library": "77"}, http.StatusNotFound, "not_found"},
	} {
		if _, code, body := tryGive(t, h, test.form); code != test.code || !strings.Contains(body, test.say) {
			t.Errorf("give %v = %d %s", test.form, code, body)
		}
	}
	for share, want := range map[string]int{"": http.StatusBadRequest, "x": http.StatusBadRequest, "-1": http.StatusBadRequest, "41": http.StatusNotFound} {
		if response := caseRequest(t, h, http.MethodPost, "/share/take", "test-admin", true, url.Values{"share": {share}}); response.Code != want {
			t.Errorf("take %q = %d", share, response.Code)
		}
	}
	if shares, err := db.Shares(t.Context()); err != nil || len(shares) != 0 {
		t.Errorf("a refused request Shared something: %+v, %v", shares, err)
	}
	// "both" shares the Formats the household holds.
	response := caseRequest(t, h, http.MethodPost, "/share/give", "test-admin", true,
		url.Values{"reader": {"Reader-Two "}, "kind": {"book"}, "format": {"both"}, "book": {"h104"}})
	if response.Code != http.StatusAccepted || strings.TrimSpace(response.Body.String()) != `{"ids":[1]}` {
		t.Errorf("give both Formats of a Book held as an ebook = %d %s", response.Code, response.Body)
	}
	select {
	case <-h.sharing.wake:
	default:
		t.Error("a give did not ask for a pass")
	}
}

// The Readers page shares a whole library and everything with what
// /api/share?reader= answers, so the two must agree: each library it lists
// is one /share/give takes, and one a Reader holds is no longer offered.
func TestTheReadersPageSharesWhatTheShareRoutesTake(t *testing.T) {
	h, _, fake := shareFixture(t)
	settle(t, h, fake)
	read := func() sharePageView {
		t.Helper()
		response := caseRequest(t, h, http.MethodGet, "/api/share?reader=reader-two", "test-admin", true, nil)
		var view sharePageView
		if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || response.Code != http.StatusOK {
			t.Fatalf("/api/share?reader= = %d %s", response.Code, response.Body)
		}
		return view
	}
	view := read()
	want := []shareLibraryView{{absID, "lib-house", "Library lib-house"}, {grimmoryID, "1", "Books"}}
	if !reflect.DeepEqual(view.Libraries, want) || view.CSRF == "" || len(view.Readers) != 2 || view.Household == nil || *view.Household != 2 {
		t.Fatalf("libraries = %+v, want %+v (the Reader's own and another Reader's Personal library are not the household's)", view.Libraries, want)
	}
	for _, library := range view.Libraries {
		give(t, h, map[string]string{"reader": "reader-two", "kind": "library", "source": library.Source, "library": library.ID})
	}
	pass(t, h, fake)
	// A Reader who holds every household library is offered none, and the page still knows two are marked.
	view = read()
	if len(view.Libraries) != 0 || len(view.Shares) != 2 || view.Household == nil || *view.Household != 2 {
		t.Fatalf("after both libraries: %+v", view)
	}
	for _, share := range view.Shares {
		if share.State != store.ShareItemApplied || share.Say != "" || share.Kind != store.ShareWholeLibrary || share.Title == "" {
			t.Errorf("a library share: %+v", share)
		}
		take(t, h, share.ID)
	}
	give(t, h, map[string]string{"reader": "reader-two", "kind": "all"})
	pass(t, h, fake)
	if view = read(); len(view.Shares) != 1 || view.Shares[0].Kind != store.ShareAll || view.Shares[0].Format != "" || view.Shares[0].State != store.ShareItemApplied {
		t.Errorf("everything: %+v", view.Shares)
	}

	// The page sends exactly these fields and reads exactly these states.
	page, err := assets.ReadFile("assets/readers.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"'/api/share?reader='", "got.libraries", "got.shares", "got.problems", "got.household", "s.state === 'pending'",
		"No library is marked as the household\\u2019s yet", `<a href="/share/">`,
		"post('/share/take', { share: button.dataset.share })", "post('/share/give', { reader, kind: 'all' })",
		"post('/share/give', { reader, kind: 'library', source, library })"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("readers.js lacks %q", want)
		}
	}
	if strings.Contains(string(page), "view.libraries || []") {
		t.Error("readers.js still offers the libraries of /api/readers, which Sharing may not call the household's")
	}
}
