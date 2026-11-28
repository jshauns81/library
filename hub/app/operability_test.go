package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestOpenAndCloseWithAllObservers(t *testing.T) {
	started := make(chan string, 8)
	canceled := make(chan string, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			fmt.Fprint(w, `{"accessToken":"fixture-token"}`)
		case "/api/v1/books/page":
			fmt.Fprint(w, `{"page":{"totalElements":0,"totalPages":0},"content":[]}`)
		case "/api/v1/bookdrop/files":
			started <- bookdropObserver
			fmt.Fprint(w, `{"page":{"totalPages":0},"content":[]}`)
		case "/api":
			fmt.Fprint(w, "[]")
		case "/healthcheck":
			fmt.Fprint(w, "OK")
		case "/rest/db/status", "/v1/graphql", "/api/status/progress":
			name := map[string]string{
				"/rest/db/status": syncthingObserver, "/v1/graphql": hardcoverObserver,
				"/api/status/progress": bridgeObserver,
			}[r.URL.Path]
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				t.Errorf("read %s fixture request: %v", name, err)
				return
			}
			started <- name
			<-r.Context().Done()
			canceled <- name
		default:
			t.Errorf("unexpected fixture request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	// Open uses the public Hardcover endpoint. Route that request to the
	// fixture while keeping the production constructor and worker in use.
	fixtureURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == adapters.HardcoverEndpoint {
			r = r.Clone(r.Context())
			r.URL.Scheme, r.URL.Host, r.Host = fixtureURL.Scheme, fixtureURL.Host, fixtureURL.Host
		}
		return transport.RoundTrip(r)
	})
	defer func() { http.DefaultTransport = transport }()

	opts := Options{
		ConfigPath: writeConfig(t, config{Services: []service{}}),
		DBPath:     filepath.Join(t.TempDir(), "hub.db"),
		Upstreams: Upstreams{
			GrimmoryURL: upstream.URL, GrimmoryUsername: "fixture-reader", GrimmoryPassword: "fixture-password",
			GrimmoryBookdrop: true, LazyLibrarianURL: upstream.URL, LazyAPIKey: "fixture-key",
			SyncthingURL: upstream.URL, SyncthingAPIKey: "fixture-key", SyncthingFolders: "fixture-folder",
			HardcoverToken: "fixture-token", BookBridgeURL: upstream.URL, BookBridgeProgressReaders: "fixture-reader",
			Timeout: 30 * time.Second,
		},
	}
	db := testDB(t, opts.DBPath)
	if err := db.saveSeries(t.Context(), testSeries(t, 17, "Oz"), nowUTC(wallClock{})); err != nil {
		t.Fatal(err)
	}
	if err := db.setFollowed(t.Context(), 17, true); err != nil {
		t.Fatal(err)
	}
	if err := db.replaceMatchResults(t.Context(), absID, []bookMatch{
		{BookID: 101, ItemID: "fixture-audio", Audiobook: "owned", Provenance: "isbn_asin"},
	}, nil, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := db.db.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h, err := Open(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		h.Close()
	}()
	want := []string{grimmoryID, lazyLibrarianID, bookBridgeID, bookdropObserver, syncthingObserver, hardcoverObserver, bridgeObserver}
	if got := h.EnabledSources(); !slices.Equal(got, want) {
		t.Fatalf("enabled sources = %v, want %v", got, want)
	}
	if _, err := h.series.lookup(t.Context(), 18, true); err != errSeriesLoading {
		t.Fatalf("could not start preview load: %v", err)
	}
	var observed []string
	for range 4 {
		observed = append(observed, await(t, started))
	}
	want = []string{bridgeObserver, bookdropObserver, hardcoverObserver, syncthingObserver}
	slices.Sort(observed)
	if !slices.Equal(observed, want) {
		t.Fatalf("started observers = %v, want %v", observed, want)
	}

	closed := make(chan error, 1)
	go func() { closed <- h.Close() }()
	if err := await(t, closed); err != nil {
		t.Fatal(err)
	}
	observed = nil
	for range 3 {
		observed = append(observed, await(t, canceled))
	}
	slices.Sort(observed)
	want = []string{bridgeObserver, hardcoverObserver, syncthingObserver}
	if !slices.Equal(observed, want) {
		t.Fatalf("canceled observers = %v, want %v", observed, want)
	}
	if err := h.poller.db.db.PingContext(t.Context()); err == nil {
		t.Fatal("Close left the database open")
	}
}

