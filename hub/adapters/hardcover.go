package adapters

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const HardcoverEndpoint = "https://api.hardcover.app/v1/graphql"

type Hardcover struct {
	client
	token string
	slot  chan struct{}
	next  time.Time
}

type SeriesInfo struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Author      struct {
		Name string `json:"name"`
	} `json:"author"`
}

type SeriesBook struct {
	Position    *float64 `json:"position"`
	Details     string   `json:"details"`
	Compilation bool     `json:"compilation"`
	Book        struct {
		ID            int    `json:"id"`
		Title         string `json:"title"`
		Category      int    `json:"book_category_id"`
		Partial       bool   `json:"is_partial_book"`
		CanonicalID   int    `json:"canonical_id"`
		ReleaseYear   int    `json:"release_year"`
		Contributions []struct {
			Author struct {
				Name string `json:"name"`
			} `json:"author"`
		} `json:"contributions"`
		Editions []struct {
			ISBN10 string `json:"isbn_10"`
			ISBN13 string `json:"isbn_13"`
			ASIN   string `json:"asin"`
		} `json:"editions"`
	} `json:"book"`
}

type Series struct {
	SeriesInfo
	Books []SeriesBook `json:"books"`
}

func NewHardcover(endpoint, token string, timeout time.Duration) (*Hardcover, error) {
	c, err := newClient(endpoint, timeout)
	token = strings.TrimSpace(token)
	if prefix, rest, ok := strings.Cut(token, " "); ok && strings.EqualFold(prefix, "Bearer") {
		token = strings.TrimSpace(rest)
	}
	return &Hardcover{client: c, token: token, slot: make(chan struct{}, 1)}, err
}

const searchSeriesQuery = `query FindSeries($name: String!) {
  series(where: {name: {_ilike: $name}, canonical_id: {_is_null: true}, books_count: {_gt: 0}},
    order_by: [{books_count: desc}, {id: asc}], limit: 20) {
    id name author { name }
  }
}`

func (h *Hardcover) Search(ctx context.Context, name string) ([]SeriesInfo, error) {
	name = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(name)
	var result struct {
		Series []SeriesInfo `json:"series"`
	}
	err := h.query(ctx, searchSeriesQuery, map[string]any{"name": "%" + name + "%"}, &result)
	return result.Series, err
}

const memberFields = `
  position details compilation
  book {
    id title release_year book_category_id is_partial_book canonical_id
    contributions(where: {contributor_role: {slug: {_eq: "author"}}}) { author { name } }
    editions(where: {_or: [{isbn_10: {_is_null: false}}, {isbn_13: {_is_null: false}}, {asin: {_is_null: false}}]}) {
      isbn_10 isbn_13 asin
    }
  }
`

const seriesPageSize = 100

// Hardcover groups ordinary books by position and compilations by range.
// Unpositioned entries are grouped by book so one null position doesn't hide the rest.
const seriesQuery = `query SeriesMembers($id: Int!, $limit: Int!, $offset: Int!) {
  series(where: {id: {_eq: $id}, canonical_id: {_is_null: true}}, limit: 1) {
    id name description author { name }
    numbered: book_series(distinct_on: position, limit: $limit, offset: $offset,
      order_by: [{position: asc}, {book: {users_count: desc}}, {book_id: asc}],
      where: {book: {canonical_id: {_is_null: true}, is_partial_book: {_eq: false}},
        position: {_is_null: false}, compilation: {_eq: false}}) {` + memberFields + `}
    unnumbered: book_series(distinct_on: book_id, limit: $limit, offset: $offset,
      order_by: [{book_id: asc}],
      where: {book: {canonical_id: {_is_null: true}, is_partial_book: {_eq: false}},
        position: {_is_null: true}, compilation: {_eq: false}}) {` + memberFields + `}
    compilations: book_series(distinct_on: details, limit: $limit, offset: $offset,
      order_by: [{details: asc}, {book: {users_count: desc}}, {book_id: asc}],
      where: {book: {canonical_id: {_is_null: true}, is_partial_book: {_eq: false}},
        details: {_is_null: false, _neq: ""}, compilation: {_eq: true}}) {` + memberFields + `}
    collections: book_series(distinct_on: book_id, limit: $limit, offset: $offset,
      order_by: [{book_id: asc}],
      where: {book: {canonical_id: {_is_null: true}, is_partial_book: {_eq: false}},
        _or: [{details: {_is_null: true}}, {details: {_eq: ""}}], compilation: {_eq: true}}) {` + memberFields + `}
  }
}`

