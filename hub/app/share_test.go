package app

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/store"
)

// A stand-in for Audiobookshelf and Grimmory as Sharing uses them. It keeps
// what the hub wrote, so a second pass reads what the first one left, and it
// records every call in the order it arrived.

const (
	fakeABSKey      = "synthetic-abs-key"
	fakeAdminLogin  = "hub-admin"
	fakeAdminSecret = "synthetic-admin-password"
)

type fakeABSItem struct {
	id, library, folder string
	tags                []string
	// title is "Audiobook <id>" when it is empty.
	title string
	// explicit is Audiobookshelf's own mark on the Book.
	explicit bool
}

type fakeABSUser struct {
	id, username, kind    string
	libraries, tags       []string
	allLibraries, allTags bool
	explicit              bool
}

type fakeGrimLibrary struct {
	id   int
	name string
	path string
}

type fakeGrimBook struct {
	id, library int
	file        string
}

type fakeGrimUser struct {
	id        int
	username  string
	libraries []int
}

type fakeServices struct {
	t     *testing.T
	mutex sync.Mutex
	// calls holds every call but Grimmory's sign-in, as "service METHOD path body".
	calls []string

	absLibraries []string
	absItems     []*fakeABSItem
	absUsers     []*fakeABSUser

	grimLibraries []*fakeGrimLibrary
	grimBooks     []*fakeGrimBook
	grimUsers     []*fakeGrimUser
	nextID        int
	// scans says whether Grimmory scans a library as soon as it is made.
	scans bool
	// fail answers a call, named "service METHOD path", with a status.
	fail map[string]int

	now time.Time
}

func (f *fakeServices) record(service string, r *http.Request, body []byte) (status int, failed bool) {
	call := service + " " + r.Method + " " + r.URL.RequestURI()
	f.calls = append(f.calls, strings.TrimSpace(call+" "+string(body)))
	status, failed = f.fail[service+" "+r.Method+" "+r.URL.Path]
	return status, failed
}

// list returns the calls so far.
func (f *fakeServices) list() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return slices.Clone(f.calls)
}

// writes returns the calls that changed a Service, and forgets every call.
func (f *fakeServices) writes() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	var changed []string
	for _, call := range f.calls {
		if !strings.Contains(call, " GET ") {
			changed = append(changed, call)
		}
	}
	f.calls = nil
	return changed
}

