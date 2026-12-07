package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// fakeABS stands in for Audiobookshelf: accounts, API keys, Books with their
// audio files, and each account's progress. It refuses what the real Service
// refuses: a key it does not know, and a Book outside the account's own.
type fakeABS struct {
	*httptest.Server
	t     *testing.T
	mutex sync.Mutex

	accounts []fakeAccount
	keys     map[string]fakeKey // by key id
	minted   int
	// wrongMe makes /api/me name another account, as a mix-up would.
	wrongMe bool
	// refuseKeys turns every Reader key away.
	refuseKeys bool

	books    map[string]fakeBook
	progress map[string]map[string]any // by account and item
	patches  []map[string]any
	// asked records which account asked for which Book or file.
	asked []string
	// gate, when set, holds every file request until it is closed.
	gate chan struct{}
	// slow is how long a file's second half waits; slowBook delays a Book.
	slow, slowBook time.Duration
	now            int64
	// quiet makes a file request go silent, as a hung connection does:
	// "headers" answers nothing, "body" stops half way through the file.
	// dropped counts the silent requests the hub has given up on.
	quiet   string
	dropped int
}

type fakeAccount struct{ id, username, email string }

type fakeKey struct{ id, name, account, token string }

type fakeBook struct {
	owner string // the only account that may open it
	body  string // the item as Audiobookshelf describes it
	files map[string][]byte
	// broken makes every file request fail.
	broken bool
}

const fakeAdminToken = "fixture-admin-token"

func newFakeABS(t *testing.T) *fakeABS {
	t.Helper()
	fake := &fakeABS{t: t, keys: make(map[string]fakeKey), books: make(map[string]fakeBook),
		progress: make(map[string]map[string]any), now: 1765000000000,
		accounts: []fakeAccount{
			{"account-1", "reader-one", "reader-one@example.org"},
			{"account-3", "reader-three", "reader-three@example.org"},
		}}
	fake.Server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.Close)
	return fake
}

// account returns who a request acts as: "admin", an account id, or "".
func (f *fakeABS) account(r *http.Request) string {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == fakeAdminToken {
		return "admin"
	}
	if f.refuseKeys {
		return ""
	}
	for _, key := range f.keys {
		if key.token == token {
			return key.account
		}
	}
	return ""
}

