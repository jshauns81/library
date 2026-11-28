package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type CatalogBook struct {
	ID, Title        string
	Authors          []string
	HardcoverID      int
	ISBNs, ASINs     []string
	Ebook, Audiobook string
}

const catalogPageSize = 200

func (a *Audiobookshelf) Catalog(ctx context.Context, emit func(CatalogBook)) error {
	if a.token == "" {
		return Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	libraries, err := a.libraries(ctx)
	if err != nil {
		return err
	}
	for _, library := range libraries {
		if library.MediaType != "book" {
			continue
		}
		for number := 0; ; number++ {
			var page struct {
				Total   *int      `json:"total"`
				Results []absItem `json:"results"`
			}
			query := url.Values{"limit": {strconv.Itoa(catalogPageSize)}, "page": {strconv.Itoa(number)},
				"sort": {"media.metadata.title"}, "minified": {"1"}}
			if err := a.json(ctx, http.MethodGet, "/api/libraries/"+library.ID+"/items?"+query.Encode(), a.token, nil, &page); err != nil {
				return err
			}
			if page.Total == nil || page.Results == nil || *page.Total < 0 {
				return invalidResponse()
			}
			for _, value := range page.Results {
				if !validABSID(value.ID) || value.Missing || value.Invalid {
					continue
				}
				meta := value.Media.Metadata
				entry := CatalogBook{ID: value.ID, Title: meta.Title, Authors: absCatalogAuthors(meta.AuthorName),
					ISBNs: []string{meta.ISBN}, ASINs: []string{meta.ASIN}}
				if value.Media.NumTracks > 0 {
					entry.Audiobook = "owned"
				}
				if value.Media.EbookFormat != "" {
					entry.Ebook = "owned"
				}
				if entry.Ebook != "" || entry.Audiobook != "" {
					emit(entry)
				}
			}
			if len(page.Results) == 0 || (number+1)*catalogPageSize >= *page.Total {
				break
			}
		}
	}
	return nil
}

func absCatalogAuthors(raw string) []string {
	var authors []string
	// Minified metadata flattens the authors into one string. Explicit
	// separators take precedence over the comma used in an inverted name.
	raw = strings.ReplaceAll(strings.ReplaceAll(raw, " & ", ";"), " and ", ";")
	for group := range strings.SplitSeq(raw, ";") {
		group = strings.TrimSpace(group)
		if invertedCatalogAuthor(group) {
			authors = append(authors, group)
			continue
		}
		for author := range strings.SplitSeq(group, ",") {
			if author = strings.TrimSpace(author); author != "" {
				authors = append(authors, author)
			}
		}
	}
	return authors
}

func invertedCatalogAuthor(group string) bool {
	first, rest, comma := strings.Cut(group, ",")
	surname, given := strings.Fields(first), strings.Fields(rest)
	if !comma || len(given) == 0 || strings.Contains(rest, ",") {
		return false
	}
	if len(surname) == 2 {
		switch strings.ToLower(strings.TrimSuffix(surname[1], ".")) {
		case "jr", "sr", "ii", "iii", "iv":
			return true
		}
	}
	if len(surname) != 1 {
		return false
	}
	// A full name after the comma is usually a second author. An initial
	// followed by a given name is a common inverted-name form.
	initial, size := utf8.DecodeRuneInString(given[0])
	return len(given) == 1 || (unicode.IsLetter(initial) && given[0][size:] == ".")
}

func (g *Grimmory) Catalog(ctx context.Context, emit func(CatalogBook)) error {
	if g.username == "" || g.password == "" {
		return Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	for number := 0; ; number++ {
		query := url.Values{"size": {strconv.Itoa(catalogPageSize)}, "page": {strconv.Itoa(number)}}
		var page grimmoryPage
		if err := g.fetchPage(ctx, query, &page); err != nil {
			return err
		}
		if page.Metadata == nil || page.Metadata.Total < 0 || page.Content == nil {
			return invalidResponse()
		}
		for _, value := range page.Content {
			if value.ID <= 0 || value.Physical {
				continue
			}
			meta := value.Metadata
			title := meta.Title
			if title == "" {
				title = value.Title
			}
			entry := CatalogBook{ID: strconv.Itoa(value.ID), Title: title, Authors: meta.Authors,
				HardcoverID: positiveID(string(meta.HardcoverBookID)),
				ISBNs:       []string{meta.ISBN10, meta.ISBN13}, ASINs: []string{meta.ASIN}}
			if entry.HardcoverID == 0 {
				entry.HardcoverID = positiveID(string(meta.HardcoverSnakeID))
			}
			if len(value.Files) == 0 && value.PrimaryFile == nil {
				// Older page responses carry a single book without file details.
				entry.Ebook = "owned"
			}
			for _, file := range value.Files {
				entry.addGrimmoryFile(file.Type)
			}
			if value.PrimaryFile != nil {
				entry.addGrimmoryFile(value.PrimaryFile.Type)
			}
			if entry.Ebook != "" || entry.Audiobook != "" {
				emit(entry)
			}
		}
		if len(page.Content) == 0 || (page.Metadata.Pages > 0 && number+1 >= page.Metadata.Pages) ||
			(page.Metadata.Pages == 0 && (number+1)*catalogPageSize >= page.Metadata.Total) {
			return nil
		}
	}
}

func (b *CatalogBook) addGrimmoryFile(kind string) {
	switch strings.ToUpper(kind) {
	case "AUDIOBOOK":
		b.Audiobook = "owned"
	case "EPUB", "PDF", "MOBI", "AZW3", "CBX", "FB2", "CBR", "CBZ":
		b.Ebook = "owned"
	}
}

type lazyBook struct {
	ID         string          `json:"BookID"`
	Title      string          `json:"BookName"`
	Author     string          `json:"AuthorName"`
	ISBN       string          `json:"BookIsbn"`
	ASIN       string          `json:"ASIN"`
	BookASIN   string          `json:"BookAsin"`
	Hardcover  json.RawMessage `json:"hc_id"`
	Status     string          `json:"Status"`
	AudioState string          `json:"AudioStatus"`
}

func (b lazyBook) catalog(author string) CatalogBook {
	if b.Author != "" {
		author = b.Author
	}
	if b.ASIN == "" {
		b.ASIN = b.BookASIN
	}
	isin := strings.FieldsFunc(b.ISBN, func(r rune) bool { return strings.ContainsRune(",;|/", r) })
	for _, id := range isin {
		if len(strings.TrimSpace(id)) == 10 && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(id)), "B") && b.ASIN == "" {
			b.ASIN = id
		}
	}
	var asins []string
	if b.ASIN != "" {
		asins = []string{b.ASIN}
	}
	return CatalogBook{ID: b.ID, Title: b.Title, Authors: []string{author},
		HardcoverID: positiveID(string(b.Hardcover)), ISBNs: isin, ASINs: asins,
		Ebook: lazyStage(b.Status), Audiobook: lazyStage(b.AudioState)}
}