func (f *fakeServices) abs(w http.ResponseWriter, r *http.Request) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("Authorization") != "Bearer "+fakeABSKey {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if status, failed := f.record("abs", r, body); failed {
		http.Error(w, "refused", status)
		return
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/api/libraries":
		var libraries []map[string]any
		for _, id := range f.absLibraries {
			libraries = append(libraries, map[string]any{"id": id, "name": "Library " + id, "mediaType": "book",
				"folders": []map[string]string{{"fullPath": "/audiobooks/" + id}}})
		}
		writeJSON(w, map[string]any{"libraries": libraries})
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/libraries/") && strings.HasSuffix(path, "/items"):
		library := strings.TrimSuffix(strings.TrimPrefix(path, "/api/libraries/"), "/items")
		results := []map[string]any{}
		for _, item := range f.absItems {
			if item.library == library {
				results = append(results, map[string]any{"id": item.id, "libraryId": item.library, "relPath": item.folder,
					"media": map[string]any{"tags": item.tags, "metadata": map[string]any{"title": cmp.Or(item.title, "Audiobook "+item.id), "authorName": "A Synthetic Author", "explicit": item.explicit}}})
			}
		}
		writeJSON(w, map[string]any{"total": len(results), "results": results})
	case r.Method == http.MethodGet && path == "/api/users":
		users := []map[string]any{}
		for _, user := range f.absUsers {
			users = append(users, map[string]any{"id": user.id, "username": user.username, "type": user.kind,
				"librariesAccessible": user.libraries, "itemTagsSelected": user.tags,
				"permissions": map[string]bool{"accessAllLibraries": user.allLibraries, "accessAllTags": user.allTags, "accessExplicitContent": user.explicit}})
		}
		writeJSON(w, map[string]any{"users": users})
	case r.Method == http.MethodPost && path == "/api/items/batch/update":
		var updates []struct {
			ID      string `json:"id"`
			Payload struct {
				Tags []string `json:"tags"`
			} `json:"mediaPayload"`
		}
		if json.Unmarshal(body, &updates) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		// Audiobookshelf writes none of a batch that names a Book it does not have.
		for _, update := range updates {
			if !slices.ContainsFunc(f.absItems, func(item *fakeABSItem) bool { return item.id == update.ID }) {
				http.Error(w, "Not all library items found", http.StatusNotFound)
				return
			}
		}
		for _, update := range updates {
			for _, item := range f.absItems {
				if item.id == update.ID {
					item.tags = update.Payload.Tags
				}
			}
		}
		writeJSON(w, map[string]any{"success": true})
	case r.Method == http.MethodPatch && strings.HasPrefix(path, "/api/users/"):
		var update struct {
			Libraries   []string `json:"librariesAccessible"`
			Tags        []string `json:"itemTagsSelected"`
			Permissions struct {
				AllLibraries bool `json:"accessAllLibraries"`
				AllTags      bool `json:"accessAllTags"`
				Explicit     bool `json:"accessExplicitContent"`
			} `json:"permissions"`
		}
		if json.Unmarshal(body, &update) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		for _, user := range f.absUsers {
			if user.id == strings.TrimPrefix(path, "/api/users/") {
				user.libraries, user.tags = update.Libraries, update.Tags
				user.allLibraries, user.allTags, user.explicit = update.Permissions.AllLibraries, update.Permissions.AllTags, update.Permissions.Explicit
			}
		}
		writeJSON(w, map[string]any{"success": true})
	default:
		f.t.Errorf("Audiobookshelf was asked %s %s", r.Method, r.URL.RequestURI())
		http.NotFound(w, r)
	}
}

// scan gives a library a record of every file under its folder that it has none of.
func (f *fakeServices) scan(library *fakeGrimLibrary) {
	var files []string
	for _, book := range f.grimBooks {
		if book.library != library.id && under(library.path, book.file) && !slices.Contains(files, book.file) {
			files = append(files, book.file)
		}
	}
	slices.Sort(files)
	for _, file := range files {
		if !slices.ContainsFunc(f.grimBooks, func(book *fakeGrimBook) bool { return book.library == library.id && book.file == file }) {
			f.nextID++
			f.grimBooks = append(f.grimBooks, &fakeGrimBook{id: f.nextID, library: library.id, file: file})
		}
	}
}