func (f *fakeABS) serve(w http.ResponseWriter, r *http.Request) {
	f.mutex.Lock()
	who := f.account(r)
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if who == "" {
		f.mutex.Unlock()
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	route := r.Method + " " + r.URL.Path
	switch {
	case route == "GET /api/users" && who == "admin":
		var users []map[string]any
		for _, account := range f.accounts {
			users = append(users, map[string]any{"id": account.id, "username": account.username, "email": account.email, "isActive": true})
		}
		f.asked = append(f.asked, "admin users")
		f.mutex.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"users": users})
	case route == "GET /api/api-keys" && who == "admin":
		keys := []map[string]any{}
		for _, key := range f.keys {
			keys = append(keys, map[string]any{"id": key.id, "name": key.name, "userId": key.account, "isActive": true})
		}
		f.mutex.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"apiKeys": keys})
	case route == "POST /api/api-keys" && who == "admin":
		var body struct{ Name, UserID string }
		json.NewDecoder(r.Body).Decode(&body)
		f.minted++
		key := fakeKey{id: fmt.Sprintf("key-%d", f.minted), name: body.Name, account: body.UserID,
			token: fmt.Sprintf("fixture-reader-token-%d", f.minted)}
		f.keys[key.id] = key
		f.mutex.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"apiKey": map[string]any{"id": key.id, "name": key.name, "userId": key.account, "apiKey": key.token}})
	case r.Method == http.MethodDelete && len(parts) == 3 && parts[1] == "api-keys" && who == "admin":
		delete(f.keys, parts[2])
		f.mutex.Unlock()
	case route == "GET /api/me" && who != "admin":
		if f.wrongMe {
			who = "account-other"
		}
		f.mutex.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"id": who, "username": "someone"})
	case len(parts) >= 3 && parts[1] == "items" && r.Method == http.MethodGet:
		book, known := f.books[parts[2]]
		f.asked = append(f.asked, who+" "+strings.Join(parts[2:], "/"))
		gate, slow, slowBook, quiet := f.gate, f.slow, f.slowBook, f.quiet
		f.mutex.Unlock()
		switch {
		case !known:
			w.WriteHeader(http.StatusNotFound)
		case book.owner != who:
			w.WriteHeader(http.StatusForbidden)
		case len(parts) == 3:
			time.Sleep(slowBook)
			io.WriteString(w, book.body)
		case len(parts) == 5 && parts[3] == "file":
			data, found := book.files[parts[4]]
			if gate != nil {
				<-gate
			}
			if !found || book.broken {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if quiet != "" {
				if quiet == "body" {
					w.Header().Set("Content-Length", fmt.Sprint(len(data)))
					w.Write(data[:len(data)/2])
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
				f.mutex.Lock()
				f.dropped++
				f.mutex.Unlock()
				return
			}
			if slow > 0 && r.Header.Get("Range") == "" {
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				w.Write(data[:len(data)/2])
				w.(http.Flusher).Flush()
				time.Sleep(slow)
				w.Write(data[len(data)/2:])
				return
			}
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	case len(parts) == 4 && parts[1] == "me" && parts[2] == "progress" && who != "admin":
		key := who + " " + parts[3]
		switch r.Method {
		case http.MethodGet:
			stored, found := f.progress[key]
			f.mutex.Unlock()
			if !found {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			json.NewEncoder(w).Encode(stored)
		case http.MethodPatch:
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			f.patches = append(f.patches, body)
			body["lastUpdate"] = f.now
			f.progress[key] = body
			f.mutex.Unlock()
		default:
			f.mutex.Unlock()
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	default:
		f.mutex.Unlock()
		// The hub's own polling is not part of these tests.
		w.WriteHeader(http.StatusNotFound)
	}
}

// addBook gives one account a Book. files are in playing order.
func (f *fakeABS) addBook(item, owner, mime, codec string, files ...[]byte) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	book := fakeBook{owner: owner, files: make(map[string][]byte)}
	var listed []string
	for i, data := range files {
		ino := fmt.Sprintf("%s%d", "90", i+1)
		book.files[ino] = data
		listed = append(listed, fmt.Sprintf(`{"ino":%q,"index":%d,"duration":60,"mimeType":%q,"codec":%q,"metadata":{"size":%d,"mtimeMs":1764000000000}}`,
			ino, i+1, mime, codec, len(data)))
	}
	book.body = fmt.Sprintf(`{"id":%q,"media":{"duration":%d,"metadata":{"title":"Cinnamon Ash","authorName":"Wren Calloway"},
		"chapters":[{"id":0,"start":0,"end":60,"title":"One"},{"id":1,"start":60,"end":%d,"title":"Two"}],
		"audioFiles":[%s]}}`, item, 60*len(files), 60*len(files), strings.Join(listed, ","))
	f.books[item] = book
}

func (f *fakeABS) setQuiet(quiet string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.quiet = quiet
}

func (f *fakeABS) givenUpOn() int {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.dropped
}

func (f *fakeABS) count(prefix string) int {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	n := 0
	for _, entry := range f.asked {
		if strings.HasPrefix(entry, prefix) {
			n++
		}
	}
	return n
}

// made, written and requests read the stand-in's records under its lock.
func (f *fakeABS) made() int {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.minted
}

func (f *fakeABS) written() []map[string]any {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return append([]map[string]any(nil), f.patches...)
}

func (f *fakeABS) requests() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return append([]string(nil), f.asked...)
}

func (f *fakeABS) keyNames() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	var names []string
	for _, key := range f.keys {
		names = append(names, key.name+"="+key.account)
	}
	return names
}

