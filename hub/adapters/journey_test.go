package adapters

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func TestSyncthingTransferPagination(t *testing.T) {
	var pages atomic.Int32
	want := make([]string, 101)
	for i := range want {
		want[i] = fmt.Sprintf("Fixture Book/track-%d.m4b", i+1)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rest/db/status":
			fmt.Fprint(w, `{"state":"syncing"}`)
		case "/rest/db/need":
			page := int(pages.Add(1))
			q := r.URL.Query()
			if page > 2 || q.Get("page") != strconv.Itoa(page) || q.Get("perpage") != "100" || q.Get("folder") != "audio" {
				t.Errorf("unexpected Syncthing page %d: %v", page, q)
				http.Error(w, "bad page", http.StatusBadRequest)
				return
			}
			var progress []map[string]string
			for _, name := range want[(page-1)*100 : min(page*100, len(want))] {
				progress = append(progress, map[string]string{"name": name})
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"progress": progress}); err != nil {
				t.Error(err)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	s, err := NewSyncthing(upstream.URL, "fixture-key", "audio", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Transfers(t.Context())
	if err != nil || pages.Load() != 2 || len(got) != 1 || got[0].Folder != "audio" || !slices.Equal(got[0].Paths, want) {
		t.Fatalf("Syncthing returned %d transfers in %d pages, error = %v", len(got), pages.Load(), err)
	}
}

func TestGrimmoryPendingBookdrop(t *testing.T) {
	var forbidden atomic.Bool
	var pages atomic.Int32
	var logins atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			logins.Add(1)
			fixtures(t, w, "grimmory-login.json")
		case "/api/v1/bookdrop/files":
			q := r.URL.Query()
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-access" ||
				q.Get("status") != "pending" || q.Get("sort") != "id,asc" {
				t.Errorf("unexpected Bookdrop request: %s %s", r.Method, r.URL)
			}
			if forbidden.Load() {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			pages.Add(1)
			switch q.Get("page") {
			case "0":
				fixtures(t, w, "grimmory-bookdrop.json")
			case "1":
				fmt.Fprint(w, `{"content":[{"status":"PENDING_REVIEW","originalMetadata":null}],"page":{"number":1,"totalPages":2}}`)
			default:
				t.Error("unexpected page")
				w.WriteHeader(http.StatusNotFound)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	g, err := NewGrimmory(upstream.URL, "fixture-reader", "fixture-password", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	files, err := g.PendingBookdrop(t.Context())
	if err != nil || len(files) != 2 || pages.Load() != 2 {
		t.Fatalf("pending files = %+v, %v", files, err)
	}
	if first := files[0]; first.FileName != "harbor.epub" || first.CreatedAt.Format(time.RFC3339) != "2026-01-04T12:03:05Z" ||
		first.Metadata[0].Title != "Harbor of Lanterns" || first.Metadata[1].ISBNs[1] != "9780000000019" ||
		first.Metadata[1].HardcoverID != 101 {
		t.Fatalf("unexpected pending file: %+v", first)
	}
	forbidden.Store(true)
	if files, err := g.PendingBookdrop(t.Context()); files != nil || !statusIs(err, http.StatusForbidden) || logins.Load() != 1 {
		t.Fatalf("denied Bookdrop = %+v, %v, logins %d", files, err, logins.Load())
	}
}

func TestJourneyAdaptersRefuseRedirectsAndSanitizeErrors(t *testing.T) {
	const credential = "fixture-credential"
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("adapter followed a redirect")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer sink.Close()

	for _, test := range []struct {
		name   string
		status int
		want   Failure
	}{
		{name: "redirect", status: http.StatusFound, want: Failure{Code: "http_error", Status: http.StatusFound}},
		{name: "malformed response", status: http.StatusOK, want: Failure{Code: "invalid_response"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/auth/login":
					fmt.Fprintf(w, `{"accessToken":%q}`, credential)
					return
				case "/rest/db/status":
					fmt.Fprint(w, `{"state":"syncing"}`)
					return
				case "/api/v1/bookdrop/files":
					if r.Header.Get("Authorization") != "Bearer "+credential {
						t.Error("Bookdrop request lacked the fixture bearer token")
					}
				case "/rest/db/need":
					if r.Header.Get("X-API-Key") != credential {
						t.Error("Syncthing request lacked the fixture API key")
					}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if test.status == http.StatusFound {
					w.Header().Set("Location", sink.URL+"/?fixture="+credential)
				}
				w.WriteHeader(test.status)
				fmt.Fprint(w, credential)
			}))
			defer upstream.Close()

			g, err := NewGrimmory(upstream.URL, "fixture-reader", "fixture-password", time.Second)
			if err != nil {
				t.Fatal(err)
			}
			s, err := NewSyncthing(upstream.URL, credential, "demo", time.Second)
			if err != nil {
				t.Fatal(err)
			}
			_, bookdropErr := g.PendingBookdrop(t.Context())
			_, syncthingErr := s.Transfers(t.Context())
			for adapter, err := range map[string]error{"Bookdrop": bookdropErr, "Syncthing": syncthingErr} {
				var got Failure
				if !errors.As(err, &got) || got != test.want || err.Error() != test.want.Code {
					t.Errorf("%s returned %v, want %+v", adapter, err, test.want)
				}
			}
		})
	}
}

func TestSyncthingTransfers(t *testing.T) {
	var need, statuses atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-API-Key") != "fixture-key" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected Syncthing request: %s %s", r.Method, r.URL)
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/rest/db/status":
			statuses.Add(1)
			switch q.Get("folder") {
			case "audio+inbox":
				fixtures(t, w, "syncthing-syncing.json")
			case "idle":
				fmt.Fprint(w, `{"state":"idle","needFiles":2}`)
			case "unavailable":
				w.WriteHeader(http.StatusNotFound)
			default:
				t.Error("unexpected folder")
			}
		case "/rest/db/need":
			need.Add(1)
			if q.Get("folder") != "audio+inbox" || q.Get("page") != "1" || q.Get("perpage") != "100" {
				t.Errorf("unexpected need query %v", q)
			}
			fixtures(t, w, "syncthing-need.json")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	s, err := NewSyncthing(upstream.URL, "fixture-key", " audio+inbox, idle, unavailable, idle, ", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	transfers, err := s.Transfers(t.Context())
	if !statusIs(err, http.StatusNotFound) || len(transfers) != 1 ||
		transfers[0].Folder != "audio+inbox" || !slices.Equal(transfers[0].Paths, []string{"Example Writer/Harbor of Lanterns/harbor.m4b"}) ||
		need.Load() != 1 || statuses.Load() != 3 {
		t.Fatalf("transfers = %+v, %v. Requests = %d status, %d need", transfers, err, statuses.Load(), need.Load())
	}
}
