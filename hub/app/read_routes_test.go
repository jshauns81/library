package app

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// fakeGrimmory stands in for Grimmory as a Reader meets it: a sign-in, Books
// with the files of their EPUB, and each Reader's place. It refuses what the
// real Service refuses, a Book outside the Reader's libraries, and like the
// real one it takes a place for any Book at all.
type fakeGrimmory struct {
	*httptest.Server
	mutex    sync.Mutex
	logins   map[string]string // password by username
	sessions map[string]string // username by token
	books    map[string]fakeEbook
	places   map[string]string // the stored place, by username and record
	saved    []fakeSavedPlace
	asked    []string
	// down makes every route but the sign-in answer 500.
	down bool
}

type fakeEbook struct {
	title, kind string
	readers     []string
	files       map[string]string
	// info is what Grimmory says of the EPUB's files, when it is not fixtureReadInfo.
	info string
}

type fakeSavedPlace struct {
	as   string
	body map[string]any
}

// One synthetic Book, three chapters. The sizes its list states are round,
// so a place in it is easy to count: 1000, 3000 and 1000 of 5000.
const fixtureReadInfo = `{"spine":[{"href":"OEBPS/chapter-1.xhtml"},{"href":"OEBPS/chapter-2.xhtml"},{"href":"OEBPS/chapter 3.xhtml"}],
 "manifest":[{"href":"OEBPS/chapter-1.xhtml","mediaType":"application/xhtml+xml","size":1000},
  {"href":"OEBPS/chapter-2.xhtml","mediaType":"application/xhtml+xml","size":3000},
  {"href":"OEBPS/chapter 3.xhtml","mediaType":"application/xhtml+xml","size":1000},
  {"href":"OEBPS/nav.xhtml","mediaType":"application/xhtml+xml","size":300},
  {"href":"OEBPS/style.css","mediaType":"text/css","size":58},
  {"href":"OEBPS/images/plate.png","mediaType":"image/png","size":543},
  {"href":"OEBPS/images/drawing.svg","mediaType":"image/svg+xml","size":200},
  {"href":"OEBPS/fonts/face.woff2","mediaType":"font/woff2","size":900},
  {"href":"OEBPS/toc.ncx","mediaType":"application/x-dtbncx+xml","size":400},
  {"href":"OEBPS/big.xhtml","mediaType":"application/xhtml+xml","size":9437184}],
 "toc":{"label":"Table of Contents","href":null,"children":[{"label":"Part One","href":"OEBPS/chapter-1.xhtml","children":[{"label":"The lamp","href":"OEBPS/chapter-2.xhtml#lamp","children":null}]}]}}`

const fixtureChapter = `<?xml version="1.0" encoding="utf-8"?><!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" lang="en"><head><title>Chapter 1</title><link rel="stylesheet" type="text/css" href="style.css"/></head>
<body><h1>The Arrival</h1><img src="images/plate.png" alt="Four squares"/><p onclick="document.title='ran'">The lamp turns up <a href="chapter-2.xhtml#lamp">in the next chapter</a>,
and the notes are kept <a href="https://example.org/notes">outside this Book</a>.</p><script>document.title='ran'</script><p style="position:fixed">Fixed.</p></body></html>`

