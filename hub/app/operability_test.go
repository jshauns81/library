package app

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func TestSharedGrimmoryLogin(t *testing.T) {
	var logins atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			logins.Add(1)
			fmt.Fprint(w, `{"accessToken":"fixture-token"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("expected the shared Grimmory token")
		}
		switch r.URL.Path {
		case "/api/v1/books/page":
			fmt.Fprint(w, `{"page":{"totalElements":0,"totalPages":0},"content":[]}`)
		case "/api/v1/bookdrop/files":
			fmt.Fprint(w, `{"page":{"totalPages":0},"content":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	u := Upstreams{GrimmoryURL: upstream.URL, GrimmoryUsername: "fixture-reader",
		GrimmoryPassword: "fixture-password", GrimmoryBookdrop: true,
		LazyLibrarianURL: "https://downloads.example.org", LazyAPIKey: "fixture-key"}
	clients := u.connect()
	_, db := setupSeries(t)
	h, err := newSeriesHub(t.Context(), db, clients)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clients.jobs[0].fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.catalogs[0].fetch(t.Context(), newMatchIndex(), func(adapters.CatalogBook) {}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.observations.bookdrop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if logins.Load() != 1 || h.lazy != clients.lazy {
		t.Fatalf("made %d Grimmory sign-ins or created a second LazyLibrarian client", logins.Load())
	}
}

func TestSeriesFingerprintPreservesLegacyMatches(t *testing.T) {
	for _, slash := range []string{"", "/"} {
		t.Run("trailing-slashes-"+fmt.Sprint(len(slash)), func(t *testing.T) {
			_, db := setupSeries(t)
			ctx := t.Context()
			const base = "https://service.example.org"
			const reader = "fixture-reader"
			u := Upstreams{ABSURL: base + slash, GrimmoryURL: base + slash,
				GrimmoryUsername: reader, LazyLibrarianURL: base + slash}
			clients := u.connect()
			saveWantedBooks(t, db, journeyTestTime, clients.jobs[2].sourceKey,
				adapters.WantedBook{Book: adapters.CatalogBook{ID: "fixture"}, Format: "ebook", State: "transit"})
			id := journeyBookKey(clients.jobs[2].sourceKey, "fixture") + ":ebook"
			for _, job := range clients.jobs {
				legacy := hashSource(base + "/")
				if job.id == grimmoryID {
					legacy = hashSource(base+"/", reader)
				}
				for _, statement := range []struct {
					sql   string
					value string
				}{
					{"INSERT INTO series_match_sources VALUES (?, ?)", legacy},
					{"INSERT INTO series_matches VALUES (1, ?, ?, 'owned', '', 'title')", "fixture"},
					{"INSERT INTO series_match_issues VALUES (2, ?, ?)", "failed"},
				} {
					if _, err := db.db.ExecContext(ctx, statement.sql, job.id, statement.value); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := db.db.ExecContext(ctx, "INSERT INTO book_journey_links VALUES (?, 'abs', 'fixture', 1, 0)", id); err != nil {
				t.Fatal(err)
			}
			if _, err := newSeriesHub(ctx, db, clients); err != nil {
				t.Fatal(err)
			}
			for _, job := range clients.jobs {
				var key string
				if err := db.db.QueryRowContext(ctx, "SELECT fingerprint FROM series_match_sources WHERE source = ?", job.id).Scan(&key); err != nil || key != job.sourceKey {
					t.Fatalf("%s fingerprints differ, error: %v", job.id, err)
				}
			}
			for table, want := range map[string]int{"series_matches": 3, "series_match_issues": 3, "book_journey_links": 1} {
				var count int
				if err := db.db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != want {
					t.Fatalf("%s count = %d, want %d, error: %v", table, count, want, err)
				}
			}

			u.GrimmoryUsername = "another-fixture"
			if _, err := newSeriesHub(ctx, db, u.connect()); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := db.db.QueryRow("SELECT count(*) FROM series_matches WHERE source = ?", grimmoryID).Scan(&count); err != nil || count != 0 {
				t.Fatalf("changed Grimmory sign-in retained %d matches, error: %v", count, err)
			}
		})
	}
}

func TestAdapterFailureLogOmitsPrivateDetails(t *testing.T) {
	const marker = "fixture-private-credential"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+marker {
			t.Error("fixture credential missing from the adapter request")
		}
		w.Header().Set("Location", "https://redirect.example.org/"+marker)
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, "fixture response body "+marker)
	}))
	defer upstream.Close()
	job := (Upstreams{ABSURL: upstream.URL, ABSToken: marker}).connect().jobs[0]
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(original) })
	p := &poller{clock: wallClock{}, data: make(map[string]snapshot)}
	if err := p.refresh(t.Context(), job); err == nil {
		t.Fatal("expected adapter failure")
	}
	logFailure("adapter", fmt.Errorf("%s: %s", marker, upstream.URL))
	logFailure("adapter", adapters.Failure{Code: marker})
	got := output.String()
	if !strings.Contains(got, "abs code=http_error status=401") || !strings.Contains(got, "error_class=") {
		t.Errorf("log lacks the failure code, status or error class: %s", got)
	}
	for _, detail := range []string{marker, upstream.URL, "redirect.example.org", "Authorization", "fixture response body"} {
		if strings.Contains(got, detail) {
			t.Error("adapter log included private request or response data")
		}
	}
}

