package adapters

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync/atomic"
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

func TestAudiobookshelfCatalog(t *testing.T) {
	const audiobook = `{"id":"audio","media":{"numTracks":3,"metadata":{"title":"The Wonderful Wizard of Oz","authorName":"Baum, L. Frank","isbn":"9780000000019"}}}`
	const ebook = `{"id":"ebook","media":{"ebookFormat":"epub","metadata":{"title":"Fixture Book","authorName":"Example Writer, Another Writer"}}}`
	const both = `{"id":"both","media":{"numTracks":1,"ebookFormat":"epub","metadata":{"title":"Fixture Omnibus","authorName":"Baum, L. Frank; Example Writer","asin":"B0000000OZ"}}}`
	const skipped = `{"id":"missing","isMissing":true,"media":{"numTracks":1}},
		{"id":"invalid","isInvalid":true,"media":{"numTracks":1}},
		{"id":"bad/id","media":{"numTracks":1}},{"id":"fileless","media":{}}`

	for _, tc := range []struct {
		name  string
		pages []string
		want  []CatalogBook
		code  string
	}{
		{"pagination, formats and authors", []string{
			`{"total":201,"results":[` + audiobook + "," + ebook + "," + skipped + "]}",
			`{"total":201,"results":[` + both + "]}",
		}, []CatalogBook{
			{ID: "audio", Title: "The Wonderful Wizard of Oz", Authors: []string{"Baum, L. Frank"}, ISBNs: []string{"9780000000019"}, ASINs: []string{""}, Audiobook: "owned"},
			{ID: "ebook", Title: "Fixture Book", Authors: []string{"Example Writer", "Another Writer"}, ISBNs: []string{""}, ASINs: []string{""}, Ebook: "owned"},
			{ID: "both", Title: "Fixture Omnibus", Authors: []string{"Baum, L. Frank", "Example Writer"}, ISBNs: []string{""}, ASINs: []string{"B0000000OZ"}, Ebook: "owned", Audiobook: "owned"},
		}, ""},
		{"empty page ends scan", []string{`{"total":1000,"results":[]}`}, nil, ""},
		{"missing total", []string{`{"results":[]}`}, nil, "invalid_response"},
		{"negative total", []string{`{"total":-1,"results":[]}`}, nil, "invalid_response"},
		{"wrong total type", []string{`{"total":"1","results":[]}`}, nil, "invalid_response"},
		{"missing results", []string{`{"total":1}`}, nil, "invalid_response"},
		{"wrong results type", []string{`{"total":1,"results":{}}`}, nil, "invalid_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pages atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("missing Audiobookshelf token")
				}
				switch r.URL.Path {
				case "/api/libraries":
					fmt.Fprint(w, `{"libraries":[{"id":"pods","mediaType":"podcast"},{"id":"books","mediaType":"book"}]}`)
				case "/api/libraries/books/items":
					page := int(pages.Add(1) - 1)
					if page >= len(tc.pages) || r.URL.Query().Get("page") != strconv.Itoa(page) ||
						r.URL.Query().Get("limit") != "200" || r.URL.Query().Get("minified") != "1" {
						t.Error("unexpected catalogue page")
						http.Error(w, "bad page", http.StatusBadRequest)
						return
					}
					fmt.Fprint(w, tc.pages[page])
				default:
					t.Error("catalogue requested a non-book library")
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			abs, err := NewAudiobookshelf(upstream.URL, "test-token", time.Second)
			if err != nil {
				t.Fatal(err)
			}
			var got []CatalogBook
			err = abs.Catalog(t.Context(), func(book CatalogBook) { got = append(got, book) })
			var wantErr error
			if tc.code != "" {
				wantErr = Failure{Code: tc.code}
			}
			if err != wantErr || !reflect.DeepEqual(got, tc.want) || int(pages.Load()) != len(tc.pages) {
				t.Errorf("catalogue = %+v, pages = %d, error = %v", got, pages.Load(), err)
			}
		})
	}
}

func TestAudiobookshelfCatalogueAuthors(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"Anonymous, Example Writer", []string{"Anonymous", "Example Writer"}},
		{"Baum, L. Frank", []string{"Baum, L. Frank"}},
		{"Smith Jr., John", []string{"Smith Jr., John"}},
		{"Smith Jr., John; Anonymous, Example Writer", []string{"Smith Jr., John", "Anonymous", "Example Writer"}},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			if got := absCatalogAuthors(tc.raw); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("authors = %q, want %q", got, tc.want)
			}
		})
	}
}
