package adapters

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLazyLibrarianCommands(t *testing.T) {
	var calls []string
	replies := map[string]string{
		"addBook":      "OK",
		"queueBook":    "OK",
		"unqueueBook":  "OK",
		"searchBook":   `"OK"`,
		"moveBook":     "Moved book fixture-book to author fixture-various",
		"addAuthor":    `["Various", "fixture-various", true]`,
		"pauseAuthor":  "OK",
		"findAuthorID": `{"authorid": "fixture-author", "authorname": "Mira Calloway", "authorlink": "https://books.example.org/authors/mira-calloway"}`,
		"getIndex": `[{"AuthorID":"fixture-author","AuthorName":"Mira Calloway","Status":"Active"},
			{"AuthorID":"fixture-various","AuthorName":"Various","Status":"Paused"}]`,
		"getWanted": `[{"BookID":"fixture-book","AuthorID":"fixture-author","BookName":"Twelve Tales of the Tideway","BookAdded":"2026-01-02"},
			{"BookID":"","AuthorID":"fixture-author"}]`,
		"getHistory": `[{"BookID":"fixture-book","AuxInfo":"eBook","Status":"Snatched","NZBdate":"2026-01-03 10:00:00"},
			{"BookID":"fixture-book","AuxInfo":" AudioBook ","Status":"Failed"},
			{"BookID":"fixture-book","AuxInfo":"Magazine","Status":"Processed"},
			{"BookID":"","AuxInfo":"eBook","Status":"Processed"}]`,
		"searchItem": `[{"title":"Various Twelve Tales of the Tideway.epub","provider":"fixture","size":1024,"mode":"direct"},
			{"title":"Tobias Wren Twelve Tales of the Tideway.mobi","provider":"fixture","size":"2048","mode":"torrent"}]`,
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/api" || q.Get("apikey") != "test-key" {
			t.Errorf("unexpected LazyLibrarian request: %s %s", r.Method, r.URL.Path)
		}
		q.Del("apikey")
		calls = append(calls, q.Encode())
		fmt.Fprint(w, replies[q.Get("cmd")])
	}))
	defer upstream.Close()
	adapter, err := NewLazyLibrarian(upstream.URL, "test-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for name, err := range map[string]error{
		"add":     adapter.AddBook(ctx, "fixture-book"),
		"queue":   adapter.Queue(ctx, "fixture-book", "ebook"),
		"unqueue": adapter.Unqueue(ctx, "fixture-book", "audiobook"),
		"search":  adapter.SearchBook(ctx, "fixture-book", "ebook"),
		"move":    adapter.MoveBook(ctx, "fixture-book", "fixture-various"),
		"pause":   adapter.PauseAuthor(ctx, "fixture-various"),
	} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if id, created, err := adapter.AddAuthor(ctx, "Various"); err != nil || id != "fixture-various" || !created {
		t.Errorf("AddAuthor = %q, %v, %v", id, created, err)
	}
	replies["addAuthor"] = `["Mira Calloway", "fixture-author", false]`
	if id, created, err := adapter.AddAuthor(ctx, "Mira Calloway"); err != nil || id != "fixture-author" || created {
		t.Errorf("AddAuthor for an author LazyLibrarian already has = %q, %v, %v", id, created, err)
	}
	if record, err := adapter.FindAuthor(ctx, "Mira Calloway"); err != nil || record.ID != "fixture-author" || record.Slug() != "mira-calloway" {
		t.Errorf("FindAuthor = %+v, %v", record, err)
	}
	authors, err := adapter.Authors(ctx)
	if err != nil || len(authors) != 2 || authors[0].Paused() || !authors[1].Paused() || authors[1].Name != "Various" {
		t.Errorf("Authors = %+v, %v", authors, err)
	}
	wanted, err := adapter.WantedAuthors(ctx)
	if err != nil || len(wanted) != 1 || wanted["fixture-book"] != "fixture-author" {
		t.Errorf("WantedAuthors = %v, %v", wanted, err)
	}
	attempts, err := adapter.Attempts(ctx)
	if err != nil || !slices.Equal(attempts, []DownloadAttempt{
		{BookID: "fixture-book", Format: "ebook", Status: "snatched"},
		{BookID: "fixture-book", Format: "audiobook", Status: "failed"},
	}) || !attempts[0].Found() || attempts[1].Found() {
		t.Errorf("Attempts = %+v, %v", attempts, err)
	}
	results, err := adapter.SearchSource(ctx, "Twelve Tales of the Tideway")
	if err != nil || len(results) != 2 || results[1].Title != "Tobias Wren Twelve Tales of the Tideway.mobi" || results[0].Provider != "fixture" ||
		results[0].Size != "1024" || results[1].Size != "2048" {
		t.Errorf("SearchSource = %+v, %v", results, err)
	}
	slices.Sort(calls)
	want := []string{
		"cat=book&cmd=searchItem&item=Twelve+Tales+of+the+Tideway",
		"cmd=addAuthor&name=Mira+Calloway",
		"cmd=addAuthor&name=Various",
		"cmd=addBook&id=fixture-book",
		"cmd=findAuthorID&name=Mira+Calloway",
		"cmd=getHistory",
		"cmd=getIndex",
		"cmd=getWanted",
		"cmd=moveBook&id=fixture-book&toid=fixture-various",
		"cmd=pauseAuthor&id=fixture-various",
		"cmd=queueBook&id=fixture-book&type=eBook",
		"cmd=searchBook&id=fixture-book&type=eBook",
		"cmd=unqueueBook&id=fixture-book&type=AudioBook",
	}
	if !slices.Equal(calls, want) {
		t.Errorf("requests = %q", calls)
	}
}