func (f *fakeServices) grimmory(w http.ResponseWriter, r *http.Request) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	body, _ := io.ReadAll(r.Body)
	path := r.URL.Path
	if r.Method == http.MethodPost && path == "/api/v1/auth/login" {
		var login struct{ Username, Password string }
		if json.Unmarshal(body, &login) != nil || login.Username != fakeAdminLogin || login.Password != fakeAdminSecret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		writeJSON(w, map[string]string{"accessToken": "synthetic-session"})
		return
	}
	if r.Header.Get("Authorization") != "Bearer synthetic-session" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if status, failed := f.record("grimmory", r, body); failed {
		http.Error(w, "refused", status)
		return
	}
	libraryJSON := func(library *fakeGrimLibrary) map[string]any {
		return map[string]any{"id": library.id, "name": library.name, "paths": []map[string]string{{"path": library.path}}}
	}
	switch {
	case r.Method == http.MethodGet && path == "/api/v1/libraries":
		libraries := []map[string]any{}
		for _, library := range f.grimLibraries {
			libraries = append(libraries, libraryJSON(library))
		}
		writeJSON(w, libraries)
	case r.Method == http.MethodPost && path == "/api/v1/libraries":
		var made struct {
			Name  string `json:"name"`
			Paths []struct {
				Path string `json:"path"`
			} `json:"paths"`
		}
		if json.Unmarshal(body, &made) != nil || len(made.Paths) != 1 {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		f.nextID++
		library := &fakeGrimLibrary{id: f.nextID, name: made.Name, path: made.Paths[0].Path}
		f.grimLibraries = append(f.grimLibraries, library)
		if f.scans {
			f.scan(library)
		}
		writeJSON(w, libraryJSON(library))
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v1/libraries/") && strings.HasSuffix(path, "/book"):
		id, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/libraries/"), "/book"))
		books := []map[string]any{}
		for _, book := range f.grimBooks {
			if book.library == id {
				entry := map[string]any{"id": book.id, "metadata": map[string]any{"title": "Ebook " + strconv.Itoa(book.id), "authors": []string{"A Synthetic Author"}}}
				if book.file != "" {
					entry["primaryFile"] = map[string]string{"filePath": book.file, "bookType": "EPUB"}
				}
				books = append(books, entry)
			}
		}
		writeJSON(w, books)
	case r.Method == http.MethodPut && strings.HasPrefix(path, "/api/v1/libraries/") && strings.HasSuffix(path, "/refresh"):
		id, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/libraries/"), "/refresh"))
		for _, library := range f.grimLibraries {
			if library.id == id {
				f.scan(library)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && path == "/api/v1/users":
		users := []map[string]any{}
		for _, user := range f.grimUsers {
			libraries := []map[string]any{}
			for _, id := range user.libraries {
				libraries = append(libraries, map[string]any{"id": id})
			}
			users = append(users, map[string]any{"id": user.id, "username": user.username, "name": user.username,
				"email": user.username + "@example.org", "permissions": map[string]bool{"canDownload": true}, "assignedLibraries": libraries})
		}
		writeJSON(w, users)
	case r.Method == http.MethodPut && strings.HasPrefix(path, "/api/v1/users/"):
		var update struct {
			Libraries []int `json:"assignedLibraries"`
		}
		if json.Unmarshal(body, &update) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		// As Grimmory 3.5.1: a user is never left with no library.
		if len(update.Libraries) == 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"message":"At least one library must be assigned.","status":400}`)
			return
		}
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/api/v1/users/"))
		for _, user := range f.grimUsers {
			if user.id == id {
				user.libraries = update.Libraries
			}
		}
		writeJSON(w, map[string]any{"id": id})
	default:
		f.t.Errorf("Grimmory was asked %s %s", r.Method, r.URL.RequestURI())
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

// The household of the tests.
//
// Audiobookshelf: library lib-house holds oz-audio (Book 101, which carries
// a tag of the household's own) and lone-audio (Book 900); lib-one is
// reader-one's Personal library and holds one-audio.
//
// Grimmory: library 1 reads /books and holds 11 (Book 101) and 12 (Book 104)
// in folders of their own under the Series' folder, 13 (Book 900) alone in
// its folder, and 14 and 15 (Books 901 and 902) in one folder together.
// Library 2 is reader-one's Personal library and holds 21.
const (
	fileWizard = "/books/Quill/Oz/Wizard/wizard.epub"
	fileThird  = "/books/Quill/Oz/Third/third.epub"
	fileLone   = "/books/Other/Lone/lone.epub"
)

func shareFixture(t *testing.T) (*Server, *store.Store, *fakeServices) {
	t.Helper()
	h, db := caseFixture(t)
	h.db = db
	fake := &fakeServices{t: t, scans: true, nextID: 100, fail: make(map[string]int), now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC),
		absLibraries: []string{"lib-house", "lib-one"},
		absItems: []*fakeABSItem{
			{id: "oz-audio", library: "lib-house", folder: "Quill/Oz/Wizard", tags: []string{"Favourite"}},
			{id: "lone-audio", library: "lib-house", folder: "Other/Lone"},
			{id: "one-audio", library: "lib-one", folder: "Mine"},
		},
		absUsers: []*fakeABSUser{
			{id: "root-user", username: "root", kind: "root", allLibraries: true, allTags: true, explicit: true},
			{id: "user-one", username: "reader-one", kind: "user", libraries: []string{"lib-one"}, explicit: true},
			{id: "user-two", username: "reader-two", kind: "user", explicit: true},
		},
		grimLibraries: []*fakeGrimLibrary{{1, "Books", "/books"}, {2, "reader-one", "/personal/reader-one"}},
		grimBooks: []*fakeGrimBook{
			{11, 1, fileWizard}, {12, 1, fileThird}, {13, 1, fileLone},
			{14, 1, "/books/Mixed/first.epub"}, {15, 1, "/books/Mixed/second.epub"},
			{21, 2, "/personal/reader-one/Mine/mine.epub"},
		},
		grimUsers: []*fakeGrimUser{
			{id: 1, username: fakeAdminLogin, libraries: []int{1, 2}},
			{id: 5, username: "reader-one", libraries: []int{2}},
			{id: 6, username: "reader-two"},
		},
	}
	absServer := httptest.NewServer(http.HandlerFunc(fake.abs))
	t.Cleanup(absServer.Close)
	grimServer := httptest.NewServer(http.HandlerFunc(fake.grimmory))
	t.Cleanup(grimServer.Close)
	abs, err := adapters.NewAudiobookshelf(absServer.URL, fakeABSKey, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	grimmory, err := adapters.NewGrimmoryAdmin(grimServer.URL, fakeAdminLogin, fakeAdminSecret, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.sharing = &shareHub{abs: abs, grimmory: grimmory, tagKey: [32]byte{9}, protect: map[string]bool{fakeAdminLogin: true},
		now: func() time.Time { fake.mutex.Lock(); defer fake.mutex.Unlock(); return fake.now }, wake: make(chan struct{}, 1),
		known: make(map[string]map[libraryKey]knownLibrary)}
	for source, matches := range map[string][]store.BookMatch{
		absID: {
			{BookID: 101, ItemID: "oz-audio", Audiobook: "owned", Provenance: "isbn_asin"},
			{BookID: 900, ItemID: "lone-audio", Audiobook: "owned", Provenance: "isbn_asin"},
		},
		grimmoryID: {
			{BookID: 101, ItemID: "11", Ebook: "owned", Provenance: "isbn_asin"},
			{BookID: 104, ItemID: "12", Ebook: "owned", Provenance: "isbn_asin"},
			{BookID: 900, ItemID: "13", Ebook: "owned", Provenance: "isbn_asin"},
			{BookID: 901, ItemID: "14", Ebook: "owned", Provenance: "isbn_asin"},
			{BookID: 902, ItemID: "15", Ebook: "owned", Provenance: "isbn_asin"},
		},
	} {
		if err := db.ReplaceMatchResults(t.Context(), source, matches, nil, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	saveReader(t, db, store.ReaderRecord{Reader: "reader-one", Name: "Reader One", State: store.ReaderReady,
		ABSAccount: "user-one", GrimmoryAccount: "5", ABSLibrary: "lib-one", GrimmoryLibrary: "2"})
	saveReader(t, db, store.ReaderRecord{Reader: "reader-two", Name: "Reader Two", State: store.ReaderReady,
		ABSAccount: "reader-two", GrimmoryAccount: "reader-two"})
	// An Admin has marked the household's library in each Service.
	markHousehold(t, db, absID, "lib-house")
	markHousehold(t, db, grimmoryID, "1")
	return h, db, fake
}

func markHousehold(t *testing.T, db *store.Store, source, library string) {
	t.Helper()
	if err := db.MarkHousehold(t.Context(), source, library, true, "test-admin", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
}

func saveReader(t *testing.T, db *store.Store, record store.ReaderRecord) {
	t.Helper()
	record.AskedAt = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	if err := db.SaveReaderRecord(t.Context(), record); err != nil {
		t.Fatal(err)
	}
}

// pass runs one sharing pass and returns the calls that changed a Service.
func pass(t *testing.T, h *Server, fake *fakeServices) []string {
	t.Helper()
	fake.writes()
	if err := h.runSharePass(t.Context()); err != nil {
		t.Fatalf("sharing pass: %v", err)
	}
	return fake.writes()
}

// settle runs the first pass, which gives every Book its library's tag and
// each Reader the libraries that are theirs, and checks a second one changes nothing.
func settle(t *testing.T, h *Server, fake *fakeServices) {
	t.Helper()
	pass(t, h, fake)
	if again := pass(t, h, fake); len(again) != 0 {
		t.Fatalf("a second pass with nothing Shared wrote %v", again)
	}
}

func give(t *testing.T, h *Server, form map[string]string) int64 {
	t.Helper()
	id, code, body := tryGive(t, h, form)
	if code != http.StatusAccepted {
		t.Fatalf("give %v = %d %s", form, code, body)
	}
	return id
}

// tryGive shares as an Admin and returns the first share made.
func tryGive(t *testing.T, h *Server, form map[string]string) (int64, int, string) {
	t.Helper()
	values := make(map[string][]string, len(form))
	for key, value := range form {
		values[key] = []string{value}
	}
	response := caseRequest(t, h, http.MethodPost, "/share/give", "test-admin", true, values)
	var made struct {
		IDs []int64 `json:"ids"`
	}
	_ = json.Unmarshal(response.Body.Bytes(), &made)
	select { // the route asks for a pass; the tests run their own
	case <-h.sharing.wake:
	default:
	}
	if len(made.IDs) == 0 {
		return 0, response.Code, strings.TrimSpace(response.Body.String())
	}
	return made.IDs[0], response.Code, ""
}

func take(t *testing.T, h *Server, id int64) {
	t.Helper()
	response := caseRequest(t, h, http.MethodPost, "/share/take", "test-admin", true, map[string][]string{"share": {strconv.FormatInt(id, 10)}})
	if response.Code != http.StatusNoContent {
		t.Fatalf("take = %d %s", response.Code, response.Body)
	}
	select {
	case <-h.sharing.wake:
	default:
	}
}

func equalCalls(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got  %s\n want %s", what, strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
}

func tagsCall(entries ...string) string {
	return "abs POST /api/items/batch/update [" + strings.Join(entries, ",") + "]"
}

func tagsOf(id string, tags ...string) string {
	list, _ := json.Marshal(tags)
	return fmt.Sprintf(`{"id":%q,"mediaPayload":{"tags":%s}}`, id, list)
}

func userCall(id string, explicit bool, libraries, tags []string) string {
	slices.Sort(libraries)
	libraryList, _ := json.Marshal(libraries)
	tagList, _ := json.Marshal(tags)
	if libraries == nil {
		libraryList = []byte("[]")
	}
	return fmt.Sprintf(`abs PATCH /api/users/%s {"itemTagsSelected":%s,"librariesAccessible":%s,"permissions":{"accessAllLibraries":false,"accessAllTags":false,"accessExplicitContent":%v,"selectedTagsNotAccessible":false}}`,
		id, tagList, libraryList, explicit)
}

func assignCall(user int, username string, libraries ...int) string {
	list, _ := json.Marshal(libraries)
	if libraries == nil {
		list = []byte("[]")
	}
	return fmt.Sprintf(`grimmory PUT /api/v1/users/%d {"assignedLibraries":%s,"email":"%s@example.org","name":%q,"permissions":{"canDownload":true}}`,
		user, list, username, username)
}

func itemsOf(t *testing.T, db *store.Store, share int64) map[string]store.ShareItem {
	t.Helper()
	all, err := db.ShareItems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	items := make(map[string]store.ShareItem)
	for _, item := range all {
		if item.ShareID == share {
			items[item.Source+" "+item.ItemID] = item
		}
	}
	return items
}