// newListenServer returns a hub with Listen on, reading from the stand-in.
func newListenServer(t *testing.T, fake *fakeABS, cfg config) *Server {
	t.Helper()
	if cfg.Services == nil {
		cfg.Services = []service{}
	}
	dbPath := filepath.Join(t.TempDir(), "hub.db")
	db, err := store.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	client, err := adapters.NewAudiobookshelf(fake.URL, fakeAdminToken, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := newVault(testSecret(1))
	if err != nil {
		t.Fatal(err)
	}
	h := &Server{db: db, adminGroup: "authentik Admins", configPath: writeConfig(t, cfg), csrfKey: secret.csrf}
	h.startListen(Options{DBPath: dbPath, ConfigPath: h.configPath}, secret, client, poll.WallClock{})
	if h.listen == nil {
		t.Fatal("Listen did not start")
	}
	t.Cleanup(func() {
		h.closing.Lock()
		h.closed = true
		h.closing.Unlock()
		h.workers.Wait()
		db.Close()
	})
	return h
}

// listenGet asks the hub for a path as one Reader.
func listenGet(h http.Handler, username, target string, headers ...string) *httptest.ResponseRecorder {
	request := testRequest(http.MethodGet, target, nil)
	if username != "" {
		request.Header.Set("X-authentik-username", username)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}

func listenCode(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("answer %d is not an error body: %q", response.Code, response.Body)
	}
	return body.Error
}

func readManifest(t *testing.T, h http.Handler, username, item string) listenManifest {
	t.Helper()
	response := listenGet(h, username, "/api/listen/"+item)
	if response.Code != http.StatusOK {
		t.Fatalf("manifest for %s as %s = %d %s", item, username, response.Code, response.Body)
	}
	var manifest listenManifest
	if err := json.Unmarshal(response.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestListenOffWithoutSecret(t *testing.T) {
	h := &Server{adminGroup: "authentik Admins"}
	response := listenGet(h, "Reader-One", "/api/listen")
	var status struct {
		Enabled      *bool
		Reader, CSRF string
	}
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil || response.Code != http.StatusOK {
		t.Fatalf("status = %d %s", response.Code, response.Body)
	}
	if status.Enabled == nil || *status.Enabled || status.Reader != "reader-one" ||
		status.CSRF != h.csrfToken(reader{Username: "Reader-One"}) {
		t.Errorf("status = %s", response.Body)
	}
	for _, path := range []string{"/api/listen/item-1", "/api/listen/item-1/stream"} {
		if got := listenGet(h, "reader-one", path); got.Code != http.StatusServiceUnavailable || listenCode(t, got) != "off" {
			t.Errorf("%s = %d %s", path, got.Code, got.Body)
		}
	}
	if got := listenGet(h, "", "/api/listen"); got.Code != http.StatusUnauthorized {
		t.Errorf("a request with no Reader = %d", got.Code)
	}
}

func TestOpenTurnsListenOnWithASecret(t *testing.T) {
	fake := newFakeABS(t)
	open := func(secret string, upstreams Upstreams) (*Server, error) {
		return Open(t.Context(), Options{DBPath: filepath.Join(t.TempDir(), "hub.db"), SecretKey: secret,
			ConfigPath: writeConfig(t, config{Services: []service{}}), Upstreams: upstreams})
	}
	abs := Upstreams{ABSURL: fake.URL, ABSToken: fakeAdminToken}
	if _, err := open("not a key", abs); err == nil {
		t.Fatal("the hub started with a secret that is not a key")
	}
	who := reader{Username: "reader-one"}
	var tokens []string
	for _, tc := range []struct {
		secret    string
		upstreams Upstreams
		want      bool
	}{{"", abs, false}, {testSecret(1), Upstreams{}, false}, {testSecret(1), abs, true}, {testSecret(1), abs, true}} {
		h, err := open(tc.secret, tc.upstreams)
		if err != nil {
			t.Fatal(err)
		}
		if h.ListenEnabled() != tc.want {
			t.Errorf("Listen on = %v, want %v", h.ListenEnabled(), tc.want)
		}
		tokens = append(tokens, h.csrfToken(who))
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// With a secret the Reader's token outlives a restart; without one it does not.
	if tokens[1] != tokens[2] || tokens[2] != tokens[3] || tokens[0] == tokens[1] {
		t.Error("the Reader's token did not follow the secret")
	}
}

func TestListenMakesOneKeyForEachReader(t *testing.T) {
	fake := newFakeABS(t)
	single := bytes.Repeat([]byte("audio"), 200)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", single)
	fake.addBook("item-3", "account-3", "audio/mp4", "aac", single)
	// A key left by an attempt that never finished.
	fake.keys["key-old"] = fakeKey{id: "key-old", name: "book-hoard:reader-one", account: "account-1", token: "fixture-old-token"}
	h := newListenServer(t, fake, config{IdentityMappings: map[string]map[string]string{absID: {"reader-alias": "reader-three"}}})

	// Several first requests at once make one key between them.
	var group sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		group.Go(func() { codes[i] = listenGet(h, "Reader-One", "/api/listen/item-1").Code })
	}
	group.Wait()
	for _, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("first requests answered %v", codes)
		}
	}
	if names := fake.keyNames(); fake.made() != 1 || len(names) != 1 || names[0] != "book-hoard:reader-one=account-1" {
		t.Fatalf("after the first requests: %d keys made, keys %v", fake.made(), names)
	}
	row, err := h.db.ReaderCredential(t.Context(), "reader-one", absID)
	if err != nil || row.Account != "account-1" || row.KeyID != "key-1" || bytes.Contains(row.Sealed, []byte("fixture")) {
		t.Fatalf("stored credential = %+v, error = %v", row, err)
	}
	if _, err := h.listen.vault.open(credentialAAD("reader-three", absID, "account-1"), row.Sealed); err == nil {
		t.Error("one Reader's sealed key opened as another's")
	}
	if client, err := h.listen.readerABS(t.Context(), reader{Username: "reader-one"}); err != nil || client == nil || fake.made() != 1 {
		t.Errorf("a kept key was not used: %v", err)
	}

	t.Run("a refused key is made again once", func(t *testing.T) {
		fake.mutex.Lock()
		delete(fake.keys, "key-1")
		fake.mutex.Unlock()
		if got := listenGet(h, "reader-one", "/api/listen/item-1"); got.Code != http.StatusOK {
			t.Fatalf("after the key was revoked: %d %s", got.Code, got.Body)
		}
		if names := fake.keyNames(); fake.made() != 2 || len(names) != 1 {
			t.Fatalf("%d keys made, keys %v", fake.made(), names)
		}
		// Audiobookshelf turning every key away is its fault, and costs one more key, not a loop.
		fake.mutex.Lock()
		fake.refuseKeys = true
		fake.mutex.Unlock()
		got := listenGet(h, "reader-one", "/api/listen/item-1")
		fake.mutex.Lock()
		fake.refuseKeys = false
		fake.mutex.Unlock()
		if got.Code != http.StatusBadGateway || listenCode(t, got) != "service" || fake.made() != 3 {
			t.Errorf("with every key refused: %d %s, %d keys made", got.Code, got.Body, fake.made())
		}
		if _, err := h.db.ReaderCredential(t.Context(), "reader-one", absID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("a refused key was kept: %v", err)
		}
		if names := fake.keyNames(); len(names) != 0 {
			t.Errorf("a refused key was left in Audiobookshelf: %v", names)
		}
		// The next request starts again from nothing.
		if got := listenGet(h, "reader-one", "/api/listen/item-1"); got.Code != http.StatusOK || fake.made() != 4 {
			t.Errorf("after the refusal: %d, %d keys made", got.Code, fake.made())
		}
	})

	t.Run("no account", func(t *testing.T) {
		got := listenGet(h, "reader-two", "/api/listen/item-1")
		if got.Code != http.StatusConflict || listenCode(t, got) != "no_account" {
			t.Errorf("a Reader with no account = %d %s", got.Code, got.Body)
		}
		if rows, err := h.db.ReaderCredentials(t.Context(), absID); err != nil || len(rows) != 1 {
			t.Errorf("credentials kept = %d, error = %v", len(rows), err)
		}
	})

	t.Run("an alias names the account", func(t *testing.T) {
		if got := listenGet(h, "reader-alias", "/api/listen/item-3"); got.Code != http.StatusOK {
			t.Fatalf("aliased Reader = %d %s", got.Code, got.Body)
		}
		row, err := h.db.ReaderCredential(t.Context(), "reader-alias", absID)
		if err != nil || row.Account != "account-3" {
			t.Errorf("aliased credential = %+v, error = %v", row, err)
		}
	})

	t.Run("a key for the wrong account is not kept", func(t *testing.T) {
		fake.mutex.Lock()
		fake.wrongMe = true
		before := len(fake.keys)
		fake.mutex.Unlock()
		got := listenGet(h, "reader-three", "/api/listen/item-3")
		fake.mutex.Lock()
		after := len(fake.keys)
		fake.wrongMe = false
		fake.mutex.Unlock()
		if got.Code != http.StatusBadGateway || before != after {
			t.Errorf("a mixed-up key: %d, keys %d then %d", got.Code, before, after)
		}
		if _, err := h.db.ReaderCredential(t.Context(), "reader-three", absID); err == nil {
			t.Error("a key for the wrong account was kept")
		}
	})
}

// setAccounts replaces the accounts Audiobookshelf lists.
func (f *fakeABS) setAccounts(accounts ...fakeAccount) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.accounts = accounts
}

