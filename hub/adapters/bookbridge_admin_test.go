package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBookBridgeAdminMakesAReader(t *testing.T) {
	var requests []string
	var bodies []map[string]any
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer fixture-token-of-thirty-two-chars" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"unauthorized"}`)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		requests = append(requests, r.Method+" "+r.URL.EscapedPath())
		bodies = append(bodies, body)
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/admin/users":
			fmt.Fprint(w, `{"users":[{"active":true,"id":1,"role":"admin","username":"e2e-admin"},{"active":false,"id":2,"role":"user","username":"reader-one"}]}`)
		case "PUT /api/v1/admin/users/new-reader":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":3,"username":"new-reader","role":"user","active":true,"created":true}`)
		case "PUT /api/v1/admin/users/e2e-admin":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":"the admin API manages reader accounts only; admin accounts are changed in the dashboard"}`)
		case "PATCH /api/v1/admin/users/new-reader/integrations":
			fmt.Fprint(w, `{"username":"new-reader","updated":["ABS_ENABLED","ABS_KEY"],"off_server_wide":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"user not found"}`)
		}
	}))
	t.Cleanup(fake.Close)
	bridge, err := NewBookBridgeAdmin(fake.URL, "fixture-token-of-thirty-two-chars", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	users, err := bridge.Users(ctx)
	if err != nil || !reflect.DeepEqual(users, []BridgeUser{{1, "e2e-admin", "admin", true}, {2, "reader-one", "user", false}}) {
		t.Fatalf("users = %+v, %v", users, err)
	}
	if err := bridge.PutUser(ctx, "new-reader", "fixture-password"); err != nil {
		t.Fatal(err)
	}
	if err := bridge.SetIntegrations(ctx, "new-reader", map[string]any{"ABS_ENABLED": true, "ABS_KEY": "fixture-key"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(requests[1:], []string{"PUT /api/v1/admin/users/new-reader", "PATCH /api/v1/admin/users/new-reader/integrations"}) ||
		!reflect.DeepEqual(bodies[1], map[string]any{"password": "fixture-password", "active": true}) ||
		!reflect.DeepEqual(bodies[2], map[string]any{"ABS_ENABLED": true, "ABS_KEY": "fixture-key"}) {
		t.Fatalf("requests = %v, bodies = %v", requests, bodies)
	}

	// BookBridge's own admin is refused, a reader who is not there is not found, and neither answer's words are kept.
	err = bridge.PutUser(ctx, "e2e-admin", "fixture-password")
	if !statusIs(err, http.StatusForbidden) || strings.Contains(err.Error(), "dashboard") {
		t.Errorf("changing an admin answered %v", err)
	}
	if err := bridge.SetIntegrations(ctx, "nobody", map[string]any{"ABS_ENABLED": false}); !statusIs(err, http.StatusNotFound) {
		t.Errorf("a reader who is not there answered %v", err)
	}
	// A name is one part of the address, whatever it holds.
	before := len(requests)
	_ = bridge.PutUser(ctx, "odd/../name", "fixture-password")
	if len(requests) != before+1 || requests[before] != "PUT /api/v1/admin/users/odd%2F..%2Fname" {
		t.Errorf("an odd name was sent as %v", requests[before:])
	}
	before = len(requests)
	if bridge.PutUser(ctx, "", "fixture-password") == nil || bridge.PutUser(ctx, "new-reader", "") == nil ||
		bridge.SetIntegrations(ctx, "new-reader", nil) == nil || len(requests) != before {
		t.Error("a call with nothing to send reached BookBridge")
	}

	refused, err := NewBookBridgeAdmin(fake.URL, "another-token", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := refused.Users(ctx); !statusIs(err, http.StatusUnauthorized) {
		t.Errorf("a wrong token answered %v", err)
	}
	if _, err := NewBookBridgeAdmin("bridge.example.org", "fixture-token", time.Second); err == nil {
		t.Error("a base that is no address was accepted")
	}
}