func TestNeedsAttentionHealthHintsAndVersion(t *testing.T) {
	h, _ := setupSeries(t)
	h.version = "0.9.0"
	h.configPath = writeConfig(t, config{Services: []service{
		{ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org"},
	}})
	h.intervals[grimmoryID] = time.Minute
	now := time.Now()
	h.poller.data[grimmoryID] = snapshot{staleSince: now,
		failure: &adapters.Failure{Code: "http_error", Status: http.StatusUnauthorized}}
	h.series.observerHealth.record(bookdropObserver, adapters.Failure{Code: "missing_credentials"})
	h.series.observerHealth.record(syncthingObserver, adapters.Failure{Code: "http_error", Status: http.StatusForbidden})
	h.series.source = &fixtureDirectory{err: adapters.Failure{Code: "http_error", Status: http.StatusTooManyRequests}}
	h.series.observerHealth.record(bridgeObserver, adapters.Failure{Code: "bridge_remote_auth_refused", Status: http.StatusUnauthorized})
	get := func(path string, admin bool, status int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-authentik-username", "fixture-reader")
		if admin {
			req.Header.Set("X-authentik-groups", "test-admins")
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, req)
		if response.Code != status || response.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("%s returned %d, headers %v", path, response.Code, response.Header())
		}
		body := response.Body.String()
		if !strings.Contains(body, "<span>Version 0.9.0</span>") {
			t.Error("page footer did not show the build version")
		}
		return body
	}
	get("/series/search?q=fixture", true, http.StatusBadGateway)
	hints := []string{"HUB_TRUSTED_PROXIES is unset", "Grimmory refused the hub’s sign-in (401)",
		"Set GRIMMORY_USERNAME and GRIMMORY_PASSWORD", "Check SYNCTHING_API_KEY",
		"Hardcover is limiting requests (429)", "BOOKBRIDGE_REMOTE_AUTH_HEADER"}
	for _, admin := range []bool{true, false} {
		body := get("/", admin, http.StatusOK)
		for _, hint := range hints {
			if strings.Contains(body, hint) != admin {
				t.Errorf("Admin = %v, unexpected visibility for %q", admin, hint)
			}
		}
	}
	h.trusted = []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}
	h.series.observerHealth.record(syncthingObserver, nil)
	h.series.observerHealth.record(bridgeObserver, adapters.Failure{Code: "bridge_web_auth_required"})
	body := get("/", true, http.StatusOK)
	if strings.Contains(body, hints[0]) || strings.Contains(body, "Check SYNCTHING_API_KEY") ||
		!strings.Contains(body, "BookBridge progress requires web login") {
		t.Fatal("recovery or web login requirement was not reflected in Needs attention")
	}
}

func TestBookBridgePartialFailureRetriesAndKeepsGoodProgress(t *testing.T) {
	h, db := setupSeries(t)
	entry := testSeries(t, 17, "Oz")
	if err := db.replaceMatchResults(t.Context(), absID,
		[]bookMatch{{BookID: 101, Source: absID, ItemID: "fixture-audio"}}, nil, nil, journeyTestTime); err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-authentik-username") {
		case "", "fixture-denied":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			fmt.Fprint(w, `{"mappings":[{"abs_id":"fixture-audio","states":{"kosync":{"percentage":42}}}]}`)
		}
	}))
	defer upstream.Close()
	bridge, err := adapters.NewBookBridgeProgress(upstream.URL, "fixture-denied,fixture-ok", "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	h.series.bridge = bridge
	h.series.positions = map[string]map[int]adapters.ReadPosition{"fixture-denied": {101: {Fraction: 0.2}}}
	err = h.series.refreshBridge(t.Context(), indexSeries([]cachedSeries{{Series: entry}}))
	if failure := safeFailure(err); failure.Code != "bridge_remote_auth_refused" || failure.Status != http.StatusUnauthorized {
		t.Fatalf("expected a retryable authentication failure, got %v", err)
	}
	if h.series.positions["fixture-ok"][101].Fraction != 0.42 || h.series.positions["fixture-denied"][101].Fraction != 0.2 {
		t.Fatal("partial failure did not preserve or update Reader progress")
	}
}

func TestNoReferrerFormRequiresSameOriginAndCSRF(t *testing.T) {
	h, _ := setupSeries(t)
	reader := visitor{Username: "fixture-reader"}
	for _, tc := range []struct {
		name, origin, fetchSite string
		validToken, want        bool
	}{
		{"browser form", "null", "same-origin", true, true},
		{"omitted origin", "", "same-origin", true, true},
		{"missing fetch metadata", "null", "", true, false},
		{"cross origin", "null", "cross-site", true, false},
		{"same site", "null", "same-site", true, false},
		{"conflicting origin", "https://another.example.org", "same-origin", true, false},
		{"invalid CSRF token", "null", "same-origin", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := "wrong-token"
			if tc.validToken {
				token = h.csrfToken(reader)
			}
			form := url.Values{"csrf": {token}}
			req := httptest.NewRequest(http.MethodPost, "https://hub.example.org/series/1", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			if got := h.validPost(httptest.NewRecorder(), req, reader); got != tc.want {
				t.Errorf("form accepted = %v, want %v", got, tc.want)
			}
		})
	}
}
