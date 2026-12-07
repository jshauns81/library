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

func TestAudiobookshelfMakesAUserWhoOpensNothing(t *testing.T) {
	var bodies []map[string]any
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method+" "+r.URL.Path != "POST /api/users" || r.Header.Get("Authorization") != "Bearer fixture-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		bodies = append(bodies, body)
		if body["username"] == "reader-one" {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "Username already taken")
			return
		}
		fmt.Fprint(w, `{"user":{"id":"3f0c1f2e-6a1b-4a52-9d0e-5c8f7a6b4d21","username":"new-reader","type":"user"}}`)
	}))
	t.Cleanup(fake.Close)
	abs, err := NewAudiobookshelf(fake.URL, "fixture-token", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := abs.CreateUser(ctx, "new-reader", "new-reader@example.org", "fixture-password", true); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"username": "new-reader", "email": "new-reader@example.org", "password": "fixture-password", "type": "user",
		"isActive": true, "librariesAccessible": []any{}, "itemTagsSelected": []any{},
		"permissions": map[string]any{"download": true, "update": false, "delete": false, "upload": false,
			"accessAllLibraries": false, "accessAllTags": false, "accessExplicitContent": true, "selectedTagsNotAccessible": false}}
	if !reflect.DeepEqual(bodies[0], want) {
		t.Fatalf("the user was made with %v", bodies[0])
	}
	// A young Reader is not shown explicit Books.
	if err := abs.CreateUser(ctx, "young-reader", "", "fixture-password", false); err != nil {
		t.Fatal(err)
	}
	if bodies[1]["permissions"].(map[string]any)["accessExplicitContent"] != false {
		t.Errorf("a young Reader was made with %v", bodies[1]["permissions"])
	}
	// What Audiobookshelf says about a name it holds already is not kept.
	err = abs.CreateUser(ctx, "reader-one", "", "fixture-password", true)
	if failure, ok := err.(Failure); !ok || failure.Status != http.StatusInternalServerError || failure.Code != "http_error" {
		t.Errorf("a taken name answered %#v", err)
	}
	if abs.CreateUser(ctx, "", "", "fixture-password", true) == nil || abs.CreateUser(ctx, "new-reader", "", "", true) == nil || len(bodies) != 3 {
		t.Error("a user with no name or no password was sent")
	}
	keyless, err := NewAudiobookshelf(fake.URL, "", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := keyless.CreateUser(ctx, "new-reader", "", "fixture-password", true); err == nil || len(bodies) != 3 {
		t.Errorf("a hub with no key answered %v", err)
	}
}
