package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestAudiobookshelfAdmin(t *testing.T) {
	bodies := map[string]string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-admin" {
			t.Errorf("%s %s did not carry the hub's own key", r.Method, r.URL.Path)
		}
		route := r.Method + " " + r.URL.Path
		body, _ := io.ReadAll(r.Body)
		bodies[route] = string(body)
		switch route {
		case "GET /api/users":
			fmt.Fprint(w, `{"users":[
				{"id":"root","username":"root","type":"root","isActive":true,
				 "permissions":{"accessAllLibraries":true,"accessAllTags":true,"accessExplicitContent":true}},
				{"id":"account-1","username":"reader-one","email":"reader-one@example.org","type":"user","isActive":true,
				 "librariesAccessible":["lib-reader-one","lib-household"],"itemTagsSelected":["hoard:lib:1a2b3c4d","hoard:to:0011223344"],
				 "permissions":{"download":true,"accessAllLibraries":false,"accessAllTags":false,"accessExplicitContent":false,"selectedTagsNotAccessible":false}},
				{"id":"account-2","username":"reader-gone","type":"user","isActive":false,"permissions":{}}]}`)
		case "PATCH /api/users/account-1":
			fmt.Fprint(w, `{"success":true}`)
		case "GET /api/libraries":
			fmt.Fprint(w, `{"libraries":[
				{"id":"lib-household","name":"Household","mediaType":"book","folders":[{"id":"f1","fullPath":"/audiobooks/household"}]},
				{"id":"lib-shows","name":"Shows","mediaType":"podcast","folders":[{"id":"f2","fullPath":"/podcasts"}]}]}`)
		case "POST /api/libraries":
			fmt.Fprint(w, `{"id":"lib-new","name":"New Reader's audiobooks","mediaType":"book","folders":[{"id":"f3","fullPath":"/audiobooks/readers/new-reader"}]}`)
		default:
			t.Errorf("unexpected request %s", route)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	abs, err := NewAudiobookshelf(upstream.URL, "fixture-admin", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	users, err := abs.Users(ctx)
	want := []ABSUser{
		{ID: "root", Username: "root", Type: "root", AllLibraries: true, AllTags: true, Explicit: true},
		{ID: "account-1", Username: "reader-one", Email: "reader-one@example.org", Type: "user",
			Libraries: []string{"lib-reader-one", "lib-household"}, Tags: []string{"hoard:lib:1a2b3c4d", "hoard:to:0011223344"}},
		// A user that cannot sign in is listed too: its name is still taken.
		{ID: "account-2", Username: "reader-gone", Type: "user"},
	}
	if err != nil || !reflect.DeepEqual(users, want) {
		t.Fatalf("users = %+v, error = %v", users, err)
	}

	change := users[1]
	change.Libraries, change.Tags, change.Explicit = []string{"lib-reader-one"}, []string{"hoard:lib:1a2b3c4d"}, true
	if err := abs.UpdateUser(ctx, change); err != nil {
		t.Fatal(err)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(bodies["PATCH /api/users/account-1"]), &sent); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent, map[string]any{
		"librariesAccessible": []any{"lib-reader-one"}, "itemTagsSelected": []any{"hoard:lib:1a2b3c4d"},
		"permissions": map[string]any{"accessAllLibraries": false, "accessAllTags": false, "selectedTagsNotAccessible": false, "accessExplicitContent": true},
	}) {
		t.Errorf("user sent = %v", sent)
	}
	// Empty lists are sent as lists, so nothing is left as it was by mistake.
	if err := abs.UpdateUser(ctx, ABSUser{ID: "account-1"}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(bodies["PATCH /api/users/account-1"]), &sent); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent["librariesAccessible"], []any{}) || !reflect.DeepEqual(sent["itemTagsSelected"], []any{}) {
		t.Errorf("empty lists sent as %v", sent)
	}
	if err := abs.UpdateUser(ctx, ABSUser{ID: "../users"}); err != (Failure{Code: "invalid_request"}) {
		t.Errorf("an id that is no id answered %v", err)
	}

	libraries, err := abs.Libraries(ctx)
	if err != nil || !reflect.DeepEqual(libraries, []ABSLibrary{{ID: "lib-household", Name: "Household", Folders: []string{"/audiobooks/household"}}}) {
		t.Fatalf("libraries = %+v, error = %v", libraries, err)
	}
	made, err := abs.CreateLibrary(ctx, "New Reader's audiobooks", "/audiobooks/readers/new-reader")
	if err != nil || !reflect.DeepEqual(made, ABSLibrary{ID: "lib-new", Name: "New Reader's audiobooks", Folders: []string{"/audiobooks/readers/new-reader"}}) {
		t.Fatalf("made = %+v, error = %v", made, err)
	}
	var library map[string]any
	if err := json.Unmarshal([]byte(bodies["POST /api/libraries"]), &library); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(library, map[string]any{"name": "New Reader's audiobooks", "mediaType": "book",
		"folders": []any{map[string]any{"fullPath": "/audiobooks/readers/new-reader"}}}) {
		t.Errorf("library sent = %v", library)
	}
	if _, err := abs.CreateLibrary(ctx, "x", ""); err != (Failure{Code: "invalid_request"}) {
		t.Errorf("a library with no folder answered %v", err)
	}
}

func TestAudiobookshelfAdminRefusesBrokenAnswers(t *testing.T) {
	answer, status := "", http.StatusOK
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, answer)
	}))
	defer upstream.Close()
	abs, err := NewAudiobookshelf(upstream.URL, "fixture-admin", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, answer = range []string{`{}`, `{"users":[{"id":"bad id","username":"x"}]}`, `{"users":[{"id":"a1","username":""}]}`} {
		if got, err := abs.Users(ctx); err != invalidResponse() {
			t.Errorf("users %s: %+v, %v", answer, got, err)
		}
	}
	for _, answer = range []string{`{}`, `{"libraries":[{"id":"","mediaType":"book"}]}`} {
		if got, err := abs.Libraries(ctx); err != invalidResponse() {
			t.Errorf("libraries %s: %+v, %v", answer, got, err)
		}
	}
	answer = `{"name":"no id"}`
	if got, err := abs.CreateLibrary(ctx, "x", "/audiobooks/x"); err != invalidResponse() {
		t.Errorf("a library made without an id: %+v, %v", got, err)
	}
	status = http.StatusForbidden
	if err := abs.UpdateUser(ctx, ABSUser{ID: "account-1"}); !statusIs(err, http.StatusForbidden) {
		t.Errorf("a refused change answered %v", err)
	}
	none, err := NewAudiobookshelf(upstream.URL, "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := none.Users(ctx); err != (Failure{Code: "missing_credentials"}) {
		t.Errorf("no key: %v", err)
	}
}