func (h *Hardcover) Series(ctx context.Context, id int) (Series, error) {
	var result Series
	seen := make(map[int]bool)
	for offset := 0; ; offset += seriesPageSize {
		var page struct {
			Series []struct {
				SeriesInfo
				Numbered     []SeriesBook `json:"numbered"`
				Unnumbered   []SeriesBook `json:"unnumbered"`
				Compilations []SeriesBook `json:"compilations"`
				Collections  []SeriesBook `json:"collections"`
			} `json:"series"`
		}
		if err := h.query(ctx, seriesQuery, map[string]any{"id": id, "offset": offset, "limit": seriesPageSize}, &page); err != nil {
			return Series{}, err
		}
		if len(page.Series) == 0 {
			if offset == 0 {
				return Series{}, Failure{Code: "series_not_found", Status: http.StatusNotFound}
			}
			return Series{}, invalidResponse()
		}
		value := page.Series[0]
		if value.ID != id || value.Name == "" {
			return Series{}, invalidResponse()
		}
		result.SeriesInfo = value.SeriesInfo
		groups := [][]SeriesBook{value.Numbered, value.Unnumbered, value.Compilations, value.Collections}
		more := false
		for _, books := range groups {
			more = more || len(books) == seriesPageSize
			for _, entry := range books {
				book := entry.Book
				if book.ID > 0 && book.Title != "" && book.CanonicalID == 0 && !book.Partial && !seen[book.ID] {
					result.Books = append(result.Books, entry)
					seen[book.ID] = true
				}
			}
		}
		if !more {
			break
		}
	}
	SortReadingOrder(result.Books)
	return result, nil
}

// SortReadingOrder also handles previously cached Series with unpositioned Omnibuses.
func SortReadingOrder(books []SeriesBook) {
	slices.SortStableFunc(books, func(a, b SeriesBook) int {
		aPosition, aOK := readingPosition(a)
		bPosition, bOK := readingPosition(b)
		switch {
		case !aOK && !bOK:
		case !aOK:
			return 1
		case !bOK:
			return -1
		default:
			if n := cmp.Compare(aPosition, bPosition); n != 0 {
				return n
			}
		}
		if a.Compilation != b.Compilation {
			if a.Compilation {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.Book.ID, b.Book.ID)
	})
}

func readingPosition(book SeriesBook) (float64, bool) {
	if book.Position != nil {
		return *book.Position, true
	}
	if !book.Compilation {
		return 0, false
	}
	details := strings.TrimSpace(book.Details)
	end := len(details)
	start := end
	for start > 0 {
		ch := details[start-1]
		if (ch < '0' || ch > '9') && ch != '.' {
			break
		}
		start--
	}
	position, err := strconv.ParseFloat(details[start:end], 64)
	return position, err == nil
}

func (h *Hardcover) query(ctx context.Context, query string, vars map[string]any, dest any) error {
	if h.token == "" {
		return Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	select {
	case h.slot <- struct{}{}:
	case <-ctx.Done():
		return requestFailure(ctx)
	}
	defer func() { <-h.slot }()
	if delay := time.Until(h.next); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return requestFailure(ctx)
		}
	}
	h.next = time.Now().Add(2 * time.Second)

	payload, err := json.Marshal(map[string]any{"query": query, "variables": vars})
	if err != nil {
		return Failure{Code: "invalid_request"}
	}
	response := struct {
		Data   any               `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}{Data: dest}
	if err := h.json(ctx, http.MethodPost, "", h.token, payload, &response); err != nil {
		if statusIs(err, http.StatusTooManyRequests) {
			h.next = time.Now().Add(time.Minute)
		}
		return err
	}
	if response.Data == nil || len(response.Errors) > 0 {
		return invalidResponse()
	}
	return nil
}