func TestSeriesPreviewSaveFailureOmitsPrivateDetails(t *testing.T) {
	h, db := setupSeries(t)
	h.series.source = &fixtureDirectory{result: testSeries(t, 17, "Oz")}
	if _, err := db.db.ExecContext(t.Context(), `
		CREATE TRIGGER reject_preview BEFORE INSERT ON series_cache BEGIN
			SELECT RAISE(ABORT, 'fixture private database detail');
		END
	`); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(original)
	if err := h.series.loadPreview(t.Context(), 17); err == nil {
		t.Fatal("expected preview save failure")
	}
	got := output.String()
	if !strings.Contains(got, "save series preview error_class=") || strings.Contains(got, "fixture private database detail") {
		t.Errorf("expected sanitized preview save failure, got %q", got)
	}
}

func TestSharedGrimmoryLogin(t *testing.T) {
	var logins, expired, fetches, catalogs atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			fmt.Fprintf(w, `{"accessToken":"fixture-token-%d"}`, logins.Add(1))
			return
		}
		token := r.Header.Get("Authorization")
		if token != fmt.Sprintf("Bearer fixture-token-%d", logins.Load()) {
			t.Error("expected the shared Grimmory token")
		}
		switch r.URL.Path {
		case "/api/v1/books/page":
			if r.URL.Query().Get("page") == "" {
				fetches.Add(1)
			} else {
				catalogs.Add(1)
			}
			fmt.Fprint(w, `{"page":{"totalElements":0,"totalPages":0},"content":[]}`)
		case "/api/v1/bookdrop/files":
			switch r.URL.Query().Get("page") {
			case "0":
				fmt.Fprint(w, `{"page":{"totalPages":2},"content":[{"status":"PENDING_REVIEW","fileName":"first.epub"}]}`)
			case "1":
				if token == "Bearer fixture-token-1" {
					expired.Add(1)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				fmt.Fprint(w, `{"page":{"totalPages":2},"content":[{"status":"PENDING_REVIEW","fileName":"second.epub"}]}`)
			default:
				t.Error("unexpected Bookdrop page")
				http.NotFound(w, r)
			}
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
	h, err := newSeriesHub(t.Context(), db, clients, wallClock{})
	if err != nil {
		t.Fatal(err)
	}
	ready, start := make(chan struct{}, 3), make(chan struct{})
	results := make(chan error, 3)
	for _, call := range []func(context.Context) error{
		func(ctx context.Context) error {
			_, err := clients.jobs[0].fetch(ctx)
			return err
		},
		func(ctx context.Context) error {
			return h.catalogs[0].fetch(ctx, newMatchIndex(), func(adapters.CatalogBook) {})
		},
		func(ctx context.Context) error {
			files, err := h.observations.bookdrop(ctx)
			if err == nil && (len(files) != 2 || files[0].FileName != "first.epub" || files[1].FileName != "second.epub") {
				return fmt.Errorf("unexpected Bookdrop files: %+v", files)
			}
			return err
		},
	} {
		go func() {
			ready <- struct{}{}
			<-start
			results <- call(t.Context())
		}()
	}
	for range 3 {
		await(t, ready)
	}
	close(start)
	for range 3 {
		if err := await(t, results); err != nil {
			t.Error(err)
		}
	}
	if logins.Load() != 2 || expired.Load() != 1 || fetches.Load() != 1 || catalogs.Load() != 1 {
		t.Fatalf("Grimmory requests: %d logins, %d expiries, %d fetches, %d catalogues",
			logins.Load(), expired.Load(), fetches.Load(), catalogs.Load())
	}
	if h.lazy != clients.lazy {
		t.Fatal("series hub created a second LazyLibrarian client")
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
			if _, err := newSeriesHub(ctx, db, clients, wallClock{}); err != nil {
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
			if _, err := newSeriesHub(ctx, db, u.connect(), wallClock{}); err != nil {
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
