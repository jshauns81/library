package main

import (
	"bytes"
	"encoding/base64"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/app"
)

func TestValidPort(t *testing.T) {
	for port, want := range map[string]bool{"8080": true, "1": true, "65535": true, "0": false, "65536": false, "-1": false, "": false, "http": false} {
		if got := validPort(port); got != want {
			t.Errorf("validPort(%q) = %v, want %v", port, got, want)
		}
	}
}

func TestParseTrustedProxies(t *testing.T) {
	got, err := parseTrustedProxies(" 192.0.2.10, 198.51.100.0/24 ,,2001:db8::1 ")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.0.2.10/32", "198.51.100.0/24", "2001:db8::1/128"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("prefix %d = %s, want %s", i, got[i], want[i])
		}
	}
	if empty, err := parseTrustedProxies(""); err != nil || len(empty) != 0 {
		t.Errorf("empty value: %v %v", empty, err)
	}
	if _, err := parseTrustedProxies("proxy.example.org"); err == nil {
		t.Error("a hostname was accepted")
	}
}

func TestDurationEnv(t *testing.T) {
	const name = "HUB_TEST_DURATION"
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"", time.Minute},
		{"30s", 30 * time.Second},
		{"8760h", 365 * 24 * time.Hour},
		{"0s", 0},
		{"-1ms", 0},
		{"8760h1s", 0},
		{"invalid", 0},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			t.Setenv(name, tc.raw)
			got, err := durationEnv(name, time.Minute)
			if got != tc.want || (err != nil) != (tc.want == 0) {
				t.Errorf("durationEnv(%q) = %v, %v", tc.raw, got, err)
			}
		})
	}
}

func TestLoadOptions(t *testing.T) {
	for _, name := range []string{"HUB_LIBRARY_INTERVAL", "HUB_DOWNLOAD_INTERVAL", "HUB_ADAPTER_TIMEOUT",
		"HUB_WANTED_LIMIT", "HUB_DOWNLOADING_LIMIT", "HUB_BOOKDROP_LIMIT", "GRIMMORY_BOOKDROP", "HUB_TRUSTED_PROXIES", "HUB_ALLOW_ANY_PEER",
		"HUB_KEEPER_MODE", "HUB_KEEPER_REFILE_AFTER", "HUB_KEEPER_GIVE_UP_AFTER",
		"HUB_SECRET_KEY", "HUB_LISTEN_JOIN_BYTES", "HUB_LISTEN_JOIN_KEEP", "HUB_PUSH_SUBJECT"} {
		t.Setenv(name, "")
	}
	opts, err := loadOptions()
	if err != nil || opts.Version != version || opts.Upstreams.GrimmoryBookdrop || opts.AllowAnyPeer || len(opts.TrustedProxies) != 0 ||
		opts.Upstreams.LibraryInterval != app.DefaultLibraryInterval || opts.Upstreams.Timeout != app.DefaultAdapterTimeout ||
		opts.BookdropLimit != app.DefaultBookdropLimit || opts.SecretKey != "" ||
		opts.ListenJoinBytes != 4<<30 || opts.ListenJoinKeep != 7*24*time.Hour ||
		opts.Keeper != (app.KeeperOptions{Mode: app.KeeperOff, RefileAfter: 6 * time.Hour, GiveUpAfter: 72 * time.Hour}) {
		t.Fatalf("default options were not loaded, error: %v", err)
	}
	t.Run("overrides", func(t *testing.T) {
		t.Setenv("HUB_LIBRARY_INTERVAL", "90s")
		t.Setenv("HUB_DOWNLOAD_INTERVAL", "15s")
		t.Setenv("HUB_ADAPTER_TIMEOUT", "8s")
		t.Setenv("HUB_WANTED_LIMIT", "48h")
		t.Setenv("HUB_DOWNLOADING_LIMIT", "12h")
		t.Setenv("HUB_BOOKDROP_LIMIT", "15m")
		t.Setenv("GRIMMORY_BOOKDROP", " true ")
		t.Setenv("HUB_TRUSTED_PROXIES", "192.0.2.1/32")
		t.Setenv("HUB_KEEPER_MODE", "observe")
		t.Setenv("HUB_KEEPER_REFILE_AFTER", "2h")
		t.Setenv("HUB_KEEPER_GIVE_UP_AFTER", "48h")
		secret := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
		t.Setenv("HUB_SECRET_KEY", secret)
		t.Setenv("HUB_LISTEN_JOIN_BYTES", "1048576")
		t.Setenv("HUB_LISTEN_JOIN_KEEP", "36h")
		opts, err := loadOptions()
		if err != nil || opts.SecretKey != secret || opts.ListenJoinBytes != 1<<20 || opts.ListenJoinKeep != 36*time.Hour ||
			!opts.Upstreams.GrimmoryBookdrop || len(opts.TrustedProxies) != 1 ||
			opts.Keeper != (app.KeeperOptions{Mode: app.KeeperObserve, RefileAfter: 2 * time.Hour, GiveUpAfter: 48 * time.Hour}) ||
			opts.Upstreams.LibraryInterval != 90*time.Second || opts.Upstreams.DownloadInterval != 15*time.Second ||
			opts.Upstreams.Timeout != 8*time.Second || opts.WantedLimit != 48*time.Hour ||
			opts.DownloadingLimit != 12*time.Hour || opts.BookdropLimit != 15*time.Minute {
			t.Fatalf("environment overrides were not loaded, error: %v", err)
		}
	})
	t.Run("explicit trust-all override", func(t *testing.T) {
		t.Setenv("HUB_TRUSTED_PROXIES", "192.0.2.1/32")
		t.Setenv("HUB_ALLOW_ANY_PEER", "true")
		opts, err := loadOptions()
		if err != nil || !opts.AllowAnyPeer {
			t.Fatalf("trust-all override was not loaded, error: %v", err)
		}
	})
	for _, name := range []string{"HUB_LIBRARY_INTERVAL", "HUB_DOWNLOAD_INTERVAL", "HUB_ADAPTER_TIMEOUT",
		"HUB_WANTED_LIMIT", "HUB_DOWNLOADING_LIMIT", "HUB_BOOKDROP_LIMIT", "GRIMMORY_BOOKDROP", "HUB_TRUSTED_PROXIES", "HUB_ALLOW_ANY_PEER",
		"HUB_KEEPER_MODE", "HUB_KEEPER_REFILE_AFTER", "HUB_KEEPER_GIVE_UP_AFTER",
		"HUB_SECRET_KEY", "HUB_LISTEN_JOIN_BYTES", "HUB_LISTEN_JOIN_KEEP", "HUB_PUSH_SUBJECT"} {
		t.Run(name, func(t *testing.T) {
			const value = "fixture-invalid-value"
			t.Setenv(name, value)
			_, err := loadOptions()
			if err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), value) {
				t.Error("expected validation to identify the setting")
			}
		})
	}
}

