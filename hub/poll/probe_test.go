package poll

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProbe(t *testing.T) {
	tests := []struct {
		name string
		code int
		up   bool
	}{
		{"no content", http.StatusNoContent, true},
		{"redirect without location", http.StatusFound, true},
		{"unauthorized", http.StatusUnauthorized, true},
		{"client error", 499, true},
		{"server error", http.StatusInternalServerError, false},
		{"bad gateway", http.StatusBadGateway, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.UserAgent() != "library-hub" {
					t.Errorf("probe sent method %q and user agent %q", r.Method, r.UserAgent())
				}
				w.WriteHeader(test.code)
			}))
			defer server.Close()
			result := probe(t.Context(), server.Client(), server.URL)
			if result.Up != test.up || result.Code == nil || *result.Code != test.code ||
				result.MS == nil || *result.MS < 0 || result.Error != "" {
				t.Errorf("unexpected probe result: %+v", result)
			}
		})
	}
}

func TestProbeDoesNotFollowRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/service", http.StatusFound)
			return
		}
		t.Error("probe followed the redirect")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()

	client := server.Client()
	client.CheckRedirect = CheckRedirect
	result := probe(t.Context(), client, server.URL)
	if !result.Up || result.Code == nil || *result.Code != http.StatusFound {
		t.Errorf("unexpected redirect result: %+v", result)
	}
}

func TestProbeTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 50 * time.Millisecond

	if result := probe(t.Context(), client, server.URL); result != (Status{Error: "TimeoutError"}) {
		t.Errorf("unexpected timeout result: %+v", result)
	}
}
