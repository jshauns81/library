package adapters

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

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
	if first := files[0]; first.CreatedAt.Format(time.RFC3339) != "2026-01-04T12:03:05Z" ||
		first.Metadata[0].Title != "Harbor of Lanterns" || first.Metadata[1].ISBNs[1] != "9780000000019" {
		t.Fatalf("unexpected pending file: %+v", first)
	}
	forbidden.Store(true)
	if files, err := g.PendingBookdrop(t.Context()); files != nil || !statusIs(err, http.StatusForbidden) || logins.Load() != 1 {
		t.Fatalf("denied Bookdrop = %+v, %v, logins %d", files, err, logins.Load())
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
