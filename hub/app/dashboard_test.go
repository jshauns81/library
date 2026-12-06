package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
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
	// Grimmory's recently added Books are for Admins: its Service account
	// cannot learn which libraries another account opens.
	if grimmory.Mode != "recent" || len(grimmory.Items) != 0 || strings.Contains(personal, "The Secret Garden") {
		t.Errorf("unexpected Grimmory continue section: %+v", grimmory)
	}
	if admin := call("/api/continue", "alpha@example.org", "hub-admins"); !strings.Contains(admin, `"url":"https://read.example.org/book/12"`) {
		t.Errorf("an Admin is not shown Grimmory's recent Books: %s", admin)
	}
	// A Reader with no Audiobookshelf account is shown none of its Books.
	fallback := call("/api/continue", "unknown@example.org", "")
	if strings.Contains(fallback, "Treasure Island") || strings.Contains(fallback, "other-progress") || strings.Contains(fallback, "The Secret Garden") {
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
		Data: adapters.Data{
			Recent:  []adapters.Item{{ID: "island", Title: "Treasure Island", Library: "lib-shared"}},
			Readers: []adapters.Reader{{Username: "test-reader", Libraries: []string{"lib-shared"}}},
		},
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
	// The saved snapshot keeps each Book's library and each account's access.
	if w.Code != http.StatusOK || !strings.Contains(body, "Treasure Island") || !strings.Contains(body, "stale_since") || strings.Contains(body, "lib-shared") {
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

// A Reader is shown recently added Books only from the libraries their own
// Service account can open. The hub reads the Services with an account that
// opens everything, so it must filter for each Reader.
func TestRecentBooksStayInsideAReadersLibraries(t *testing.T) {
	cfg := config{
		Services: []service{
			{ID: absID, Name: "Audiobookshelf", URL: "https://audio.example.org/"},
			{ID: grimmoryID, Name: "Grimmory", URL: "https://read.example.org/"},
		},
		IdentityMappings: map[string]map[string]string{absID: {"test-mapped": "test-bravo"}},
	}
	now := time.Date(2024, 8, 1, 12, 10, 0, 0, time.UTC)
	added := func(minutes int) time.Time { return now.Add(-time.Duration(minutes) * time.Minute) }
	recent := []adapters.Item{
		{ID: "shared-1", Title: "Treasure Island", Kind: "Audiobook", Time: added(1), Library: "lib-shared"},
		{ID: "alpha-1", Title: "Kidnapped", Kind: "Audiobook", Time: added(2), Library: "lib-alpha"},
		{ID: "bravo-1", Title: "The Time Machine", Kind: "Audiobook", Time: added(3), Library: "lib-bravo"},
		{ID: "unfiled-1", Title: "The Invisible Man", Kind: "Audiobook", Time: added(4)},
	}
	// Seven more in the shared library: one Reader is shown six at most.
	for i, title := range []string{"Emma", "Persuasion", "Evelina", "Cranford", "Middlemarch", "Villette", "Shirley"} {
		recent = append(recent, adapters.Item{ID: "shared-old-" + title, Title: title, Kind: "Audiobook", Time: added(10 + i), Library: "lib-shared"})
	}
	handler := &Server{
		configPath: writeConfig(t, cfg), adminGroup: "hub-admins",
		series:    &seriesHub{db: testDB(t, filepath.Join(t.TempDir(), "series.db"))},
		intervals: map[string]time.Duration{absID: 5 * time.Minute, grimmoryID: 5 * time.Minute},
		poller: newTestPoller(&fakeClock{now: now}, map[string]poll.Snapshot{
			absID: {UpdatedAt: now, Data: adapters.Data{Recent: recent, Readers: []adapters.Reader{
				{Username: "test-alpha", Email: "alpha@example.org", Libraries: []string{"lib-shared", "lib-alpha"}},
				{Username: "test-bravo", Libraries: []string{"lib-bravo"}},
				{Username: "test-admin", AllLibraries: true},
				{Username: "test-nothing"},
			}}},
			grimmoryID: {UpdatedAt: now, Data: adapters.Data{Recent: []adapters.Item{{ID: "12", Title: "The Secret Garden", Kind: "Book", Time: added(5)}}}},
		}),
	}
	get := func(path, username, email, groups string) *httptest.ResponseRecorder {
		t.Helper()
		r := testRequest(http.MethodGet, path, nil)
		r.Header.Set("X-authentik-username", username)
		r.Header.Set("X-authentik-email", email)
		r.Header.Set("X-authentik-groups", groups)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	everything := []string{"Treasure Island", "Kidnapped", "The Time Machine", "The Invisible Man", "The Secret Garden"}
	for _, tc := range []struct {
		name, username, email, groups string
		shown                         []string
	}{
		{"a Reader with no Service account", "test-unknown", "unknown@example.org", "", nil},
		{"a Reader whose account opens no library", "test-nothing", "", "", nil},
		{"a Reader with two libraries", "test-alpha", "", "", []string{"Treasure Island", "Kidnapped"}},
		{"a Reader matched by email", "sso-alpha", "alpha@example.org", "", []string{"Treasure Island", "Kidnapped"}},
		{"a Reader with their own library only", "test-bravo", "", "", []string{"The Time Machine"}},
		{"a Reader mapped to an account", "test-mapped", "", "", []string{"The Time Machine"}},
		{"an Admin whose account opens everything", "test-admin", "", "hub-admins", everything},
		{"an Admin with no Audiobookshelf account", "test-owner", "", "hub-admins", []string{"The Secret Garden"}},
		{"an Admin whose account opens one library", "test-bravo", "", "hub-admins", []string{"The Time Machine", "The Secret Garden"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{"/api/continue", workshopPath} {
				res := get(path, tc.username, tc.email, tc.groups)
				if res.Code != http.StatusOK {
					t.Fatalf("%s = %d", path, res.Code)
				}
				body := res.Body.String()
				for _, title := range everything {
					if want := slices.Contains(tc.shown, title); strings.Contains(body, title) != want {
						t.Errorf("%s shows %q = %t, want %t", path, title, !want, want)
					}
				}
				for _, private := range []string{"lib-shared", "lib-alpha", "lib-bravo"} {
					if strings.Contains(body, private) {
						t.Errorf("%s names the library %q", path, private)
					}
				}
			}
			for id, title := range map[string]string{"shared-1": "Treasure Island", "alpha-1": "Kidnapped", "bravo-1": "The Time Machine", "unfiled-1": "The Invisible Man"} {
				want := http.StatusNotFound
				if slices.Contains(tc.shown, title) {
					want = http.StatusOK
				}
				if res := get("/books/reading/abs/"+id, tc.username, tc.email, tc.groups); res.Code != want {
					t.Errorf("the Book page of %q = %d, want %d", title, res.Code, want)
				}
			}
			want := http.StatusNotFound
			if slices.Contains(tc.shown, "The Secret Garden") {
				want = http.StatusOK
			}
			if res := get("/books/reading/grimmory/12", tc.username, tc.email, tc.groups); res.Code != want {
				t.Errorf("the Book page of the Grimmory Book = %d, want %d", res.Code, want)
			}
		})
	}

	var response struct{ Sections []continueSection }
	if err := json.Unmarshal(get("/api/continue", "test-alpha", "", "").Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Sections) != 2 || len(response.Sections[0].Items) != adapters.RecentLimit ||
		response.Sections[0].Items[0].ID != "shared-1" || response.Sections[0].Items[1].ID != "alpha-1" ||
		response.Sections[0].Items[1].URL != "https://audio.example.org/item/alpha-1" {
		t.Errorf("a Reader's recent Books are not their newest six: %+v", response.Sections)
	}
	if grimmory := response.Sections[1]; grimmory.ID != grimmoryID || grimmory.Mode != "recent" || len(grimmory.Items) != 0 || grimmory.UpdatedAt == nil {
		t.Errorf("unexpected Grimmory section for a Reader: %+v", grimmory)
	}
}
