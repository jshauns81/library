package adapters

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestBookBridgePositionsAreReaderScoped(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/api/status/progress" ||
			r.Header.Get("Accept") != "application/json" || r.Header.Get("X-Auth-Key") != "" ||
			len(r.Header.Values("Cookie")) != 0 {
			t.Errorf("unexpected BookBridge request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		switch r.Header.Get("X-authentik-username") {
		case "":
			w.WriteHeader(http.StatusUnauthorized)
		case "test-reader":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "synthetic", Path: "/"})
			fmt.Fprint(w, `{"mappings":[{"abs_id":"fixture-audio","states":{"KoSync":{"percentage":70},"ABS":{"percentage":95}}},{"abs_id":"unrelated","states":{"KoSync":{"percentage":100}}}]}`)
		case "test-other":
			fmt.Fprint(w, `{"mappings":[{"abs_id":"fixture-audio","states":{"KoSync":{"percentage":40}}}]}`)
		default:
			t.Error("unexpected Reader")
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer upstream.Close()
	bridge, err := NewBookBridgeProgress(upstream.URL, " Test-Reader , test-other ", "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for reader, want := range map[string]float64{"TEST-READER": 0.7, "test-other": 0.4} {
		positions, err := bridge.Positions(t.Context(), reader, map[string]int{"fixture-audio": 17})
		if err != nil || positions[17].Fraction != want || len(positions) != 1 {
			t.Errorf("positions for %s = %+v, %v", reader, positions, err)
		}
	}
	positions, err := bridge.Positions(t.Context(), "unconfigured", map[string]int{"fixture-audio": 17})
	if err != nil || len(positions) != 0 {
		t.Errorf("unconfigured Reader got %+v, %v", positions, err)
	}
	if count := requests.Load(); count != 4 {
		t.Errorf("requested the feed %d times", count)
	}
}

func TestBookBridgeRejectsUnauthenticatedProgressFeed(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("X-authentik-username") != "" || len(r.Header.Values("Cookie")) != 0 {
			t.Error("sent authentication to a public feed")
		}
		fmt.Fprint(w, `{"mappings":[{"abs_id":"fixture","states":{"KoSync":{"percentage":100}}}]}`)
	}))
	defer upstream.Close()
	bridge, err := NewBookBridgeProgress(upstream.URL, "test-reader", "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if positions, err := bridge.Positions(t.Context(), "test-reader", map[string]int{"fixture": 17}); positions != nil ||
		err != (Failure{Code: "bridge_web_auth_required"}) {
		t.Errorf("unauthenticated feed = %+v, %v", positions, err)
	}
	if count := requests.Load(); count != 1 {
		t.Errorf("requested the public feed %d times", count)
	}
}

func TestBookBridgeRemoteAuthRefused(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusFound, http.StatusTemporaryRedirect} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/status/progress" {
					t.Error("followed the redirect")
					http.NotFound(w, r)
					return
				}
				switch r.Header.Get("X-Test-Reader") {
				case "":
					w.WriteHeader(http.StatusUnauthorized)
				case "test-reader":
					if status >= 300 && status < 400 {
						http.Redirect(w, r, "/login", status)
						return
					}
					w.WriteHeader(status)
				default:
					t.Error("unexpected Reader in custom auth header")
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer upstream.Close()
			bridge, err := NewBookBridgeProgress(upstream.URL, "test-reader", "X-Test-Reader", time.Second)
			if err != nil {
				t.Fatal(err)
			}
			positions, err := bridge.Positions(t.Context(), "test-reader", map[string]int{"fixture": 17})
			if positions != nil || err != (Failure{Code: "bridge_remote_auth_refused", Status: status}) {
				t.Errorf("refused remote auth = %+v, %v", positions, err)
			}
		})
	}
}

func TestBookBridgeProgressReaders(t *testing.T) {
	const base = "https://bridge.example.org"
	bridge, err := NewBookBridgeProgress(base, " Test-Reader, test-other ", "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bridge.Readers(), []string{"test-other", "test-reader"}; !slices.Equal(got, want) {
		t.Errorf("Readers() = %v, want %v", got, want)
	}
	for _, readers := range []string{"", " ", "test-reader,", ",test-reader", "test-reader, ,test-other", "Test-Reader, test-reader "} {
		if _, err := NewBookBridgeProgress(base, readers, "", time.Second); err != (Failure{Code: "invalid_bridge_readers"}) {
			t.Errorf("invalid Reader list %q returned %v", readers, err)
		}
	}
}