func TestListenFollowsTheAccountMatch(t *testing.T) {
	fake := newFakeABS(t)
	single := bytes.Repeat([]byte("audio"), 200)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", single)
	fake.addBook("item-9", "account-9", "audio/mp4", "aac", single)
	h := newListenServer(t, fake, config{})
	var later atomic.Int64
	h.listen.now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	account := func() string {
		t.Helper()
		row, err := h.db.ReaderCredential(t.Context(), "reader-one", absID)
		if errors.Is(err, store.ErrNotFound) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return row.Account
	}
	if got := listenGet(h, "reader-one", "/api/listen/item-1"); got.Code != http.StatusOK || account() != "account-1" {
		t.Fatalf("first Listen = %d, key for %q", got.Code, account())
	}

	// The account is made again in Audiobookshelf: same name, another id.
	// The key the hub holds still works there, and acts as the old account.
	fake.setAccounts(fakeAccount{"account-9", "reader-one", "reader-one@example.org"})
	// The match is looked up again only now and then.
	users := fake.count("admin users")
	if got := listenGet(h, "reader-one", "/api/listen/item-1"); got.Code != http.StatusOK || fake.count("admin users") != users {
		t.Errorf("a request soon after = %d, accounts listed %d more times", got.Code, fake.count("admin users")-users)
	}
	later.Store(int64(listenMatchFor + time.Second))
	if got := listenGet(h, "reader-one", "/api/listen/item-9"); got.Code != http.StatusOK {
		t.Fatalf("after the account changed: %d %s", got.Code, got.Body)
	}
	if names := fake.keyNames(); account() != "account-9" || len(names) != 1 || names[0] != "book-hoard:reader-one=account-9" {
		t.Errorf("key kept for %q, keys in Audiobookshelf %v", account(), names)
	}
	if got := listenGet(h, "reader-one", "/api/listen/item-1"); got.Code != http.StatusNotFound {
		t.Errorf("the old account's Book = %d", got.Code)
	}
	if fake.count("account-1 item-9") != 0 {
		t.Error("the new account's Book was asked for as the old account")
	}

	// The Reader is matched to no account any more: the key goes, here and there.
	fake.setAccounts(fakeAccount{"account-3", "reader-three", "reader-three@example.org"})
	later.Store(int64(3 * listenMatchFor))
	got := listenGet(h, "reader-one", "/api/listen/item-9")
	if got.Code != http.StatusConflict || listenCode(t, got) != "no_account" {
		t.Errorf("with no account: %d %s", got.Code, got.Body)
	}
	if names := fake.keyNames(); account() != "" || len(names) != 0 {
		t.Errorf("key kept for %q, keys in Audiobookshelf %v", account(), names)
	}
}