func TestAccessLogSkipsHealthAndOmitsRequestDetails(t *testing.T) {
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(original) })
	handler := accessLog(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, path := range []string{"/healthz", "/fixture-path?token=fixture-credential"} {
		req := httptest.NewRequest(http.MethodGet, path, strings.NewReader("fixture-body"))
		req.Header.Set("Authorization", "Bearer fixture-header")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusNoContent {
			t.Fatalf("status = %d", res.Code)
		}
	}
	if got := output.String(); strings.Count(got, "HTTP request") != 1 || strings.Contains(got, "fixture-") {
		t.Error("health check or private request data was logged")
	}
}

func TestStartupLog(t *testing.T) {
	var output bytes.Buffer
	logger := log.New(&output, "", 0)
	opts := app.Options{Version: "0.9.0", DBPath: "/data/hub.db", AllowAnyPeer: true}
	logStartup(logger, "8080", opts, []string{"grimmory", "Bookdrop"})
	for _, part := range []string{"WARNING: HUB_ALLOW_ANY_PEER=true", `version="0.9.0"`, "Listen is off: HUB_SECRET_KEY is not set",
		"port=8080", `db_path="/data/hub.db"`, `sources="grimmory, Bookdrop"`, "trusted_proxies=trust-all", "keeper=off"} {
		if !strings.Contains(output.String(), part) {
			t.Errorf("startup log missing %q", part)
		}
	}
	output.Reset()
	opts.AllowAnyPeer = false
	opts.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}
	opts.DBPath = "https://fixture.example.org/?token=fixture-credential"
	opts.SecretKey = "fixture-secret-key"
	logStartup(logger, "8080", opts, nil)
	if got := output.String(); !strings.Contains(got, "trusted_proxies=restricted") || strings.Contains(got, "Listen is off") ||
		strings.Contains(got, "WARNING") || strings.Contains(got, "fixture") || strings.Contains(got, "192.0.2.1") {
		t.Error("restricted startup exposed configuration details or warned incorrectly")
	}
}

