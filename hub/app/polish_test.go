package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
)

func TestOnboarding(t *testing.T) {
	for _, tc := range []struct {
		name       string
		admin      bool
		hardcover  bool
		want, omit string
	}{
		{"Admin", true, true, "Find a series</a>", "Configure a Hardcover token"},
		{"Reader", false, true, "Your Books will appear here", "Find a series</a>"},
		{"Admin without Hardcover", true, false, "Configure a Hardcover token", "Find a series</a>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := setupSeries(t)
			if tc.hardcover {
				h.series.source = &fixtureDirectory{}
			}
			req := testRequest(http.MethodGet, workshopPath, nil)
			req.Header.Set("X-authentik-username", "test-reader")
			if tc.admin {
				req.Header.Set("X-authentik-groups", "test-admins")
			}
			res := httptest.NewRecorder()
			h.ServeHTTP(res, req)
			body := res.Body.String()
			if res.Code != http.StatusOK || strings.Contains(body, "No series followed yet") != tc.admin ||
				!strings.Contains(body, tc.want) || strings.Contains(body, tc.omit) {
				t.Fatalf("unexpected onboarding (%d): %s", res.Code, body)
			}
			attention := strings.Index(body, `id="needs-attention"`)
			if tc.admin && !strings.Contains(body, `id="needs-attention" aria-labelledby="attention-title" hidden`) {
				t.Fatal("empty Needs attention should be hidden")
			}
			if !tc.admin && attention >= 0 {
				t.Fatal("Needs attention was visible to a Reader")
			}
		})
	}
}

func TestPageTime(t *testing.T) {
	at := time.Date(2026, 1, 2, 1, 4, 5, 0, time.UTC)
	browserZone := time.FixedZone("Test", -6*60*60)
	for _, tc := range []struct {
		offset time.Duration
		age    string
	}{
		{-time.Minute, "Just now"},
		{59 * time.Second, "Just now"},
		{time.Minute, "1m ago"},
		{time.Hour, "1h ago"},
		{49 * time.Hour, "2d ago"},
	} {
		got := describeTime(at, at.Add(tc.offset), browserZone)
		want := pageTime{ISO: "2026-01-02T01:04:05Z", Local: "1 Jan 2026, 19:04", Age: tc.age}
		if got != want {
			t.Errorf("time at age %s = %+v, want %+v", tc.offset, got, want)
		}
	}
	if got := formatPageTime((*time.Time)(nil), at); got != (pageTime{}) {
		t.Errorf("missing time = %+v", got)
	}
}

func TestHomeRendersRelativeTimeFromClock(t *testing.T) {
	h, _ := setupSeries(t)
	at := time.Date(2026, 1, 2, 1, 4, 5, 0, time.FixedZone("Fixture", 3600))
	h.poller = poll.New(&fakeClock{now: at.Add(2 * time.Minute)})
	h.poller.Seed(absID, poll.Snapshot{UpdatedAt: at.UTC()})
	w := httptest.NewRecorder()
	req := testRequestWithContext(t.Context(), http.MethodGet, workshopPath, nil)
	req.Header.Set("X-authentik-username", "test-reader")
	req.Header.Set("X-authentik-groups", "test-admins")
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `datetime="2026-01-02T00:04:05Z" title="2026-01-02T00:04:05Z"><span>2m ago</span>`) {
		t.Errorf("home page did not use the injected time: %d %s", w.Code, w.Body)
	}
}

func TestCollapseCompleted(t *testing.T) {
	for _, tc := range []struct {
		name            string
		count           int
		completed, want bool
	}{
		{"six series with a complete series", 6, true, false},
		{"seven series without a complete series", 7, false, false},
		{"seven series with a complete series", 7, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries := make([]nextSeries, tc.count)
			for i := range entries[:len(entries)-1] {
				entries[i] = nextSeries{Book: &seriesBookView{}, Total: 1}
			}
			if tc.completed {
				entries[len(entries)-1] = nextSeries{Total: 1, Read: 1}
			}
			if got := collapseCompleted(entries); got != tc.want {
				t.Errorf("collapseCompleted = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestNovellaOnlySeriesFilter(t *testing.T) {
	h, db := setupSeries(t)
	entry := testSeries(t, 17, "Oz")
	entry.Books = entry.Books[2:4]
	if err := db.SaveSeries(t.Context(), entry, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.SetFollowed(t.Context(), entry.ID, true); err != nil {
		t.Fatal(err)
	}
	req := testRequest(http.MethodGet, "/series/17?novels=1", nil)
	req.Header.Set("X-authentik-username", "test-reader")
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if body := res.Body.String(); res.Code != http.StatusOK || !strings.Contains(body, "No Books match this filter") ||
		!strings.Contains(body, "/series/17?novels=0") || !strings.Contains(body, "0 of 0 read") ||
		strings.Contains(body, "Little Wizard Stories") {
		t.Fatalf("unexpected filtered Series (%d): %s", res.Code, body)
	}
}

func TestStyledSeriesErrors(t *testing.T) {
	h, _ := setupSeries(t)
	h.series.source = &fixtureDirectory{}
	h.series.loading[17] = seriesLoad{err: adapters.Failure{Code: "connection_error"}}
	for i := range cap(h.series.loads) {
		h.series.loads <- i + 20
	}

	for _, tc := range []struct {
		code  int
		path  string
		title string
		admin bool
	}{
		{http.StatusNotFound, "/series/17", "Page not found", false},
		{http.StatusBadGateway, "/series/17", "Hardcover unavailable", true},
		{http.StatusServiceUnavailable, "/series/18", "Book Hoard is busy", true},
	} {
		req := testRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("X-authentik-username", "test-reader")
		if tc.admin {
			req.Header.Set("X-authentik-groups", "test-admins")
		}
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		body := res.Body.String()
		if res.Code != tc.code || !strings.Contains(body, tc.title) ||
			!strings.Contains(body, "← Home") || !strings.Contains(body, "/assets/hoard.css") {
			t.Errorf("unexpected %d error (%d): %s", tc.code, res.Code, body)
		}
	}
}
