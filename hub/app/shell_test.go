package app

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// get asks the hub for a page or file, signed in as the fixture Reader or not at all.
func shellGet(t *testing.T, method, target string, signedIn bool) *httptest.ResponseRecorder {
	t.Helper()
	request := testRequest(method, target, nil)
	if signedIn {
		request.Header.Set("X-authentik-username", "fixture-reader")
		request.Header.Set("X-authentik-name", "Fixture <Reader>")
		request.Header.Set("X-authentik-email", "fixture-reader@example.org")
	}
	response := httptest.NewRecorder()
	(&Server{version: "test"}).ServeHTTP(response, request)
	return response
}

func TestAppManifest(t *testing.T) {
	response := shellGet(t, http.MethodGet, "/assets/app.webmanifest", false)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/manifest+json" {
		t.Fatalf("manifest: %d %q", response.Code, response.Header().Get("Content-Type"))
	}
	var manifest struct {
		Name       string `json:"name"`
		ShortName  string `json:"short_name"`
		ID         string `json:"id"`
		StartURL   string `json:"start_url"`
		Scope      string `json:"scope"`
		Display    string `json:"display"`
		Theme      string `json:"theme_color"`
		Background string `json:"background_color"`
		Icons      []struct {
			Src, Sizes, Type, Purpose string
		} `json:"icons"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Name != "Book Hoard" || manifest.ShortName == "" || manifest.ID != "/" || manifest.StartURL != "/" ||
		manifest.Scope != "/" || manifest.Display != "standalone" {
		t.Errorf("manifest identity: %+v", manifest)
	}
	css, err := assets.ReadFile("assets/case.css")
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"theme_color": manifest.Theme, "background_color": manifest.Background} {
		if len(value) != 7 || !bytes.Contains(css, []byte(value)) {
			t.Errorf("%s %q is not a colour of case.css", name, value)
		}
	}

	purposes := map[string]bool{}
	sizes := map[string]bool{}
	for _, icon := range manifest.Icons {
		purposes[icon.Purpose] = true
		sizes[icon.Sizes] = true
		if icon.Type != "image/png" || strings.Contains(icon.Src, "?") {
			t.Errorf("icon %+v: want an unversioned PNG", icon)
		}
		var width, height int
		if _, err := fmt.Sscanf(icon.Sizes, "%dx%d", &width, &height); err != nil {
			t.Errorf("icon %s sizes %q: %v", icon.Src, icon.Sizes, err)
			continue
		}
		checkIcon(t, icon.Src, width, height, icon.Purpose == "maskable")
	}
	if !purposes["any"] || !purposes["maskable"] || !sizes["192x192"] || !sizes["512x512"] {
		t.Errorf("manifest icons lack a plain or maskable icon, or a 192 or 512 size: %+v", manifest.Icons)
	}
	// The phone's home screen takes this one from the page, not the manifest.
	checkIcon(t, "/assets/icon-180.png", 180, 180, true)
}

// checkIcon fetches an icon without signing in and checks its size, that it
// carries no metadata and, for an icon the phone crops, that its ground is solid.
func checkIcon(t *testing.T, src string, width, height int, solid bool) {
	t.Helper()
	response := shellGet(t, http.MethodGet, src, false)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "image/png" ||
		response.Header().Get("Cache-Control") != assetCacheShort {
		t.Errorf("%s: %d %q %q", src, response.Code, response.Header().Get("Content-Type"), response.Header().Get("Cache-Control"))
		return
	}
	data := response.Body.Bytes()
	picture, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Errorf("%s: %v", src, err)
		return
	}
	if size := picture.Bounds().Size(); size.X != width || size.Y != height {
		t.Errorf("%s is %dx%d, declared %dx%d", src, size.X, size.Y, width, height)
	}
	// Only the chunks that draw the picture: no text, time, EXIF or colour profile.
	for at := 8; at+8 <= len(data); {
		length, kind := int(binary.BigEndian.Uint32(data[at:])), string(data[at+4:at+8])
		if kind != "IHDR" && kind != "PLTE" && kind != "tRNS" && kind != "IDAT" && kind != "IEND" {
			t.Errorf("%s carries a %s chunk", src, kind)
		}
		at += 12 + length
	}
	if !solid {
		return
	}
	bounds := picture.Bounds()
	ground := color.NRGBAModel.Convert(picture.At(bounds.Min.X, bounds.Min.Y)).(color.NRGBA)
	for _, corner := range [][2]int{{bounds.Max.X - 1, bounds.Min.Y}, {bounds.Min.X, bounds.Max.Y - 1}, {bounds.Max.X - 1, bounds.Max.Y - 1},
		{bounds.Dx() / 2, bounds.Dy() / 20}, {bounds.Dx() / 20, bounds.Dy() / 2}} {
		if got := color.NRGBAModel.Convert(picture.At(corner[0], corner[1])).(color.NRGBA); got != ground || got.A != 255 {
			t.Errorf("%s: the ground at %v is %v, want solid %v", src, corner, got, ground)
		}
	}
}

func TestServiceWorkerScript(t *testing.T) {
	for _, target := range []string{serviceWorkerPath, serviceWorkerPath + "?v=" + assetVersions[serviceWorkerPath]} {
		response := shellGet(t, http.MethodGet, target, false)
		headers := response.Header()
		if response.Code != http.StatusOK || headers.Get("Content-Type") != "text/javascript; charset=utf-8" ||
			headers.Get("Cache-Control") != "no-cache" || headers.Get("Service-Worker-Allowed") != "/" {
			t.Errorf("%s: %d %v", target, response.Code, headers)
		}
		first, _, _ := strings.Cut(response.Body.String(), "\n")
		if first != "importScripts('/assets/sw-saved.js');" {
			t.Errorf("%s starts with %q", target, first)
		}
	}
	if other := shellGet(t, http.MethodGet, "/assets/shell.js", false); other.Header().Get("Service-Worker-Allowed") != "" {
		t.Error("another script may be registered for the whole site")
	}
}

func TestShellContentSecurityPolicy(t *testing.T) {
	policy := shellGet(t, http.MethodGet, "/trial", true).Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "script-src 'self'", "style-src 'self'", "connect-src 'self'",
		"manifest-src 'self'", "worker-src 'self'", "media-src 'self'"} {
		if !strings.Contains(policy, want+";") {
			t.Errorf("policy lacks %q: %s", want, policy)
		}
	}
	for _, loose := range []string{"unsafe-inline", "unsafe-eval", "blob:", "data:", "*"} {
		if strings.Contains(policy, loose) {
			t.Errorf("policy allows %q: %s", loose, policy)
		}
	}
	// The policy forbids inline script and style, so the page must carry none.
	for _, inline := range []string{"<style", " style=", " onclick=", "<script>"} {
		if strings.Contains(trialHTML, inline) {
			t.Errorf("trial.html carries inline %q", inline)
		}
	}
}

func TestTrialPageNeedsAReader(t *testing.T) {
	if response := shellGet(t, http.MethodGet, "/trial", false); response.Code != http.StatusUnauthorized {
		t.Errorf("/trial without a Reader: %d", response.Code)
	}
	if response := shellGet(t, http.MethodGet, "/api/trial?standalone=1", false); response.Code != http.StatusUnauthorized ||
		strings.Contains(response.Body.String(), "{") {
		t.Errorf("/api/trial without a Reader: %d %s", response.Code, response.Body)
	}

	response := shellGet(t, http.MethodGet, "/trial", true)
	body := response.Body.String()
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
		response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("/trial: %d %v", response.Code, response.Header())
	}
	for _, want := range []string{"Fixture &lt;Reader&gt;", `id="check"`, `id="result"`, `href="/assets/icon-180.png"`} {
		if !strings.Contains(body, want) {
			t.Errorf("trial page lacks %q", want)
		}
	}
	for _, name := range []string{"case.css", "trial.css", "shell.js", "trial.js"} {
		link, err := assetURL(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(body, `"`+link+`"`) {
			t.Errorf("trial page does not link %s", link)
		}
		if asset := shellGet(t, http.MethodGet, link, false); asset.Code != http.StatusOK ||
			asset.Header().Get("Cache-Control") != assetCacheImmutable {
			t.Errorf("%s: %d %q", link, asset.Code, asset.Header().Get("Cache-Control"))
		}
	}
	// The manifest starts the app at the bookcase; this page must start it here.
	if strings.Contains(body, `rel="manifest"`) || strings.Contains(body, "fixture-reader@example.org") {
		t.Error("trial page links the manifest or shows the Reader's email")
	}
	if response := shellGet(t, http.MethodPost, "/trial", true); response.Code == http.StatusOK {
		t.Error("/trial accepted a POST")
	}
}

func TestTrialCheck(t *testing.T) {
	var output bytes.Buffer
	original, flags := log.Writer(), log.Flags()
	log.SetOutput(&output)
	log.SetFlags(0)
	t.Cleanup(func() { log.SetOutput(original); log.SetFlags(flags) })

	for _, standalone := range []string{"0", "1"} {
		output.Reset()
		before := time.Now().UTC().Add(-time.Second)
		response := shellGet(t, http.MethodGet, "/api/trial?standalone="+standalone, true)
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" ||
			response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("/api/trial: %d %v", response.Code, response.Header())
		}
		var answer map[string]string
		if err := json.Unmarshal(response.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		at, err := time.Parse(time.RFC3339, answer["at"])
		if err != nil || at.Before(before.Truncate(time.Second)) || at.After(time.Now().Add(time.Second)) {
			t.Errorf("at = %q: %v", answer["at"], err)
		}
		if len(answer) != 3 || answer["reader"] != "fixture-reader" || answer["name"] != "Fixture <Reader>" {
			t.Errorf("answer = %v", answer)
		}
		if got, want := output.String(), "trial sign-in check standalone="+standalone+"\n"; got != want {
			t.Errorf("log = %q, want %q", got, want)
		}
	}

	output.Reset()
	for _, target := range []string{"/api/trial", "/api/trial?standalone=yes", "/api/trial?standalone=1%0Aforged"} {
		if response := shellGet(t, http.MethodGet, target, true); response.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", target, response.Code)
		}
	}
	if output.Len() != 0 {
		t.Errorf("a refused check was logged: %q", output.String())
	}
}