// The settings of Join requests, Sharing, Notices and Read are all optional:
// none set leaves every one of them empty.
func TestLoadFamilyOptions(t *testing.T) {
	names := []string{"AUTHENTIK_URL", "AUTHENTIK_TOKEN", "HUB_READER_GROUP", "HUB_JOIN_PATH", "HUB_PERSONAL_EBOOK_ROOT", "HUB_PERSONAL_AUDIO_ROOT",
		"GRIMMORY_ADMIN_USERNAME", "GRIMMORY_ADMIN_PASSWORD", "BOOKBRIDGE_ADMIN_TOKEN", "HUB_PUSH_SUBJECT", "HUB_SECRET_KEY"}
	for _, name := range names {
		t.Setenv(name, "")
	}
	opts, err := loadOptions()
	if err != nil || opts.ReaderGroup != "" || opts.JoinPath != "" || opts.PersonalEbookRoot != "" || opts.PersonalAudioRoot != "" ||
		opts.PushSubject != "" || opts.Upstreams.AuthentikURL != "" || opts.Upstreams.AuthentikToken != "" ||
		opts.Upstreams.GrimmoryAdminUsername != "" || opts.Upstreams.GrimmoryAdminPassword != "" || opts.Upstreams.BookBridgeAdminToken != "" {
		t.Fatalf("unset settings were not empty, error: %v", err)
	}

	t.Setenv("AUTHENTIK_URL", " http://authentik-server:9000 ")
	t.Setenv("AUTHENTIK_TOKEN", "fixture-sso-token")
	t.Setenv("HUB_READER_GROUP", " Family ")
	t.Setenv("HUB_JOIN_PATH", "/book-hoard/join/")
	t.Setenv("HUB_PERSONAL_EBOOK_ROOT", "/books/readers/")
	t.Setenv("HUB_PERSONAL_AUDIO_ROOT", "/audiobooks/readers")
	t.Setenv("GRIMMORY_ADMIN_USERNAME", "fixture-admin")
	t.Setenv("GRIMMORY_ADMIN_PASSWORD", "fixture-password")
	t.Setenv("BOOKBRIDGE_ADMIN_TOKEN", "fixture-bridge-token")
	t.Setenv("HUB_PUSH_SUBJECT", "https://library.example.org")
	opts, err = loadOptions()
	if err != nil || opts.ReaderGroup != "Family" || opts.JoinPath != "book-hoard/join" || opts.PersonalEbookRoot != "/books/readers" ||
		opts.PersonalAudioRoot != "/audiobooks/readers" || opts.PushSubject != "https://library.example.org" {
		t.Fatalf("options = %+v %+v %+v %+v %+v, error: %v", opts.ReaderGroup, opts.JoinPath, opts.PersonalEbookRoot, opts.PersonalAudioRoot, opts.PushSubject, err)
	}
	if u := opts.Upstreams; u.AuthentikURL != "http://authentik-server:9000" || u.AuthentikToken != "fixture-sso-token" ||
		u.GrimmoryAdminUsername != "fixture-admin" || u.GrimmoryAdminPassword != "fixture-password" || u.BookBridgeAdminToken != "fixture-bridge-token" {
		t.Error("the admin connections were not loaded")
	}
	t.Setenv("HUB_PUSH_SUBJECT", "mailto:library@example.org")
	if opts, err = loadOptions(); err != nil || opts.PushSubject != "mailto:library@example.org" {
		t.Errorf("a mailto: subject: %q, %v", opts.PushSubject, err)
	}
}

func TestStartupNamesEachPartThatIsOff(t *testing.T) {
	var output bytes.Buffer
	logger := log.New(&output, "", 0)
	logParts(logger, []app.Part{{Name: "Join requests"}, {Name: "Sharing", On: true}, {Name: "Notices"}, {Name: "Read"}})
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("log = %q", output.String())
	}
	for i, part := range []string{"Join requests", "Notices", "Read"} {
		if !strings.HasPrefix(lines[i], part+": off. Needs HUB_SECRET_KEY") || !strings.HasSuffix(lines[i], ".") {
			t.Errorf("line %d = %q", i, lines[i])
		}
	}
	if strings.Contains(output.String(), "Sharing") {
		t.Error("a part that is on was logged as off")
	}
	// Every part the hub reports has its line.
	handler, err := app.Open(t.Context(), app.Options{ConfigPath: filepath.Join(t.TempDir(), "missing.json"), DBPath: filepath.Join(t.TempDir(), "hub.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()
	for _, part := range handler.Parts() {
		if partNeeds[part.Name] == "" {
			t.Errorf("no start-up line for %s", part.Name)
		}
	}
}

func TestHealthy(t *testing.T) {
	for _, tc := range []struct {
		code int
		want bool
	}{{http.StatusOK, true}, {http.StatusServiceUnavailable, false}, {http.StatusFound, false}} {
		t.Run(http.StatusText(tc.code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/healthz" {
					t.Error("health check followed the redirect")
					return
				}
				if tc.code == http.StatusFound {
					http.Redirect(w, r, "/unexpected", tc.code)
					return
				}
				w.WriteHeader(tc.code)
			}))
			defer server.Close()
			_, port, err := net.SplitHostPort(server.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			if got := healthy(port); got != tc.want {
				t.Errorf("healthy() = %v, want %v", got, tc.want)
			}
		})
	}
	if healthy("0") {
		t.Error("unreachable hub reported healthy")
	}
}