func TestListenActsAsTheReader(t *testing.T) {
	fake := newFakeABS(t)
	single := bytes.Repeat([]byte("audio"), 200)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", single)
	fake.addBook("item-3", "account-3", "audio/mp4", "aac", single)
	h := newListenServer(t, fake, config{})

	for _, tc := range []struct {
		username, item string
		want           int
	}{
		{"reader-one", "item-1", http.StatusOK},
		{"reader-three", "item-3", http.StatusOK},
		// Audiobookshelf refuses a Book outside the Reader's own; the page is told it is not there.
		{"reader-one", "item-3", http.StatusNotFound},
		{"reader-three", "item-1", http.StatusNotFound},
		{"reader-one", "item-none", http.StatusNotFound},
	} {
		for _, path := range []string{"", "/stream"} {
			got := listenGet(h, tc.username, "/api/listen/"+tc.item+path)
			if got.Code != tc.want {
				t.Errorf("%s asking for %s%s = %d, want %d", tc.username, tc.item, path, got.Code, tc.want)
			}
			if tc.want == http.StatusNotFound && (listenCode(t, got) != "not_found" || bytes.Contains(got.Body.Bytes(), single[:20])) {
				t.Errorf("refused answer = %s", got.Body)
			}
		}
	}
	// Every call for a Book carried the key of the Reader who asked.
	if fake.count("account-1 item-") == 0 || fake.count("account-3 item-") == 0 || fake.count("admin item-") != 0 {
		t.Errorf("calls were not made as each Reader: %v", fake.requests())
	}
	if fake.count("account-1 item-3/file") != 0 || fake.count("account-3 item-1/file") != 0 {
		t.Error("a file was asked for after the Book was refused")
	}
	// What is not an item id never reaches Audiobookshelf.
	before := len(fake.requests())
	for _, path := range []string{"/api/listen/", "/api/listen/item.1", "/api/listen/item-1/", "/api/listen/item-1/other",
		"/api/listen/item-1/stream/more", "/api/listen/..%2Fusers", "/api/listen/item-1/progress"} {
		if got := listenGet(h, "reader-one", path); got.Code != http.StatusNotFound {
			t.Errorf("%s = %d", path, got.Code)
		}
	}
	if len(fake.requests()) != before {
		t.Error("a malformed path reached Audiobookshelf")
	}
}

func TestListenRefusesAGetFromAnotherSite(t *testing.T) {
	fake := newFakeABS(t)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", bytes.Repeat([]byte("audio"), 200))
	h := newListenServer(t, fake, config{})
	paths := []string{"/api/listen", "/api/listen/item-1", "/api/listen/item-1/stream"}
	// A page on another site can send a Reader's browser here; it must not
	// make a key or start a join by doing so.
	for _, path := range paths {
		got := listenGet(h, "reader-one", path, "Sec-Fetch-Site", "cross-site")
		if got.Code != http.StatusForbidden || listenCode(t, got) != "cross_site" {
			t.Errorf("%s from another site = %d %s", path, got.Code, got.Body)
		}
	}
	if fake.made() != 0 || len(fake.requests()) != 0 {
		t.Errorf("a refused request reached Audiobookshelf: %d keys, %v", fake.made(), fake.requests())
	}
	// The page itself, a sibling address, a typed address and a browser that sends no such header are let in.
	for _, site := range []string{"same-origin", "same-site", "none", ""} {
		for _, path := range paths {
			if got := listenGet(h, "reader-one", path, "Sec-Fetch-Site", site); got.Code != http.StatusOK {
				t.Errorf("%s with Sec-Fetch-Site %q = %d", path, site, got.Code)
			}
		}
	}
}