func TestLazyLibrarianCommandFailures(t *testing.T) {
	// A handler can outlive a request that timed out, so its settings are guarded.
	var mu sync.Mutex
	reply, status, delay, requests := "Invalid id", http.StatusOK, time.Duration(0), 0
	set := func(change func()) {
		mu.Lock()
		defer mu.Unlock()
		change()
	}
	sent := func() int {
		mu.Lock()
		defer mu.Unlock()
		return requests
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		body, code, wait := reply, status, delay
		mu.Unlock()
		time.Sleep(wait)
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	}))
	defer upstream.Close()
	adapter, err := NewLazyLibrarian(upstream.URL, "fixture-secret-key", 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	commands := map[string]func() error{
		"queue":   func() error { return adapter.Queue(ctx, "fixture-book", "ebook") },
		"unqueue": func() error { return adapter.Unqueue(ctx, "fixture-book", "ebook") },
		"search":  func() error { return adapter.SearchBook(ctx, "fixture-book", "ebook") },
		"book":    func() error { return adapter.AddBook(ctx, "fixture-book") },
		"move":    func() error { return adapter.MoveBook(ctx, "fixture-book", "fixture-author") },
		"pause":   func() error { return adapter.PauseAuthor(ctx, "fixture-author") },
		"add":     func() error { _, _, err := adapter.AddAuthor(ctx, "Various"); return err },
		"find":    func() error { _, err := adapter.FindAuthor(ctx, "Mira Calloway"); return err },
		"authors": func() error { _, err := adapter.Authors(ctx); return err },
		"wanted":  func() error { _, err := adapter.WantedAuthors(ctx); return err },
		"history": func() error { _, err := adapter.Attempts(ctx); return err },
		"source":  func() error { _, err := adapter.SearchSource(ctx, "Salt and Cinder"); return err },
	}
	check := func(t *testing.T, name string, err error, code string, status int) {
		t.Helper()
		var failure Failure
		if !errors.As(err, &failure) || failure.Code != code || failure.Status != status {
			t.Errorf("%s error = %v, want %s", name, err, code)
		}
		if err != nil && (strings.Contains(err.Error(), "fixture-secret-key") || strings.Contains(err.Error(), upstream.URL)) {
			t.Errorf("%s error exposes the request", name)
		}
	}
	t.Run("unexpected reply", func(t *testing.T) {
		for name, run := range commands {
			if name == "find" {
				// An unreadable reply confirms nothing and is not a failure.
				if record, err := adapter.FindAuthor(ctx, "Mira Calloway"); err != nil || record != (AuthorRecord{}) {
					t.Errorf("FindAuthor = %+v, %v", record, err)
				}
				continue
			}
			if name == "book" {
				// addBook answers before the Book is added. Queue confirms it.
				if err := run(); err != nil {
					t.Errorf("AddBook = %v", err)
				}
				continue
			}
			code := "command_rejected"
			if name == "authors" || name == "wanted" || name == "history" || name == "source" {
				code = "invalid_response"
			}
			check(t, name, run(), code, 0)
		}
	})
	t.Run("author without an ID", func(t *testing.T) {
		for _, body := range []string{`["Various", "", true]`, `["Various"]`, `{"AuthorID":"fixture-various"}`, `["Various", 7, true]`,
			// Without the flag the hub cannot tell a new author from one LazyLibrarian already had.
			`["Various", "fixture-various"]`, `["Various", "fixture-various", "yes"]`} {
			set(func() { reply = body })
			check(t, body, commands["add"](), "command_rejected", 0)
		}
	})
	t.Run("HTTP error", func(t *testing.T) {
		set(func() { status = http.StatusForbidden })
		for name, run := range commands {
			check(t, name, run(), "http_error", http.StatusForbidden)
		}
		set(func() { status = http.StatusOK })
	})
	t.Run("timeout", func(t *testing.T) {
		set(func() { delay = 300 * time.Millisecond })
		check(t, "unqueue", commands["unqueue"](), "timeout", 0)
		check(t, "source", commands["source"](), "timeout", 0)
		set(func() { delay = 0 })
	})
	t.Run("invalid request sends nothing", func(t *testing.T) {
		before := sent()
		for name, err := range map[string]error{
			"format":       adapter.Unqueue(ctx, "fixture-book", "magazine"),
			"book":         adapter.SearchBook(ctx, "", "ebook"),
			"queue format": adapter.Queue(ctx, "fixture-book", "magazine"),
			"new book":     adapter.AddBook(ctx, ""),
			"move target":  adapter.MoveBook(ctx, "fixture-book", ""),
			"pause target": adapter.PauseAuthor(ctx, ""),
			"author name":  func() error { _, _, err := adapter.AddAuthor(ctx, " "); return err }(),
			"find name":    func() error { _, err := adapter.FindAuthor(ctx, " "); return err }(),
			"search text":  func() error { _, err := adapter.SearchSource(ctx, ""); return err }(),
		} {
			check(t, name, err, "invalid_request", 0)
		}
		if sent() != before {
			t.Errorf("invalid requests reached LazyLibrarian: %d", sent()-before)
		}
	})
	t.Run("missing key", func(t *testing.T) {
		keyless, err := NewLazyLibrarian(upstream.URL, "", time.Second)
		if err != nil {
			t.Fatal(err)
		}
		before := sent()
		check(t, "unqueue", keyless.Unqueue(ctx, "fixture-book", "ebook"), "missing_credentials", 0)
		_, err = keyless.Authors(ctx)
		check(t, "authors", err, "missing_credentials", 0)
		if sent() != before {
			t.Error("a request was sent without a key")
		}
	})
}

