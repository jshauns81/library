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

	"github.com/jshauns81/library/hub/match"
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
	// Top holds the Series' most read Book when a search asked for it.
	Top []struct {
		Book struct {
			UsersCount int `json:"users_count"`
		} `json:"book"`
	} `json:"top,omitempty"`
}

// Readers is how many readers the Series' most read Book has, when known. It
// tells apart Series that share a name.
func (s SeriesInfo) Readers() int {
	if len(s.Top) == 0 {
		return 0
	}
	return s.Top[0].Book.UsersCount
}

type SeriesBook struct {
	Position    *float64 `json:"position"`
	Details     string   `json:"details"`
	Compilation bool     `json:"compilation"`
	Book        Book     `json:"book"`
}

type Book struct {
	ID            int    `json:"id"`
	Title         string `json:"title"`
	Pages         int    `json:"pages,omitempty"`
	AudioSeconds  int    `json:"audio_seconds,omitempty"`
	Category      int    `json:"book_category_id"`
	Partial       bool   `json:"is_partial_book"`
	CanonicalID   int    `json:"canonical_id"`
	ReleaseYear   int    `json:"release_year"`
	ReleaseDate   string `json:"release_date,omitempty"`
	Contributions []struct {
		Author struct {
			Name string `json:"name"`
		} `json:"author"`
	} `json:"contributions"`
	Editions []struct {
		ISBN10       string `json:"isbn_10"`
		ISBN13       string `json:"isbn_13"`
		ASIN         string `json:"asin"`
		Pages        int    `json:"pages,omitempty"`
		AudioSeconds int    `json:"audio_seconds,omitempty"`
	} `json:"editions"`
	Series []BookSeries `json:"book_series,omitempty"`
}

type BookSeries struct {
	Position    *float64 `json:"position,omitempty"`
	Details     string   `json:"details,omitempty"`
	Compilation bool     `json:"compilation,omitempty"`
	Series      struct {
		ID        int    `json:"id"`
		Name      string `json:"name"`
		Books     int    `json:"books_count"`
		Canonical int    `json:"canonical_id"`
	} `json:"series"`
}

func (b Book) Identity() match.Identity {
	identity := match.Identity{HardcoverID: b.ID, Title: b.Title}
	for _, contribution := range b.Contributions {
		if contribution.Author.Name != "" {
			identity.Authors = append(identity.Authors, contribution.Author.Name)
		}
	}
	for _, edition := range b.Editions {
		identity.ISBNs = append(identity.ISBNs, edition.ISBN10, edition.ISBN13)
		identity.ASINs = append(identity.ASINs, edition.ASIN)
	}
	return identity
}