func fixtureEbook(readers ...string) fakeEbook {
	return fakeEbook{title: "The Understairs Atlas", kind: "EPUB", readers: readers, files: map[string]string{
		"OEBPS/chapter-1.xhtml":    fixtureChapter,
		"OEBPS/chapter-2.xhtml":    `<html><body><p id="lamp">Two</p></body></html>`,
		"OEBPS/chapter 3.xhtml":    `<html><body><p>Three</p></body></html>`,
		"OEBPS/nav.xhtml":          `<html><body><nav><a href="chapter-1.xhtml">One</a></nav></body></html>`,
		"OEBPS/style.css":          `@import "https://example.org/x.css";body{line-height:1.5;background:url(images/plate.png)}h1{background:url(https://example.org/y.png)}`,
		"OEBPS/images/plate.png":   "\x89PNG fixture",
		"OEBPS/images/drawing.svg": `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		"OEBPS/fonts/face.woff2":   "wOF2 fixture",
		"OEBPS/toc.ncx":            `<ncx/>`,
		"OEBPS/big.xhtml":          `<html><body><p>` + strings.Repeat("word ", (9<<20)/5) + `</p></body></html>`,
	}}
}

func newFakeGrimmory(t *testing.T) *fakeGrimmory {
	t.Helper()
	fake := &fakeGrimmory{
		logins:   map[string]string{"reader-one": "fixture-password-one", "reader-two": "fixture-password-two"},
		sessions: make(map[string]string), places: make(map[string]string),
		books: map[string]fakeEbook{
			"12": fixtureEbook("reader-one"),
			"13": {title: "Notes on a Paper Engine", kind: "PDF", readers: []string{"reader-one"}},
			// the household's record of a Book, and reader-one's own record of the same Book
			"15": fixtureEbook("reader-two"),
			"31": fixtureEbook("reader-one"),
		},
	}
	fake.Server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.Close)
	return fake
}

func (f *fakeGrimmory) serve(w http.ResponseWriter, r *http.Request) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/api/v1/auth/login" {
		var login map[string]string
		if json.Unmarshal(body, &login) != nil || login["password"] == "" || f.logins[login["username"]] != login["password"] {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		token := fmt.Sprintf("session-%d", len(f.sessions)+1)
		f.sessions[token] = login["username"]
		fmt.Fprintf(w, `{"accessToken":%q}`, token)
		return
	}
	who := f.sessions[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if who == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.asked = append(f.asked, who+" "+r.Method+" "+r.URL.Path)
	if f.down {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/v1/books/progress" {
		var saved map[string]any
		json.Unmarshal(body, &saved)
		f.saved = append(f.saved, fakeSavedPlace{who, saved})
		w.WriteHeader(http.StatusNoContent)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/")
	id := ""
	switch {
	case len(parts) >= 3 && parts[0] == "app" && parts[1] == "books":
		id = parts[2]
	case len(parts) >= 2:
		id = parts[1]
	}
	book, held := f.books[id]
	if !held {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	allowed := false
	for _, reader := range book.readers {
		allowed = allowed || reader == who
	}
	if !allowed {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"You are not authorized to access this book.","status":403}`)
		return
	}
	switch {
	case len(parts) == 2 && parts[0] == "books":
		fmt.Fprintf(w, `{"id":%s,"metadata":{"title":%q,"authors":["Juno Pellham"]},"primaryFile":{"bookType":%q}}`, id, book.title, book.kind)
	case len(parts) == 3 && parts[0] == "epub" && parts[2] == "info":
		if book.kind != "EPUB" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if book.info != "" {
			fmt.Fprint(w, book.info)
			return
		}
		fmt.Fprint(w, fixtureReadInfo)
	case len(parts) > 3 && parts[0] == "epub" && parts[2] == "file":
		file, ok := book.files[strings.Join(parts[3:], "/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		io.WriteString(w, file)
	case len(parts) == 4 && parts[0] == "app" && parts[3] == "progress":
		place := f.places[who+"/"+id]
		if place == "" {
			place = "{}"
		}
		fmt.Fprint(w, place)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// askedOf lists what Grimmory was asked after a mark, without the sign-ins.
func (f *fakeGrimmory) askedOf(mark int) []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return append([]string(nil), f.asked[mark:]...)
}

func (f *fakeGrimmory) hold(reader, record, place string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.places[reader+"/"+record] = place
}

// readNow is the hub's clock in these tests.
var readNow = time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)

func readStamp(ago time.Duration) string { return readNow.Add(-ago).Format(time.RFC3339) }

// newReadServer is a hub with Read on, a Grimmory to call and a sealed login
// for reader-one. It also answers the path of its database.
func newReadServer(t *testing.T) (*Server, *fakeGrimmory, string) {
	t.Helper()
	fake := newFakeGrimmory(t)
	dbPath := filepath.Join(t.TempDir(), "hub.db")
	db, err := store.Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	secret, err := newVault(testSecret(1))
	if err != nil {
		t.Fatal(err)
	}
	client, err := adapters.NewGrimmory(fake.URL, "hub", "fixture-hub-password", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h := &Server{db: db, adminGroup: familyAdminGroup, vault: secret, csrfKey: secret.csrf}
	h.startRead(Options{}, upstreamClients{grimmory: client}, poll.WallClock{})
	if h.read == nil {
		t.Fatal("Read did not start")
	}
	h.read.now = func() time.Time { return readNow }
	sealLogin(t, h, "reader-one", "fixture-password-one")
	return h, fake, dbPath
}

func sealLogin(t *testing.T, h *Server, reader, password string) {
	t.Helper()
	login, _ := json.Marshal(map[string]string{"username": reader, "password": password})
	if err := h.sealCredential(t.Context(), reader, grimmoryID, "7", "", login); err != nil {
		t.Fatal(err)
	}
}

func readError(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct{ Error string }
	if json.Unmarshal(response.Body.Bytes(), &body) != nil {
		return "(not JSON: " + response.Body.String() + ")"
	}
	return body.Error
}

func readGet(h *Server, reader, target string) *httptest.ResponseRecorder {
	return hubRequest(h, http.MethodGet, target, reader, false, nil)
}

const readVersionQuery = "?v="

// readVersion asks the hub which version of a Book it serves.
func readVersion(t *testing.T, h *Server, reader, id string) string {
	t.Helper()
	var manifest readerManifest
	response := readGet(h, reader, "/api/read/"+id)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &manifest) != nil || len(manifest.Version) != 16 {
		t.Fatalf("manifest of %s: %d %s", id, response.Code, response.Body.String())
	}
	return manifest.Version
}

func TestReadStartsOnlyWithAVaultAndAGrimmory(t *testing.T) {
	h := familyServer(t)
	h.startRead(Options{}, upstreamClients{}, poll.WallClock{})
	if h.read != nil {
		t.Error("Read is on with no Grimmory to open Books in")
	}
	client, _ := adapters.NewGrimmory("http://grimmory.example.org", "hub", "fixture-hub-password", time.Second)
	bare := &Server{db: h.db}
	bare.startRead(Options{}, upstreamClients{grimmory: client}, poll.WallClock{})
	if bare.read != nil {
		t.Error("Read is on with no secret to keep a login under")
	}
	// off: the page is told so, a Book answers that Read is off, and the bookcase names nothing to open
	var hello struct {
		Enabled, Account bool
		Reader, CSRF     string
	}
	response := readGet(h, "Reader-One", "/api/read")
	if json.Unmarshal(response.Body.Bytes(), &hello); response.Code != http.StatusOK || hello.Enabled || hello.Account || hello.Reader != "reader-one" || hello.CSRF == "" {
		t.Errorf("GET /api/read with Read off: %d %s", response.Code, response.Body.String())
	}
	if response := readGet(h, "reader-one", "/api/read/12"); response.Code != http.StatusServiceUnavailable || readError(t, response) != "off" {
		t.Errorf("a Book with Read off: %d %s", response.Code, response.Body.String())
	}
	b := caseBuilder{h: h}
	owned := []store.BookMatch{{Source: grimmoryID, ItemID: "12", Ebook: "owned"}}
	if open := b.openItem(owned); open != "" {
		t.Errorf("the bookcase names %q for a reader that is off", open)
	}
	if open := (&caseBuilder{}).openItem(owned); open != "" {
		t.Errorf("a bookcase with no hub names %q", open)
	}
	if response := readGet(&Server{}, "reader-one", "/api/read"); response.Code != http.StatusOK {
		t.Errorf("GET /api/read on a hub with nothing: %d", response.Code)
	}
}

func TestBookcaseNamesTheRecordToOpen(t *testing.T) {
	h, _, _ := newReadServer(t)
	b := caseBuilder{h: h, ctx: t.Context()}
	for _, test := range []struct {
		copies []store.BookMatch
		want   string
	}{
		{[]store.BookMatch{{Source: absID, ItemID: "item-1", Audiobook: "owned"}, {Source: grimmoryID, ItemID: "12", Ebook: "owned"}}, "12"},
		{[]store.BookMatch{{Source: grimmoryID, ItemID: "12", Ebook: "wanted"}}, ""},
		{[]store.BookMatch{{Source: absID, ItemID: "12", Ebook: "owned"}}, ""},
		{[]store.BookMatch{{Source: grimmoryID, ItemID: "twelve", Ebook: "owned"}}, ""},
		{nil, ""},
	} {
		if open := b.openItem(test.copies); open != test.want {
			t.Errorf("openItem(%+v) = %q, want %q", test.copies, open, test.want)
		}
	}
}

func TestReadHello(t *testing.T) {
	h, fake, _ := newReadServer(t)
	var hello struct {
		Enabled, Account bool
		Reader, CSRF     string
	}
	for reader, account := range map[string]bool{"reader-one": true, "reader-two": false} {
		response := readGet(h, reader, "/api/read")
		if err := json.Unmarshal(response.Body.Bytes(), &hello); err != nil || !hello.Enabled || hello.Account != account || hello.Reader != reader ||
			hello.CSRF != h.csrfToken(reader2(reader)) {
			t.Errorf("GET /api/read as %s: %d %s", reader, response.Code, response.Body.String())
		}
	}
	if asked := fake.askedOf(0); len(asked) != 0 {
		t.Errorf("saying hello asked Grimmory %v", asked)
	}
}

func reader2(name string) reader { return reader{Username: name} }

func TestReadManifest(t *testing.T) {
	h, fake, _ := newReadServer(t)
	fake.hold("reader-one", "12", `{"readStatus":"READING","lastReadTime":"`+readStamp(time.Hour)+`","epubProgress":{"cfi":"epubcfi(/6/4!/4/6)","href":"OEBPS/chapter-2.xhtml","percentage":50.0}}`)
	response := readGet(h, "reader-one", "/api/read/12")
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("manifest: %d %v %s", response.Code, response.Header(), response.Body.String())
	}
	var manifest readerManifest
	if err := json.Unmarshal(response.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	v := manifest.Version
	if len(v) != 16 || strings.Trim(v, "0123456789abcdef") != "" {
		t.Fatalf("version = %q", v)
	}
	file := func(name string) string { return "/api/read/12/file/OEBPS/" + name + readVersionQuery + v }
	want := readerManifest{Book: "12", Title: "The Understairs Atlas", Author: "Juno Pellham", Cover: "/covers/cgrimmory:12", Format: "epub", Version: v,
		Spine: []readFile{{"OEBPS/chapter-1.xhtml", 1000, file("chapter-1.xhtml")}, {"OEBPS/chapter-2.xhtml", 3000, file("chapter-2.xhtml")}, {"OEBPS/chapter 3.xhtml", 1000, file("chapter%203.xhtml")}},
		Toc:   []readContent{{"Part One", "OEBPS/chapter-1.xhtml", 0}, {"The lamp", "OEBPS/chapter-2.xhtml#lamp", 1}},
		// every other file the hub serves, for Save for offline: no drawing, no font, no list of contents for older readers
		Files: []readFile{{"", 300, file("nav.xhtml")}, {"", 58, file("style.css")}, {"", 543, file("images/plate.png")}, {"", 9437184, file("big.xhtml")}},
		// half way through the Book is a third of the way through its long second chapter
		Place: readPlace{Href: "OEBPS/chapter-2.xhtml", Fraction: 0.5, CFI: "epubcfi(/6/4!/4/6)", Percent: 50, Updated: readNow.Add(-time.Hour).UnixMilli()},
		Now:   readNow.UnixMilli(), CSRF: h.csrfToken(reader2("reader-one"))}
	if got, _ := json.Marshal(manifest); !bytes.Equal(got, mustJSON(want)) {
		t.Errorf("manifest:\n%s\nwant:\n%s", got, mustJSON(want))
	}
	// a Book never opened starts at its first page
	if fresh := readVersion(t, h, "reader-one", "31"); fresh != v {
		t.Errorf("the same files have versions %s and %s", v, fresh)
	}
	json.Unmarshal(readGet(h, "reader-one", "/api/read/31").Body.Bytes(), &manifest)
	if manifest.Place != (readPlace{Href: "OEBPS/chapter-1.xhtml"}) {
		t.Errorf("a Book never opened stands at %+v", manifest.Place)
	}
}

func mustJSON(value any) []byte {
	out, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return out
}

func TestReadManifestPlaces(t *testing.T) {
	h, fake, _ := newReadServer(t)
	old := readStamp(time.Hour)
	for name, test := range map[string]struct {
		held string
		want readPlace
	}{
		// an e-reader syncs a percentage and nothing else: 70% of 5000 is 3500, which is 2500 of the 3000 in chapter 2
		"a percentage alone": {`{"readStatus":"READING","koreaderProgress":{"percentage":70,"timestamp":"` + old + `"}}`,
			readPlace{Href: "OEBPS/chapter-2.xhtml", Fraction: 0.8333, Percent: 70}},
		"a percentage in the first chapter": {`{"koreaderProgress":{"percentage":10,"timestamp":"` + old + `"}}`,
			readPlace{Href: "OEBPS/chapter-1.xhtml", Fraction: 0.5, Percent: 10}},
		"the whole Book": {`{"readStatus":"READ","koreaderProgress":{"percentage":100,"timestamp":"` + old + `"}}`,
			readPlace{Href: "OEBPS/chapter 3.xhtml", Fraction: 1, Percent: 100, Finished: true}},
		// Grimmory's own reader names the chapter in the spot it keeps, and no chapter beside it
		"a spot and no chapter": {`{"epubProgress":{"cfi":"epubcfi(/6/6!/4/2/1:0)","href":null,"percentage":85,"updatedAt":"` + old + `"}}`,
			readPlace{Href: "OEBPS/chapter 3.xhtml", Fraction: 0.25, CFI: "epubcfi(/6/6!/4/2/1:0)", Percent: 85}},
		// a percentage counted another way does not place the Reader within the chapter the spot names
		"a spot and a percentage that disagree": {`{"epubProgress":{"cfi":"epubcfi(/6/4!/4/2/1:0)","href":null,"percentage":5,"updatedAt":"` + old + `"}}`,
			readPlace{Href: "OEBPS/chapter-2.xhtml", CFI: "epubcfi(/6/4!/4/2/1:0)", Percent: 5}},
		"a chapter the Book does not have": {`{"epubProgress":{"cfi":"epubcfi(/6/40!/4/2)","href":"OEBPS/gone.xhtml","percentage":30,"updatedAt":"` + old + `"}}`,
			readPlace{Href: "OEBPS/chapter-2.xhtml", Fraction: 0.1667, Percent: 30}},
		"a chapter named with a place in it": {`{"epubProgress":{"cfi":"","href":"OEBPS/chapter-2.xhtml#lamp","percentage":20,"updatedAt":"` + old + `"}}`,
			readPlace{Href: "OEBPS/chapter-2.xhtml", Percent: 20}},
	} {
		fake.hold("reader-one", "12", test.held)
		var manifest readerManifest
		response := readGet(h, "reader-one", "/api/read/12")
		if err := json.Unmarshal(response.Body.Bytes(), &manifest); err != nil {
			t.Fatalf("%s: %d %s", name, response.Code, response.Body.String())
		}
		test.want.Updated = readNow.Add(-time.Hour).UnixMilli()
		if manifest.Place != test.want {
			t.Errorf("%s: %+v, want %+v", name, manifest.Place, test.want)
		}
	}
}

func TestReadAnswersOnlyForTheReadersOwnBooks(t *testing.T) {
	h, fake, _ := newReadServer(t)
	sealLogin(t, h, "reader-two", "fixture-password-two")
	// Grimmory answers 403 for a Book outside the Reader's libraries: to the page, that Book is gone,
	// and it is told so in a word no other 404 carries
	for _, target := range []string{"/api/read/15", "/api/read/15/file/OEBPS/chapter-1.xhtml", "/api/read/999", "/api/read/999/file/OEBPS/chapter-1.xhtml"} {
		if response := readGet(h, "reader-one", target); response.Code != http.StatusNotFound || readError(t, response) != "gone" {
			t.Errorf("GET %s: %d %s", target, response.Code, response.Body.String())
		}
	}
	// a route that is not there says nothing about the Book
	for _, target := range []string{"/api/read/12/nothing", "/api/read/12/", "/api/read/not-a-record"} {
		if response := readGet(h, "reader-one", target); response.Code != http.StatusNotFound || readError(t, response) == "gone" {
			t.Errorf("GET %s: %d %s", target, response.Code, response.Body.String())
		}
	}
	mark := len(fake.askedOf(0))
	form := url.Values{"href": {"OEBPS/chapter-2.xhtml"}, "fraction": {"0.5"}, "percent": {"50"}, "age": {"0"}, "cfi": {""}}
	if response := hubRequest(h, http.MethodPost, "/api/read/15/progress", "reader-one", false, form); response.Code != http.StatusNotFound {
		t.Errorf("a place in another Reader's Book: %d %s", response.Code, response.Body.String())
	}
	// Grimmory itself would have taken that place, so the hub must not have sent it
	if len(fake.saved) != 0 {
		t.Errorf("a place was written for a Book the Reader cannot open: %+v", fake.saved)
	}
	for _, asked := range fake.askedOf(mark) {
		if !strings.HasPrefix(asked, "reader-one ") {
			t.Errorf("Grimmory was asked as someone else: %s", asked)
		}
	}
	// each Reader is answered through their own sign-in
	if response := readGet(h, "reader-two", "/api/read/15"); response.Code != http.StatusOK {
		t.Errorf("reader-two's own Book: %d %s", response.Code, response.Body.String())
	}
	if response := readGet(h, "reader-two", "/api/read/12"); response.Code != http.StatusNotFound {
		t.Errorf("reader-one's Book as reader-two: %d", response.Code)
	}
	if response := readGet(h, "reader-one", "/api/read/12"); response.Code != http.StatusOK {
		t.Errorf("reader-one's own Book: %d %s", response.Code, response.Body.String())
	}
	// a Reader with no sealed login, or one Grimmory no longer takes, keeps the link to Grimmory
	if response := readGet(h, "reader-three", "/api/read/12"); response.Code != http.StatusConflict || readError(t, response) != "no_account" {
		t.Errorf("a Reader with no login: %d %s", response.Code, response.Body.String())
	}
	sealLogin(t, h, "reader-two", "a-password-grimmory-refuses")
	if response := readGet(h, "reader-two", "/api/read/15"); response.Code != http.StatusConflict || readError(t, response) != "no_account" {
		t.Errorf("a login Grimmory refuses: %d %s", response.Code, response.Body.String())
	}
	if response := readGet(h, "", "/api/read/12"); response.Code == http.StatusOK {
		t.Errorf("a Book was answered to nobody: %d", response.Code)
	}
}

func TestReadOpensTheReadersOwnRecordOfASharedBook(t *testing.T) {
	h, fake, dbPath := newReadServer(t)
	// the bookcase names the household's record, 15, which reader-one cannot open
	if response := readGet(h, "reader-one", "/api/read/15"); response.Code != http.StatusNotFound {
		t.Fatalf("before the Book is Shared: %d", response.Code)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`INSERT INTO shares (id, reader, kind, format, book_id, given_by, reason, created_at) VALUES (1, 'reader-one', 'book', 'ebook', 7, 'admin-reader', 'admin', 1)`,
		`INSERT INTO share_items (share_id, source, item_id, reader_item, state, updated_at) VALUES (1, 'grimmory', '15', '31', 'applied', 1)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	mark := len(fake.askedOf(0))
	response := readGet(h, "reader-one", "/api/read/15")
	var manifest readerManifest
	if err := json.Unmarshal(response.Body.Bytes(), &manifest); err != nil || response.Code != http.StatusOK {
		t.Fatalf("a Shared Book: %d %s", response.Code, response.Body.String())
	}
	// the page goes on asking by the record the bookcase named
	if manifest.Book != "15" || !strings.HasPrefix(manifest.Spine[0].URL, "/api/read/15/file/") || manifest.Cover != "/covers/cgrimmory:15" {
		t.Errorf("the manifest names %s, %s, %s", manifest.Book, manifest.Spine[0].URL, manifest.Cover)
	}
	if response := readGet(h, "reader-one", manifest.Spine[0].URL); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "/api/read/15/file/OEBPS/chapter-2.xhtml") {
		t.Errorf("a chapter of a Shared Book: %d %s", response.Code, response.Body.String())
	}
	form := url.Values{"href": {"OEBPS/chapter-2.xhtml"}, "fraction": {"0.5"}, "percent": {"50"}, "age": {"0"}}
	if response := hubRequest(h, http.MethodPost, "/api/read/15/progress", "reader-one", false, form); response.Code != http.StatusOK {
		t.Errorf("a place in a Shared Book: %d %s", response.Code, response.Body.String())
	}
	// Grimmory was asked only for the Reader's own record, and the place is kept on it
	for _, asked := range fake.askedOf(mark) {
		if strings.Contains(asked, "/15") {
			t.Errorf("Grimmory was asked for the household's record: %s", asked)
		}
	}
	if len(fake.saved) != 1 || fake.saved[0].as != "reader-one" || fake.saved[0].body["bookId"] != float64(31) {
		t.Errorf("the place was saved as %+v", fake.saved)
	}
	// un-shared: the Book is not there again
	if _, err := db.Exec(`UPDATE shares SET ended_at = 2 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if response := readGet(h, "reader-one", "/api/read/15"); response.Code != http.StatusNotFound {
		t.Errorf("after the Book is taken away: %d", response.Code)
	}
}

func TestReadFiles(t *testing.T) {
	h, fake, _ := newReadServer(t)
	v := readVersion(t, h, "reader-one", "12")
	file := func(name string) string { return "/api/read/12/file/OEBPS/" + name + readVersionQuery + v }

	// a chapter is rewritten, sent as HTML and given a policy of its own in place of the page's
	chapter := readGet(h, "reader-one", file("chapter-1.xhtml"))
	if chapter.Code != http.StatusOK || chapter.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
		chapter.Header().Get("Content-Security-Policy") != chapterPolicy || chapter.Header().Get("X-Content-Type-Options") != "nosniff" ||
		chapter.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("chapter: %d %v", chapter.Code, chapter.Header())
	}
	page := chapter.Body.String()
	holdsToReadRoute(t, page)
	style, _ := assetURL("read-page.css")
	for _, want := range []string{
		`<img src="` + file("images/plate.png") + `" alt="Four squares">`,
		`<a href="` + file("chapter-2.xhtml") + `#lamp">in the next chapter</a>`,
		`<a>outside this Book</a>`,
		`<link rel="stylesheet" href="` + file("style.css") + `"><link rel="stylesheet" href="` + style + `"></head>`,
		`<p>Fixed.</p>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the chapter lacks %s:\n%s", want, page)
		}
	}
	for _, not := range []string{"script", "onclick", "ran", "style=", "example.org", "position"} {
		if strings.Contains(page, not) {
			t.Errorf("the chapter holds %q:\n%s", not, page)
		}
	}
	for _, part := range []string{"default-src 'none'", "frame-ancestors 'self'", "sandbox allow-same-origin", "form-action 'none'", "base-uri 'none'"} {
		if !strings.Contains(chapterPolicy, part) {
			t.Errorf("the chapter policy lacks %s", part)
		}
	}
	for _, never := range []string{"script-src", "allow-scripts", "unsafe", "connect-src", "frame-src", "allow-top-navigation", "allow-forms", "allow-popups", "*", "data:", "blob:"} {
		if strings.Contains(chapterPolicy, never) || strings.Contains(filePolicy, never) {
			t.Errorf("a policy for a Book's file allows %s", never)
		}
	}

	// a name with a space in it, and a chapter the reading order leaves out
	if response := readGet(h, "reader-one", file("chapter%203.xhtml")); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "<p>Three</p>") {
		t.Errorf("chapter 3: %d %s", response.Code, response.Body.String())
	}
	if response := readGet(h, "reader-one", file("nav.xhtml")); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `<a href="`+file("chapter-1.xhtml")+`">One</a>`) {
		t.Errorf("nav: %d %s", response.Code, response.Body.String())
	}

	// a stylesheet keeps its rules and loses everything that fetches from elsewhere
	sheet := readGet(h, "reader-one", file("style.css"))
	if sheet.Code != http.StatusOK || sheet.Header().Get("Content-Type") != "text/css; charset=utf-8" || sheet.Header().Get("Content-Security-Policy") != filePolicy {
		t.Fatalf("stylesheet: %d %v", sheet.Code, sheet.Header())
	}
	if css := sheet.Body.String(); strings.Contains(css, "@import") || strings.Contains(css, "example.org/y.png") ||
		!strings.Contains(css, `body{line-height:1.5;background:url("`+file("images/plate.png")+`")}h1{background:none}`) {
		t.Errorf("stylesheet: %s", css)
	}

	// an image is passed on as it is, under the type the Book's list gives it
	image := readGet(h, "reader-one", file("images/plate.png"))
	if image.Code != http.StatusOK || image.Header().Get("Content-Type") != "image/png" || image.Body.String() != "\x89PNG fixture" ||
		image.Header().Get("Content-Security-Policy") != filePolicy || image.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("image: %d %v", image.Code, image.Header())
	}

	// what the hub does not pass on at all, and what the Book does not list
	mark := len(fake.askedOf(0))
	for _, name := range []string{"images/drawing.svg", "fonts/face.woff2", "toc.ncx", "missing.xhtml", "", "chapter-1.xhtml/extra",
		"../OEBPS/chapter-1.xhtml", "..%2FOEBPS%2Fchapter-1.xhtml", "%2e%2e/%2e%2e/15/info", "./chapter-1.xhtml", "images//plate.png", "chapter-1.xhtml%00", "CHAPTER-1.XHTML"} {
		if response := readGet(h, "reader-one", file(name)); response.Code != http.StatusNotFound || readError(t, response) != "not_found" {
			t.Errorf("GET %s: %d %s", name, response.Code, response.Body.String())
		}
	}
	for _, target := range []string{"/api/read/12/file", "/api/read/12/file/", "/api/read/12/", "/api/read/12/info", "/api/read/12/../15", "/api/read/", "/api/read/twelve", "/api/read/12/progress", "/api/readers-not"} {
		if response := readGet(h, "reader-one", target); response.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d %s", target, response.Code, response.Body.String())
		}
	}
	for _, asked := range fake.askedOf(mark) {
		if strings.Contains(asked, "/file/") {
			t.Errorf("Grimmory was asked for a file the Book does not list or the hub does not serve: %s", asked)
		}
	}

	// a chapter over the limit is refused, not rewritten
	if response := readGet(h, "reader-one", file("big.xhtml")); response.Code != http.StatusBadGateway || readError(t, response) != "service" {
		t.Errorf("a 9 MiB chapter: %d %.80s", response.Code, response.Body.String())
	}

	// an address from an older look at the Book: its files have changed since
	stale := readGet(h, "reader-one", "/api/read/12/file/OEBPS/chapter-1.xhtml?v=0000000000000000")
	if stale.Code != http.StatusConflict || readError(t, stale) != "changed" || stale.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("an old version: %d %s", stale.Code, stale.Body.String())
	}
	// no version: answered, and not kept by the browser
	bare := readGet(h, "reader-one", "/api/read/12/file/OEBPS/chapter-1.xhtml")
	if bare.Code != http.StatusOK || bare.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("no version: %d %s", bare.Code, bare.Header().Get("Cache-Control"))
	}

	// a page on another site may not ask
	request := testRequest(http.MethodGet, file("chapter-1.xhtml"), nil)
	request.Header.Set("X-authentik-username", "reader-one")
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || readError(t, response) != "cross_site" {
		t.Errorf("a request from another site: %d %s", response.Code, response.Body.String())
	}
}

// holdsToReadRoute fails on a chapter that names any address but the hub's own.
func holdsToReadRoute(t *testing.T, page string) {
	t.Helper()
	for _, attr := range []string{`href="`, `src="`} {
		for rest := page; ; {
			at := strings.Index(rest, attr)
			if at < 0 {
				break
			}
			rest = rest[at+len(attr):]
			address := rest[:strings.IndexByte(rest, '"')]
			if !strings.HasPrefix(address, "/api/read/12/file/") && !strings.HasPrefix(address, "/assets/read-page.css?v=") && !strings.HasPrefix(address, "#") {
				t.Errorf("the chapter names %q", address)
			}
		}
	}
}

func TestReadFileOfAPDF(t *testing.T) {
	h, fake, _ := newReadServer(t)
	for _, target := range []string{"/api/read/13", "/api/read/13/file/OEBPS/chapter-1.xhtml"} {
		response := readGet(h, "reader-one", target)
		var body struct{ Error, Format string }
		if json.Unmarshal(response.Body.Bytes(), &body); response.Code != http.StatusUnsupportedMediaType || body.Error != "unsupported" || body.Format != "PDF" {
			t.Errorf("GET %s: %d %s", target, response.Code, response.Body.String())
		}
	}
	// Grimmory cannot unpack a PDF and answers 500 when asked: the hub asks what the Book is first
	for _, asked := range fake.askedOf(0) {
		if strings.Contains(asked, "/epub/") {
			t.Errorf("Grimmory was asked to unpack a PDF: %s", asked)
		}
	}
}

func TestReadWhenGrimmoryDoesNotAnswer(t *testing.T) {
	h, fake, _ := newReadServer(t)
	v := readVersion(t, h, "reader-one", "12")
	fake.mutex.Lock()
	fake.down = true
	fake.mutex.Unlock()
	for _, target := range []string{"/api/read/12", "/api/read/12/file/OEBPS/chapter-1.xhtml?v=" + v} {
		if response := readGet(h, "reader-one", target); response.Code != http.StatusBadGateway || readError(t, response) != "service" {
			t.Errorf("GET %s: %d %s", target, response.Code, response.Body.String())
		}
	}
	form := url.Values{"href": {"OEBPS/chapter-2.xhtml"}, "fraction": {"0.5"}, "percent": {"50"}, "age": {"0"}}
	if response := hubRequest(h, http.MethodPost, "/api/read/12/progress", "reader-one", false, form); response.Code != http.StatusBadGateway {
		t.Errorf("a place: %d %s", response.Code, response.Body.String())
	}
}

type readAnswer struct {
	Applied bool
	Place   readPlace
	Updated int64
}

func postPlace(t *testing.T, h *Server, form url.Values) (int, readAnswer) {
	t.Helper()
	response := hubRequest(h, http.MethodPost, "/api/read/12/progress", "reader-one", false, form)
	var answer readAnswer
	if response.Code == http.StatusOK {
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatalf("progress answered %s", response.Body.String())
		}
	}
	return response.Code, answer
}

func TestReadProgressTheNewerPlaceWins(t *testing.T) {
	h, fake, _ := newReadServer(t)
	now := readNow.UnixMilli()
	place := func(fraction, age string) url.Values {
		return url.Values{"href": {"OEBPS/chapter-2.xhtml"}, "fraction": {fraction}, "percent": {"1"}, "cfi": {"epubcfi(/6/4!/4/10)"}, "age": {age}}
	}
	heldAt := func(percent float64, ago time.Duration) {
		fake.hold("reader-one", "12", fmt.Sprintf(`{"readStatus":"READING","lastReadTime":%q,"epubProgress":{"cfi":"epubcfi(/6/6!/4/2)","href":"OEBPS/chapter 3.xhtml","percentage":%g}}`, readStamp(ago), percent))
	}

	// nothing held: the place is written to Grimmory as the Reader, counted by the hub (1000 + half of 3000, of 5000)
	code, answer := postPlace(t, h, place("0.5", "0"))
	want := readPlace{Href: "OEBPS/chapter-2.xhtml", Fraction: 0.5, CFI: "epubcfi(/6/4!/4/10)", Percent: 50, Updated: now}
	if code != http.StatusOK || !answer.Applied || answer.Place != want || answer.Updated != now {
		t.Fatalf("a first place: %d %+v", code, answer)
	}
	if len(fake.saved) != 1 || fake.saved[0].as != "reader-one" {
		t.Fatalf("saved %+v", fake.saved)
	}
	saved, _ := json.Marshal(fake.saved[0].body)
	if string(saved) != `{"bookId":12,"epubProgress":{"cfi":"epubcfi(/6/4!/4/10)","href":"OEBPS/chapter-2.xhtml","percentage":50}}` {
		t.Errorf("saved %s", saved)
	}

	// Grimmory took a different place an hour after the device recorded this one: Grimmory's stands and is sent back
	heldAt(90, time.Hour)
	code, answer = postPlace(t, h, place("0.5", fmt.Sprint((2*time.Hour).Milliseconds())))
	kept := readPlace{Href: "OEBPS/chapter 3.xhtml", Fraction: 0.5, CFI: "epubcfi(/6/6!/4/2)", Percent: 90, Updated: readNow.Add(-time.Hour).UnixMilli()}
	if code != http.StatusOK || answer.Applied || answer.Place != kept || answer.Updated != kept.Updated || len(fake.saved) != 1 {
		t.Errorf("an older place from the device: %d %+v, saved %d", code, answer, len(fake.saved))
	}

	// the device recorded its place after Grimmory took that one: the device's wins
	code, answer = postPlace(t, h, place("0.5", fmt.Sprint((30*time.Minute).Milliseconds())))
	if code != http.StatusOK || !answer.Applied || answer.Place.Percent != 50 || len(fake.saved) != 2 {
		t.Errorf("a newer place from the device: %d %+v, saved %d", code, answer, len(fake.saved))
	}

	// within five seconds of each other the device's stands: two clocks, and a save a moment before another
	heldAt(90, 3*time.Second)
	if code, answer = postPlace(t, h, place("0.5", "7000")); code != http.StatusOK || !answer.Applied || len(fake.saved) != 3 {
		t.Errorf("a place four seconds older than Grimmory's: %d %+v", code, answer)
	}
	heldAt(90, time.Second)
	if code, answer = postPlace(t, h, place("0.5", "7000")); code != http.StatusOK || answer.Applied || len(fake.saved) != 3 {
		t.Errorf("a place six seconds older than Grimmory's: %d %+v", code, answer)
	}

	// the same place, taken later: nothing to keep from Grimmory, so the device's is written
	heldAt(50.3, time.Minute)
	if code, answer = postPlace(t, h, place("0.5", "3600000")); code != http.StatusOK || !answer.Applied || len(fake.saved) != 4 {
		t.Errorf("the same place: %d %+v", code, answer)
	}

	// a device whose own clock is wrong still says how long ago, and the hub's clock orders the places
	if answer.Updated != now {
		t.Errorf("the place is stamped %d, not the hub's %d", answer.Updated, now)
	}

	// a place from an e-reader, later than the device's: kept, and turned into a chapter and a fraction
	fake.hold("reader-one", "12", `{"readStatus":"READING","koreaderProgress":{"percentage":70,"timestamp":"`+readStamp(time.Minute)+`"}}`)
	code, answer = postPlace(t, h, place("0.1", "3600000"))
	if code != http.StatusOK || answer.Applied || answer.Place.Href != "OEBPS/chapter-2.xhtml" || answer.Place.Fraction != 0.8333 || answer.Place.Percent != 70 || answer.Place.CFI != "" {
		t.Errorf("an e-reader's later place: %d %+v", code, answer)
	}
}

func TestReadProgressOfAFinishedBook(t *testing.T) {
	h, fake, _ := newReadServer(t)
	end := url.Values{"href": {"OEBPS/chapter 3.xhtml"}, "fraction": {"0.98"}, "percent": {"99.6"}, "age": {"0"}, "finished": {"1"}}
	code, answer := postPlace(t, h, end)
	if code != http.StatusOK || !answer.Applied || !answer.Place.Finished || answer.Place.Percent != 100 {
		t.Fatalf("finishing: %d %+v", code, answer)
	}
	if body := fake.saved[0].body; body["dateFinished"] != readNow.Format(time.RFC3339) || body["epubProgress"].(map[string]any)["percentage"] != float64(100) {
		t.Errorf("finishing saved %+v", body)
	}
	// a Read Book opened at its first page is not started again
	fake.hold("reader-one", "12", `{"readStatus":"READ","lastReadTime":"`+readStamp(24*time.Hour)+`","epubProgress":{"cfi":"","href":"OEBPS/chapter 3.xhtml","percentage":100}}`)
	first := url.Values{"href": {"OEBPS/chapter-1.xhtml"}, "fraction": {"0.01"}, "percent": {"0.2"}, "age": {"0"}, "finished": {"0"}}
	if code, answer = postPlace(t, h, first); code != http.StatusOK || answer.Applied || !answer.Place.Finished || len(fake.saved) != 1 {
		t.Errorf("the first page of a Read Book: %d %+v", code, answer)
	}
	// reading it again, further in, is a place like any other
	again := url.Values{"href": {"OEBPS/chapter-2.xhtml"}, "fraction": {"0.5"}, "percent": {"50"}, "age": {"0"}, "finished": {"0"}}
	if code, answer = postPlace(t, h, again); code != http.StatusOK || !answer.Applied || len(fake.saved) != 2 {
		t.Errorf("reading a Read Book again: %d %+v", code, answer)
	}
	if _, set := fake.saved[1].body["dateFinished"]; set {
		t.Error("a place in the middle of a Book says it was finished")
	}
}

func TestReadProgressRefusesWhatItCannotRead(t *testing.T) {
	h, fake, _ := newReadServer(t)
	good := func() url.Values {
		return url.Values{"href": {"OEBPS/chapter-2.xhtml"}, "fraction": {"0.5"}, "percent": {"50"}, "cfi": {"epubcfi(/6/4!/4/10)"}, "age": {"1000"}, "finished": {"0"}}
	}
	for field, values := range map[string][]string{
		"href":     {"", "OEBPS/missing.xhtml", "OEBPS/style.css", "OEBPS/nav.xhtml", "OEBPS/chapter-2.xhtml#lamp", "../chapter-2.xhtml", "https://example.org/"},
		"fraction": {"", "-0.1", "1.1", "NaN", "Inf", "half"},
		"percent":  {"", "-1", "100.1", "NaN"},
		"age":      {"", "-1", "soon", "1.5"},
		"cfi":      {"/6/4", "epubcfi()", "epubcfi(/6/4!/4/10) and more", "epubcfi(" + strings.Repeat("/2", 300) + ")", "epubcfi(/6/4 \n)"},
		"finished": {"2", "yes"},
	} {
		for _, value := range values {
			form := good()
			form.Set(field, value)
			if code, _ := postPlace(t, h, form); code != http.StatusBadRequest {
				t.Errorf("%s=%q: %d", field, value, code)
			}
		}
	}
	if len(fake.saved) != 0 {
		t.Errorf("a place that could not be read was saved: %+v", fake.saved)
	}
	if code, answer := postPlace(t, h, good()); code != http.StatusOK || !answer.Applied {
		t.Errorf("a good place: %d %+v", code, answer)
	}
	// a POST without the token, or from another origin, never reaches the route
	request := testRequest(http.MethodPost, "/api/read/12/progress", strings.NewReader(good().Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("X-authentik-username", "reader-one")
	request.Header.Set("Origin", "http://example.com")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || len(fake.saved) != 1 {
		t.Errorf("a place with no token: %d, saved %d", response.Code, len(fake.saved))
	}
	if response := hubRequest(h, http.MethodPost, "/api/read/12", "reader-one", false, good()); response.Code != http.StatusNotFound {
		t.Errorf("POST to the manifest: %d", response.Code)
	}
	if response := hubRequest(h, http.MethodPost, "/api/read", "reader-one", false, good()); response.Code != http.StatusNotFound {
		t.Errorf("POST to /api/read: %d", response.Code)
	}
}

func TestReadLooksAtABookAgain(t *testing.T) {
	h, fake, _ := newReadServer(t)
	v := readVersion(t, h, "reader-one", "12")
	chapter := "/api/read/12/file/OEBPS/chapter-1.xhtml?v=" + v
	mark := len(fake.askedOf(0))
	for range 3 {
		if response := readGet(h, "reader-one", chapter); response.Code != http.StatusOK {
			t.Fatalf("chapter: %d", response.Code)
		}
	}
	// the files of a Book are listed once for a chapter and its images, not once for each
	for _, asked := range fake.askedOf(mark) {
		if !strings.Contains(asked, "/file/") {
			t.Errorf("the hub looked at the Book again within moments: %s", asked)
		}
	}
	// the Book is taken away: its next file is refused at once, whatever the hub remembers
	fake.mutex.Lock()
	book := fake.books["12"]
	book.readers = nil
	fake.books["12"] = book
	fake.mutex.Unlock()
	if response := readGet(h, "reader-one", chapter); response.Code != http.StatusNotFound {
		t.Errorf("a chapter of a Book taken away: %d", response.Code)
	}
	if response := readGet(h, "reader-one", "/api/read/12"); response.Code != http.StatusNotFound {
		t.Errorf("the manifest of a Book taken away: %d", response.Code)
	}
	// after half a minute the hub looks again by itself
	fake.mutex.Lock()
	book.readers = []string{"reader-one"}
	fake.books["12"] = book
	fake.mutex.Unlock()
	readVersion(t, h, "reader-one", "12")
	mark = len(fake.askedOf(0))
	h.read.now = func() time.Time { return readNow.Add(readBookFor + time.Second) }
	if response := readGet(h, "reader-one", chapter); response.Code != http.StatusOK {
		t.Errorf("chapter: %d", response.Code)
	}
	if asked := strings.Join(fake.askedOf(mark), "\n"); !strings.Contains(asked, "/epub/12/info") {
		t.Errorf("after %v the hub did not look at the Book again:\n%s", readBookFor, asked)
	}
}

// A chapter the browser keeps is one it must ask the hub about before every
// use, so the hub's look at whose Book it is comes first each time.
func TestReadFilesAreAskedForAgainBeforeEachUse(t *testing.T) {
	h, fake, _ := newReadServer(t)
	v := readVersion(t, h, "reader-one", "12")
	ask := func(reader, target, tag string) *httptest.ResponseRecorder {
		request := testRequest(http.MethodGet, target, nil)
		request.Header.Set("X-authentik-username", reader)
		request.Header.Set("If-None-Match", tag)
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		return response
	}
	for _, name := range []string{"chapter-1.xhtml", "style.css", "images/plate.png"} {
		target := "/api/read/12/file/OEBPS/" + name + readVersionQuery + v
		first := readGet(h, "reader-one", target)
		cache, tag := first.Header().Get("Cache-Control"), first.Header().Get("ETag")
		if first.Code != http.StatusOK || cache != "private, no-cache" || len(tag) < 10 {
			t.Fatalf("%s: %d Cache-Control %q ETag %q", name, first.Code, cache, tag)
		}
		// the same Reader, the same file: not sent twice, and still under its policy
		if again := ask("reader-one", target, tag); again.Code != http.StatusNotModified || again.Body.Len() != 0 || again.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s asked for again: %d, %d bytes, %v", name, again.Code, again.Body.Len(), again.Header())
		}
		// the next Reader on the same browser holds the kept copy and its tag, and is not answered by it
		if other := ask("reader-three", target, tag); other.Code == http.StatusNotModified || other.Code == http.StatusOK {
			t.Errorf("%s was confirmed to another Reader: %d", name, other.Code)
		}
	}
	// taken away: the kept copy is not confirmed
	target := "/api/read/12/file/OEBPS/chapter-1.xhtml" + readVersionQuery + v
	tag := readGet(h, "reader-one", target).Header().Get("ETag")
	fake.mutex.Lock()
	book := fake.books["12"]
	book.readers = nil
	fake.books["12"] = book
	fake.mutex.Unlock()
	if response := ask("reader-one", target, tag); response.Code != http.StatusNotFound || readError(t, response) != "gone" {
		t.Errorf("a chapter of a Book taken away: %d %s", response.Code, response.Body.String())
	}
}

// An EPUB that names no chapter in its reading order cannot be opened here.
// The hub says so as it does of a PDF, and comes to no harm.
func TestReadOfAnEPUBWithNoChapters(t *testing.T) {
	h, fake, _ := newReadServer(t)
	empty := fixtureEbook("reader-one")
	empty.info = `{"spine":[],"manifest":[{"href":"OEBPS/style.css","mediaType":"text/css","size":58}],"toc":null}`
	fake.mutex.Lock()
	fake.books["40"] = empty
	fake.mutex.Unlock()
	fake.hold("reader-one", "40", `{"epubProgress":{"percentage":40}}`)
	for _, target := range []string{"/api/read/40", "/api/read/40/file/OEBPS/style.css"} {
		response := readGet(h, "reader-one", target)
		if response.Code != http.StatusUnsupportedMediaType || readError(t, response) != "unsupported" || !strings.Contains(response.Body.String(), `"format":"EPUB"`) {
			t.Errorf("GET %s: %d %s", target, response.Code, response.Body.String())
		}
	}
	form := url.Values{"href": {"OEBPS/chapter-1.xhtml"}, "fraction": {"0.5"}, "percent": {"50"}, "age": {"0"}}
	if response := hubRequest(h, http.MethodPost, "/api/read/40/progress", "reader-one", false, form); response.Code != http.StatusUnsupportedMediaType {
		t.Errorf("a place in a Book with no chapters: %d %s", response.Code, response.Body.String())
	}
	if len(fake.saved) != 0 {
		t.Errorf("a place was written: %+v", fake.saved)
	}
}

// readerWithLibrary gives a Reader a record at the hub and a Personal library
// holding the copies named. Record 15 is another Reader's Personal Book.
func readerWithLibrary(t *testing.T, h *Server, name, library string, copies ...string) {
	t.Helper()
	if err := h.db.SaveReaderRecord(t.Context(), store.ReaderRecord{Reader: name, State: store.ReaderReady, GrimmoryLibrary: library, AskedAt: readNow}); err != nil {
		t.Fatal(err)
	}
	held := []store.LibraryCopy{{Source: grimmoryID, ItemID: "15", Library: "somebody-else", Title: "Another Book"}}
	for _, id := range copies {
		held = append(held, store.LibraryCopy{Source: grimmoryID, ItemID: id, Library: library, Title: "A Book"})
	}
	if err := h.db.ReplaceLibraryCopies(t.Context(), grimmoryID, held, readNow); err != nil {
		t.Fatal(err)
	}
}

// The hub does not leave it to Grimmory to say whose Book a Book is. A Reader
// it has set up opens only what its own tables put on their bookcase, even
// when Grimmory would let them open more.
func TestReadOpensOnlyWhatTheHubPutsOnTheReadersBookcase(t *testing.T) {
	h, fake, dbPath := newReadServer(t)
	// Grimmory, wrongly, lets reader-one open everything
	fake.mutex.Lock()
	for id, book := range fake.books {
		book.readers = append(book.readers, "reader-one")
		fake.books[id] = book
	}
	fake.mutex.Unlock()
	readerWithLibrary(t, h, "reader-one", "personal-one", "12")
	v := readVersion(t, h, "reader-one", "12")
	mark := len(fake.askedOf(0))
	form := url.Values{"href": {"OEBPS/chapter-2.xhtml"}, "fraction": {"0.5"}, "percent": {"50"}, "age": {"0"}}
	for _, target := range []string{"/api/read/15", "/api/read/15/file/OEBPS/chapter-1.xhtml" + readVersionQuery + v, "/api/read/31"} {
		if response := readGet(h, "reader-one", target); response.Code != http.StatusNotFound || readError(t, response) != "gone" {
			t.Errorf("GET %s: %d %s", target, response.Code, response.Body.String())
		}
	}
	if response := hubRequest(h, http.MethodPost, "/api/read/15/progress", "reader-one", false, form); response.Code != http.StatusNotFound {
		t.Errorf("a place in a Book that is not theirs: %d %s", response.Code, response.Body.String())
	}
	// the hub refused by itself: Grimmory was asked nothing about those Books
	if asked := fake.askedOf(mark); len(asked) != 0 || len(fake.saved) != 0 {
		t.Errorf("Grimmory was asked %v and a place saved %+v", asked, fake.saved)
	}

	// Shared with them: the household's record opens, as their own second record
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`INSERT INTO shares (id, reader, kind, format, book_id, given_by, reason, created_at) VALUES (1, 'reader-one', 'book', 'ebook', 7, 'admin-reader', 'admin', 1)`,
		`INSERT INTO share_items (share_id, source, item_id, reader_item, state, updated_at) VALUES (1, 'grimmory', '15', '31', 'applied', 1)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if response := readGet(h, "reader-one", "/api/read/15"); response.Code != http.StatusOK {
		t.Errorf("a Book Shared with the Reader: %d %s", response.Code, response.Body.String())
	}
	if _, err := db.Exec(`UPDATE shares SET ended_at = 2 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if response := readGet(h, "reader-one", "/api/read/15"); response.Code != http.StatusNotFound || readError(t, response) != "gone" {
		t.Errorf("after the share ended: %d %s", response.Code, response.Body.String())
	}

	// an Admin is not held to a bookcase, whatever record the hub keeps of them
	if response := hubRequest(h, http.MethodGet, "/api/read/15", "reader-one", true, nil); response.Code != http.StatusOK {
		t.Errorf("an Admin: %d %s", response.Code, response.Body.String())
	}
	// a Reader who has asked to join and is not yet set up opens nothing
	sealLogin(t, h, "reader-two", "fixture-password-two")
	if err := h.db.SaveReaderRecord(t.Context(), store.ReaderRecord{Reader: "reader-two", State: store.ReaderAsked, AskedAt: readNow}); err != nil {
		t.Fatal(err)
	}
	if response := readGet(h, "reader-two", "/api/read/15"); response.Code != http.StatusNotFound {
		t.Errorf("a Reader not yet set up: %d %s", response.Code, response.Body.String())
	}
}

// For a Reader the hub has set up, only the hub's own tables say a Book is
// gone, the word on which the page drops a Saved copy. When the hub puts the
// Book on their bookcase and Grimmory refuses it or does not find it, the two
// are out of step for a moment, and the Reader is told to try again.
func TestReadDoesNotCallABookGoneOnGrimmorysWordForAReaderTheHubSetUp(t *testing.T) {
	h, fake, _ := newReadServer(t)
	readerWithLibrary(t, h, "reader-one", "personal-one", "12")
	v := readVersion(t, h, "reader-one", "12")
	form := url.Values{"href": {"OEBPS/chapter-2.xhtml"}, "fraction": {"0.5"}, "percent": {"50"}, "age": {"0"}}
	check := func(when string, admin bool, code int, word string) {
		t.Helper()
		for _, target := range []string{"/api/read/12", "/api/read/12/file/OEBPS/chapter-1.xhtml" + readVersionQuery + v} {
			if response := hubRequest(h, http.MethodGet, target, "reader-one", admin, nil); response.Code != code || readError(t, response) != word {
				t.Errorf("%s, GET %s: %d %s", when, target, response.Code, response.Body.String())
			}
		}
		if response := hubRequest(h, http.MethodPost, "/api/read/12/progress", "reader-one", admin, form); response.Code != code || readError(t, response) != word {
			t.Errorf("%s, a place: %d %s", when, response.Code, response.Body.String())
		}
	}
	// Grimmory refuses the Book (403)
	fake.mutex.Lock()
	book := fake.books["12"]
	book.readers = nil
	fake.books["12"] = book
	fake.mutex.Unlock()
	check("refused by Grimmory", false, http.StatusBadGateway, "service")
	// an Admin is answered as before, whatever record the hub keeps of them
	check("refused by Grimmory, as an Admin", true, http.StatusNotFound, "gone")
	// Grimmory does not find the Book (404)
	fake.mutex.Lock()
	delete(fake.books, "12")
	fake.mutex.Unlock()
	check("not found by Grimmory", false, http.StatusBadGateway, "service")
	if len(fake.saved) != 0 {
		t.Errorf("a place was written: %+v", fake.saved)
	}
	// the hub's own word is still "gone"
	if response := readGet(h, "reader-one", "/api/read/15"); response.Code != http.StatusNotFound || readError(t, response) != "gone" {
		t.Errorf("a Book the hub does not put on the bookcase: %d %s", response.Code, response.Body.String())
	}
}

// A cover asked for by the id of a copy is a cover of that Reader's copy. A
// Reader the hub has set up gets no cover of another Reader's Personal Book
// by guessing its id; an Admin and a Reader the hub never set up get what
// they always did.
func TestCoverOfACopyIsOnlyForAReaderWhoHoldsIt(t *testing.T) {
	h, services := coverFixture(t)
	// the fixture is a hub from before Readers had records: it is given the table they are kept in
	h.db = h.series.db
	services.grimmory = testPNG(t, 400, 600)
	h.series.owned.note(grimmoryID, []adapters.CatalogBook{{ID: "7", Title: "Kidnapped", Authors: []string{"Robert Louis Stevenson"}, Ebook: "owned"}})
	h.shelf.show("cgrimmory:7", "Kidnapped", "Robert Louis Stevenson")
	get := func(reader string, admin bool) *httptest.ResponseRecorder {
		return caseRequest(t, h, http.MethodGet, "/covers/cgrimmory:7", reader, admin, nil)
	}
	// record 7 is in reader-one's Personal library; reader-two has a library of their own without it
	for name, library := range map[string]string{"reader-one": "personal-one", "reader-two": "personal-two"} {
		if err := h.db.SaveReaderRecord(t.Context(), store.ReaderRecord{Reader: name, State: store.ReaderReady, GrimmoryLibrary: library, AskedAt: readNow}); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.db.ReplaceLibraryCopies(t.Context(), grimmoryID, []store.LibraryCopy{{Source: grimmoryID, ItemID: "7", Library: "personal-one"}}, readNow); err != nil {
		t.Fatal(err)
	}
	if res := get("reader-two", false); res.Code != http.StatusNotFound || res.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("the cover of another Reader's Personal Book: %d %q", res.Code, res.Header().Get("Cache-Control"))
	}
	if asked := services.asked; len(asked) != 0 {
		t.Errorf("a cover that is not the Reader's was looked for: %v", asked)
	}
	if res := get("reader-one", false); res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), services.grimmory) {
		t.Errorf("the cover of the Reader's own copy: %d", res.Code)
	}
	// kept beside the database now, and still not handed to a Reader who does not hold the copy
	if res := get("reader-two", false); res.Code != http.StatusNotFound {
		t.Errorf("a kept cover of another Reader's Personal Book: %d", res.Code)
	}
	if res := get("reader-two", true); res.Code != http.StatusOK {
		t.Errorf("an Admin: %d", res.Code)
	}
	if res := get("reader-three", false); res.Code != http.StatusOK {
		t.Errorf("a Reader the hub never set up: %d", res.Code)
	}
	// a cover asked for by its Book names nobody's copy
	if res := caseRequest(t, h, http.MethodGet, "/covers/h101", "reader-two", false, nil); res.Code != http.StatusOK {
		t.Errorf("the cover of a Book: %d", res.Code)
	}
}
