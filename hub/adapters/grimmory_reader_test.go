package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGrimmoryReader stands in for the routes Grimmory answers a Reader on.
// Book 12 is the Reader's EPUB, 13 their PDF and 15 a Book in a library that
// is not theirs. Its session is counted so a test can end it.
type fakeGrimmoryReader struct {
	*httptest.Server
	mutex    sync.Mutex
	logins   int
	requests []string
	accepts  map[string]string
	saved    string
	progress string
}

const fixtureEPUB = `{"containerPath":"OEBPS/content.opf","rootPath":"OEBPS/",
 "spine":[{"idref":"c1","href":"OEBPS/chapter-1.xhtml","mediaType":"application/xhtml+xml","linear":true},{"idref":"c2","href":"OEBPS/chapter 2.xhtml","mediaType":"application/xhtml+xml","linear":true}],
 "manifest":[{"id":"c1","href":"OEBPS/chapter-1.xhtml","mediaType":"application/xhtml+xml","properties":["scripted"],"size":5464},
  {"id":"c2","href":"OEBPS/chapter 2.xhtml","mediaType":"application/xhtml+xml","properties":null,"size":4932},
  {"id":"plate","href":"OEBPS/images/plate.png","mediaType":"image/png","properties":null,"size":543},
  {"id":"css","href":"OEBPS/style.css","mediaType":"Text/CSS","properties":null,"size":58}],
 "toc":{"label":"Table of Contents","href":null,"children":[
  {"label":"Part One","href":"OEBPS/chapter-1.xhtml","children":[
   {"label":"Chapter 1","href":"OEBPS/chapter-1.xhtml","children":null},
   {"label":" Chapter 2 ","href":"OEBPS/chapter 2.xhtml","children":[{"label":"The lamp","href":"OEBPS/chapter 2.xhtml#lamp","children":null}]}]},
  {"label":"Elsewhere","href":"https://example.org/outside","children":null},
  {"label":"","href":"OEBPS/chapter-1.xhtml","children":null},
  {"label":"No address","href":null,"children":null}]},
 "metadata":{"title":"The Understairs Atlas"},"coverPath":"OEBPS/cover.jpg"}`

