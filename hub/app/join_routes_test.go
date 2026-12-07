package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Placeholder: package A (Join requests and Approve) replaces this file with the tests of its own routes.

func TestJoinPlaceholder(t *testing.T) {
	h := familyServer(t)
	if h.join != nil {
		t.Fatal("Join requests are on")
	}
	for _, target := range []string{"/readers", "/api/readers", "/api/setup"} {
		for _, admin := range []bool{false, true} {
			if response := hubRequest(h, http.MethodGet, target, "admin-reader", admin, nil); response.Code != http.StatusNotFound {
				t.Errorf("GET %s admin=%v: %d", target, admin, response.Code)
			}
		}
	}
	for _, target := range []string{"/readers/approve", "/readers/retry", "/readers/decline", "/readers/young", "/join"} {
		if response := hubRequest(h, http.MethodPost, target, "admin-reader", true, nil); response.Code != http.StatusNotFound {
			t.Errorf("POST %s: %d", target, response.Code)
		}
	}
	// The gate lets everyone through, signed in or not, on every kind of path.
	for _, target := range []string{"/", "/workshop", "/api/case", "/assets/case.js", "/healthz", "/join"} {
		request := testRequest(http.MethodGet, target, nil)
		if response := httptest.NewRecorder(); h.serveGate(response, request, reader{Username: "new-reader"}, target) || response.Body.Len() != 0 {
			t.Errorf("the gate answered %s", target)
		}
	}
	// Both pages are in the image and parse; their owner fills them.
	for _, name := range []string{"readers", "setup"} {
		var page strings.Builder
		if err := joinPages.ExecuteTemplate(&page, name, nil); err != nil || !strings.Contains(page.String(), `<main id="`+name+`">`) {
			t.Errorf("%s page: %v", name, err)
		}
	}
}
