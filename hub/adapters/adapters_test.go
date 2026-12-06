package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fixtures(t *testing.T, w http.ResponseWriter, name string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(body)
}

func TestAudiobookshelf(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("wrong ABS token")
		}
		switch r.URL.Path {
		case "/abs/api/libraries":
			fixtures(t, w, "abs-libraries.json")
		case "/abs/api/libraries/audio/items", "/abs/api/libraries/spoken/items":
			query := r.URL.Query()
			if query.Get("sort") != "addedAt" || query.Get("desc") != "1" || query.Get("limit") != "6" || query.Get("minified") != "1" {
				t.Errorf("unexpected item query %v", query)
			}
			if strings.Contains(r.URL.Path, "/spoken/") {
				fixtures(t, w, "abs-spoken.json")
			} else {
				fixtures(t, w, "abs-items.json")
			}
		case "/abs/api/libraries/podcasts/items":
			fmt.Fprint(w, `{"total":4,"results":[]}`)
		case "/abs/api/users":
			fixtures(t, w, "abs-users.json")
		case "/abs/api/users/alpha":
			fixtures(t, w, "abs-progress.json")
		case "/abs/api/users/bravo":
			fmt.Fprint(w, `{"mediaProgress":[]}`)
		default:
			t.Errorf("unexpected request for %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	a, err := NewAudiobookshelf(upstream.URL+"/abs/", "fixture-token", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	data, err := a.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(data.Counts, []Count{{"Books", 20}, {"Podcasts", 4}}) ||
		len(data.Recent) != 2 || data.Recent[0].ID != "treasure-audio" || data.Recent[1].Kind != "Ebook" {
		t.Fatalf("unexpected ABS catalog: %+v", data)
	}
	if len(data.Readers) != 2 || data.Readers[0].Email != "alpha@example.org" || len(data.Readers[0].Items) != 2 ||
		len(data.Readers[1].Items) != 0 {
		t.Fatalf("unexpected ABS readers: %+v", data.Readers)
	}
	books := data.Readers[0].Items
	if books[0].Kind != "Ebook" || *books[0].Progress != .42 || books[1].Kind != "Audiobook" || *books[1].Progress != .27 {
		t.Errorf("unexpected progress: %+v", books)
	}
	if position := data.Readers[0].SeriesProgress["poems-audio"]; !position.Finished || position.Fraction != .77 {
		t.Errorf("unexpected finished audiobook: %+v", position)
	}
	// Each recently added Book carries its library, and each account the
	// libraries it can open, so the hub can filter for one Reader.
	if data.Recent[0].Library != "spoken" || data.Recent[1].Library != "audio" {
		t.Errorf("recent Books lost their libraries: %+v", data.Recent)
	}
	alpha, bravo := data.Readers[0], data.Readers[1]
	if alpha.AllLibraries || !slices.Equal(alpha.Libraries, []string{"spoken"}) || !bravo.AllLibraries || len(bravo.Libraries) != 0 {
		t.Errorf("unexpected library access: %+v, %+v", alpha, bravo)
	}
}

func TestGrimmory(t *testing.T) {
	var logins, pages atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			logins.Add(1)
			var login map[string]string
			if err := json.NewDecoder(r.Body).Decode(&login); err != nil || r.Method != http.MethodPost ||
				login["username"] != "fixture-reader" || login["password"] != "fixture-password" {
				t.Error("wrong Grimmory login request")
			}
			fixtures(t, w, "grimmory-login.json")
		case "/api/v1/books/page":
			query := r.URL.Query()
			if query.Get("sort") != "-addedOn" || query.Get("size") != "6" ||
				r.Header.Get("Authorization") != "Bearer fixture-access" {
				t.Error("wrong Grimmory library request")
			}
			if pages.Add(1) == 3 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fixtures(t, w, "grimmory-page.json")
		default:
			t.Errorf("unexpected request for %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	g, err := NewGrimmory(upstream.URL, "fixture-reader", "fixture-password", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		data, err := g.Fetch(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(data.Counts, []Count{{"Books", 12}}) || len(data.Recent) != 2 ||
			data.Recent[0].ID != "12" || data.Recent[0].Author != "Example Fiction Author" || data.Recent[1].Title != "The Secret Garden" ||
			len(data.Readers) != 0 || data.Recent[0].Progress != nil {
			t.Fatalf("unexpected Grimmory data: %+v", data)
		}
	}
	if logins.Load() != 2 || pages.Load() != 4 {
		t.Errorf("saw %d logins and %d page requests", logins.Load(), pages.Load())
	}
}

func TestLazyLibrarian(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/lazylibrarian/api" || q.Get("apikey") != "test+key&?" {
			t.Error("wrong LazyLibrarian API request")
		}
		if q.Get("cmd") == "getHistory" {
			fixtures(t, w, "lazylibrarian-history.json")
			return
		}
		if q.Get("cmd") == "getBook" {
			if q.Get("id") == "garden" {
				fmt.Fprint(w, `{"book":[{"BookID":"garden","hc_id":"41","ASIN":"B0000000SG"}]}`)
			} else {
				fmt.Fprint(w, `{"book":[]}`)
			}
			return
		}
		if q.Get("cmd") != "getAllBooks" {
			t.Error("unexpected LazyLibrarian command")
		}
		switch {
		case q.Get("status") == "Wanted":
			fixtures(t, w, "lazylibrarian-wanted.json")
		case q.Get("audiostatus") == "Wanted":
			fixtures(t, w, "lazylibrarian-wanted-audio.json")
		case q.Get("status") == "Snatched":
			fixtures(t, w, "lazylibrarian-snatched.json")
		case q.Get("audiostatus") == "Snatched":
			fmt.Fprint(w, `[]`)
		default:
			t.Error("unexpected LazyLibrarian status filter")
		}
	}))
	defer upstream.Close()
	l, err := NewLazyLibrarian(upstream.URL+"/lazylibrarian", "test+key&?", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	data, err := l.Fetch(t.Context())
	if err != nil || !slices.Equal(data.Counts, []Count{{"Wanted", 3}, {"Snatched", 1}}) || calls.Load() != 9 {
		t.Fatalf("unexpected LazyLibrarian data: %+v (%v), %d calls", data, err, calls.Load())
	}
	var got []string
	for _, book := range data.WantedBooks {
		value := book.Book.ID + "/" + book.Format + "/" + book.State
		if book.Failed {
			value += "/failed"
		}
		got = append(got, value)
	}
	if want := []string{"garden/ebook/wanted/failed", "time-machine/ebook/wanted", "garden/audiobook/wanted", "island/audiobook/wanted", "sherlock/ebook/transit"}; !slices.Equal(got, want) {
		t.Fatalf("per-Format observations = %v, want %v", got, want)
	}
	cached, err := l.Fetch(t.Context())
	if err != nil || calls.Load() != 14 || len(cached.WantedBooks) != len(data.WantedBooks) {
		t.Fatalf("cached poll issued %d total calls, error %v", calls.Load(), err)
	}
	for _, index := range []int{0, 2} {
		book := cached.WantedBooks[index].Book
		if book.HardcoverID != 41 || !slices.Equal(book.ASINs, []string{"B0000000SG"}) {
			t.Fatalf("cached metadata for either Format = %+v", book)
		}
	}
}