func positiveID(raw string) int {
	value, err := strconv.Atoi(strings.Trim(raw, "\" "))
	if err != nil || value < 1 {
		return 0
	}
	return value
}

func lazyStage(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "wanted":
		return "wanted"
	case "snatched", "downloading", "downloaded", "processing", "processed", "seeding":
		return "transit"
	default:
		return ""
	}
}

func (l *LazyLibrarian) Catalog(ctx context.Context, includeAuthor func(string) bool, emit func(CatalogBook)) error {
	if l.key == "" {
		return Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()

	var authors []struct {
		ID   string `json:"AuthorID"`
		Name string `json:"AuthorName"`
	}
	if err := l.json(ctx, http.MethodGet, l.apiPath("getIndex", "", ""), "", nil, &authors); err != nil {
		return err
	}
	if authors == nil {
		return invalidResponse()
	}
	for _, author := range authors {
		if author.ID == "" || !includeAuthor(author.Name) {
			continue
		}
		var result struct {
			Books []lazyBook `json:"books"`
		}
		if err := l.json(ctx, http.MethodGet, l.apiPath("getAuthor", author.ID, ""), "", nil, &result); err != nil {
			return err
		}
		if result.Books == nil {
			return invalidResponse()
		}
		for _, book := range result.Books {
			if book.ID != "" {
				emit(book.catalog(author.Name))
			}
		}
	}
	return nil
}

func (l *LazyLibrarian) Queue(ctx context.Context, id, format string) error {
	if l.key == "" {
		return Failure{Code: "missing_credentials"}
	}
	var kind string
	switch format {
	case "ebook":
		kind = "eBook"
	case "audiobook":
		kind = "AudioBook"
	default:
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	var result string
	body, err := l.request(ctx, http.MethodGet, l.apiPath("queueBook", id, kind), "", nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(body)) != "OK" && (json.Unmarshal(body, &result) != nil || result != "OK") {
		return Failure{Code: "queue_rejected"}
	}
	return nil
}

func (l *LazyLibrarian) apiPath(command, id, kind string) string {
	query := url.Values{"cmd": {command}, "apikey": {l.key}}
	if id != "" {
		query.Set("id", id)
	}
	if kind != "" {
		query.Set("type", kind)
	}
	return "/api?" + query.Encode()
}