func (b Book) MostSpecificSeries() int {
	id, count := 0, 0
	for _, member := range b.Series {
		series := member.Series
		if series.ID > 0 && series.Canonical == 0 && series.Books > 0 &&
			(id == 0 || series.Books < count || (series.Books == count && series.ID < id)) {
			id, count = series.ID, series.Books
		}
	}
	return id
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

// Hardcover refuses pattern operators such as _ilike with 403, so a Series is
// found through its search index and then read by ID.
const searchSeriesQuery = `query FindSeries($query: String!) {
  search(query: $query, query_type: "Series", per_page: 20, page: 1) { ids }
}`

const seriesByIDQuery = `query SeriesByID($ids: [Int!]!) {
  series(where: {id: {_in: $ids}, canonical_id: {_is_null: true}, books_count: {_gt: 0}}) {
    id name author { name }
    top: book_series(order_by: [{book: {users_count: desc_nulls_last}}], limit: 1) { book { users_count } }
  }
}`

// Search returns the Series Hardcover ranks for a name, best first.
func (h *Hardcover) Search(ctx context.Context, name string) ([]SeriesInfo, error) {
	var found struct {
		Search struct {
			IDs []json.Number `json:"ids"`
		} `json:"search"`
	}
	if err := h.query(ctx, searchSeriesQuery, map[string]any{"query": name}, &found); err != nil {
		return nil, err
	}
	var ids []int
	order := map[int]int{}
	for _, raw := range found.Search.IDs {
		if id, err := strconv.Atoi(strings.Trim(raw.String(), `"`)); err == nil && id > 0 {
			order[id] = len(ids)
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var result struct {
		Series []SeriesInfo `json:"series"`
	}
	if err := h.query(ctx, seriesByIDQuery, map[string]any{"ids": ids}, &result); err != nil {
		return nil, err
	}
	slices.SortStableFunc(result.Series, func(a, b SeriesInfo) int { return cmp.Compare(order[a.ID], order[b.ID]) })
	return result.Series, nil
}

const bookFields = `
    id title release_year release_date book_category_id is_partial_book canonical_id pages audio_seconds
    contributions(where: {contributor_role: {slug: {_eq: "author"}}}) { author { name } }
    editions(where: {_or: [{isbn_10: {_is_null: false}}, {isbn_13: {_is_null: false}}, {asin: {_is_null: false}}]}) {
      isbn_10 isbn_13 asin pages audio_seconds
    }
`

const memberFields = `
  position details compilation
  book {` + bookFields + `
    book_series(where: {series: {canonical_id: {_is_null: true}}},
      distinct_on: series_id, order_by: [{series_id: asc}, {position: asc}], limit: 24) {
      position details compilation series { id name books_count canonical_id }
    }
  }
`

const readingBooksQuery = `query ReadingBooks($where: books_bool_exp!) {
  books(where: $where, order_by: [{users_count: desc}, {id: asc}], limit: 50) {` + bookFields + `
    book_series { position details compilation series { id name books_count canonical_id } }
  }
}`

// ReadingBooks looks up only Books with active reading positions. The hub's
// Match rules still weigh all returned candidates before accepting one.
func (h *Hardcover) ReadingBooks(ctx context.Context, copy match.Identity) ([]Book, error) {
	var idFilters []map[string]any
	if copy.HardcoverID > 0 {
		idFilters = append(idFilters, map[string]any{"id": map[string]int{"_eq": copy.HardcoverID}})
	}
	isbn10, isbn13, asins := match.EditionIdentifiers(copy)
	for field, values := range map[string][]string{"isbn_10": isbn10, "isbn_13": isbn13, "asin": asins} {
		if len(values) != 0 {
			idFilters = append(idFilters, map[string]any{"editions": map[string]any{field: map[string]any{"_in": values}}})
		}
	}
	if len(idFilters) != 0 {
		books, err := h.readingBooks(ctx, idFilters)
		if err != nil || len(books) != 0 {
			return books, err
		}
	}
	if len(copy.Authors) == 0 {
		return nil, nil
	}
	literal := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)
	var titleFilters []map[string]any
	seen := make(map[string]bool)
	addPattern := func(pattern string) {
		if pattern == "" || seen[pattern] {
			return
		}
		seen[pattern] = true
		titleFilters = append(titleFilters, map[string]any{"title": map[string]string{"_ilike": pattern}})
	}
	addTitle := func(series string) {
		title, numbered, _ := match.TitleVariants(copy.Title, series)
		if title != "" {
			pattern := literal.Replace(title)
			addPattern(pattern)
			addPattern(pattern + ":%")
			if numbered != "" {
				addPattern(pattern + ",%")
			}
		}
		addPattern(literal.Replace(numbered))
	}
	addTitle("")
	if copy.Series != "" {
		addTitle(copy.Series)
	}
	if prefix := match.TitleSeriesPrefix(copy.Title); prefix != "" {
		addTitle(prefix)
		addPattern(literal.Replace(prefix))
	}
	addPattern(literal.Replace(strings.TrimSpace(copy.Title)))
	if len(titleFilters) == 0 {
		return nil, nil
	}
	return h.readingBooks(ctx, titleFilters)
}

func (h *Hardcover) readingBooks(ctx context.Context, filters []map[string]any) ([]Book, error) {
	var result struct {
		Books []Book `json:"books"`
	}
	vars := map[string]any{"where": map[string]any{
		"canonical_id": map[string]bool{"_is_null": true}, "is_partial_book": map[string]bool{"_eq": false}, "_or": filters,
	}}
	if err := h.query(ctx, readingBooksQuery, vars, &result); err != nil {
		return nil, err
	}
	if result.Books == nil {
		return nil, invalidResponse()
	}
	return result.Books, nil
}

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
