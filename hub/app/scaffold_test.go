package app

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/store"
)

// What Join requests, Sharing, Notices and Read all stand on. These tests
// hold whichever of the four is built; the tests of one part's own routes
// live beside that part.

const familyAdminGroup = "authentik Admins"

// hubRequest sends one request to the hub as a signed-in person. A POST
// carries its form with the right token from the hub's own origin.
func hubRequest(h *Server, method, target, username string, admin bool, form url.Values) *httptest.ResponseRecorder {
	var request *http.Request
	if method == http.MethodPost {
		if form == nil {
			form = url.Values{}
		}
		form.Set("csrf", h.csrfToken(reader{Username: username}))
		request = testRequest(method, target, strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", "http://example.com") // the host httptest gives a request
	} else {
		request = testRequest(method, target, nil)
	}
	request.Header.Set("X-authentik-username", username)
	if admin {
		request.Header.Set("X-authentik-groups", familyAdminGroup)
	}
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	return response
}

// familyServer is a hub with a database and a vault and none of the four parts on.
func familyServer(t *testing.T) *Server {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	secret, err := newVault(testSecret(1))
	if err != nil {
		t.Fatal(err)
	}
	return &Server{db: db, adminGroup: familyAdminGroup, vault: secret, csrfKey: secret.csrf}
}

func TestContentSecurityPolicyAllowsOnlyTheHubsOwnFrames(t *testing.T) {
	const want = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; " +
		"media-src 'self'; manifest-src 'self'; worker-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
	if contentSecurityPolicy != want {
		t.Errorf("policy = %s", contentSecurityPolicy)
	}
	response := hubRequest(&Server{}, http.MethodGet, "/assets/case.js", "", false, nil)
	if got := response.Header().Get("Content-Security-Policy"); got != want {
		t.Errorf("served policy = %s", got)
	}
}

func TestCasePageLinksTheFamilyApp(t *testing.T) {
	page, err := os.ReadFile("case.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	for _, want := range []string{
		`<link rel="stylesheet" href="{{asset "read.css"}}">`,
		`<link rel="stylesheet" href="{{asset "notices.css"}}">`,
		`<link rel="stylesheet" href="{{asset "sharing.css"}}">`,
		`<script src="{{asset "notices.js"}}" defer></script>`,
		`<script src="{{asset "sharing.js"}}" defer></script>`,
		`<script src="{{asset "read.js"}}" defer></script>`,
		` data-admin="{{.Admin}}" `,
		`<div id="corner"></div>`,
		`<section id="notices" hidden></section>`,
		`<section id="share" hidden></section>`,
		`<section id="reader" hidden></section>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("case.html lacks %s", want)
		}
	}
	// each sheet reads what the case and the player set up, and stands after them in the page
	last := -1
	for _, name := range []string{`{{asset "case.js"}}`, `{{asset "listen.js"}}`, `{{asset "notices.js"}}`, `{{asset "sharing.js"}}`, `{{asset "read.js"}}`,
		`id="player"`, `id="corner"`, `id="notices"`, `id="share"`, `id="reader"`} {
		at := strings.Index(html, name)
		if at < last {
			t.Errorf("%s is out of order", name)
		}
		last = at
	}

	// The page the hub sends says whether the Reader is an Admin, and links each file by its version.
	for _, admin := range []bool{false, true} {
		response := httptest.NewRecorder()
		err := executeTemplate(response, http.StatusOK, "case", struct {
			Version, CSRF, JSON string
			Admin               bool
			Reading             []caseReading
		}{"test", "token", `{"books":{}}`, admin, nil})
		if err != nil {
			t.Fatal(err)
		}
		body := response.Body.String()
		want := ` data-admin="false" `
		if admin {
			want = ` data-admin="true" `
		}
		if !strings.Contains(body, want) {
			t.Errorf("the page for admin=%v lacks %s", admin, want)
		}
		for _, name := range []string{"read.css", "notices.css", "sharing.css", "notices.js", "sharing.js", "read.js"} {
			link, err := assetURL(name)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(body, `"`+link+`"`) {
				t.Errorf("the page does not link %s", link)
			}
		}
	}
}

func TestFamilyAssetsAreServed(t *testing.T) {
	handler := &Server{}
	for name, wantType := range map[string]string{
		"readers.js": "text/javascript; charset=utf-8", "readers.css": "text/css; charset=utf-8", "setup.css": "text/css; charset=utf-8",
		"sharing.js": "text/javascript; charset=utf-8", "sharing.css": "text/css; charset=utf-8",
		"notices.js": "text/javascript; charset=utf-8", "notices.css": "text/css; charset=utf-8", "sw-notices.js": "text/javascript; charset=utf-8",
		"read.js": "text/javascript; charset=utf-8", "read.css": "text/css; charset=utf-8", "read-page.css": "text/css; charset=utf-8",
		"sw-read.js": "text/javascript; charset=utf-8",
	} {
		link, err := assetURL(name)
		if err != nil {
			t.Errorf("%s is not an asset: %v", name, err)
			continue
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, testRequest(http.MethodGet, link, nil))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != wantType ||
			response.Header().Get("Cache-Control") != assetCacheImmutable || response.Header().Get("Service-Worker-Allowed") != "" {
			t.Errorf("%s: got %d %v", name, response.Code, response.Header())
		}
	}
}

func TestSharedScriptsCarryTheFamilySeams(t *testing.T) {
	worker, shell, bookcase := listenAsset(t, "sw.js"), listenAsset(t, "shell.js"), listenAsset(t, "case.js")
	if !strings.Contains(worker, "\nimportScripts('/assets/sw-read.js', '/assets/sw-notices.js');\n") {
		t.Error("sw.js does not import the parts for Read and Notices")
	}
	// another Reader on the device inherits no Saved Book of either Format
	if !strings.Contains(worker, "if (kept.startsWith('saved-')) await caches.delete(kept)") {
		t.Error("sw.js does not empty every cache of Saved Books when the Reader changes")
	}
	for _, list := range []string{"'hoard.saved'", "'hoard.read'"} {
		if !strings.Contains(shell, list) {
			t.Errorf("shell.js does not forget %s when the Reader changes", list)
		}
	}
	for _, want := range []string{
		"data-read=\"${esc(b.open)}\"",
		"return (D.admin || D.ask) ? 'offer' : 'gap';",
		"post(D.admin ? '/case/get' : '/case/ask', ",
		"post(D.admin ? '/case/get-series' : '/case/ask-series', ",
		"canAll = (D.admin || D.ask) && ",
		"data-share=\"${esc(b.id)}\"",
		"data-share-series=\"${esc(sh.id)}\"",
		"window.hoardCase = D;",
		"document.dispatchEvent(new CustomEvent('hoard:case', { detail: D }))",
		"document.dispatchEvent(new CustomEvent('hoard:pull', { detail: { id, book: b } }));",
	} {
		if !strings.Contains(bookcase, want) {
			t.Errorf("case.js lacks %s", want)
		}
	}
	image, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app/readers.html", "app/setup.html"} {
		if !strings.Contains(string(image), " "+name+" ") {
			t.Errorf("the image is built without %s", name)
		}
	}
}

func TestSealedCredentialsRoundTrip(t *testing.T) {
	h := familyServer(t)
	ctx := t.Context()
	if _, _, err := h.openCredential(ctx, "new-reader", grimmoryID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("nothing kept answered %v", err)
	}
	login := []byte(`{"username":"new-reader","password":"fixture-password"}`)
	if err := h.sealCredential(ctx, "new-reader", grimmoryID, "7", "", login); err != nil {
		t.Fatal(err)
	}
	account, plain, err := h.openCredential(ctx, "new-reader", grimmoryID)
	if err != nil || account != "7" || !bytes.Equal(plain, login) {
		t.Fatalf("opened %q %q, error = %v", account, plain, err)
	}
	row, err := h.db.ReaderCredential(ctx, "new-reader", grimmoryID)
	if err != nil || bytes.Contains(row.Sealed, []byte("fixture-password")) || row.CreatedAt.IsZero() {
		t.Fatalf("the row holds the login in the clear, or no time: %+v, %v", row, err)
	}
	// Sealing again replaces the row, and the key's name in the Service is kept beside it.
	if err := h.sealCredential(ctx, "new-reader", grimmoryID, "8", "key-2", []byte("second")); err != nil {
		t.Fatal(err)
	}
	if account, plain, err = h.openCredential(ctx, "new-reader", grimmoryID); err != nil || account != "8" || string(plain) != "second" {
		t.Fatalf("after sealing again: %q %q, %v", account, plain, err)
	}
	if row, err = h.db.ReaderCredential(ctx, "new-reader", grimmoryID); err != nil || row.KeyID != "key-2" {
		t.Fatalf("key id = %q, %v", row.KeyID, err)
	}

	// A row moved to another Reader, Service or account does not open.
	for name, moved := range map[string]store.ReaderCredential{
		"another Reader":  {Reader: "young-reader", Service: grimmoryID, Account: "8"},
		"another Service": {Reader: "new-reader", Service: bookBridgeID, Account: "8"},
		"another account": {Reader: "new-reader", Service: grimmoryID, Account: "9"},
	} {
		moved.Sealed, moved.CreatedAt, moved.CheckedAt = row.Sealed, row.CreatedAt, row.CheckedAt
		if err := h.db.SaveReaderCredential(ctx, moved); err != nil {
			t.Fatal(err)
		}
		if account, plain, err := h.openCredential(ctx, moved.Reader, moved.Service); !errors.Is(err, store.ErrNotFound) || account != "" || plain != nil {
			t.Errorf("%s: opened %q %q, %v", name, account, plain, err)
		}
	}

	// A row sealed under an earlier secret counts as none, and a hub with no secret keeps and opens nothing.
	if err := h.sealCredential(ctx, "new-reader", absID, "account-1", "key-1", []byte("key")); err != nil {
		t.Fatal(err)
	}
	later, err := newVault(testSecret(2))
	if err != nil {
		t.Fatal(err)
	}
	h.vault = later
	if _, _, err := h.openCredential(ctx, "new-reader", absID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a row sealed under an earlier secret answered %v", err)
	}
	h.vault = nil
	if _, _, err := h.openCredential(ctx, "new-reader", absID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("opening with no secret answered %v", err)
	}
	if err := h.sealCredential(ctx, "new-reader", absID, "account-1", "", []byte("key")); !errors.Is(err, errNoVault) {
		t.Errorf("sealing with no secret answered %v", err)
	}
}

func TestRouteAnswers(t *testing.T) {
	response := httptest.NewRecorder()
	apiError(response, http.StatusConflict, "not_asked")
	if response.Code != http.StatusConflict || response.Header().Get("Content-Type") != "application/json" ||
		response.Body.String() != `{"error":"not_asked"}` {
		t.Errorf("apiError: %d %v %s", response.Code, response.Header(), response.Body)
	}
	for site, want := range map[string]bool{"cross-site": true, " Cross-Site ": true, "same-origin": false, "same-site": false, "none": false, "": false} {
		request := testRequest(http.MethodGet, "/api/readers", nil)
		if site != "" {
			request.Header.Set("Sec-Fetch-Site", site)
		}
		if got := crossSite(request); got != want {
			t.Errorf("crossSite(%q) = %v", site, got)
		}
	}
	post := testRequest(http.MethodPost, "/share/give", nil)
	post.Header.Set("Sec-Fetch-Site", "cross-site")
	if crossSite(post) {
		t.Error("a POST is checked by its token, not here")
	}

	h := &Server{}
	for target, page := range map[string]bool{"/readers": true, "/api/readers": false, "/api": false} {
		response := httptest.NewRecorder()
		h.notFound(response, testRequest(http.MethodGet, target, nil), reader{Username: "reader-one"})
		if html := strings.HasPrefix(response.Header().Get("Content-Type"), "text/html"); response.Code != http.StatusNotFound || html != page {
			t.Errorf("%s: %d %q", target, response.Code, response.Header().Get("Content-Type"))
		}
	}
	response = httptest.NewRecorder()
	h.notFound(response, testRequest(http.MethodPost, "/readers/approve", nil), reader{Username: "reader-one"})
	if response.Code != http.StatusNotFound || response.Header().Get("Content-Type") != "text/plain" {
		t.Errorf("a POST: %d %q", response.Code, response.Header().Get("Content-Type"))
	}
}

func TestAdminClientsNeedTheirSettings(t *testing.T) {
	if clients := (Upstreams{ABSURL: "http://abs.example.org", GrimmoryURL: "http://grimmory.example.org", GrimmoryUsername: "hub",
		GrimmoryPassword: "fixture-password", BookBridgeURL: "http://bridge.example.org"}).connect(); clients.sso != nil ||
		clients.grimmoryAdmin != nil || clients.bridgeAdmin != nil {
		t.Error("an admin client was built from today's settings alone")
	}
	// An address without its secret, or a secret without its address, builds nothing.
	for name, upstreams := range map[string]Upstreams{
		"addresses only": {AuthentikURL: "http://sso.example.org", GrimmoryURL: "http://grimmory.example.org", GrimmoryAdminUsername: "fixture-admin",
			BookBridgeURL: "http://bridge.example.org"},
		"secrets only": {AuthentikToken: "fixture-token", GrimmoryAdminUsername: "fixture-admin", GrimmoryAdminPassword: "fixture-password",
			BookBridgeAdminToken: "fixture-token"},
		"addresses that are none": {AuthentikURL: "sso", AuthentikToken: "fixture-token", GrimmoryURL: "grimmory", GrimmoryAdminUsername: "fixture-admin",
			GrimmoryAdminPassword: "fixture-password", BookBridgeURL: "bridge", BookBridgeAdminToken: "fixture-token"},
	} {
		if clients := upstreams.connect(); clients.sso != nil || clients.grimmoryAdmin != nil || clients.bridgeAdmin != nil {
			t.Errorf("%s: an admin client was built", name)
		}
	}
	clients := Upstreams{AuthentikURL: "http://sso.example.org", AuthentikToken: "fixture-token",
		GrimmoryURL: "http://grimmory.example.org", GrimmoryAdminUsername: "fixture-admin", GrimmoryAdminPassword: "fixture-password",
		BookBridgeURL: "http://bridge.example.org", BookBridgeAdminToken: "fixture-token"}.connect()
	if clients.sso == nil || clients.grimmoryAdmin == nil || clients.bridgeAdmin == nil {
		t.Errorf("admin clients were not built: %v %v %v", clients.sso != nil, clients.grimmoryAdmin != nil, clients.bridgeAdmin != nil)
	}
	// The admin clients add no polling of their own.
	if len(clients.jobs) != 2 {
		t.Errorf("jobs = %d", len(clients.jobs))
	}
}

// With none of the new settings a hub runs as it did: no part is on, and its
// workers stop when it closes.
func TestEveryPartIsOffWithoutSettings(t *testing.T) {
	h, err := Open(t.Context(), Options{ConfigPath: writeConfig(t, config{Services: []service{}}), DBPath: filepath.Join(t.TempDir(), "hub.db"),
		AdminGroup: familyAdminGroup})
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	t.Cleanup(func() {
		go func() { closed <- h.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the hub did not stop")
		}
	})
	parts := h.Parts()
	if len(parts) != 4 {
		t.Fatalf("parts = %+v", parts)
	}
	for i, name := range []string{"Join requests", "Sharing", "Notices", "Read"} {
		if parts[i].Name != name || parts[i].On {
			t.Errorf("part %d = %+v, want %s off", i, parts[i], name)
		}
	}
	if h.vault != nil || h.ListenEnabled() {
		t.Error("a hub with no secret holds a vault or plays audiobooks")
	}
	// The bookcase is drawn for a Reader as before: nothing to ask for, nothing to share.
	response := hubRequest(h, http.MethodGet, "/api/case", "reader-one", false, nil)
	if body := response.Body.String(); response.Code != http.StatusOK || strings.Contains(body, `"ask"`) || strings.Contains(body, `"share"`) ||
		strings.Contains(body, `"open"`) {
		t.Errorf("/api/case: %d %s", response.Code, body)
	}
	if response := hubRequest(h, http.MethodGet, "/", "reader-one", false, nil); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), ` data-admin="false" `) {
		t.Errorf("the bookcase page: %d", response.Code)
	}
}

// The image is built from the files the Dockerfile names one by one, so a
// page embedded here and not named there builds in a checkout and not in
// the image.
func TestTheImageCopiesEveryEmbeddedFile(t *testing.T) {
	dockerfile, err := os.ReadFile("../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	embedded := 0
	for _, source := range sources {
		if strings.HasSuffix(source, "_test.go") {
			continue
		}
		code, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(code), "\n") {
			name, found := strings.CutPrefix(line, "//go:embed ")
			if !found || strings.HasPrefix(name, "assets/") {
				continue // the assets are copied as a folder
			}
			embedded++
			if !strings.Contains(string(dockerfile), " app/"+strings.TrimSpace(name)+" ") {
				t.Errorf("%s embeds %s, which the Dockerfile does not copy", source, name)
			}
		}
	}
	if embedded < 7 {
		t.Errorf("only %d embedded files were found", embedded)
	}
}
