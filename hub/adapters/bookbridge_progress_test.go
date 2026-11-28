package adapters

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestBookBridgePositionsAreReaderScoped(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/api/status/progress" ||
			r.Header.Get("Accept") != "application/json" || r.Header.Get("X-Auth-Key") != "" {
			t.Errorf("unexpected BookBridge request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		switch r.Header.Get("Cookie") {
		case "":
			w.WriteHeader(http.StatusUnauthorized)
		case "session=synthetic-first":
			fmt.Fprint(w, `{"mappings":[{"abs_id":"fixture-audio","states":{"KoSync":{"percentage":70},"ABS":{"percentage":95}}},{"abs_id":"unrelated","states":{"KoSync":{"percentage":100}}}]}`)
		case "session=synthetic-second":
			fmt.Fprint(w, `{"mappings":[]}`)
		default:
			t.Error("unexpected session header")
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer upstream.Close()
	bridge, err := NewBookBridgeProgress(upstream.URL, `{
		"Test-Reader":{"session":"synthetic-first"},
		"test-other":{"session":"synthetic-second"}
	}`, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for reader, want := range map[string]float64{"TEST-READER": 0.7, "test-other": 0, "unconfigured": 0} {
		positions, err := bridge.Positions(t.Context(), reader, map[string]int{"fixture-audio": 17})
		if err != nil || positions[17].Fraction != want || len(positions) > 1 {
			t.Errorf("positions for %s = %+v, %v", reader, positions, err)
		}
	}
	if count := requests.Load(); count != 4 {
		t.Errorf("requested the feed %d times", count)
	}
}

func TestBookBridgeRejectsUnauthenticatedProgressFeed(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("sent the session to a public feed")
		}
		fmt.Fprint(w, `{"mappings":[{"abs_id":"fixture","states":{"KoSync":{"percentage":100}}}]}`)
	}))
	defer upstream.Close()
	bridge, err := NewBookBridgeProgress(upstream.URL, `{"reader":{"session":"synthetic"}}`, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if positions, err := bridge.Positions(t.Context(), "reader", map[string]int{"fixture": 17}); positions != nil ||
		err != (Failure{Code: "bridge_web_auth_required"}) {
		t.Errorf("unauthenticated feed = %+v, %v", positions, err)
	}
}

func TestBookBridgeRejectsAmbiguousAccounts(t *testing.T) {
	for _, accounts := range []string{
		`{"Test-Reader":{"session":"synthetic-first"},"test-reader":{"session":"synthetic-second"}}`,
		`{"test-reader ":{"session":"synthetic"}}`,
		`{"test-reader":{"session":"synthetic"},"test-other":{"session":"synthetic"}}`,
	} {
		if _, err := NewBookBridgeProgress("https://bridge.example.org", accounts, time.Second); err == nil {
			t.Error("accepted invalid reader mapping")
		}
	}
}