func TestLazyLibrarianBoundsDetailsRequestsForNewBooks(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cmd") != "getBook" {
			t.Error("unexpected LazyLibrarian command")
		}
		calls.Add(1)
		fmt.Fprint(w, `{"book":[]}`)
	}))
	t.Cleanup(upstream.Close)
	lazy, err := NewLazyLibrarian(upstream.URL, "test-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var books []WantedBook
	for i := range lazyDetailBatch + 1 {
		books = append(books, WantedBook{Book: CatalogBook{ID: fmt.Sprintf("book-%d", i)}})
	}
	lazy.enrichWantedBooks(t.Context(), books)
	lazy.enrichWantedBooks(t.Context(), books)
	if got := calls.Load(); got != lazyDetailBatch {
		t.Fatalf("details request count = %d, want %d in one window", got, lazyDetailBatch)
	}
	lazy.nextDetails = time.Time{}
	lazy.enrichWantedBooks(t.Context(), books)
	if got := calls.Load(); got != lazyDetailBatch+1 {
		t.Fatalf("details request count = %d after the next window", got)
	}
}

func TestBookBridge(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthcheck" || r.Method != http.MethodGet {
			t.Error("unexpected BookBridge health request")
		}
		fixtures(t, w, "bookbridge-health.txt")
	}))
	defer upstream.Close()
	b, err := NewBookBridge(upstream.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestAdapterFailures(t *testing.T) {
	factories := map[string]func(string, time.Duration) (Source, error){
		"abs": func(base string, timeout time.Duration) (Source, error) {
			return NewAudiobookshelf(base, "test-token", timeout)
		},
		"grimmory": func(base string, timeout time.Duration) (Source, error) {
			return NewGrimmory(base, "test-reader", "test-password", timeout)
		},
		"lazylibrarian": func(base string, timeout time.Duration) (Source, error) {
			return NewLazyLibrarian(base, "test-api-key", timeout)
		},
		"bookbridge": func(base string, timeout time.Duration) (Source, error) {
			return NewBookBridge(base, timeout)
		},
	}
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    Failure
	}{
		{"HTTP error", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "fixture-private-error", http.StatusForbidden)
		}, Failure{"http_error", http.StatusForbidden}},
		{"invalid response", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"fixture-private-error":"credential"}`)
		}, Failure{"invalid_response", 0}},
		{"timeout", func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		}, Failure{"timeout", 0}},
	}
	for name, create := range factories {
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				upstream := httptest.NewServer(tc.handler)
				defer upstream.Close()
				timeout := time.Second
				if tc.want.Code == "timeout" {
					timeout = 40 * time.Millisecond
				}
				s, err := create(upstream.URL, timeout)
				if err != nil {
					t.Fatal(err)
				}
				_, err = s.Fetch(t.Context())
				var got Failure
				if !errors.As(err, &got) || got != tc.want || err.Error() != tc.want.Code {
					t.Fatalf("failure = %v, want %+v", err, tc.want)
				}
			})
		}
	}
}

func TestAdapterDoesNotFollowRedirect(t *testing.T) {
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("adapter followed redirect to another server")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer sink.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	defer upstream.Close()
	l, err := NewLazyLibrarian(upstream.URL, "fixture-private-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Fetch(context.Background()); !statusIs(err, http.StatusFound) || strings.Contains(err.Error(), "fixture-private-key") {
		t.Fatalf("unexpected failure: %v", err)
	}
}

func TestAudiobookshelfKeepsAllContinueItemsInActivityOrder(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/libraries":
			fmt.Fprint(w, `{"libraries":[]}`)
		case "/api/users":
			fmt.Fprint(w, `{"users":[{"id":"alpha","username":"test-alpha","isActive":true}]}`)
		case "/api/users/alpha":
			var progress []string
			for i := range 9 {
				progress = append(progress, fmt.Sprintf(`{"libraryItemId":"book-%d","mediaItemType":"book","displayTitle":"Book %d","progress":0.5,"lastUpdate":%d}`, i, i, 1722679200000+int64(i)))
			}
			fmt.Fprintf(w, `{"mediaProgress":[%s]}`, strings.Join(progress, ","))
		default:
			t.Errorf("unexpected request for %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	a, err := NewAudiobookshelf(upstream.URL, "fixture-token", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	data, err := a.Fetch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Readers) != 1 || len(data.Readers[0].Items) != 9 || data.Readers[0].Items[0].ID != "book-8" {
		t.Fatalf("continue items were not retained in activity order: %+v", data.Readers)
	}
}

// Grimmory's calls run side by side: one slow answer never holds up another.
func TestGrimmoryCallsDoNotWaitOnEachOther(t *testing.T) {
	const slow = 300 * time.Millisecond
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			fmt.Fprint(w, `{"accessToken":"fixture-session"}`)
			return
		}
		time.Sleep(slow)
		w.Write([]byte("cover"))
	}))
	defer upstream.Close()
	g, err := NewGrimmory(upstream.URL, "fixture-reader", "fixture-password", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	var wait sync.WaitGroup
	for id := range 6 {
		wait.Go(func() {
			if _, err := g.Cover(t.Context(), strconv.Itoa(id+1)); err != nil {
				t.Errorf("cover %d: %v", id+1, err)
			}
		})
	}
	wait.Wait()
	if took := time.Since(started); took > 3*slow {
		t.Errorf("six covers took %v, want them fetched together in about %v", took, slow)
	}
}
