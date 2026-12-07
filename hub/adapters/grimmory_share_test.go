package adapters

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestGrimmoryShareCalls(t *testing.T) {
	var asked []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := r.Method + " " + r.URL.Path
		if route == "POST /api/v1/auth/login" {
			fmt.Fprint(w, `{"accessToken":"session-1"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer session-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		asked = append(asked, route)
		switch route {
		case "GET /api/v1/libraries/21/book":
			fmt.Fprint(w, `[
				{"id":31,"libraryId":21,"metadata":{"title":"Ember Ledger","authors":["Marrow Quill"]},
				 "primaryFile":{"id":9,"fileName":"Ember Ledger.epub","filePath":"/books/household/Marrow Quill/Ember Ledger/Ember Ledger.epub","bookType":"EPUB"}},
				{"id":32,"libraryId":21,"metadata":{"title":"Lost"},"primaryFile":null}]`)
		case "GET /api/v1/libraries/22/book":
			fmt.Fprint(w, `[]`)
		case "GET /api/v1/libraries/23/book":
			fmt.Fprint(w, `{"content":[]}`)
		case "PUT /api/v1/libraries/21/refresh":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s", route)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	admin, err := NewGrimmoryAdmin(upstream.URL, "fixture-admin", "fixture-password", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	copies, err := admin.LibraryBooks(ctx, 21)
	want := []GrimmoryCopy{
		{ID: 31, Library: 21, File: "/books/household/Marrow Quill/Ember Ledger/Ember Ledger.epub", Type: "EPUB",
			Title: "Ember Ledger", Authors: []string{"Marrow Quill"}},
		{ID: 32, Library: 21, Title: "Lost"},
	}
	if err != nil || !reflect.DeepEqual(copies, want) {
		t.Fatalf("copies = %+v, error = %v", copies, err)
	}
	if copies, err = admin.LibraryBooks(ctx, 22); err != nil || copies == nil || len(copies) != 0 {
		t.Fatalf("an empty library = %+v, %v", copies, err)
	}
	if _, err = admin.LibraryBooks(ctx, 23); err == nil {
		t.Error("an answer that is not a list was taken as a library with no Books")
	}
	if err := admin.Refresh(ctx, 21); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.LibraryBooks(ctx, 0); err == nil {
		t.Error("library 0 was asked for")
	}
	if err := admin.Refresh(ctx, -1); err == nil {
		t.Error("library -1 was scanned")
	}
	if want := []string{"GET /api/v1/libraries/21/book", "GET /api/v1/libraries/22/book", "GET /api/v1/libraries/23/book", "PUT /api/v1/libraries/21/refresh"}; !reflect.DeepEqual(asked, want) {
		t.Errorf("asked %v", asked)
	}
}
