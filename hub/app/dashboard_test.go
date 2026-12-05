package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
)

func TestDashboardFiltersSectionsAndEscapesProgress(t *testing.T) {
	cfg := config{Services: []service{
		{ID: absID, Name: "Audiobookshelf", URL: "https://audio.example.org/listen/"},
		{ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org/"},
		// Queue counts stay private even if the operator makes the link public.
		{ID: lazyLibrarianID, Name: "LazyLibrarian"},
		{ID: bookBridgeID, Name: "BookBridge", Admin: true, Health: "https://sync.example.org/healthcheck"},
	}}
	now := time.Date(2024, 8, 1, 12, 10, 0, 0, time.UTC)
	fraction := 0.42
	handler := &Server{
		configPath: writeConfig(t, cfg), adminGroup: "hub-admins",
		series: &seriesHub{db: testDB(t, filepath.Join(t.TempDir(), "series.db"))},
		intervals: map[string]time.Duration{
			absID: 5 * time.Minute, grimmoryID: 5 * time.Minute, lazyLibrarianID: 30 * time.Second, bookBridgeID: 30 * time.Second,
		},
		poller: newTestPoller(&fakeClock{now: now}, map[string]poll.Snapshot{
			absID: {
				UpdatedAt: now.Add(-time.Minute), StaleSince: now, Failure: &adapters.Failure{Code: "timeout"},
				Data: adapters.Data{
					Counts: []adapters.Count{{Label: "Books", Value: 7}},
					Recent: []adapters.Item{{ID: "island", Title: "Treasure Island"}},
					Readers: []adapters.Reader{
						{Username: "test-alpha", Email: "alpha@example.org", Items: []adapters.Item{
							{ID: "continue-book", Title: `<img src=x onerror="alert(1)">`, Progress: &fraction, Kind: "Audiobook"},
						}},
						{Username: "test-bravo", Email: "bravo@example.org", Items: []adapters.Item{
							{ID: "other-progress", Title: "The Time Machine", Progress: &fraction},
						}},
					},
				},
			},
			grimmoryID: {
				UpdatedAt: now,
				Data:      adapters.Data{Recent: []adapters.Item{{ID: "12", Title: "The Secret Garden"}}},
			},
			lazyLibrarianID: {
				UpdatedAt: now, Data: adapters.Data{Counts: []adapters.Count{{Label: "Wanted", Value: 13}}},
			},
			bookBridgeID: {UpdatedAt: now},
		}),
	}
	call := func(path, email, groups string) string {
		t.Helper()
		r := testRequest(http.MethodGet, path, nil)
		r.Header.Set("X-authentik-email", email)
		if email == "alpha@example.org" {
			r.Header.Set("X-authentik-username", "test-alpha")
		} else {
			r.Header.Set("X-authentik-username", "test-unknown")
		}
		r.Header.Set("X-authentik-groups", groups)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s returned %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}

	personal := call("/api/continue", "alpha@example.org", "")
	for _, forbidden := range []string{"Treasure Island", "The Time Machine", "alpha@example.org", "bravo@example.org", "test-bravo"} {
		if strings.Contains(personal, forbidden) {
			t.Errorf("personal response exposed %q", forbidden)
		}
	}
	var response struct{ Sections []continueSection }
	if err := json.Unmarshal([]byte(personal), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Sections) != 2 {
		t.Fatalf("unexpected continue sections: %s", personal)
	}
	abs, grimmory := response.Sections[0], response.Sections[1]
	if abs.Mode != "continue" || abs.UpdatedAt == nil || !abs.UpdatedAt.Equal(now.Add(-time.Minute)) ||
		abs.StaleSince == nil || abs.Failure == nil || abs.Failure.Code != "timeout" ||
		len(abs.Items) != 1 || abs.Items[0].URL != "https://audio.example.org/listen/item/continue-book" ||
		abs.Items[0].Progress == nil || *abs.Items[0].Progress != fraction {
		t.Errorf("unexpected ABS continue section: %+v", abs)
	}
	if grimmory.Mode != "recent" || len(grimmory.Items) != 1 ||
		grimmory.Items[0].URL != "https://read.example.org/book/12" {
		t.Errorf("unexpected Grimmory continue section: %+v", grimmory)
	}
	fallback := call("/api/continue", "unknown@example.org", "")
	if !strings.Contains(fallback, "Treasure Island") || strings.Contains(fallback, "other-progress") {
		t.Errorf("unexpected fallback: %s", fallback)
	}

	reading := call("/books/reading/abs/continue-book", "alpha@example.org", "")
	if !strings.Contains(reading, "In progress · 42%") || strings.Contains(reading, "Journey timeline") {
		t.Errorf("unexpected Book detail: %s", reading)
	}
	req := testRequest(http.MethodGet, "/books/reading/abs/other-progress", nil)
	req.Header.Set("X-authentik-username", "test-alpha")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusNotFound {
		t.Errorf("another Reader’s Book detail returned %d", res.Code)
	}

	for _, group := range []string{"hub-admins-copy", "readers|hub-admins"} {
		admin := group == "readers|hub-admins"
		services := call("/api/services", "alpha@example.org", group)
		if strings.Contains(services, "Wanted") != admin ||
			strings.Contains(services, `"id":"bridge"`) != admin {
			t.Errorf("unexpected services response for admin=%t: %s", admin, services)
		}
		if !strings.Contains(services, `"badge":"down"`) || !strings.Contains(services, `"label":"Books","value":7`) {
			t.Errorf("stale service did not retain its count and red badge: %s", services)
		}
		html := call(workshopPath, "alpha@example.org", group)
		if !strings.Contains(html, "&lt;img src=x") || strings.Contains(html, "Stale since") != admin ||
			!strings.Contains(html, "42%") || strings.Contains(html, "<img src=x") ||
			strings.Contains(html, "The Time Machine") {
			t.Errorf("unexpected continue rendering for admin=%t: %s", admin, html)
		}
		if strings.Contains(html, "On the way") != admin || strings.Contains(html, "Needs attention") != admin ||
			strings.Contains(html, "Wanted 13") != admin {
			t.Errorf("unexpected admin rendering for admin=%t", admin)
		}
	}
}

func TestOpenServesSavedDataWhileUpstreamRefreshRuns(t *testing.T) {
	started := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer upstream.Close()

	opts := Options{
		ConfigPath: writeConfig(t, config{Services: []service{{ID: absID, URL: "https://audio.example.org/"}}}),
		DBPath:     filepath.Join(t.TempDir(), "hub.db"),
		Upstreams: Upstreams{
			ABSURL: upstream.URL, ABSToken: "test-token", Timeout: 30 * time.Second, LibraryInterval: 5 * time.Minute,
		},
	}
	db := testDB(t, opts.DBPath)
	saved := poll.Snapshot{
		UpdatedAt: time.Now().UTC(),
		Data:      adapters.Data{Recent: []adapters.Item{{ID: "island", Title: "Treasure Island"}}},
	}
	job := opts.Upstreams.connect().jobs[0]
	if err := db.SaveSnapshot(t.Context(), job.id, job.sourceKey, saved.Data, saved.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	handler, err := Open(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()
	await(t, started)

	w := httptest.NewRecorder()
	req := testRequest(http.MethodGet, "/api/continue", nil)
	req.Header.Set("X-authentik-username", "test-reader")
	handler.ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "Treasure Island") || !strings.Contains(body, "stale_since") {
		t.Fatalf("saved snapshot unavailable during refresh: %d %s", w.Code, body)
	}
	select {
	case <-started:
		t.Fatal("request started another upstream fetch")
	default:
	}
}

func TestNeverFetchedServiceIsUnavailableNotStale(t *testing.T) {
	cfg := config{Services: []service{{ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org/"}}}
	now := time.Date(2024, 8, 1, 12, 10, 0, 0, time.UTC)
	handler := &Server{
		configPath: writeConfig(t, cfg), adminGroup: "hub-admins",
		intervals: map[string]time.Duration{grimmoryID: 5 * time.Minute},
		poller: newTestPoller(&fakeClock{now: now}, map[string]poll.Snapshot{
			grimmoryID: {StaleSince: now, Failure: &adapters.Failure{Code: "connection_error"}},
		}),
	}
	get := func(path string) string {
		t.Helper()
		r := testRequest(http.MethodGet, path, nil)
		r.Header.Set("X-authentik-username", "test-alpha")
		r.Header.Set("X-authentik-email", "alpha@example.org")
		r.Header.Set("X-authentik-groups", "hub-admins")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s returned %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if services := get("/api/services"); !strings.Contains(services, `"state":"Unavailable"`) || strings.Contains(services, `"state":"Stale"`) {
		t.Errorf("never-fetched service should be unavailable, not stale: %s", services)
	}
	if html := get(workshopPath); strings.Contains(html, "Stale since") || !strings.Contains(html, "Library unavailable") {
		t.Errorf("never-fetched library rendered as stale: %s", html)
	}
}

func TestContinueSeriesLinksPreserveInput(t *testing.T) {
	const originalURL = "/books/reading/abs/copy"
	sections := []continueSection{{ID: absID, Items: []dashboardItem{
		{Item: adapters.Item{ID: "copy"}, BookURL: originalURL},
	}}}
	got := continueWithSeriesLinks(sections, map[string]string{absID + "\x00copy": "/series/17/books/101"})
	if got[0].Items[0].BookURL != "/series/17/books/101" || got[0].Items[0].TimelineURL != "/series/17#book-101" {
		t.Fatalf("Continue links = %+v", got)
	}
	if sections[0].Items[0].BookURL != originalURL || sections[0].Items[0].TimelineURL != "" {
		t.Fatalf("Continue input changed: %+v", sections)
	}
}
