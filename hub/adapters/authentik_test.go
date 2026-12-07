package adapters

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const fakeSSOGroup = "0b6e1c4e-5a0d-4d53-9a7c-1f2e3d4c5b6a"

// fakeSSO stands in for the sign-on's API with the shapes it answers in.
type fakeSSO struct {
	*httptest.Server
	mutex    sync.Mutex
	requests []string
	bodies   []string
	// unfiltered answers the list of people as if no filter had been given.
	unfiltered bool
}

func newFakeSSO(t *testing.T) *fakeSSO {
	t.Helper()
	fake := &fakeSSO{}
	person := func(pk int, username string, active bool, path, mark string) string {
		return fmt.Sprintf(`{"pk":%d,"username":%q,"name":"Synthetic %d","email":"%s@example.org","is_active":%v,"path":%q,
			"attributes":{%s},"groups":[],"uid":"u%d","uuid":"00000000-0000-4000-8000-00000000000%d"}`,
			pk, username, pk, username, active, path, mark, pk, pk)
	}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mutex.Lock()
		defer fake.mutex.Unlock()
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"detail":"Authentication credentials were not provided."}`)
			return
		}
		fake.requests = append(fake.requests, r.Method+" "+r.URL.Path)
		fake.bodies = append(fake.bodies, string(body))
		query := r.URL.Query()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v3/core/users/":
			if query.Get("is_active") != "false" || query.Get("path") != "book-hoard/join" ||
				query.Get("attributes") != `{"book_hoard_join":"confirmed"}` {
				t.Errorf("the list of people was asked for with %s", r.URL.RawQuery)
			}
			if fake.unfiltered {
				fmt.Fprintf(w, `{"pagination":{"next":0},"results":[%s,%s,%s,%s,%s]}`,
					person(8, "new-reader", false, "book-hoard/join", `"book_hoard_join":"confirmed"`),
					person(4, "admin-reader", true, "users", ``),
					person(9, "unconfirmed", false, "book-hoard/join", ``),
					person(10, "elsewhere", false, "users", `"book_hoard_join":"confirmed"`),
					person(11, "odd-mark", false, "book-hoard/join", `"book_hoard_join":true`))
				return
			}
			if query.Get("page") == "2" {
				fmt.Fprintf(w, `{"pagination":{"next":0,"current":2},"results":[%s]}`,
					person(12, "second-page", false, "book-hoard/join", `"book_hoard_join":"confirmed"`))
				return
			}
			fmt.Fprintf(w, `{"pagination":{"next":2,"current":1},"results":[%s]}`,
				person(8, "new-reader", false, "book-hoard/join", `"book_hoard_join":"confirmed"`))
		case "GET /api/v3/core/users/8/":
			fmt.Fprint(w, person(8, "new-reader", false, "book-hoard/join", `"book_hoard_join":"confirmed"`))
		case "PATCH /api/v3/core/users/8/":
			fmt.Fprint(w, person(8, "new-reader", true, "book-hoard/join", `"book_hoard_join":"confirmed"`))
		case "GET /api/v3/core/groups/":
			if query.Get("name") == "nobody" {
				fmt.Fprint(w, `{"pagination":{},"results":[]}`)
				return
			}
			fmt.Fprintf(w, `{"pagination":{},"results":[{"pk":"11111111-0000-4000-8000-000000000001","num_pk":2,"name":"readers of old","users":[]},
				{"pk":%q,"num_pk":1,"name":"readers","users":[4,5,6,7]}]}`, fakeSSOGroup)
		case "POST /api/v3/core/groups/" + fakeSSOGroup + "/add_user/":
			w.WriteHeader(http.StatusNoContent)
		case "DELETE /api/v3/core/users/8/":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"detail":"Not found."}`)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

func (f *fakeSSO) seen() ([]string, []string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return append([]string(nil), f.requests...), append([]string(nil), f.bodies...)
}

