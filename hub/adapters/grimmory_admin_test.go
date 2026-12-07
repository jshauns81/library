package adapters

import (
	"encoding/json"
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

// fakeGrimmoryAdmin stands in for Grimmory's admin routes. Its session is
// counted so a test can end it and see the adapter sign in again.
type fakeGrimmoryAdmin struct {
	*httptest.Server
	mutex    sync.Mutex
	logins   int
	requests []string
	bodies   map[string]string
	refuse   bool
}

func newFakeGrimmoryAdmin(t *testing.T) *fakeGrimmoryAdmin {
	t.Helper()
	fake := &fakeGrimmoryAdmin{bodies: make(map[string]string)}
	fake.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mutex.Lock()
		defer fake.mutex.Unlock()
		body, _ := io.ReadAll(r.Body)
		route := r.Method + " " + r.URL.Path
		if route == "POST /api/v1/auth/login" {
			var login map[string]string
			if json.Unmarshal(body, &login) != nil || login["username"] != "fixture-admin" || login["password"] != "fixture-password" || fake.refuse {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fake.logins++
			fmt.Fprintf(w, `{"accessToken":"session-%d"}`, fake.logins)
			return
		}
		if r.Header.Get("Authorization") != fmt.Sprintf("Bearer session-%d", fake.logins) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fake.requests = append(fake.requests, route)
		fake.bodies[route] = string(body)
		switch route {
		case "GET /api/v1/users":
			fmt.Fprint(w, `[
				{"id":1,"username":"fixture-admin","name":"Admin","email":"admin@example.org","permissions":{"admin":true},"assignedLibraries":[{"id":3,"name":"Household"}]},
				{"id":7,"username":"reader-one","name":"Reader One","email":"reader-one@example.org",
				 "permissions":{"admin":false,"canDownload":true,"canSyncKoReader":true},"assignedLibraries":[{"id":4,"name":"Reader One's ebooks"},9]},
				{"id":8,"username":"no-email","name":null,"email":null,"permissions":{"admin":false},"assignedLibraries":[]}]`)
		case "GET /api/v1/libraries":
			fmt.Fprint(w, `[{"id":3,"name":"Household","paths":[{"id":1,"path":"/books/household"}]},
				{"id":4,"name":"Reader One's ebooks","paths":[{"id":2,"path":"/books/readers/reader-one"}]}]`)
		case "POST /api/v1/libraries":
			fmt.Fprint(w, `{"id":12,"name":"New Reader's ebooks","paths":[{"id":5,"path":"/books/readers/new-reader"}]}`)
		case "PUT /api/v1/users/7":
			fmt.Fprint(w, `{"id":7}`)
		default:
			t.Errorf("unexpected request %s", route)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fake.Close)
	return fake
}

func (f *fakeGrimmoryAdmin) endSession() {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.logins++ // the session the adapter holds is no longer the current one
}

func (f *fakeGrimmoryAdmin) seen() (logins int, requests []string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.logins, append([]string(nil), f.requests...)
}

func TestGrimmoryAdmin(t *testing.T) {
	fake := newFakeGrimmoryAdmin(t)
	admin, err := NewGrimmoryAdmin(fake.URL, "fixture-admin", "fixture-password", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	users, err := admin.Users(ctx)
	want := []GrimmoryUser{
		{ID: 1, Username: "fixture-admin", Email: "admin@example.org", Libraries: []int{3}},
		{ID: 7, Username: "reader-one", Email: "reader-one@example.org", Libraries: []int{4, 9}},
		{ID: 8, Username: "no-email"},
	}
	if err != nil || !reflect.DeepEqual(users, want) {
		t.Fatalf("users = %+v, error = %v", users, err)
	}
	libraries, err := admin.Libraries(ctx)
	if err != nil || !reflect.DeepEqual(libraries, []GrimmoryLibrary{
		{ID: 3, Name: "Household", Paths: []string{"/books/household"}},
		{ID: 4, Name: "Reader One's ebooks", Paths: []string{"/books/readers/reader-one"}},
	}) {
		t.Fatalf("libraries = %+v, error = %v", libraries, err)
	}

	made, err := admin.CreateLibrary(ctx, "New Reader's ebooks", "/books/readers/new-reader")
	if err != nil || !reflect.DeepEqual(made, GrimmoryLibrary{ID: 12, Name: "New Reader's ebooks", Paths: []string{"/books/readers/new-reader"}}) {
		t.Fatalf("made = %+v, error = %v", made, err)
	}
	var library map[string]any
	if err := json.Unmarshal([]byte(fake.bodies["POST /api/v1/libraries"]), &library); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(library, map[string]any{"name": "New Reader's ebooks", "icon": "book", "iconType": "LUCIDE",
		"paths": []any{map[string]any{"path": "/books/readers/new-reader"}}, "watch": false}) {
		t.Errorf("library sent = %v", library)
	}
	if _, err := admin.CreateLibrary(ctx, "", "/books"); err == nil {
		t.Error("a library with no name was asked for")
	}

	// Assigning sends the user back as it was read, with the new libraries.
	if err := admin.Assign(ctx, 7, []int{4, 12}); err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(fake.bodies["PUT /api/v1/users/7"]), &sent); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent, map[string]any{"name": "Reader One", "email": "reader-one@example.org",
		"permissions":       map[string]any{"admin": false, "canDownload": true, "canSyncKoReader": true},
		"assignedLibraries": []any{4.0, 12.0}}) {
		t.Errorf("user sent = %v", sent)
	}
	if err := admin.Assign(ctx, 7, nil); err != nil || !strings.Contains(fake.bodies["PUT /api/v1/users/7"], `"assignedLibraries":[]`) {
		t.Errorf("taking every library away sent %s, error = %v", fake.bodies["PUT /api/v1/users/7"], err)
	}
	if err := admin.Assign(ctx, 99, []int{4}); !NotFound(err) {
		t.Errorf("a user that is not there answered %v", err)
	}
	if logins, _ := fake.seen(); logins != 1 {
		t.Errorf("the adapter signed in %d times for one session", logins)
	}
}

func TestGrimmoryAdminSignsInAgainOnce(t *testing.T) {
	fake := newFakeGrimmoryAdmin(t)
	admin, err := NewGrimmoryAdmin(fake.URL, "fixture-admin", "fixture-password", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err := admin.Libraries(ctx); err != nil {
		t.Fatal(err)
	}

	// Grimmory forgets the session: the call signs in again and is answered.
	fake.endSession()
	if _, err := admin.Libraries(ctx); err != nil {
		t.Fatalf("after the session ended: %v", err)
	}
	if logins, requests := fake.seen(); logins != 3 || len(requests) != 2 {
		t.Errorf("logins = %d, answered requests = %v", logins, requests)
	}

	// A sign-in that is refused is reported, and is not tried over and over.
	fake.endSession()
	fake.mutex.Lock()
	fake.refuse = true
	fake.mutex.Unlock()
	if _, err := admin.Libraries(ctx); !statusIs(err, http.StatusUnauthorized) {
		t.Errorf("a refused sign-in answered %v", err)
	}

	for name, login := range map[string][2]string{"no username": {"", "fixture-password"}, "no password": {"fixture-admin", ""}} {
		missing, err := NewGrimmoryAdmin(fake.URL, login[0], login[1], time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := missing.Users(ctx); err != (Failure{Code: "missing_credentials"}) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := NewGrimmoryAdmin("not a url", "fixture-admin", "fixture-password", time.Second); err == nil {
		t.Error("a base that is no address was accepted")
	}
}

func TestGrimmoryAdminRefusesBrokenAnswers(t *testing.T) {
	answers := map[string]string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			fmt.Fprint(w, `{"accessToken":"session"}`)
			return
		}
		fmt.Fprint(w, answers[r.URL.Path])
	}))
	defer upstream.Close()
	admin, err := NewGrimmoryAdmin(upstream.URL, "fixture-admin", "fixture-password", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, users := range []string{`null`, `{}`, `[{"id":0,"username":"x"}]`, `[{"id":2,"username":""}]`,
		`[{"id":2,"username":"x","assignedLibraries":["four"]}]`} {
		answers["/api/v1/users"] = users
		if got, err := admin.Users(ctx); err != invalidResponse() {
			t.Errorf("users %s: %+v, %v", users, got, err)
		}
	}
	// A user listed without permissions cannot be sent back whole.
	answers["/api/v1/users"] = `[{"id":2,"username":"x"}]`
	if err := admin.Assign(ctx, 2, []int{1}); err != invalidResponse() {
		t.Errorf("assign without permissions: %v", err)
	}
	for _, libraries := range []string{`null`, `[{"id":0,"name":"x"}]`} {
		answers["/api/v1/libraries"] = libraries
		if got, err := admin.Libraries(ctx); err != invalidResponse() {
			t.Errorf("libraries %s: %+v, %v", libraries, got, err)
		}
	}
	answers["/api/v1/libraries"] = `{"name":"no id"}`
	if got, err := admin.CreateLibrary(ctx, "x", "/books/x"); err != invalidResponse() {
		t.Errorf("a library made without an id: %+v, %v", got, err)
	}
}
