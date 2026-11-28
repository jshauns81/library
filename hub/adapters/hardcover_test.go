package adapters

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHardcoverSeries(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Query     string
			Variables map[string]int
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/graphql" ||
			r.Header.Get("Authorization") != "Bearer synthetic-token" ||
			json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Variables["id"] != 17 {
			t.Errorf("unexpected Hardcover request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		for _, clause := range []string{"distinct_on: position", "distinct_on: [details, position]", "canonical_id:", "is_partial_book:", "users_count: desc", "book_category_id"} {
			if !strings.Contains(payload.Query, clause) {
				t.Errorf("missing query clause %q", clause)
			}
		}
		fmt.Fprint(w, `{"data":{"series":[{"id":17,"name":"Oz","author":{"name":"L. Frank Baum"},
		  "numbered":[
			{"position":3.5,"book":{"id":35,"title":"Little Wizard Stories of Oz","book_category_id":2}},
			{"position":1,"book":{"id":1,"title":"The Wonderful Wizard of Oz","book_category_id":1}},
			{"position":2.5,"book":{"id":25,"title":"A partial work","is_partial_book":true}},
			{"position":2,"book":{"id":2,"title":"A merged work","canonical_id":1}},
			{"position":1.5,"book":{"id":15,"title":"The Cowardly Lion and the Hungry Tiger","book_category_id":3}}
		  ],
		  "compilations":[{"position":1,"details":"1-3","compilation":true,"book":{"id":33,"title":"The First Three Oz Tales"}}],
		  "unnumbered":[{"book":{"id":99,"title":"An Oz Companion"}}]
		}]}}`)
	}))
	defer upstream.Close()
	adapter, err := NewHardcover(upstream.URL+"/v1/graphql", "Bearer synthetic-token", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got, err := adapter.Series(t.Context(), 17)
	if err != nil || got.Name != "Oz" || got.Author.Name != "L. Frank Baum" || len(got.Books) != 5 {
		t.Fatalf("series metadata = %+v, err = %v", got, err)
	}
	for i, id := range []int{1, 33, 15, 35, 99} {
		if got.Books[i].Book.ID != id {
			t.Fatalf("wrong position %d: %+v", i, got.Books[i])
		}
	}
	if !got.Books[1].Compilation || got.Books[1].Details != "1-3" ||
		got.Books[2].Book.Category != 3 || got.Books[3].Book.Category != 2 || *got.Books[3].Position != 3.5 {
		t.Fatalf("incorrect compilation or shorter work: %+v", got.Books)
	}
}

func TestHardcoverSearchAndBackoff(t *testing.T) {
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var payload struct {
			Variables map[string]string
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Variables["name"] != `%Oz\_\%%` {
			t.Errorf("incorrect search variables: %+v, %v", payload, err)
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer upstream.Close()
	adapter, err := NewHardcover(upstream.URL, "synthetic-token", 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Search(t.Context(), "Oz_%"); !statusIs(err, http.StatusTooManyRequests) {
		t.Fatalf("expected rate limiting, got %v", err)
	}
	if _, err := adapter.Search(t.Context(), "Oz_%"); err != (Failure{Code: "timeout"}) {
		t.Fatalf("expected cancellation during backoff, got %v", err)
	}
	if requests != 1 {
		t.Fatalf("repeated rate-limited request: %d", requests)
	}
}

func TestBookBridgePositionsAreReaderScoped(t *testing.T) {
	const linked = "1234567890abcdef1234567890abcdef"
	const unrelated = "fedcba0987654321fedcba0987654321"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-Auth-Key") != "synthetic-key" {
			t.Error("missing test reader credentials")
		}
		switch r.URL.Path {
		case "/device-sync/manifest":
			if r.Header.Get("X-Auth-User") == "test-bridge-reader" {
				fmt.Fprintf(w, `{"books":[{"abs_id":"oz-audio","content_hash":"%s"},{"abs_id":"unrelated","content_hash":"%s"}]}`, linked, unrelated)
			} else {
				fmt.Fprint(w, `{"books":[]}`)
			}
		case "/syncs/progress/" + linked:
			fmt.Fprint(w, `{"percentage":0.7}`)
		default:
			t.Errorf("requested an unrelated book: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	bridge, err := NewBookBridgeProgress(upstream.URL, `{
		"test-reader":{"username":"test-bridge-reader","key":"synthetic-key"},
		"test-other":{"username":"test-bridge-other","key":"synthetic-key"}
	}`, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for reader, want := range map[string]float64{"test-reader": 0.7, "test-other": 0, "unconfigured": 0} {
		positions, err := bridge.Positions(t.Context(), reader, map[string]int{"oz-audio": 17})
		if err != nil || positions[17].Fraction != want {
			t.Errorf("positions for %s = %+v, %v", reader, positions, err)
		}
	}
}
