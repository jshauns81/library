package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

// readAssets are the files of the reader and its Save for offline.
var readAssets = map[string]string{
	"read.js":       "text/javascript; charset=utf-8",
	"sw-read.js":    "text/javascript; charset=utf-8",
	"read.css":      "text/css; charset=utf-8",
	"read-page.css": "text/css; charset=utf-8",
}

func TestReadAssetsAreServed(t *testing.T) {
	handler := &Server{}
	for name, wantType := range readAssets {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, testRequest(http.MethodGet, "/assets/"+name, nil))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != wantType ||
			response.Header().Get("Content-Security-Policy") != contentSecurityPolicy {
			t.Errorf("%s: got %d %v", name, response.Code, response.Header())
		}
		if strings.Contains(strings.ToLower(response.Body.String()), "placeholder") || response.Body.Len() < 500 {
			t.Errorf("%s is still a placeholder", name)
		}
	}
}

func TestCasePageLinksTheReader(t *testing.T) {
	page, err := os.ReadFile("case.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	for _, want := range []string{
		`{{asset "read.css"}}`,
		`<script src="{{asset "read.js"}}" defer></script>`,
		`<section id="reader" hidden></section>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("case.html lacks %s", want)
		}
	}
	// the reader reads the bookcase's Books and tells the shell who is signed in
	if case_, shell, reader := strings.Index(html, `{{asset "case.js"}}`), strings.Index(html, `{{asset "shell.js"}}`), strings.Index(html, `{{asset "read.js"}}`); case_ > reader || shell > reader {
		t.Error("read.js is loaded before what it uses")
	}
	if strings.Contains(html, "read-page.css") {
		t.Error("the bookcase page links the stylesheet that is for chapters alone")
	}
	for name := range readAssets {
		if name == "sw-read.js" {
			continue
		}
		if _, err := assetURL(name); err != nil {
			t.Errorf("%s cannot be linked: %v", name, err)
		}
	}
}

// The page's policy allows no inline style or script, and the reader may put
// nothing into a chapter but the classes it sets on it.
func TestReadAssetsKeepToThePolicy(t *testing.T) {
	script := listenAsset(t, "read.js")
	for _, banned := range []string{`style="`, "<script", "onclick=", "javascript:", "blob:", "createObjectURL", "eval(", "new Function", "srcdoc", "document.write", "cssText", "postMessage", "allow-scripts", "allow-forms", "allow-popups", "allow-top-navigation"} {
		if strings.Contains(script, banned) {
			t.Errorf("read.js contains %q", banned)
		}
	}
	// every frame is made in one place, and the only sandbox it is ever given runs nothing
	if strings.Count(script, "createElement('iframe')") != 1 || strings.Count(script, "<iframe") != 0 ||
		strings.Count(script, "setAttribute('sandbox'") != 1 || !strings.Contains(script, "setAttribute('sandbox', 'allow-same-origin')") {
		t.Error("read.js does not make its one frame sandboxed without scripts")
	}
	// a frame is left bare only for a chapter whose own policy was seen to sandbox it
	if !strings.Contains(script, `if (!/\bsandbox\b/.test(r.headers.get('Content-Security-Policy') || '')) return 'what';`) {
		t.Error("read.js no longer checks that a chapter comes with its own sandbox before it is framed")
	}
	if !strings.Contains(chapterPolicy, "sandbox allow-same-origin") || strings.Contains(chapterPolicy, "allow-scripts") {
		t.Error("the chapter policy does not sandbox a chapter without scripts")
	}
	// nothing of the page's is written inside a chapter: no listener, no element, no text
	inside := regexp.MustCompile(`(doc|contentDocument|contentWindow)\.[A-Za-z.]*(addEventListener|appendChild|insertAdjacent|innerHTML|outerHTML|createElement|setAttribute|textContent\s*=)`)
	if found := inside.FindString(script); found != "" {
		t.Errorf("read.js reaches into a chapter with %q", found)
	}
	if !strings.Contains(contentSecurityPolicy, "frame-src 'self'") || !strings.Contains(chapterPolicy, "frame-ancestors 'self'") {
		t.Error("the policies do not let the bookcase page frame a chapter")
	}
	sheet := listenAsset(t, "read-page.css")
	for _, banned := range []string{"@import", "http:", "https:", "//", "expression(", "behavior:", "javascript:"} {
		if strings.Contains(strings.ReplaceAll(sheet, "/*", ""), banned) {
			t.Errorf("read-page.css contains %q", banned)
		}
	}
	for _, name := range []string{"read-page.css", "read.css"} {
		for _, address := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(listenAsset(t, name), -1) {
			if !regexp.MustCompile(`^font-[a-z0-9-]+\.woff2$`).MatchString(address[1]) {
				t.Errorf("%s fetches %s", name, address[1])
			}
		}
	}
}

func TestReadAssetsAgreeWithEachOther(t *testing.T) {
	page, worker, sheet, chapter, bookcase := listenAsset(t, "read.js"), listenAsset(t, "sw-read.js"), listenAsset(t, "read.css"), listenAsset(t, "read-page.css"), listenAsset(t, "case.js")
	// the page saves into the cache the service worker reads from
	for _, shared := range []string{"'saved-read-v1'", "'/_read/'"} {
		if !strings.Contains(page, shared) || !strings.Contains(worker, shared) {
			t.Errorf("read.js and sw-read.js do not both use %s", shared)
		}
	}
	// the worker of the shell empties every cache named saved-… for another Reader, and the shell the list of Saved Books
	if !strings.Contains(listenAsset(t, "sw.js"), "kept.startsWith('saved-')") || !strings.Contains(listenAsset(t, "shell.js"), "'hoard.read'") || !strings.Contains(page, "DB = 'hoard.read'") {
		t.Error("another Reader on the device would inherit a Saved ebook")
	}
	if !strings.Contains(listenAsset(t, "sw.js"), "'/assets/sw-read.js'") {
		t.Error("sw.js does not import sw-read.js")
	}
	// the worker shares one scope with sw.js, whose names it must not take
	if !strings.HasPrefix(strings.TrimSpace(worker[strings.Index(worker, "*/")+2:]), "(() => {") || !strings.Contains(worker, "await self.hoardReader()") {
		t.Error("sw-read.js is not wrapped, or does not ask whose device this is")
	}
	if !strings.Contains(worker, `/^\/api\/read\/([0-9]{1,12})\/file\/./`) {
		t.Error("sw-read.js does not answer the file route")
	}
	// Both Read controls carry the record to open: the one in a Book's panel
	// and the tab on the shelf, so the reader need not find the Book by its link.
	if strings.Count(bookcase, "` data-read=\"${esc(b.open)}\"`") != 2 {
		t.Error("case.js does not give both Read controls the Book to open")
	}
	if strings.Contains(page, "x.read === a.getAttribute('href')") {
		t.Error("read.js still finds a Book by its Read link")
	}
	for _, want := range []string{"a[data-read]", "'/api/read'", "/progress", "redirect: 'manual'", "keepalive: true", "window.hoardShell", "'hoard:case'", "'hoard:pull'", "navigator.storage.persist"} {
		if !strings.Contains(page, want) {
			t.Errorf("read.js lacks %s", want)
		}
	}
	if strings.Contains(page, "sendBeacon(") {
		t.Error("read.js sends a place with a beacon, which WebKit sends as from no origin")
	}
	// every field the progress route reads is sent, under the route's own names
	for _, field := range []string{"csrf,", "href:", "fraction:", "cfi:", "percent:", "age:", "finished:"} {
		if !strings.Contains(page[strings.Index(page, "const form = "):strings.Index(page, "const progressURL")], field) {
			t.Errorf("read.js does not send %s", field)
		}
	}
	// the classes the page sets on a chapter are the ones the chapter's stylesheet knows
	for _, class := range []string{"html.r-dark", "html.r-sepia", "html.r-sans", "html.r-s0", "html.r-s4"} {
		if !strings.Contains(chapter, class) {
			t.Errorf("read-page.css has no rule for %s", class)
		}
	}
	if !strings.Contains(page, "'r-' + theme() + ' r-' + SET.face + ' r-s' + SET.size") || !strings.Contains(page, "const SIZES = 5;") {
		t.Error("read.js no longer names the classes read-page.css styles")
	}
	// the page colours of the chapter and of the bars around it are the same three
	for _, colour := range []string{"#fbfaf6", "#f3ead7", "#26272d", "#1c1a22", "#3a2f23", "#eeeae2"} {
		if !strings.Contains(chapter, colour) || !strings.Contains(sheet, colour) {
			t.Errorf("read.css and read-page.css do not both use %s", colour)
		}
	}
	// the words the Reader sees are the glossary's
	for _, word := range []string{"Save for offline", "Saved", "Remove", "Sign in again", "Contents", "Previous", "Next", "Close"} {
		if !strings.Contains(page, word) {
			t.Errorf("read.js never says %q", word)
		}
	}
	for _, avoided := range []string{"Download", "Cached"} {
		if strings.Contains(page, avoided) {
			t.Errorf("read.js says %q", avoided)
		}
	}
}
