package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/poll"
)

func testRequest(method, target string, body io.Reader) *http.Request {
	return testRequestWithContext(context.Background(), method, target, body)
}

func testRequestWithContext(ctx context.Context, method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequestWithContext(ctx, method, target, body)
	req.RemoteAddr = "127.0.0.1:41000"
	return req
}

func TestLoadConfig(t *testing.T) {
	cfg, err := loadConfig(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil || cfg.Title != "Library" || len(cfg.Services) == 0 || cfg.Services[0].ID != "abs" {
		t.Fatalf("unexpected embedded config: %+v, %v", cfg, err)
	}

	path := writeConfig(t, config{Title: "Test Library", Services: []service{{ID: "public"}}})
	cfg, err = loadConfig(path)
	if err != nil || cfg.Title != "Test Library" || len(cfg.Services) != 1 || cfg.Services[0].ID != "public" {
		t.Fatalf("unexpected mounted config: %+v, %v", cfg, err)
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil {
		t.Error("malformed config was accepted")
	}
	for _, body := range []string{"{}", "null", `{"title":"x"}`} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(path); err == nil {
			t.Errorf("config without services list was accepted: %s", body)
		}
	}
}

func TestStatusFiltersSharedCache(t *testing.T) {
	var calls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer target.Close()

	path := writeConfig(t, config{Services: []service{
		{ID: "public", Health: target.URL},
		{ID: "hidden", Health: target.URL, Admin: true},
		{ID: "no-health"},
	}})
	handler := &Server{configPath: path, adminGroup: "authentik Admins"}
	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 4, 12, 0, 0, 0, time.FixedZone("Fixture", 3600))
	handler.cache.Refresh(t.Context(), target.Client(), cfg.probeTargets(), &fakeClock{now: now})
	if _, updated := handler.cache.Get(); updated != now.UTC() {
		t.Fatalf("status cache timestamp = %v, want %v", updated, now.UTC())
	}
	for _, admin := range []bool{false, true, false} {
		request := testRequest(http.MethodGet, "/api/status?refresh=1", nil)
		request.Header.Set("X-authentik-username", "test-reader")
		if admin {
			request.Header.Set("X-authentik-groups", "readers|authentik Admins")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" ||
			response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected response: %d %v %s", response.Code, response.Header(), response.Body)
		}
		var body struct {
			User   reader                 `json:"user"`
			Status map[string]poll.Status `json:"status"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		wantUser := reader{Username: "test-reader", Name: "test-reader", Admin: admin}
		if body.User != wantUser {
			t.Errorf("user = %+v, want %+v", body.User, wantUser)
		}
		_, hidden := body.Status["hidden"]
		_, noHealth := body.Status["no-health"]
		public := body.Status["public"]
		if hidden != admin || noHealth || !public.Up || public.Code == nil || *public.Code != http.StatusUnauthorized {
			t.Errorf("unexpected status for admin=%t: %+v", admin, body.Status)
		}
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("ran %d probes, want one per health URL entry across all requests", got)
	}
}

func TestPageEscapesFieldsAndFiltersTiles(t *testing.T) {
	path := writeConfig(t, config{Title: "Configured Title", Services: []service{
		{
			ID: `tile" onclick="alert(1)`, Name: "<Public>", Blurb: "<script>alert(1)</script>",
			URL: "javascript:alert(1)", LAN: "https://example.org/?a=1&b=2",
		},
		{ID: "hidden", Name: "Admin Only", Admin: true},
	}})
	handler := &Server{configPath: path, title: "<Override>", adminGroup: "authentik Admins"}
	for _, admin := range []bool{false, true} {
		request := testRequest(http.MethodGet, workshopPath, nil)
		request.Header.Set("X-authentik-username", "test-reader")
		request.Header.Set("X-authentik-name", "<Reader>")
		if admin {
			request.Header.Set("X-authentik-groups", "authentik Admins")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected page response: %d %s", response.Code, response.Body)
		}
		body := response.Body.String()
		wants := []string{
			"<title>Book Hoard · &lt;Override&gt;</title>", "Hi &lt;Reader&gt;",
			`href="/outpost.goauthentik.io/sign_out"`, "Status refreshes every 20s",
		}
		if admin {
			wants = append(wants, "&lt;Public&gt;", `data-id="tile&#34; onclick=&#34;alert(1)"`,
				"&lt;script&gt;alert(1)&lt;/script&gt;", `href="#ZgotmplZ"`, `href="https://example.org/?a=1&amp;b=2"`)
		}
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("page missing %q", want)
			}
		}
		if strings.Contains(body, `id="services"`) != admin || strings.Contains(body, "Admin Only") != admin || strings.Contains(body, `class="tag">Admin`) != admin {
			t.Errorf("incorrect admin tile visibility for admin=%t", admin)
		}
	}
}

func TestEmbeddedPageAssets(t *testing.T) {
	handler := &Server{}
	for path, wantType := range map[string]string{
		"/assets/dragon-32.webp":  "image/webp",
		"/assets/dragon-192.webp": "image/webp",
		"/assets/hoard.css":       "text/css; charset=utf-8",
		"/assets/hoard.js":        "text/javascript; charset=utf-8",
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, testRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || response.Body.Len() == 0 ||
			response.Header().Get("Content-Type") != wantType ||
			response.Header().Get("Content-Security-Policy") != contentSecurityPolicy {
			t.Errorf("unexpected asset response for %s: %d %v", path, response.Code, response.Header())
		}
	}
}

func TestAssetCacheLifetimeFollowsVersion(t *testing.T) {
	handler := &Server{}
	versioned, err := assetURL("hoard.css")
	if err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]string{
		versioned:                           assetCacheImmutable,
		"/assets/hoard.css":                 assetCacheShort,
		"/assets/hoard.css?v=000000000000":  assetCacheShort,
		"/assets/hoard.css?v=":              assetCacheShort,
		"/assets/dragon-32.webp?v=mismatch": assetCacheShort,
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, testRequest(http.MethodGet, target, nil))
		if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != want {
			t.Errorf("%s: got %d %q, want 200 %q", target, response.Code, response.Header().Get("Cache-Control"), want)
		}
	}
}

func TestPagesLinkVersionedAssets(t *testing.T) {
	if len(assetVersions) < 4 {
		t.Fatalf("expected the embedded assets, got %v", assetVersions)
	}
	for path, version := range assetVersions {
		if len(version) != 12 {
			t.Errorf("%s version %q is not 12 hex characters", path, version)
		}
	}
	if _, err := assetURL("missing.css"); err == nil {
		t.Error("unknown asset name should fail template execution")
	}
	response := httptest.NewRecorder()
	(&Server{}).renderPageError(response, reader{}, http.StatusNotFound)
	body := response.Body.String()
	for _, name := range []string{"hoard.css", "hoard.js", "dragon-192.webp", "dragon-32.webp"} {
		path := "/assets/" + name
		version := assetVersions[path]
		if !strings.Contains(body, path+"?v="+version) {
			t.Errorf("page does not link %s at version %s", path, version)
		}
		for _, attr := range []string{`href="` + path + `"`, `src="` + path + `"`} {
			if strings.Contains(body, attr) {
				t.Errorf("page links unversioned %s", attr)
			}
		}
	}
}

func TestRoutes(t *testing.T) {
	handler := &Server{configPath: filepath.Join(t.TempDir(), "missing.json"), adminGroup: "authentik Admins"}
	tests := []struct {
		path string
		code int
		body string
	}{
		{"/healthz?check=1", http.StatusOK, "ok"},
		{"/api/status/", http.StatusNotFound, "not found"},
		{"/api/missing", http.StatusNotFound, "not found"},
	}
	for _, test := range tests {
		response := httptest.NewRecorder()
		req := testRequest(http.MethodGet, test.path, nil)
		req.Header.Set("X-authentik-username", "test-reader")
		handler.ServeHTTP(response, req)
		if response.Code != test.code || response.Body.String() != test.body ||
			response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Content-Type") != "text/plain" {
			t.Errorf("%s = %d %q %v", test.path, response.Code, response.Body, response.Header())
		}
	}
}

func TestAnonymousRequestsRequireSignIn(t *testing.T) {
	h := &Server{adminGroup: "test-admins"}
	for _, path := range []string{"/", "/series/search", "/series/17/books/101", "/books/reading/abs/test",
		"/books/acquisition/test", "/api", "/api/status", "/api/continue", "/api/services"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			for _, username := range []string{"", " \t "} {
				req := testRequest(method, path, nil)
				req.Header.Set("X-authentik-username", username)
				req.Header.Set("X-authentik-groups", "test-admins")
				req.Header.Set("X-authentik-name", "Spoofed Reader")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				var wantType, wantBody string
				if strings.HasPrefix(path, "/api") {
					wantType, wantBody = "text/plain", "sign in to continue"
				} else {
					wantType, wantBody = "text/html; charset=utf-8", "<h1 class=\"section-title\">Sign in to continue</h1>"
				}
				if w.Code != http.StatusUnauthorized || w.Header().Get("Content-Type") != wantType ||
					w.Header().Get("Cache-Control") != "no-store" ||
					!strings.Contains(w.Body.String(), wantBody) || strings.Contains(w.Body.String(), "Spoofed Reader") {
					t.Errorf("%s %s = %d %s %q", method, path, w.Code, w.Header().Get("Content-Type"), w.Body)
				}
			}
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, testRequest(http.MethodGet, "/healthz", nil))
	if w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Errorf("anonymous healthcheck = %d %q", w.Code, w.Body)
	}
}

func TestUnknownPagesRenderStyledNotFound(t *testing.T) {
	handler := &Server{configPath: filepath.Join(t.TempDir(), "missing.json"), adminGroup: "authentik Admins"}
	for _, path := range []string{"/missing", "/%68ealthz"} {
		response := httptest.NewRecorder()
		request := testRequest(http.MethodGet, path, nil)
		request.Header.Set("X-authentik-username", "test-reader")
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/html") ||
			!strings.Contains(response.Body.String(), "Page not found") {
			t.Errorf("%s = %d %q %v", path, response.Code, response.Body, response.Header())
		}
	}
}

func writeConfig(t *testing.T, cfg config) string {
	t.Helper()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "services.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTrustedProxiesRefuseOtherPeers(t *testing.T) {
	h := &Server{trusted: []netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")}}
	cases := []struct {
		remote, path string
		want         bool
	}{
		{"192.0.2.10:41000", "/", true},
		{"192.0.2.11:41000", "/", false},
		{"192.0.2.11:41000", "/api/services", false},
		{"127.0.0.1:41000", "/healthz", true},
		{"127.0.0.1:41000", "/", false},
		{"[::1]:41000", "/healthz", true},
		{"[::ffff:192.0.2.10]:41000", "/", true},
		{"not-an-address", "/", false},
	}
	for _, c := range cases {
		if got := h.trustedPeer(c.remote, c.path); got != c.want {
			t.Errorf("trustedPeer(%q, %q) = %v, want %v", c.remote, c.path, got, c.want)
		}
	}
	defaults := &Server{}
	for _, remote := range []string{"127.0.0.1:41000", "[::1]:41000", "[::ffff:127.0.0.1]:41000"} {
		if !defaults.trustedPeer(remote, "/") {
			t.Errorf("default rejected %s", remote)
		}
	}
	for _, remote := range []string{"127.0.0.2:41000", "198.51.100.7:41000"} {
		if defaults.trustedPeer(remote, "/") {
			t.Errorf("default accepted %s", remote)
		}
	}
	open := &Server{allowAnyPeer: true, trusted: h.trusted}
	if !open.trustedPeer("198.51.100.7:1", "/") {
		t.Error("trust-all override should accept other peers")
	}

	r := testRequest(http.MethodGet, "/api/services", nil)
	r.RemoteAddr = "192.0.2.11:41000"
	r.Header.Set("X-authentik-username", "spoofed")
	r.Header.Set("X-authentik-groups", "authentik Admins")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("spoofed identity from an untrusted peer returned %d", w.Code)
	}
}

func TestAppShellRoutesAndServiceWorkerHeaders(t *testing.T) {
	handler := &Server{}
	for _, path := range []string{"/api/listen", "/api/listen/item-one", "/trial", "/api/trial"} {
		request := testRequest(http.MethodGet, path, nil)
		request.Header.Set("X-authentik-username", "test-alpha")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound || strings.TrimSpace(response.Body.String()) != "not found" ||
			response.Header().Get("Content-Type") != "text/plain" {
			t.Errorf("%s: got %d %q %q, want the placeholder's 404", path, response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
	}

	versioned, err := assetURL("sw.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/assets/sw.js", versioned} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, testRequest(http.MethodGet, target, nil))
		if response.Code != http.StatusOK || response.Header().Get("Service-Worker-Allowed") != "/" ||
			response.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: got %d %v", target, response.Code, response.Header())
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, testRequest(http.MethodGet, "/assets/app.webmanifest", nil))
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/manifest+json" ||
		!json.Valid(response.Body.Bytes()) {
		t.Errorf("manifest: got %d %v", response.Code, response.Header())
	}
	for _, directive := range []string{"media-src 'self'", "manifest-src 'self'", "worker-src 'self'"} {
		if !strings.Contains(contentSecurityPolicy, directive) {
			t.Errorf("content security policy lacks %q", directive)
		}
	}
}
