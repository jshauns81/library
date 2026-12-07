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

func TestAudiobookshelfLibraryCopiesReadsEveryPage(t *testing.T) {
	var asked []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-admin" {
			t.Errorf("%s did not carry the hub's own key", r.URL.Path)
		}
		asked = append(asked, r.Method+" "+r.URL.RequestURI())
		if r.URL.Path != "/api/libraries/lib-household/items" || r.URL.Query().Get("minified") != "1" || r.URL.Query().Get("limit") != "200" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var results []string
		first, last := 0, 200
		if r.URL.Query().Get("page") == "1" {
			first, last = 200, 203
		}
		for n := first; n < last; n++ {
			tags := `[]`
			if n == 201 {
				tags = `["hoard:lib:1a2b3c4d","favourite"]`
			}
			if n == 202 {
				tags = `null`
			}
			results = append(results, fmt.Sprintf(`{"id":"item-%d","libraryId":"lib-household","relPath":"Marrow Quill/Book %d","media":{"tags":%s,"metadata":{"title":"Synthetic %d","authorName":"Marrow Quill"}}}`, n, n, tags, n))
		}
		fmt.Fprintf(w, `{"results":[%s],"total":203,"limit":200,"page":%s}`, strings.Join(results, ","), r.URL.Query().Get("page"))
	}))
	defer upstream.Close()
	abs, err := NewAudiobookshelf(upstream.URL, "fixture-admin", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	copies, err := abs.LibraryCopies(t.Context(), "lib-household")
	if err != nil || len(copies) != 203 {
		t.Fatalf("copies = %d, error = %v", len(copies), err)
	}
	if want := (ABSCopy{ID: "item-201", Library: "lib-household", Folder: "Marrow Quill/Book 201", Tags: []string{"hoard:lib:1a2b3c4d", "favourite"},
		Title: "Synthetic 201", Author: "Marrow Quill"}); !reflect.DeepEqual(copies[201], want) {
		t.Errorf("a tagged Book = %+v", copies[201])
	}
	if copies[202].Tags == nil || len(copies[202].Tags) != 0 {
		t.Errorf("a Book with no tags = %+v", copies[202])
	}
	if want := []string{"GET /api/libraries/lib-household/items?minified=1&limit=200&page=0", "GET /api/libraries/lib-household/items?minified=1&limit=200&page=1"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("asked %v", asked)
	}
	if _, err := abs.LibraryCopies(t.Context(), "lib/../users"); err == nil {
		t.Error("a library id that is not one was asked for")
	}
}

func TestAudiobookshelfLibraryCopiesRefusesABookOfAnotherLibrary(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"results":[{"id":"item-1","libraryId":"lib-other","relPath":"x","media":{"tags":[]}}],"total":1}`)
	}))
	defer upstream.Close()
	abs, _ := NewAudiobookshelf(upstream.URL, "fixture-admin", time.Second)
	if _, err := abs.LibraryCopies(t.Context(), "lib-household"); err == nil {
		t.Fatal("a Book filed under another library was taken as this library's")
	}
}

func TestAudiobookshelfTagItemsSendsWholeListsInBatches(t *testing.T) {
	var batches [][]map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/items/batch/update" || r.Header.Get("Authorization") != "Bearer fixture-admin" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		var batch []map[string]any
		if err := json.Unmarshal(body, &batch); err != nil {
			t.Error(err)
		}
		batches = append(batches, batch)
		fmt.Fprintf(w, `{"success":true,"updates":%d}`, len(batch))
	}))
	defer upstream.Close()
	abs, _ := NewAudiobookshelf(upstream.URL, "fixture-admin", time.Second)
	items := []ABSTags{{ID: "item-1", Tags: []string{"favourite", "hoard:lib:1a2b3c4d"}}, {ID: "item-2"}}
	for n := 3; n <= 201; n++ {
		items = append(items, ABSTags{ID: fmt.Sprintf("item-%d", n), Tags: []string{"hoard:lib:1a2b3c4d"}})
	}
	if err := abs.TagItems(t.Context(), items); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 || len(batches[0]) != 200 || len(batches[1]) != 1 {
		t.Fatalf("batches = %d", len(batches))
	}
	want := map[string]any{"id": "item-1", "mediaPayload": map[string]any{"tags": []any{"favourite", "hoard:lib:1a2b3c4d"}}}
	if !reflect.DeepEqual(batches[0][0], want) {
		t.Errorf("first update = %v", batches[0][0])
	}
	// A Book left with no tag is sent an empty list, never null.
	if got := batches[0][1]["mediaPayload"].(map[string]any)["tags"]; !reflect.DeepEqual(got, []any{}) {
		t.Errorf("no tags = %#v", got)
	}
	if err := abs.TagItems(t.Context(), nil); err != nil || len(batches) != 2 {
		t.Errorf("nothing to tag asked Audiobookshelf anyway: %v", err)
	}
	if err := abs.TagItems(t.Context(), []ABSTags{{ID: "../users"}}); err == nil || len(batches) != 2 {
		t.Error("an id that is not one was sent")
	}
}
