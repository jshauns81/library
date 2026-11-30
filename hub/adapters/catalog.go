package adapters

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jshauns81/library/hub/match"
)

type CatalogBook struct {
	ID, Title        string
	Authors          []string
	HardcoverID      int
	ISBNs, ASINs     []string
	Ebook, Audiobook string
	Series           []BookPosition
	Pages            int
	Duration         float64
}

func (b CatalogBook) Identity() match.Identity {
	return match.Identity{HardcoverID: b.HardcoverID, Title: b.Title, Authors: b.Authors,
		ISBNs: b.ISBNs, ASINs: b.ASINs}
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
				entry := CatalogBook{ID: value.ID, Title: meta.Title, Authors: match.CatalogueAuthors(meta.AuthorName),
					ISBNs: []string{meta.ISBN}, ASINs: []string{meta.ASIN}, HardcoverID: match.HardcoverID(string(meta.Hardcover))}
				for _, series := range meta.Series {
					entry.Series = append(entry.Series, BookPosition{Series: series.Name, Position: parsePosition(series.Sequence)})
				}
				if len(entry.Series) == 0 && meta.SeriesName != "" {
					entry.Series = []BookPosition{{Series: meta.SeriesName}}
				}
				if value.Media.NumTracks > 0 {
					entry.Duration = value.Media.Duration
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
				HardcoverID: match.HardcoverID(string(meta.HardcoverBookID)),
				ISBNs:       []string{meta.ISBN10, meta.ISBN13}, ASINs: []string{meta.ASIN}}
			entry.Pages = meta.PageCount
			if meta.SeriesName != "" {
				entry.Series = []BookPosition{{Series: meta.SeriesName, Position: parsePosition(string(meta.SeriesNumber))}}
			}
			if entry.HardcoverID == 0 {
				entry.HardcoverID = match.HardcoverID(string(meta.HardcoverSnakeID))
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

func parsePosition(raw string) *float64 {
	position, err := strconv.ParseFloat(strings.Trim(strings.TrimSpace(raw), `"`), 64)
	if err != nil || math.IsNaN(position) || math.IsInf(position, 0) || position < 0 {
		return nil
	}
	return &position
}

func (b *CatalogBook) addGrimmoryFile(kind string) {
	// These two Grimmory file types describe a group of formats.
	switch strings.ToUpper(kind) {
	case "AUDIOBOOK":
		b.Audiobook = "owned"
	case "CBX":
		b.Ebook = "owned"
	default:
		switch match.FileFormat("." + kind) {
		case match.Ebook:
			b.Ebook = "owned"
		case match.Audiobook:
			b.Audiobook = "owned"
		}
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
		HardcoverID: match.HardcoverID(string(b.Hardcover)), ISBNs: isin, ASINs: asins,
		Ebook: lazyStage(b.Status), Audiobook: lazyStage(b.AudioState)}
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
