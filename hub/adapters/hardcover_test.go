package adapters

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/match"
)

func TestHardcoverReadingLookupIncludesNumberedTitles(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Variables struct {
				Where struct {
					Filters []struct {
						Title map[string]string
					} `json:"_or"`
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode Hardcover query: %v", err)
		}
		for _, filter := range request.Variables.Where.Filters {
			if filter.Title["_ilike"] == "The Moth Gate,%" {
				fmt.Fprint(w, `{"data":{"books":[{"id":32,"title":"The Moth Gate, Part 2"}]}}`)
				return
			}
		}
		fmt.Fprint(w, `{"data":{"books":[]}}`)
	}))
	defer upstream.Close()
	h, err := NewHardcover(upstream.URL, "fixture-token", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	books, err := h.ReadingBooks(t.Context(), match.Identity{Title: "The Moth Gate, Part 2 (Unabridged)", Authors: []string{"Example Writer"}})
	if err != nil || len(books) != 1 || books[0].ID != 32 {
		t.Fatalf("ReadingBooks = %+v, %v, want the numbered Book", books, err)
	}
}

func TestHardcoverSeriesPagination(t *testing.T) {
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Variables map[string]int
		}
		page := int(requests.Add(1) - 1)
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || page > 1 ||
			request.Variables["offset"] != page*seriesPageSize || request.Variables["limit"] != seriesPageSize {
			t.Errorf("unexpected Hardcover page %d: %v, %v", page, request.Variables, err)
			http.Error(w, "bad page", http.StatusBadRequest)
			return
		}
		// A full unnumbered group must trigger another page even when the
		// numbered group has fewer than the limit.
		var numbered, unnumbered []SeriesBook
		switch page {
		case 0:
			for id := 1; id <= seriesPageSize; id++ {
				var book SeriesBook
				book.Book.ID, book.Book.Title = id, fmt.Sprintf("Fixture Book %d", id)
				unnumbered = append(unnumbered, book)
			}
		case 1:
			position := 1.0
			for _, id := range []int{seriesPageSize + 1, seriesPageSize} {
				var book SeriesBook
				book.Book.ID, book.Book.Title = id, fmt.Sprintf("Fixture Book %d", id)
				book.Position = &position
				numbered = append(numbered, book)
			}
		}
		err := json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{"series": []any{map[string]any{
				"id": 17, "name": "Fixture Series", "numbered": numbered, "unnumbered": unnumbered,
			}}},
		})
		if err != nil {
			t.Error(err)
		}
	}))
	defer upstream.Close()
	h, err := NewHardcover(upstream.URL, "fixture-token", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.Series(t.Context(), 17)
	if err != nil || requests.Load() != 2 || len(got.Books) != seriesPageSize+1 {
		t.Fatalf("got %d Books in %d requests, error = %v", len(got.Books), requests.Load(), err)
	}
	for i, book := range got.Books {
		want := i
		if i == 0 {
			want = seriesPageSize + 1
		}
		if book.Book.ID != want {
			t.Errorf("Book at index %d = %d, want %d", i, book.Book.ID, want)
		}
	}
}