func TestListenManifest(t *testing.T) {
	fake := newFakeABS(t)
	single := bytes.Repeat([]byte("audio"), 200)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", single)
	h := newListenServer(t, fake, config{})
	h.listen.now = func() time.Time { return time.UnixMilli(1765000600123) }

	response := listenGet(h, "reader-one", "/api/listen/item-1")
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" ||
		response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("X-Content-Type-Options") != "nosniff" ||
		response.Header().Get("Referrer-Policy") != "no-referrer" || response.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("manifest answer = %d %v", response.Code, response.Header())
	}
	etag := streamETag([]adapters.ABSFile{{Ino: "901", Size: int64(len(single)), ModifiedMs: 1764000000000}})
	want := fmt.Sprintf(`{"item":"item-1","title":"Cinnamon Ash","author":"Wren Calloway","cover":"/covers/cabs:item-1",
		"duration":60,"chapters":[{"start":0,"end":60,"title":"One"},{"start":60,"end":60,"title":"Two"}],
		"position":0,"finished":false,"updated":0,"now":1765000600123,
		"stream":{"state":"ready","url":"/api/listen/item-1/stream?v=%s","size":1000,"type":"audio/mp4","etag":%q},
		"csrf":%q}`, etag, etag, h.csrfToken(reader{Username: "reader-one"}))
	var got, expected any
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != fmt.Sprint(expected) || len(etag) != 16 {
		t.Errorf("manifest = %s\nwant %s", response.Body, want)
	}

	// The Reader's own place comes from Audiobookshelf.
	fake.mutex.Lock()
	fake.progress["account-1 item-1"] = map[string]any{"currentTime": 24.5, "duration": 60, "progress": 0.41, "isFinished": true, "lastUpdate": 1765000000123}
	fake.mutex.Unlock()
	manifest := readManifest(t, h, "reader-one", "item-1")
	if manifest.Position != 24.5 || !manifest.Finished || manifest.Updated != 1765000000123 {
		t.Errorf("place = %v finished %v updated %d", manifest.Position, manifest.Finished, manifest.Updated)
	}

	// A Book that is not one audio file the player can take says why.
	fake.addBook("item-none", "account-1", "audio/mpeg", "mp3")
	fake.addBook("item-text", "account-1", "application/octet-stream", "", single)
	fake.addBook("item-parts", "account-1", "audio/mp4", "aac", single, single)
	for item, reason := range map[string]string{"item-none": "no_audio", "item-text": "format", "item-parts": "several_files"} {
		stream := readManifest(t, h, "reader-one", item).Stream
		if stream.State != streamUnsupported || stream.Reason != reason || stream.URL != "" {
			t.Errorf("%s stream = %+v", item, stream)
		}
		if got := listenGet(h, "reader-one", "/api/listen/"+item+"/stream"); got.Code != http.StatusNotFound {
			t.Errorf("%s stream route = %d", item, got.Code)
		}
	}
}

// listenPost sends a progress form the way the page does.
func listenPost(h *Server, username, item string, form url.Values, origin string) *httptest.ResponseRecorder {
	request := testRequest(http.MethodPost, "/api/listen/"+item+"/progress", strings.NewReader(form.Encode()))
	request.Header.Set("X-authentik-username", username)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=UTF-8")
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}