func TestAuthentikReadsJoinRequests(t *testing.T) {
	fake := newFakeSSO(t)
	sso, err := NewAuthentik(fake.URL, "fixture-token", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := sso.Pending(t.Context(), "book-hoard/join")
	want := []SSOUser{
		{ID: 8, Username: "new-reader", Name: "Synthetic 8", Email: "new-reader@example.org", Path: "book-hoard/join", Confirmed: true},
		{ID: 12, Username: "second-page", Name: "Synthetic 12", Email: "second-page@example.org", Path: "book-hoard/join", Confirmed: true},
	}
	if err != nil || !reflect.DeepEqual(pending, want) {
		t.Fatalf("pending = %+v, %v", pending, err)
	}

	// A sign-on that ignored the filter still puts only confirmed, inactive people of the join path in front of an Admin.
	fake.unfiltered = true
	if pending, err = sso.Pending(t.Context(), "book-hoard/join"); err != nil || len(pending) != 1 || pending[0].Username != "new-reader" {
		t.Fatalf("unfiltered pending = %+v, %v", pending, err)
	}

	user, err := sso.User(t.Context(), 8)
	if err != nil || user != want[0] {
		t.Fatalf("user = %+v, %v", user, err)
	}
	if _, err := sso.User(t.Context(), 99); !statusIs(err, http.StatusNotFound) {
		t.Errorf("a person who is not there answered %v", err)
	}
}

func TestAuthentikSwitchesASignInOn(t *testing.T) {
	fake := newFakeSSO(t)
	sso, err := NewAuthentik(fake.URL, "fixture-token", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	group, err := sso.Group(ctx, "readers")
	if err != nil || group != fakeSSOGroup {
		t.Fatalf("group = %q, %v", group, err)
	}
	if _, err := sso.Group(ctx, "nobody"); !statusIs(err, http.StatusNotFound) {
		t.Errorf("a group that is not there answered %v", err)
	}
	if err := sso.Activate(ctx, 8); err != nil {
		t.Fatal(err)
	}
	if err := sso.AddToGroup(ctx, group, 8); err != nil {
		t.Fatal(err)
	}
	if err := sso.Remove(ctx, 8); err != nil {
		t.Fatal(err)
	}
	// Removing a person who is already gone is not an error.
	if err := sso.Remove(ctx, 99); err != nil {
		t.Errorf("removing nobody answered %v", err)
	}
	requests, bodies := fake.seen()
	want := []string{"GET /api/v3/core/groups/", "GET /api/v3/core/groups/", "PATCH /api/v3/core/users/8/",
		"POST /api/v3/core/groups/" + fakeSSOGroup + "/add_user/", "DELETE /api/v3/core/users/8/", "DELETE /api/v3/core/users/99/"}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("requests = %v", requests)
	}
	if bodies[2] != `{"is_active":true}` || bodies[3] != `{"pk":8}` {
		t.Errorf("bodies = %q", bodies)
	}

	// Nothing that is not an id becomes part of an address.
	for _, bad := range []string{"", "../users/4", "group/1", strings.Repeat("a", 65)} {
		if err := sso.AddToGroup(ctx, bad, 8); err == nil {
			t.Errorf("group %q was accepted", bad)
		}
	}
	if sso.Activate(ctx, 0) == nil || sso.Remove(ctx, -1) == nil || sso.AddToGroup(ctx, group, 0) == nil {
		t.Error("a person with no id was accepted")
	}
	if after, _ := fake.seen(); len(after) != len(want) {
		t.Errorf("a refused call reached the sign-on: %v", after[len(want):])
	}
}

func TestAuthentikSwitchesASignInOff(t *testing.T) {
	fake := newFakeSSO(t)
	sso, err := NewAuthentik(fake.URL, "fixture-token", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := sso.Deactivate(t.Context(), 8); err != nil {
		t.Fatal(err)
	}
	requests, bodies := fake.seen()
	if !reflect.DeepEqual(requests, []string{"PATCH /api/v3/core/users/8/"}) || bodies[0] != `{"is_active":false}` {
		t.Errorf("requests = %v %q", requests, bodies)
	}
	if sso.Deactivate(t.Context(), 0) == nil {
		t.Error("a person with no id was accepted")
	}
}

func TestAuthentikFailuresCarryNoText(t *testing.T) {
	fake := newFakeSSO(t)
	sso, err := NewAuthentik(fake.URL, "another-token", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, err = sso.Pending(t.Context(), "book-hoard/join")
	if failure, ok := err.(Failure); !ok || failure.Status != http.StatusForbidden || failure.Code != "http_error" {
		t.Fatalf("a refused token answered %#v", err)
	}
	if strings.Contains(err.Error(), "credentials") || strings.Contains(err.Error(), "another-token") {
		t.Errorf("the failure carries the sign-on's words or the token: %v", err)
	}
	if _, err := NewAuthentik("sso.example.org", "fixture-token", time.Second); err == nil {
		t.Error("a base that is no address was accepted")
	}
}
