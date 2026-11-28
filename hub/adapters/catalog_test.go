package adapters

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGrimmoryCatalogueIncludesFormatsAndIdentifiers(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			fmt.Fprint(w, `{"accessToken":"test-token"}`)
		case "/api/v1/books/page":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				t.Error("missing service token")
			}
			fmt.Fprint(w, `{"page":{"totalElements":2,"totalPages":1},"content":[
				{"id":1,"primaryFile":{"bookType":"AUDIOBOOK"},"alternativeFormats":[{"bookType":"EPUB"}],
				 "metadata":{"title":"A Princess of Mars","hardcoverBookId":17,"asin":"B0000000M9","authors":["Edgar Rice Burroughs"]}},
				{"id":2,"isPhysical":true,"metadata":{"title":"The Gods of Mars"}}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	adapter, err := NewGrimmory(upstream.URL, "test-reader", "test-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var results []CatalogBook
	if err := adapter.Catalog(t.Context(), func(b CatalogBook) { results = append(results, b) }); err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].HardcoverID != 17 || results[0].Ebook != "owned" ||
		results[0].Audiobook != "owned" || results[0].ASINs[0] != "B0000000M9" {
		t.Fatalf("catalog matches = %+v", results)
	}
}

func TestLazyLibrarianAuthorRecordsAndEbookRequest(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("cmd") {
		case "getIndex":
			fmt.Fprint(w, `[{"AuthorID":"baum","AuthorName":"L. Frank Baum"},{"AuthorID":"doyle","AuthorName":"Arthur Conan Doyle"}]`)
		case "getAuthor":
			if q.Get("id") != "baum" {
				t.Error("requested an unrelated author")
			}
			fmt.Fprint(w, `{"author":[{"AuthorID":"baum"}],"books":[
				{"BookID":"oz-1","BookName":"The Wonderful Wizard of Oz","hc_id":"101",
				 "BookIsbn":"9780000000019","Status":"Wanted","audiostatus":"Snatched"}
			]}`)
		case "queueBook":
			if q.Get("id") != "oz-1" || q.Get("type") != "eBook" || q.Get("apikey") != "test-key" {
				t.Error("wrong LazyLibrarian ebook request")
			}
			fmt.Fprint(w, "OK")
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	adapter, err := NewLazyLibrarian(upstream.URL, "test-key", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var results []CatalogBook
	if err := adapter.Catalog(t.Context(), func(author string) bool { return author == "L. Frank Baum" },
		func(book CatalogBook) { results = append(results, book) }); err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].HardcoverID != 101 || results[0].Ebook != "wanted" || results[0].Audiobook != "transit" {
		t.Fatalf("catalog matches = %+v", results)
	}
	if err := adapter.Queue(t.Context(), results[0].ID, "ebook"); err != nil {
		t.Fatal(err)
	}
}

func TestLazyLibrarianStage(t *testing.T) {
	for _, test := range []struct{ state, want string }{
		{"Wanted", "wanted"}, {"Snatched", "transit"}, {"DownLoading", "transit"},
		{"Processing", "transit"}, {"Downloaded", "transit"}, {"Processed", "transit"}, {"Seeding", "transit"},
		{"Have", ""}, {"Open", ""}, {"Skipped", ""}, {"Failed", ""}, {"", ""},
	} {
		if got := lazyStage(test.state); got != test.want {
			t.Errorf("lazyStage(%q) = %q, want %q", test.state, got, test.want)
		}
	}
}