func TestListenProgressNewerWins(t *testing.T) {
	fake := newFakeABS(t)
	single := bytes.Repeat([]byte("audio"), 200)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", single)
	fake.addBook("item-3", "account-3", "audio/mp4", "aac", single)
	h := newListenServer(t, fake, config{})
	const now = int64(1765000600000)
	h.listen.now = func() time.Time { return time.UnixMilli(now) }
	who := reader{Username: "reader-one"}
	const origin = "http://example.com" // the host httptest gives a request
	form := func(position string, at int64, finished string) url.Values {
		return url.Values{"csrf": {h.csrfToken(who)}, "position": {position}, "duration": {"999"},
			"at": {fmt.Sprint(at)}, "finished": {finished}}
	}
	type answer struct {
		Applied  *bool
		Position float64
		Finished bool
		Updated  int64
	}
	post := func(t *testing.T, values url.Values) answer {
		t.Helper()
		response := listenPost(h, "reader-one", "item-1", values, origin)
		var body answer
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusOK || body.Applied == nil {
			t.Fatalf("progress answer = %d %s", response.Code, response.Body)
		}
		return body
	}

	t.Run("the form needs this origin and the Reader's token", func(t *testing.T) {
		good := form("12.5", now-1000, "0")
		if got := listenPost(h, "reader-one", "item-1", good, "https://elsewhere.example.org"); got.Code != http.StatusForbidden {
			t.Errorf("another origin = %d", got.Code)
		}
		if got := listenPost(h, "reader-one", "item-1", good, ""); got.Code != http.StatusForbidden {
			t.Errorf("no origin = %d", got.Code)
		}
		bad := form("12.5", now-1000, "0")
		bad.Set("csrf", h.csrfToken(reader{Username: "reader-three"}))
		if got := listenPost(h, "reader-one", "item-1", bad, origin); got.Code != http.StatusForbidden {
			t.Errorf("another Reader's token = %d", got.Code)
		}
		if len(fake.written()) != 0 {
			t.Error("a refused form wrote progress")
		}
	})

	t.Run("a Book never started takes the position", func(t *testing.T) {
		got := post(t, form("12.5", now-1000, "0"))
		if !*got.Applied || got.Position != 12.5 || got.Finished || got.Updated != now {
			t.Errorf("answer = %+v", got)
		}
		// The length is the one Audiobookshelf plays the Book at, not the page's.
		if len(fake.written()) != 1 || fmt.Sprint(fake.written()[0]["currentTime"], fake.written()[0]["duration"], fake.written()[0]["isFinished"]) != "12.5 60 <nil>" ||
			fmt.Sprintf("%.4f", fake.written()[0]["progress"]) != "0.2083" {
			t.Errorf("written progress = %v", fake.written())
		}
	})

	stamp := func(lastUpdate int64) {
		fake.mutex.Lock()
		fake.progress["account-1 item-1"]["lastUpdate"] = lastUpdate
		fake.mutex.Unlock()
	}
	aged := func(position string, at, age int64) url.Values {
		values := form(position, at, "0")
		values.Set("age", fmt.Sprint(age))
		return values
	}

	t.Run("a newer record in Audiobookshelf is kept", func(t *testing.T) {
		// The stand-in stamped the last write at its own clock; this position
		// was reached more than the tolerance before that, somewhere else.
		got := post(t, form("40", fake.now-progressTolerance.Milliseconds()-1, "0"))
		if *got.Applied || got.Position != 12.5 || got.Updated != fake.now || len(fake.written()) != 1 {
			t.Errorf("answer = %+v after %d writes", got, len(fake.written()))
		}
		// One reached within the tolerance of that moment, or later, replaces it.
		got = post(t, form("40", fake.now-progressTolerance.Milliseconds(), "1"))
		if !*got.Applied || got.Position != 40 || !got.Finished || len(fake.written()) != 2 || fake.written()[1]["isFinished"] != true {
			t.Errorf("answer = %+v after %d writes", got, len(fake.written()))
		}
	})

	t.Run("a device that says how long ago is not asked the time", func(t *testing.T) {
		stamp(now - 10000)
		// Recorded twenty seconds ago, whatever the device's clock says.
		for _, at := range []int64{1, now - 1000, now + 3600000} {
			if got := post(t, aged("20", at, 20000)); *got.Applied || got.Position != 40 || got.Updated != now-10000 {
				t.Errorf("at %d: answer = %+v", at, got)
			}
		}
		// Recorded a second ago, by a device whose clock is years behind.
		if got := post(t, aged("20", 1, 1000)); !*got.Applied || got.Position != 20 || len(fake.written()) != 3 {
			t.Errorf("answer = %+v after %d writes", got, len(fake.written()))
		}
		// With an age the device's own time is not needed at all.
		bare := aged("21", 1, 0)
		bare.Del("at")
		if got := post(t, bare); !*got.Applied || got.Position != 21 || len(fake.written()) != 4 {
			t.Errorf("with no time: answer = %+v after %d writes", got, len(fake.written()))
		}
		for _, age := range []string{"-1", "1.5", "soon", "9223372036854775808"} {
			values := form("22", now, "0")
			values.Set("age", age)
			if got := listenPost(h, "reader-one", "item-1", values, origin); got.Code != http.StatusBadRequest || listenCode(t, got) != "invalid" {
				t.Errorf("age %q = %d %s", age, got.Code, got.Body)
			}
		}
		if len(fake.written()) != 4 {
			t.Error("a refused age was written")
		}
	})

	t.Run("two saves in quick succession both land", func(t *testing.T) {
		// Audiobookshelf stamped the first save a moment after the device
		// recorded the second.
		stamp(now + 2000)
		if got := post(t, aged("30", now, 0)); !*got.Applied || got.Position != 30 || len(fake.written()) != 5 {
			t.Errorf("answer = %+v after %d writes", got, len(fake.written()))
		}
		// A later record of the same place is no disagreement.
		stamp(now + 60000)
		if got := post(t, aged("30.9", now, 0)); !*got.Applied || len(fake.written()) != 6 {
			t.Errorf("the same place: answer = %+v after %d writes", got, len(fake.written()))
		}
		stamp(now + 60000)
		if got := post(t, aged("35", now, 0)); *got.Applied || got.Position != 30.9 || len(fake.written()) != 6 {
			t.Errorf("another place: answer = %+v after %d writes", got, len(fake.written()))
		}
	})

	t.Run("a clock that runs ahead does not outrank later records", func(t *testing.T) {
		stamp(now + progressTolerance.Milliseconds() + 1)
		if got := post(t, form("50", now+3600000, "0")); *got.Applied {
			t.Errorf("a position from the future was written: %+v", got)
		}
		stamp(now)
		// A position past the end is held at the end.
		if got := post(t, form("75", now+3600000, "0")); !*got.Applied || got.Position != 60 || len(fake.written()) != 7 {
			t.Errorf("answer = %+v", got)
		}
	})

	t.Run("opening a finished Book does not start it again", func(t *testing.T) {
		fake.mutex.Lock()
		fake.progress["account-1 item-1"] = map[string]any{"currentTime": 60.0, "duration": 60.0, "progress": 1.0,
			"isFinished": true, "lastUpdate": now - 86400000}
		fake.mutex.Unlock()
		for _, position := range []string{"0", "0.9"} {
			for _, finished := range []string{"0", ""} {
				values := aged(position, now, 0)
				values.Set("finished", finished)
				if got := post(t, values); *got.Applied || !got.Finished || got.Position != 60 || got.Updated != now-86400000 {
					t.Errorf("position %s finished %q: answer = %+v", position, finished, got)
				}
			}
		}
		if len(fake.written()) != 7 {
			t.Fatalf("a finished Book was written to %d times", len(fake.written())-7)
		}
		// Listening on from a real place in it is still saved.
		if got := post(t, aged("30", now, 0)); !*got.Applied || got.Position != 30 || got.Finished || len(fake.written()) != 8 {
			t.Errorf("a place in a finished Book: answer = %+v after %d writes", got, len(fake.written()))
		}
	})

	t.Run("what is not a position is refused", func(t *testing.T) {
		writes := len(fake.written())
		for name, change := range map[string][2]string{
			"no position": {"position", ""}, "negative": {"position", "-1"}, "not a number": {"position", "NaN"},
			"no time": {"at", ""}, "zero time": {"at", "0"}, "odd flag": {"finished", "yes"}, "no length": {"duration", "x"},
		} {
			values := form("10", now, "0")
			values.Set(change[0], change[1])
			if got := listenPost(h, "reader-one", "item-1", values, origin); got.Code != http.StatusBadRequest || listenCode(t, got) != "invalid" {
				t.Errorf("%s = %d %s", name, got.Code, got.Body)
			}
		}
		if got := listenPost(h, "reader-one", "item-3", form("10", now, "0"), origin); got.Code != http.StatusNotFound {
			t.Errorf("another Reader's Book = %d", got.Code)
		}
		if got := listenPost(h, "reader-one", "item-1/stream", form("10", now, "0"), origin); got.Code != http.StatusNotFound {
			t.Errorf("a form sent to the stream = %d", got.Code)
		}
		if len(fake.written()) != writes {
			t.Error("a refused position was written")
		}
	})
}