func TestHardcoverSeries(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Query     string
			Variables map[string]int
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/graphql" ||
			r.Header.Get("Authorization") != "Bearer synthetic-token" ||
			json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Variables["id"] != 17 || payload.Variables["limit"] != 100 {
			t.Errorf("unexpected Hardcover request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		for _, clause := range []string{
			"numbered: book_series(limit: $limit", "compilations: book_series(distinct_on: details", "collections: book_series(distinct_on: book_id",
			`details: {_is_null: false, _neq: ""}`, `_or: [{details: {_is_null: true}}, {details: {_eq: ""}}]`,
			`contributor_role: {slug: {_eq: "author"}}`, "canonical_id:", "is_partial_book:", "users_count: desc", "book_category_id",
			"distinct_on: series_id", "position details compilation series { id name books_count canonical_id }",
		} {
			if !strings.Contains(payload.Query, clause) {
				t.Errorf("missing query clause %q", clause)
			}
		}
		fmt.Fprint(w, `{"data":{"series":[{"id":17,"name":"Oz","author":{"name":"L. Frank Baum"},
		  "numbered":[
			{"position":3,"book":{"id":3,"title":"Ozma of Oz","book_category_id":1,"book_series":[
			  {"position":3,"series":{"id":17,"name":"Oz","books_count":8}},
			  {"position":4.5,"series":{"id":18,"name":"Example Collection","books_count":20}}
			]}},
			{"position":3.5,"book":{"id":35,"title":"Little Wizard Stories of Oz","book_category_id":2}},
			{"position":1,"book":{"id":41,"title":"Der Zauberer von Oz","book_category_id":1,"editions":[{"isbn_13":"978-3-00-000000-1"}]}},
			{"position":1,"book":{"id":1,"title":"The Wonderful Wizard of Oz","book_category_id":1,
			  "editions":[{"isbn_13":"9783000000002"},{"isbn_10":"0000000000"}]}},
			{"position":1,"book":{"id":42,"title":"The Annotated Wizard of Oz","book_category_id":1,"editions":[{"isbn_13":"9780000000003"}]}},
			{"position":2.5,"book":{"id":25,"title":"A partial work","is_partial_book":true}},
			{"position":2,"book":{"id":2,"title":"A merged work","canonical_id":1}},
			{"position":1.5,"book":{"id":15,"title":"The Cowardly Lion and the Hungry Tiger","book_category_id":3}}
		  ],
		  "compilations":[{"position":null,"details":"1–3","compilation":true,"book":{"id":33,"title":"The First Three Oz Tales"}}],
		  "unnumbered":[{"book":{"id":99,"title":"An Oz Companion"}},{"book":{"id":98,"title":"Oz-Begleiter","editions":[{"isbn_10":"3-00-000000-0"}]}}],
		  "collections":[
		    {"details":null,"compilation":true,"book":{"id":100,"title":"Collection Without a Range"}},
		    {"details":"","compilation":true,"book":{"id":101,"title":"Another Collection Without a Range"}}
		  ]
		}]}}`)
	}))
	defer upstream.Close()
	adapter, err := NewHardcover(upstream.URL+"/v1/graphql", "Bearer synthetic-token", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// Hardcover lists every Book at a Position, most read first; the engine
	// keeps the first English one, so the German record and the less read
	// English one at Position 1 both stay out.
	got, err := adapter.Series(t.Context(), 17)
	if err != nil || got.Name != "Oz" || got.Author.Name != "L. Frank Baum" || len(got.Books) != 8 {
		t.Fatalf("series metadata = %+v, err = %v", got, err)
	}
	for i, id := range []int{1, 15, 3, 33, 35, 99, 100, 101} {
		if got.Books[i].Book.ID != id {
			t.Fatalf("wrong position %d: %+v", i, got.Books[i])
		}
	}
	if !got.Books[3].Compilation || got.Books[3].Details != "1–3" || got.Books[3].Position != nil ||
		got.Books[1].Book.Category != 3 || got.Books[4].Book.Category != 2 || *got.Books[4].Position != 3.5 {
		t.Fatalf("incorrect compilation or shorter work: %+v", got.Books)
	}
	if memberships := got.Books[2].Book.Series; len(memberships) != 2 || memberships[1].Series.ID != 18 ||
		memberships[1].Position == nil || *memberships[1].Position != 4.5 {
		t.Fatalf("incorrect cross memberships: %+v", memberships)
	}
}

func TestHardcoverSearchAndBackoff(t *testing.T) {
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var payload struct {
			Variables map[string]string
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Variables["query"] != "Oz_%" {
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

func TestHardcoverSearchKeepsTheRankedOrder(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct{ Query string }
		_ = json.NewDecoder(r.Body).Decode(&payload)
		switch {
		case strings.Contains(payload.Query, "_ilike"), strings.Contains(payload.Query, "_regex"):
			w.WriteHeader(http.StatusForbidden)
		case strings.Contains(payload.Query, `query_type: "Series"`):
			fmt.Fprint(w, `{"data":{"search":{"ids":["18","17",44]}}}`)
		default:
			fmt.Fprint(w, `{"data":{"series":[{"id":17,"name":"Oz","author":{"name":"L. Frank Baum"},"top":[{"book":{"users_count":90}}]},{"id":18,"name":"Land of Oz","top":[]}]}}`)
		}
	}))
	defer upstream.Close()
	adapter, err := NewHardcover(upstream.URL, "synthetic-token", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	found, err := adapter.Search(t.Context(), "oz")
	if err != nil || len(found) != 2 || found[0].ID != 18 || found[1].ID != 17 || found[1].Author.Name != "L. Frank Baum" || found[1].Readers() != 90 || found[0].Readers() != 0 {
		t.Fatalf("Search = %+v, %v", found, err)
	}
}