func newFakeGrimmoryReader(t *testing.T) (*fakeGrimmoryReader, *Grimmory) {
	t.Helper()
	fake := &fakeGrimmoryReader{accepts: make(map[string]string), progress: `{}`}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mutex.Lock()
		defer fake.mutex.Unlock()
		body, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.EscapedPath()
		if route == "POST /api/v1/auth/login" {
			var login map[string]string
			if json.Unmarshal(body, &login) != nil || login["username"] != "reader-one" || login["password"] != "fixture-password" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fake.logins++
			fmt.Fprintf(w, `{"accessToken":"reader-session-%d","refreshToken":"unused"}`, fake.logins)
			return
		}
		if r.Header.Get("Authorization") != fmt.Sprintf("Bearer reader-session-%d", fake.logins) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fake.requests = append(fake.requests, route)
		fake.accepts[route] = r.Header.Get("Accept")
		switch {
		case strings.Contains(route, "/15"):
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"You are not authorized to access this book.","status":403}`)
		case route == "GET /api/v1/books/12":
			fmt.Fprint(w, `{"id":12,"title":"file name","metadata":{"title":"The Understairs Atlas","authors":["Juno Pellham","Mira Dunmore"]},"primaryFile":{"bookType":"epub"}}`)
		case route == "GET /api/v1/books/13":
			fmt.Fprint(w, `{"id":13,"title":"Notes on a Paper Engine","metadata":{},"primaryFile":{"bookType":"PDF"}}`)
		case route == "GET /api/v1/epub/12/info":
			fmt.Fprint(w, fixtureEPUB)
		case route == "GET /api/v1/epub/13/info":
			w.WriteHeader(http.StatusInternalServerError)
		case route == "GET /api/v1/epub/12/file/OEBPS/chapter%202.xhtml":
			w.Header().Set("Content-Type", "application/xhtml+xml")
			fmt.Fprint(w, `<html><body><p>Two</p></body></html>`)
		case route == "GET /api/v1/app/books/12/progress":
			fmt.Fprint(w, fake.progress)
		case route == "POST /api/v1/books/progress":
			fake.saved = string(body)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fake.Close)
	grimmory, err := NewGrimmory(fake.URL, "hub", "hub-password", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return fake, grimmory
}

func TestGrimmoryReaderSignsInAsTheReaderAndAgainWhenTheSessionEnds(t *testing.T) {
	fake, grimmory := newFakeGrimmoryReader(t)
	reader := grimmory.AsReader("reader-one", "fixture-password")
	if reader.base != grimmory.base {
		t.Fatal("a Reader's client does not call the same Grimmory")
	}
	book, err := reader.Book(t.Context(), "12")
	if err != nil || book != (GrimmoryBook{ID: "12", Title: "The Understairs Atlas", Author: "Juno Pellham, Mira Dunmore", Type: "EPUB"}) {
		t.Fatalf("book = %+v, %v", book, err)
	}
	if _, err := reader.Book(t.Context(), "12"); err != nil || fake.logins != 1 {
		t.Fatalf("a second call signed in again: %d sign-ins, %v", fake.logins, err)
	}
	// Grimmory forgets the session, as it does when it restarts
	fake.mutex.Lock()
	fake.logins++
	fake.mutex.Unlock()
	if pdf, err := reader.Book(t.Context(), "13"); err != nil || pdf.Type != "PDF" || pdf.Title != "Notes on a Paper Engine" || fake.logins != 3 {
		t.Fatalf("after the session ended: %+v, %v, %d sign-ins", pdf, err, fake.logins)
	}
}

func TestGrimmoryReaderWithALoginGrimmoryRefuses(t *testing.T) {
	_, grimmory := newFakeGrimmoryReader(t)
	for _, reader := range []*GrimmoryReader{grimmory.AsReader("reader-one", "another-password"), grimmory.AsReader("", "")} {
		_, err := reader.Book(t.Context(), "12")
		if failure, ok := err.(Failure); !ok || failure.Code != BadCredentials {
			t.Errorf("a refused login answers %v", err)
		}
	}
}

func TestGrimmoryReaderPassesOnWhatGrimmoryRefuses(t *testing.T) {
	fake, grimmory := newFakeGrimmoryReader(t)
	reader := grimmory.AsReader("reader-one", "fixture-password")
	if _, err := reader.Book(t.Context(), "15"); !statusIs(err, http.StatusForbidden) {
		t.Errorf("another Reader's Book: %v", err)
	}
	if _, err := reader.EPUB(t.Context(), "15"); !statusIs(err, http.StatusForbidden) {
		t.Errorf("another Reader's EPUB: %v", err)
	}
	if _, err := reader.Progress(t.Context(), "15"); !statusIs(err, http.StatusForbidden) {
		t.Errorf("another Reader's place: %v", err)
	}
	if _, err := reader.EPUB(t.Context(), "13"); !statusIs(err, http.StatusInternalServerError) {
		t.Errorf("a PDF's EPUB: %v", err)
	}
	before := len(fake.requests)
	for _, id := range []string{"", "12/../15", "abc", "-1", "1.5", strings.Repeat("9", 13)} {
		if _, err := reader.Book(t.Context(), id); !statusIs(err, http.StatusNotFound) {
			t.Errorf("Book(%q): %v", id, err)
		}
		if _, err := reader.File(t.Context(), id, "OEBPS/chapter-1.xhtml"); !statusIs(err, http.StatusNotFound) {
			t.Errorf("File(%q): %v", id, err)
		}
	}
	for _, href := range []string{"", "/etc/passwd", "../15/info", "OEBPS/../../15/info", "OEBPS//x", "OEBPS/./x", `OEBPS\x`, "OEBPS/x?y=1", "OEBPS/x#y", "OEBPS/\x00x", strings.Repeat("a", 1025)} {
		if _, err := reader.File(t.Context(), "12", href); !statusIs(err, http.StatusNotFound) {
			t.Errorf("File(%q): %v", href, err)
		}
	}
	if len(fake.requests) != before {
		t.Errorf("Grimmory was asked for what could not be there: %v", fake.requests[before:])
	}
}

func TestGrimmoryReaderEPUB(t *testing.T) {
	fake, grimmory := newFakeGrimmoryReader(t)
	reader := grimmory.AsReader("reader-one", "fixture-password")
	epub, err := reader.EPUB(t.Context(), "12")
	if err != nil {
		t.Fatal(err)
	}
	want := GrimmoryEPUB{
		Spine: []string{"OEBPS/chapter-1.xhtml", "OEBPS/chapter 2.xhtml"},
		Files: []EPUBFile{{"OEBPS/chapter-1.xhtml", "application/xhtml+xml", 5464}, {"OEBPS/chapter 2.xhtml", "application/xhtml+xml", 4932},
			{"OEBPS/images/plate.png", "image/png", 543}, {"OEBPS/style.css", "text/css", 58}},
		// the root, an address outside the Book, a line with no words and a line with no address are left out
		Contents: []EPUBEntry{{"Part One", "OEBPS/chapter-1.xhtml", 0}, {"Chapter 1", "OEBPS/chapter-1.xhtml", 1},
			{"Chapter 2", "OEBPS/chapter 2.xhtml", 1}, {"The lamp", "OEBPS/chapter 2.xhtml#lamp", 2}},
	}
	if !reflect.DeepEqual(epub, want) {
		t.Errorf("epub = %+v", epub)
	}
	file, err := reader.File(t.Context(), "12", "OEBPS/chapter 2.xhtml")
	if err != nil || string(file) != `<html><body><p>Two</p></body></html>` {
		t.Errorf("file = %q, %v", file, err)
	}
	// Grimmory answers a file with its own type, which a client that asks for JSON alone would refuse
	if accept := fake.accepts["GET /api/v1/epub/12/file/OEBPS/chapter%202.xhtml"]; accept != "*/*" {
		t.Errorf("a file was asked for with Accept: %s", accept)
	}
}

func TestGrimmoryReaderRefusesAnEPUBThatMakesNoSense(t *testing.T) {
	for name, info := range map[string]string{
		"no files":               `{"spine":[],"manifest":[]}`,
		"a chapter not listed":   `{"spine":[{"href":"b.xhtml"}],"manifest":[{"href":"a.xhtml","size":1}]}`,
		"a file outside":         `{"spine":[{"href":"a.xhtml"}],"manifest":[{"href":"a.xhtml","size":1},{"href":"../other.epub","size":1}]}`,
		"a file with an address": `{"spine":[{"href":"a.xhtml"}],"manifest":[{"href":"a.xhtml","size":1},{"href":"https://example.org/x.png","size":1},{"href":"/etc/passwd","size":1}]}`,
		"a file listed twice":    `{"spine":[{"href":"a.xhtml"}],"manifest":[{"href":"a.xhtml","size":1},{"href":"a.xhtml","size":2}]}`,
		"a size below nothing":   `{"spine":[{"href":"a.xhtml"}],"manifest":[{"href":"a.xhtml","size":-1}]}`,
		"not an answer":          `[]`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/auth/login" {
				fmt.Fprint(w, `{"accessToken":"session"}`)
				return
			}
			fmt.Fprint(w, info)
		}))
		grimmory, _ := NewGrimmory(server.URL, "hub", "hub-password", time.Second)
		if epub, err := grimmory.AsReader("reader-one", "fixture-password").EPUB(t.Context(), "12"); err == nil {
			t.Errorf("%s: taken as %+v", name, epub)
		}
		server.Close()
	}
}

// An EPUB with files and no reading order is passed on as it is: it is a Book
// with nothing to open, which the hub says in its own words.
func TestGrimmoryReaderTakesAnEPUBWithNoChapters(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			fmt.Fprint(w, `{"accessToken":"session"}`)
			return
		}
		fmt.Fprint(w, `{"spine":[],"manifest":[{"href":"a.xhtml","mediaType":"application/xhtml+xml","size":1}]}`)
	}))
	defer server.Close()
	grimmory, _ := NewGrimmory(server.URL, "hub", "hub-password", time.Second)
	epub, err := grimmory.AsReader("reader-one", "fixture-password").EPUB(t.Context(), "12")
	if err != nil || len(epub.Spine) != 0 || len(epub.Files) != 1 {
		t.Errorf("an EPUB with no chapters: %+v, %v", epub, err)
	}
}

func TestGrimmoryReaderProgress(t *testing.T) {
	fake, grimmory := newFakeGrimmoryReader(t)
	reader := grimmory.AsReader("reader-one", "fixture-password")
	at := func(text string) int64 {
		when, err := time.Parse(time.RFC3339, text)
		if err != nil {
			t.Fatal(err)
		}
		return when.UnixMilli()
	}
	for name, test := range map[string]struct {
		stored string
		want   GrimmoryPlace
	}{
		"never opened": {`{}`, GrimmoryPlace{}},
		"a place from a browser": {`{"readProgress":30.0,"readStatus":"READING","lastReadTime":"2026-12-07T14:24:31Z","epubProgress":{"cfi":"epubcfi(/6/4!/4/2/1:0)","href":null,"percentage":30.0,"updatedAt":"2026-12-07T14:24:31Z"}}`,
			GrimmoryPlace{CFI: "epubcfi(/6/4!/4/2/1:0)", Percent: 30, Updated: at("2026-12-07T14:24:31Z")}},
		"a place with its chapter": {`{"readStatus":"READING","lastReadTime":"2026-12-07T14:24:31Z","epubProgress":{"cfi":"epubcfi(/6/4!/4/6)","href":"OEBPS/chapter 2.xhtml","percentage":61.5}}`,
			GrimmoryPlace{CFI: "epubcfi(/6/4!/4/6)", Href: "OEBPS/chapter 2.xhtml", Percent: 61.5, Updated: at("2026-12-07T14:24:31Z")}},
		"an e-reader alone": {`{"readStatus":"READING","lastReadTime":"2026-12-07T15:00:00Z","koreaderProgress":{"percentage":42.5,"timestamp":"2026-12-07T15:00:00Z"}}`,
			GrimmoryPlace{Percent: 42.5, Updated: at("2026-12-07T15:00:00Z")}},
		"an e-reader later": {`{"readStatus":"READING","epubProgress":{"cfi":"epubcfi(/6/2!/4/2)","href":"OEBPS/chapter-1.xhtml","percentage":10,"updatedAt":"2026-12-07T14:00:00Z"},"koreaderProgress":{"percentage":55,"timestamp":1796655600}}`,
			GrimmoryPlace{Percent: 55, Updated: 1796655600000}},
		"an e-reader earlier": {`{"readStatus":"READING","epubProgress":{"cfi":"epubcfi(/6/2!/4/2)","href":"OEBPS/chapter-1.xhtml","percentage":10,"updatedAt":"2026-12-07T16:00:00Z"},"koreaderProgress":{"percentage":55,"timestamp":"2026-12-07T15:00:00Z"}}`,
			GrimmoryPlace{CFI: "epubcfi(/6/2!/4/2)", Href: "OEBPS/chapter-1.xhtml", Percent: 10, Updated: at("2026-12-07T16:00:00Z")}},
		"read": {`{"readProgress":100,"readStatus":"READ","lastReadTime":"2026-12-07T14:24:31Z","epubProgress":{"cfi":null,"href":null,"percentage":140}}`,
			GrimmoryPlace{Percent: 100, Finished: true, Updated: at("2026-12-07T14:24:31Z")}},
	} {
		fake.mutex.Lock()
		fake.progress = test.stored
		fake.mutex.Unlock()
		if got, err := reader.Progress(t.Context(), "12"); err != nil || got != test.want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

func TestGrimmoryReaderSaveProgress(t *testing.T) {
	fake, grimmory := newFakeGrimmoryReader(t)
	reader := grimmory.AsReader("reader-one", "fixture-password")
	place := GrimmoryPlace{CFI: "epubcfi(/6/4!/4/6)", Href: "OEBPS/chapter 2.xhtml", Percent: 61.5}
	finished := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)
	if err := reader.SaveProgress(t.Context(), "12", place, finished); err != nil {
		t.Fatal(err)
	}
	if want := `{"bookId":12,"epubProgress":{"cfi":"epubcfi(/6/4!/4/6)","href":"OEBPS/chapter 2.xhtml","percentage":61.5}}`; fake.saved != want {
		t.Errorf("saved %s", fake.saved)
	}
	place.Finished, place.Percent = true, 100
	if err := reader.SaveProgress(t.Context(), "12", place, finished); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fake.saved, `"dateFinished":"2026-12-07T16:00:00Z"`) || !strings.Contains(fake.saved, `"percentage":100`) {
		t.Errorf("a finished Book saved %s", fake.saved)
	}
	if err := reader.SaveProgress(t.Context(), "twelve", place, finished); !statusIs(err, http.StatusNotFound) {
		t.Errorf("a place for no Book: %v", err)
	}
}
