package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAudiobookshelfReaderKeys(t *testing.T) {
	var minted map[string]any
	revoked := ""
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-admin" {
			t.Errorf("%s %s did not carry the hub's own key", r.Method, r.URL.Path)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/users":
			fmt.Fprint(w, `{"users":[
				{"id":"account-1","username":"reader-one","email":"reader-one@example.org","isActive":true},
				{"id":"account-2","username":"reader-gone","isActive":false},
				{"id":"account-3","username":"reader-locked","isActive":true,"isLocked":true}]}`)
		case "GET /api/api-keys":
			fmt.Fprint(w, `{"apiKeys":[{"id":"key-1","name":"book-hoard:reader-one","userId":"account-1","expiresAt":null,"isActive":true}]}`)
		case "POST /api/api-keys":
			if err := json.NewDecoder(r.Body).Decode(&minted); err != nil {
				t.Error(err)
			}
			fmt.Fprint(w, `{"apiKey":{"id":"key-2","name":"book-hoard:reader-one","userId":"account-1","apiKey":"fixture-reader-key"}}`)
		case "DELETE /api/api-keys/key-1":
			revoked = "key-1"
		case "DELETE /api/api-keys/key-gone":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	abs, err := NewAudiobookshelf(upstream.URL, "fixture-admin", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()

	accounts, err := abs.Accounts(ctx)
	if err != nil || len(accounts) != 1 || accounts[0] != (ABSAccount{ID: "account-1", Username: "reader-one", Email: "reader-one@example.org"}) {
		t.Fatalf("accounts = %+v, error = %v", accounts, err)
	}
	keys, err := abs.Keys(ctx)
	if err != nil || len(keys) != 1 || keys[0] != (ABSKey{ID: "key-1", Name: "book-hoard:reader-one", Account: "account-1"}) {
		t.Fatalf("keys = %+v, error = %v", keys, err)
	}
	id, key, err := abs.MintKey(ctx, "book-hoard:reader-one", "account-1")
	if err != nil || id != "key-2" || key != "fixture-reader-key" {
		t.Fatalf("minted %q, error = %v", id, err)
	}
	if minted["name"] != "book-hoard:reader-one" || minted["userId"] != "account-1" || minted["isActive"] != true || len(minted) != 3 {
		t.Errorf("mint request = %v", minted)
	}
	if _, _, err := abs.MintKey(ctx, "book-hoard:reader-one", "../users"); err == nil {
		t.Error("a key was minted for an account id that is not one")
	}
	if err := abs.RevokeKey(ctx, "key-1"); err != nil || revoked != "key-1" {
		t.Errorf("revoke: %v, revoked %q", err, revoked)
	}
	if err := abs.RevokeKey(ctx, "key-gone"); err != nil {
		t.Errorf("revoking a key that is gone failed: %v", err)
	}
}

func TestAudiobookshelfAsReader(t *testing.T) {
	var saved map[string]any
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-reader-key" {
			t.Errorf("%s %s did not carry the Reader's key", r.Method, r.URL.Path)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/me":
			fmt.Fprint(w, `{"id":"account-1","username":"reader-one"}`)
		case "GET /api/items/item-1":
			if r.URL.Query().Get("expanded") != "1" {
				t.Error("the Book was not asked for in full")
			}
			fmt.Fprint(w, `{"id":"item-1","media":{"duration":180.5,
				"metadata":{"title":"Cinnamon Ash","authorName":"Wren Calloway"},
				"chapters":[{"id":0,"start":0,"end":60,"title":"One"},{"id":1,"start":60,"end":180.5,"title":"Two"}],
				"audioFiles":[
					{"ino":"302","index":2,"duration":120.5,"mimeType":"audio/mpeg","codec":"mp3","metadata":{"size":2000,"mtimeMs":1765000000002.5}},
					{"ino":"300","index":3,"exclude":true,"mimeType":"audio/mpeg","codec":"mp3","metadata":{"size":9,"mtimeMs":1}},
					{"ino":"301","index":1,"duration":60,"mimeType":"audio/mpeg","codec":"mp3","metadata":{"size":1000,"mtimeMs":1765000000001}}]}}`)
		case "GET /api/items/item-other":
			w.WriteHeader(http.StatusForbidden)
		case "GET /api/items/item-1/file/301":
			if r.Header.Get("Range") != "bytes=2-5" {
				t.Errorf("Range = %q", r.Header.Get("Range"))
			}
			w.Header().Set("Content-Range", "bytes 2-5/1000")
			w.WriteHeader(http.StatusPartialContent)
			fmt.Fprint(w, "2345")
		case "GET /api/items/item-1/file/302":
			w.WriteHeader(http.StatusUnauthorized)
		case "GET /api/me/progress/item-1":
			fmt.Fprint(w, `{"currentTime":72.2,"duration":180.5,"progress":0.4,"isFinished":false,"lastUpdate":1765000000000}`)
		case "GET /api/me/progress/item-new":
			w.WriteHeader(http.StatusNotFound)
		case "PATCH /api/me/progress/item-1":
			if err := json.NewDecoder(r.Body).Decode(&saved); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	abs, err := NewAudiobookshelf(upstream.URL, "fixture-admin", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	reader := abs.AsReader("fixture-reader-key")
	ctx := t.Context()

	if me, err := reader.Me(ctx); err != nil || me.ID != "account-1" || me.Username != "reader-one" {
		t.Fatalf("me = %+v, error = %v", me, err)
	}
	book, err := reader.Book(ctx, "item-1")
	if err != nil || book.Title != "Cinnamon Ash" || book.Author != "Wren Calloway" || book.Duration != 180.5 ||
		len(book.Chapters) != 2 || book.Chapters[1] != (ABSChapter{Start: 60, End: 180.5, Title: "Two"}) {
		t.Fatalf("book = %+v, error = %v", book, err)
	}
	// Files come in playing order, without the one Audiobookshelf leaves out.
	if len(book.Files) != 2 || book.Files[0] != (ABSFile{Ino: "301", Mime: "audio/mpeg", Codec: "mp3", Size: 1000,
		ModifiedMs: 1765000000001, Duration: 60, Index: 1}) || book.Files[1].Ino != "302" || book.Files[1].ModifiedMs != 1765000000002 {
		t.Fatalf("files = %+v", book.Files)
	}
	if _, err := reader.Book(ctx, "item-other"); !statusIs(err, http.StatusForbidden) {
		t.Errorf("a refused Book answered %v", err)
	}
	if _, err := reader.Book(ctx, "item/../../users"); !statusIs(err, http.StatusNotFound) {
		t.Errorf("an item id that is not one answered %v", err)
	}

	resp, err := reader.File(ctx, "item-1", "301", "bytes=2-5")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(body) != "2345" || resp.Header.Get("Content-Range") != "bytes 2-5/1000" {
		t.Errorf("file = %d %q %q", resp.StatusCode, body, resp.Header.Get("Content-Range"))
	}
	if _, err := reader.File(ctx, "item-1", "302", ""); !statusIs(err, http.StatusUnauthorized) {
		t.Errorf("a refused file answered %v", err)
	}
	if _, err := reader.File(ctx, "item-1", "30/1", ""); !statusIs(err, http.StatusNotFound) {
		t.Errorf("a file id that is not one answered %v", err)
	}

	progress, err := reader.Progress(ctx, "item-1")
	if err != nil || progress != (ABSProgress{CurrentTime: 72.2, Duration: 180.5, Progress: 0.4, LastUpdate: 1765000000000}) {
		t.Fatalf("progress = %+v, error = %v", progress, err)
	}
	if none, err := reader.Progress(ctx, "item-new"); err != nil || none != (ABSProgress{}) {
		t.Errorf("a Book never started answered %+v, %v", none, err)
	}
	err = reader.SaveProgress(ctx, "item-1", ABSProgress{CurrentTime: 90.25, Duration: 180.5, Progress: 0.5, Finished: true, LastUpdate: 5})
	if err != nil || saved["currentTime"] != 90.25 || saved["duration"] != 180.5 || saved["progress"] != 0.5 ||
		saved["isFinished"] != true || len(saved) != 4 {
		t.Errorf("saved progress = %v, error = %v", saved, err)
	}
	// A place that does not finish the Book says nothing about finishing:
	// Audiobookshelf would start a finished Book again from the beginning.
	saved = nil
	err = reader.SaveProgress(ctx, "item-1", ABSProgress{CurrentTime: 54, Duration: 180.5, Progress: 0.3})
	if _, sent := saved["isFinished"]; err != nil || sent || saved["currentTime"] != 54.0 || saved["progress"] != 0.3 || len(saved) != 3 {
		t.Errorf("saved progress = %v, error = %v", saved, err)
	}
	if strings.Contains(fmt.Sprint(err), "fixture") {
		t.Error("an error carried a key")
	}
}