func TestBookcaseNamesWhatThePlayerOpens(t *testing.T) {
	now := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	h := &Server{intervals: map[string]time.Duration{absID: time.Minute},
		poller: newTestPoller(&fakeClock{now: now}, map[string]poll.Snapshot{
			absID: {Data: adapters.Data{Readers: []adapters.Reader{{Username: "reader-one"}}}, UpdatedAt: now},
		})}
	one, two := reader{Username: "Reader-One"}, reader{Username: "reader-two"}
	if h.canListen(config{}, one) {
		t.Error("the player was offered with Listen off")
	}
	h.listen = &listenHub{}
	if !h.canListen(config{}, one) || h.canListen(config{}, two) || h.canListen(config{}, reader{}) {
		t.Error("the player is offered to the wrong Readers")
	}

	copies := []store.BookMatch{
		{Source: grimmoryID, ItemID: "12", Ebook: "owned"},
		{Source: absID, ItemID: "item-wanted", Audiobook: "wanted"},
		{Source: absID, ItemID: "item-1", Audiobook: "owned"},
		{Source: absID, ItemID: "item-2", Audiobook: "owned"},
	}
	audio := &readingCopy{dashboardItem: dashboardItem{Item: adapters.Item{Kind: "Audiobook"}}, Key: copyKey{absID, "item-9"}}
	ebook := &readingCopy{dashboardItem: dashboardItem{Item: adapters.Item{Kind: "Ebook"}}, Key: copyKey{absID, "item-9"}}
	elsewhere := &readingCopy{dashboardItem: dashboardItem{Item: adapters.Item{Kind: "Audiobook"}}, Key: copyKey{grimmoryID, "9"}}
	b := caseBuilder{play: true}
	if b.playItem(copies) != "item-1" || b.playItem(copies[:2]) != "" || b.playCopy(audio) != "item-9" ||
		b.playCopy(ebook) != "" || b.playCopy(elsewhere) != "" {
		t.Error("the player was pointed at the wrong copy")
	}
	b.play = false
	if b.playItem(copies) != "" || b.playCopy(audio) != "" {
		t.Error("a Reader who cannot Listen was given something to play")
	}
	if data, err := json.Marshal(caseBook{Play: "item-1"}); err != nil || !strings.Contains(string(data), `"play":"item-1"`) {
		t.Errorf("case Book = %s", data)
	}
	if data, _ := json.Marshal(caseBook{}); strings.Contains(string(data), "play") {
		t.Errorf("a Book with nothing to play = %s", data)
	}
}
