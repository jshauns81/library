package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// listenAssets are the files of the player and Save for offline.
var listenAssets = map[string]string{
	"listen.js":   "text/javascript; charset=utf-8",
	"saved.js":    "text/javascript; charset=utf-8",
	"sw-saved.js": "text/javascript; charset=utf-8",
	"listen.css":  "text/css; charset=utf-8",
}

func listenAsset(t *testing.T, name string) string {
	t.Helper()
	data, err := assets.ReadFile("assets/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestListenAssetsAreServed(t *testing.T) {
	handler := &Server{}
	for name, wantType := range listenAssets {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, testRequest(http.MethodGet, "/assets/"+name, nil))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != wantType ||
			response.Header().Get("Content-Security-Policy") != contentSecurityPolicy {
			t.Errorf("%s: got %d %v", name, response.Code, response.Header())
		}
		if strings.Contains(response.Body.String(), "Placeholder") || response.Body.Len() < 500 {
			t.Errorf("%s is still a placeholder", name)
		}
	}
}

func TestCasePageLinksThePlayer(t *testing.T) {
	page, err := os.ReadFile("case.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	for _, want := range []string{
		`{{asset "listen.css"}}`,
		`<script src="{{asset "saved.js"}}" defer></script>`,
		`<script src="{{asset "listen.js"}}" defer></script>`,
		`<section id="player" hidden></section>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("case.html lacks %s", want)
		}
	}
	// the player reads what saved.js sets up, and both need the case to be drawn first
	order := []string{`{{asset "case.js"}}`, `{{asset "saved.js"}}`, `{{asset "listen.js"}}`}
	last := -1
	for _, name := range order {
		at := strings.Index(html, name)
		if at < last {
			t.Errorf("%s is loaded out of order", name)
		}
		last = at
	}
	for _, name := range []string{"listen.css", "saved.js", "listen.js"} {
		if _, err := assetURL(name); err != nil {
			t.Errorf("the case page cannot link %s: %v", name, err)
		}
	}
}

// The content security policy allows no inline style or script, so the player
// may not write either into its markup.
func TestListenAssetsKeepToThePolicy(t *testing.T) {
	for _, name := range []string{"listen.js", "saved.js"} {
		script := listenAsset(t, name)
		for _, banned := range []string{`style="`, "<script", "onclick=", "javascript:", "blob:", "createObjectURL", "eval("} {
			if strings.Contains(script, banned) {
				t.Errorf("%s contains %q, which the content security policy forbids", name, banned)
			}
		}
	}
	if !strings.Contains(contentSecurityPolicy, "media-src 'self'") {
		t.Error("the policy does not let the player load audio from the hub")
	}
}

func TestListenAssetsAgreeWithEachOther(t *testing.T) {
	page, worker, player, bookcase := listenAsset(t, "saved.js"), listenAsset(t, "sw-saved.js"), listenAsset(t, "listen.js"), listenAsset(t, "case.js")
	// the page saves into the cache the service worker reads from
	for _, shared := range []string{"'saved-audio-v1'", "'/_saved/'", "'meta'"} {
		if !strings.Contains(page, shared) || !strings.Contains(worker, shared) {
			t.Errorf("saved.js and sw-saved.js do not both use %s", shared)
		}
	}
	if !strings.Contains(listenAsset(t, "sw.js"), "importScripts('/assets/sw-saved.js')") {
		t.Error("sw.js does not import sw-saved.js")
	}
	if !strings.Contains(worker, `/^\/api\/listen\/([A-Za-z0-9_-]+)\/stream$/`) {
		t.Error("sw-saved.js does not answer the stream route")
	}
	if strings.Count(bookcase, `data-listen="${esc(b.play)}"`) != 2 {
		t.Error("case.js does not give both Listen links the Book to play")
	}
	for _, want := range []string{"a[data-listen]", "'/api/listen'", "/progress", "sendBeacon", "redirect: 'manual'", "window.hoardSaved"} {
		if !strings.Contains(player, want) {
			t.Errorf("listen.js lacks %s", want)
		}
	}
	// the words the Reader sees are the glossary's
	for _, word := range []string{"Save for offline", "Saved", "Remove", "Sign in again", "Open in Audiobookshelf"} {
		if !strings.Contains(player, word) {
			t.Errorf("listen.js never says %q", word)
		}
	}
	for _, avoided := range []string{"Download", "Cached", ">ABS<"} {
		if strings.Contains(player, avoided) {
			t.Errorf("listen.js says %q, which the glossary avoids", avoided)
		}
	}
}
