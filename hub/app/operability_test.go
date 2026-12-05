package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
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
			started <- poll.BookdropObserver
			fmt.Fprint(w, `{"page":{"totalPages":0},"content":[]}`)
		case "/api/v1/bookdrop/notification":
			fmt.Fprint(w, `{"pendingCount":0,"totalCount":0,"lastUpdatedAt":"2026-01-04T12:00:00Z"}`)
		case "/api":
			fmt.Fprint(w, "[]")
		case "/healthcheck":
			fmt.Fprint(w, "OK")
		case "/rest/db/status", "/v1/graphql", "/api/status/progress":
			name := map[string]string{
				"/rest/db/status": poll.SyncthingObserver, "/v1/graphql": poll.HardcoverObserver,
				"/api/status/progress": poll.BridgeObserver,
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
	if err := db.SaveSeries(t.Context(), testSeries(t, 17, "Oz"), poll.NowUTC(poll.WallClock{})); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), 17, true); err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceMatchResults(t.Context(), absID, []store.BookMatch{
		{BookID: 101, ItemID: "fixture-audio", Audiobook: "owned", Provenance: "isbn_asin"},
	}, nil, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := db.SaveBridgePositions(t.Context(), hashSource(upstream.URL, ""), "fixture-reader",
		map[string]adapters.ReadPosition{"fixture-audio": {Fraction: 0.42, At: now}}, now); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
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
	want := []string{grimmoryID, lazyLibrarianID, bookBridgeID, poll.BookdropObserver, poll.SyncthingObserver, poll.HardcoverObserver, poll.BridgeObserver}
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
	want = []string{poll.BridgeObserver, poll.BookdropObserver, poll.HardcoverObserver, poll.SyncthingObserver}
	slices.Sort(observed)
	if !slices.Equal(observed, want) {
		t.Fatalf("started observers = %v, want %v", observed, want)
	}
	h.series.bridgeMutex.RLock()
	position := h.series.positions["fixture-reader"][101]
	h.series.bridgeMutex.RUnlock()
	if position.Fraction != 0.42 {
		t.Errorf("saved BookBridge position during refresh = %+v", position)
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
	want = []string{poll.BridgeObserver, poll.HardcoverObserver, poll.SyncthingObserver}
	if !slices.Equal(observed, want) {
		t.Fatalf("canceled observers = %v, want %v", observed, want)
	}
	if _, _, err := h.db.LoadSnapshot(t.Context(), absID, "fixture"); err == nil {
		t.Fatal("Close left the database open")
	}
}

func TestSeriesPreviewSaveFailureOmitsPrivateDetails(t *testing.T) {
	h, db := setupSeries(t)
	h.series.source = &fixtureDirectory{result: testSeries(t, 17, "Oz"), beforeReturn: func() {
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}}
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(original)
	if err := h.series.loadPreview(t.Context(), 17); err == nil {
		t.Fatal("expected preview save failure")
	}
	got := output.String()
	if !strings.Contains(got, "save series preview error_class=") || strings.Contains(got, "database is closed") {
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
	h, err := newSeriesHub(t.Context(), db, clients, poll.WallClock{})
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
			return h.catalogs[0].fetch(ctx, match.NewIndex[int](), func(adapters.CatalogBook) {})
		},
		func(ctx context.Context) error {
			files, err := h.observations.Bookdrop(ctx)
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
			id := store.JourneyBookKey(clients.jobs[2].sourceKey, "fixture") + ":ebook"
			for _, job := range clients.jobs {
				legacy := hashSource(base + "/")
				if job.id == grimmoryID {
					legacy = hashSource(base+"/", reader)
				}
				if err := db.CheckMatchSource(ctx, job.id, legacy); err != nil {
					t.Fatal(err)
				}
				var arrivals map[string][]store.Arrival
				if job.id == absID {
					arrivals = map[string][]store.Arrival{id: {{ItemID: "fixture", Ebook: true}}}
				}
				if err := db.ReplaceMatchResults(ctx, job.id, []store.BookMatch{{BookID: 1, ItemID: "fixture", Ebook: "owned"}},
					map[store.MatchIssue]bool{{BookID: 2, Source: job.id, Reason: "failed"}: true}, arrivals, journeyTestTime); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := newSeriesHub(ctx, db, clients, poll.WallClock{}); err != nil {
				t.Fatal(err)
			}
			matches, err := db.Matches(ctx)
			if err != nil || len(matches[1]) != 3 {
				t.Fatalf("legacy Matches = %+v, %v", matches, err)
			}
			issues, err := db.MatchIssues(ctx)
			if err != nil || len(issues) != 3 {
				t.Fatalf("legacy Match issues = %+v, %v", issues, err)
			}
			links, err := db.JourneyLinks(ctx, clients.jobs[2].sourceKey, store.JourneyBookKey(clients.jobs[2].sourceKey, "fixture"))
			if err != nil || len(links) != 1 {
				t.Fatalf("legacy Journey links = %+v, %v", links, err)
			}

			u.GrimmoryUsername = "another-fixture"
			if _, err := newSeriesHub(ctx, db, u.connect(), poll.WallClock{}); err != nil {
				t.Fatal(err)
			}
			matches, err = db.Matches(ctx)
			if err != nil || len(matches[1]) != 2 {
				t.Fatalf("Matches after changing Grimmory sign-in = %+v, %v", matches, err)
			}
			for _, item := range matches[1] {
				if item.Source == grimmoryID {
					t.Fatal("changed Grimmory sign-in retained a Match")
				}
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
	p := poll.New(poll.WallClock{})
	if err := p.Refresh(t.Context(), job.id, job.interval, job.fetch, nil); err == nil {
		t.Fatal("expected adapter failure")
	}
	poll.LogFailure("adapter", fmt.Errorf("%s: %s", marker, upstream.URL))
	poll.LogFailure("adapter", adapters.Failure{Code: marker})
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
	h.allowAnyPeer = true
	h.version = "0.9.0"
	h.configPath = writeConfig(t, config{Services: []service{
		{ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org"},
	}})
	h.intervals[grimmoryID] = time.Minute
	now := time.Now()
	h.poller.Seed(grimmoryID, poll.Snapshot{StaleSince: now,
		Failure: &adapters.Failure{Code: "http_error", Status: http.StatusUnauthorized}})
	h.series.observerHealth.Record(poll.BookdropObserver, adapters.Failure{Code: "missing_credentials"})
	h.series.observerHealth.Record(poll.SyncthingObserver, adapters.Failure{Code: "http_error", Status: http.StatusForbidden})
	h.series.source = &fixtureDirectory{err: adapters.Failure{Code: "http_error", Status: http.StatusTooManyRequests}}
	h.series.observerHealth.Record(poll.BridgeObserver, adapters.Failure{Code: "bridge_remote_auth_refused", Status: http.StatusUnauthorized})
	get := func(path string, admin bool, status int) string {
		t.Helper()
		req := testRequest(http.MethodGet, path, nil)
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
	hints := []string{"HUB_ALLOW_ANY_PEER=true", "Grimmory refused the hub’s sign-in (401)",
		"Set GRIMMORY_USERNAME and GRIMMORY_PASSWORD", "Check SYNCTHING_API_KEY",
		"Hardcover is limiting requests (429)", "BOOKBRIDGE_REMOTE_AUTH_HEADER"}
	for _, admin := range []bool{true, false} {
		body := get(workshopPath, admin, http.StatusOK)
		for _, hint := range hints {
			if strings.Contains(body, hint) != admin {
				t.Errorf("Admin = %v, unexpected visibility for %q", admin, hint)
			}
		}
	}
	h.allowAnyPeer = false
	h.series.observerHealth.Record(poll.SyncthingObserver, nil)
	h.series.observerHealth.Record(poll.BridgeObserver, adapters.Failure{Code: "bridge_web_auth_required"})
	body := get(workshopPath, true, http.StatusOK)
	if strings.Contains(body, hints[0]) || strings.Contains(body, "Check SYNCTHING_API_KEY") ||
		!strings.Contains(body, "BookBridge progress requires web login") {
		t.Fatal("recovery or web login requirement was not reflected in Needs attention")
	}
}

func TestBookBridgePartialFailureRetriesAndKeepsGoodProgress(t *testing.T) {
	h, db := setupSeries(t)
	entry := testSeries(t, 17, "Oz")
	if err := db.ReplaceMatchResults(t.Context(), absID,
		[]store.BookMatch{{BookID: 101, Source: absID, ItemID: "fixture-audio"}}, nil, nil, journeyTestTime); err != nil {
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
	err = h.series.refreshBridge(t.Context(), indexSeries([]store.CachedSeries{{Series: entry}}))
	if failure := poll.SafeFailure(err); failure.Code != "bridge_remote_auth_refused" || failure.Status != http.StatusUnauthorized {
		t.Fatalf("expected a retryable authentication failure, got %v", err)
	}
	if h.series.positions["fixture-ok"][101].Fraction != 0.42 || h.series.positions["fixture-denied"][101].Fraction != 0.2 {
		t.Fatal("partial failure did not preserve or update Reader progress")
	}
}

func TestNoReferrerFormRequiresSameOriginAndCSRF(t *testing.T) {
	h, _ := setupSeries(t)
	reader := reader{Username: "fixture-reader"}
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
			req := testRequest(http.MethodPost, "https://hub.example.org/series/1", strings.NewReader(form.Encode()))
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
