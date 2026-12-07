package app

import (
	"testing"

	"github.com/jshauns81/library/hub/adapters"
)

func testReadBook() *readBook {
	book := &readBook{version: "0123456789abcdef", spine: []string{"text/one.xhtml", "text/two.xhtml"}, sizes: []int64{1000, 3000}, total: 4000,
		files: map[string]adapters.EPUBFile{}}
	for href, kind := range map[string]string{
		"text/one.xhtml": "application/xhtml+xml", "text/two.xhtml": "application/xhtml+xml", "notes.xhtml": "application/xhtml+xml",
		"text/style.css": "text/css", "images/a plate.png": "image/png", "images/drawing.svg": "image/svg+xml", "fonts/face.woff2": "font/woff2",
	} {
		book.files[href] = adapters.EPUBFile{Href: href, Type: kind, Size: 10}
	}
	return book
}

// An address written in a chapter is kept only when it names a file of the
// same Book, of the kind the place it is written in may load.
func TestReadAddressesStayInsideTheBook(t *testing.T) {
	address := testReadBook().addresses("7", "text/one.xhtml")
	const file = "/api/read/7/file/"
	const v = "?v=0123456789abcdef"
	for _, test := range []struct {
		kind readRef
		ref  string
		want string
	}{
		{refChapter, "two.xhtml", file + "text/two.xhtml" + v},
		{refChapter, "two.xhtml#part-2", file + "text/two.xhtml" + v + "#part-2"},
		{refChapter, "./two.xhtml?x=1#part-2", file + "text/two.xhtml" + v + "#part-2"},
		{refChapter, "../notes.xhtml", file + "notes.xhtml" + v},
		{refChapter, "#part-2", "#part-2"},
		{refChapter, " two.xhtml ", file + "text/two.xhtml" + v},
		{refImage, "../images/a%20plate.png", file + "images/a%20plate.png" + v},
		{refImage, "../images/a plate.png", file + "images/a%20plate.png" + v},
		{refStyle, "style.css", file + "text/style.css" + v},
		// a place the fragment cannot be: it is dropped, the file kept
		{refChapter, `two.xhtml#"><script>`, file + "text/two.xhtml" + v},
		{refImage, "../images/a%20plate.png#x", file + "images/a%20plate.png" + v},
		// the wrong kind of file for the place it is written in
		{refImage, "two.xhtml", ""},
		{refChapter, "../images/a%20plate.png", ""},
		{refStyle, "two.xhtml", ""},
		{refChapter, "style.css", ""},
		// files the hub never passes on
		{refImage, "../images/drawing.svg", ""},
		{refStyle, "../fonts/face.woff2", ""},
		// not in the Book's list
		{refChapter, "three.xhtml", ""},
		{refChapter, "TWO.xhtml", ""},
		{refChapter, "", ""},
		{refImage, "#x", ""},
		{refChapter, "#", ""},
		// outside the Book, or not an address within it at all
		{refChapter, "../../text/two.xhtml", ""},
		{refChapter, "../../../../etc/passwd", ""},
		{refChapter, "/text/two.xhtml", ""},
		{refChapter, "//example.org/two.xhtml", ""},
		{refChapter, "https://example.org/two.xhtml", ""},
		{refChapter, "javascript:alert(1)", ""},
		{refChapter, "JaVaScRiPt:alert(1)", ""},
		{refChapter, "java\tscript:alert(1)", ""},
		{refImage, "data:image/png;base64,AAAA", ""},
		{refChapter, "mailto:reader@example.org", ""},
		{refChapter, `..\text\two.xhtml`, ""},
		{refChapter, "two.xhtml%00", ""},
		{refChapter, "%zz", ""},
		{refChapter, "two.xhtml%5c", ""},
	} {
		if got := address(test.kind, test.ref); got != test.want {
			t.Errorf("address(%d, %q) = %q, want %q", test.kind, test.ref, got, test.want)
		}
	}
	// what `..` climbs to depends on where the address is written
	top := testReadBook().addresses("7", "notes.xhtml")
	if got := top(refChapter, "text/two.xhtml"); got != file+"text/two.xhtml"+v {
		t.Errorf("an address from the top of the Book: %q", got)
	}
	if got := top(refChapter, "../text/two.xhtml"); got != "" {
		t.Errorf("an address that climbs out of the Book and back in: %q", got)
	}
}

func TestReadPercentCountsAChapterByItsSize(t *testing.T) {
	book := testReadBook()
	for _, test := range []struct {
		chapter  int
		fraction float64
		want     float64
	}{{0, 0, 0}, {0, 0.5, 12.5}, {0, 1, 25}, {1, 0, 25}, {1, 0.5, 62.5}, {1, 1, 100}, {1, 0.3333, 50}} {
		if got := book.percent(test.chapter, test.fraction); got != test.want {
			t.Errorf("percent(%d, %g) = %g, want %g", test.chapter, test.fraction, got, test.want)
		}
	}
	// a chapter whose size the Book does not state still counts for something
	empty := &readBook{spine: []string{"a", "b"}, sizes: []int64{1, 1}, total: 2}
	if got := empty.percent(1, 0); got != 50 {
		t.Errorf("percent in a Book with no sizes = %g", got)
	}
}

func TestReadPlaceOfABookNeverOpened(t *testing.T) {
	if got := testReadBook().place(adapters.GrimmoryPlace{}); got != (readPlace{Href: "text/one.xhtml"}) {
		t.Errorf("place = %+v", got)
	}
	// a spot far longer than any reader writes is not handed to the page
	long := make([]byte, 600)
	for i := range long {
		long[i] = '2'
	}
	if got := testReadBook().place(adapters.GrimmoryPlace{CFI: "epubcfi(/6/4!/" + string(long) + ")", Percent: 30}); got.CFI != "" || got.Href != "text/two.xhtml" {
		t.Errorf("place with an overlong spot = %+v", got)
	}
}

func TestReadManifestLeavesOutWhatTheHubDoesNotServe(t *testing.T) {
	book := testReadBook()
	book.title, book.order = "A Book", []adapters.EPUBFile{book.files["text/one.xhtml"], book.files["images/drawing.svg"], book.files["text/style.css"], book.files["fonts/face.woff2"]}
	manifest := book.manifest("7")
	if len(manifest.Spine) != 2 || manifest.Spine[1].URL != "/api/read/7/file/text/two.xhtml?v=0123456789abcdef" {
		t.Errorf("spine = %+v", manifest.Spine)
	}
	if len(manifest.Files) != 1 || manifest.Files[0].URL != "/api/read/7/file/text/style.css?v=0123456789abcdef" {
		t.Errorf("files = %+v", manifest.Files)
	}
	if manifest.Toc == nil || manifest.Format != "epub" || manifest.Cover != "/covers/cgrimmory:7" {
		t.Errorf("manifest = %+v", manifest)
	}
}