func TestLazyLibrarianFindAuthorReplies(t *testing.T) {
	var reply string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, reply)
	}))
	defer upstream.Close()
	adapter, err := NewLazyLibrarian(upstream.URL, "test-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ reply, id, slug string }{
		"JSON":                    {`{"authorid": "fixture-7", "authorlink": "https://books.example.org/authors/mira-calloway", "authorimg": ""}`, "fixture-7", "mira-calloway"},
		"JSON in a string":        {`"{\"authorid\": \"fixture-7\", \"authorlink\": \"https://books.example.org/authors/mira-calloway/\"}"`, "fixture-7", "mira-calloway"},
		"Python dictionary":       {`{'authorid': 'fixture-7', 'authorname': 'Mira Calloway', 'authorlink': 'https://books.example.org/authors/Mira-Calloway?ref=search', 'about': None}`, "fixture-7", "mira-calloway"},
		"Python, name apostrophe": {`{'authorname': "Odile O'Marsh", 'authorid': 'fixture-8', 'authorlink': "https://books.example.org/authors/odile-o-marsh"}`, "fixture-8", "odile-o-marsh"},
		"no link":                 {`{"authorid": "fixture-7"}`, "fixture-7", ""},
		"link of another type":    {`{"authorid": 7, "authorlink": ["mira-calloway"]}`, "", ""},
		"empty object":            {`{}`, "", ""},
		"Python empty":            {`{}`, "", ""},
		"not found text":          {`Author not found`, "", ""},
		"empty":                   {``, "", ""},
		"HTML error page":         {`<html><body>authorlink: mira-calloway</body></html>`, "", ""},
		"a list":                  {`["mira-calloway"]`, "", ""},
		"quoted fields in a page": {`<p>'authorid': 'fixture-7', 'authorlink': 'https://books.example.org/authors/mira-calloway'</p>`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			reply = tc.reply
			record, err := adapter.FindAuthor(t.Context(), "Mira Calloway")
			if err != nil || record.ID != tc.id || record.Slug() != tc.slug {
				t.Errorf("FindAuthor = %+v (slug %q), %v; want %q, %q", record, record.Slug(), err, tc.id, tc.slug)
			}
		})
	}
}
