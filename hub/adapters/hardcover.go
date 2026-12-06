package adapters

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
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
	Readers       int    `json:"users_count,omitempty"`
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

// MostSpecificSeries is the Series with the fewest Books among those Hardcover
// lists for the Book, such as Stormlight Archive rather than The Cosmere. A
// Series that gives the Book the same Position as a larger one is left out: it
// numbers the same run again, as a translation's numbering does, rather than
// being a smaller run of its own.
func (b Book) MostSpecificSeries() int {
	usable := func(member BookSeries) bool {
		return member.Series.ID > 0 && member.Series.Canonical == 0 && member.Series.Books > 0
	}
	renumbered := func(member BookSeries) bool {
		return member.Position != nil && slices.ContainsFunc(b.Series, func(other BookSeries) bool {
			return usable(other) && other.Series.ID != member.Series.ID && other.Position != nil &&
				*other.Position == *member.Position && other.Series.Books > member.Series.Books
		})
	}
	id, count := 0, 0
	for _, member := range b.Series {
		series := member.Series
		if usable(member) && !renumbered(member) &&
			(id == 0 || series.Books < count || (series.Books == count && series.ID < id)) {
			id, count = series.ID, series.Books
		}
	}
	return id
}

// English reports whether a Book is published in English, going by its ISBNs:
// English-language ISBNs begin 978-0, 978-1 or 979-8 (ISBN-10: 0 or 1). A Book
// with no ISBN at all, such as one not yet released, is not ruled out.
func (b Book) English() bool {
	var isbns []string
	for _, edition := range b.Editions {
		isbns = append(isbns, edition.ISBN13, edition.ISBN10)
	}
	return EnglishISBNs(isbns...)
}

// EnglishISBNs reports whether any of the ISBNs is an English-language one, or
// none of them is a well-formed ISBN at all.
func EnglishISBNs(isbns ...string) bool {
	known := false
	for _, isbn := range isbns {
		digits := isbnDigits(isbn)
		switch {
		case len(digits) == 13 && (strings.HasPrefix(digits, "9780") || strings.HasPrefix(digits, "9781") || strings.HasPrefix(digits, "9798")):
			return true
		case len(digits) == 10 && (digits[0] == '0' || digits[0] == '1'):
			return true
		case len(digits) == 13 || len(digits) == 10:
			known = true
		}
	}
	return !known
}

func isbnDigits(isbn string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == 'X' || r == 'x' {
			return r
		}
		return -1
	}, isbn)
}

// EnglishOnly keeps the Books published in English.
func EnglishOnly(books []Book) []Book {
	return slices.DeleteFunc(books, func(book Book) bool { return !book.English() })
}

type Series struct {
	SeriesInfo
	Books []SeriesBook `json:"books"`
	// Picking records which rule chose the Books, so a Series cached under an
	// older rule is fetched again instead of waiting for its daily refresh.
	Picking int `json:"picking,omitempty"`
}

// SeriesPicking is the current rule: one English Book for each Position.
const SeriesPicking = 1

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
    id title release_year release_date book_category_id is_partial_book canonical_id pages audio_seconds users_count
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
	return EnglishOnly(result.Books), nil
}

const seriesPageSize = 100

// Ordinary books come back most read first within each position, so the
// engine can keep the first English one; compilations are grouped by range.
// Unpositioned entries are grouped by book so one null position doesn't hide the rest.
const seriesQuery = `query SeriesMembers($id: Int!, $limit: Int!, $offset: Int!) {
  series(where: {id: {_eq: $id}, canonical_id: {_is_null: true}}, limit: 1) {
    id name description author { name }
    numbered: book_series(limit: $limit, offset: $offset,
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
	taken := make(map[float64]bool)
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
				if book.ID <= 0 || book.Title == "" || book.CanonicalID != 0 || book.Partial || seen[book.ID] || !book.English() {
					continue
				}
				if !entry.Compilation && entry.Position != nil {
					// One Book for each Position: the most read English one.
					if taken[*entry.Position] {
						continue
					}
					taken[*entry.Position] = true
				}
				result.Books = append(result.Books, entry)
				seen[book.ID] = true
			}
		}
		if !more {
			break
		}
	}
	SortReadingOrder(result.Books)
	result.Picking = SeriesPicking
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

// ReadingList is a Series as a Reader goes through it: one Book for each
// Position, the Books Hardcover lists without one, and only the Omnibuses
// whose Books do not already stand in the Series on their own. keep, when
// given, holds back an Omnibus the Reader has, wants or is reading.
func ReadingList(books []SeriesBook, keep func(SeriesBook) bool) []SeriesBook {
	single := make(map[float64]bool)
	titles := make(map[string]bool)
	for _, member := range books {
		if !member.Compilation && member.Position != nil && member.Book.English() {
			single[*member.Position] = true
			titles[match.NormalizedTitle(member.Book.Title, "")] = true
		}
	}
	kept := make([]SeriesBook, 0, len(books))
	for _, member := range books {
		switch {
		case !member.Book.English():
			// Only English Books, even in a Series cached before this rule.
			continue
		case keep != nil && keep(member):
		case member.Compilation:
			named := omnibusPositions(member.Details)
			if len(named) == 0 && member.Position != nil {
				named = []float64{*member.Position}
			}
			if omnibusReplaced(named, single) {
				continue
			}
		case member.Position == nil && titles[match.NormalizedTitle(member.Book.Title, "")]:
			// A second record of a numbered Book, filed without a Position.
			continue
		}
		kept = append(kept, member)
	}
	return kept
}

// omnibusPositions lists the Positions an Omnibus range names: "1-3" names 1,
// 2 and 3, "1, 8" names 1 and 8, and "1-4, 2.5" also names 2.5. It returns nil
// for a range that is not made of numbers.
func omnibusPositions(details string) []float64 {
	// Hardcover's details are edited by anyone. A value such as "Inf" or "1e17"
	// parses as a float but never advances under position++, so every value is
	// held to a real Position before the loop, and the whole list is capped.
	const lastPosition, mostPositions = 10000, 500
	position := func(text string) (float64, bool) {
		value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		return value, err == nil && value >= 0 && value <= lastPosition
	}
	var named []float64
	for part := range strings.FieldsFuncSeq(details, func(r rune) bool { return r == ',' || r == '&' }) {
		first, last, isRange := strings.Cut(strings.NewReplacer("–", "-", "—", "-").Replace(part), "-")
		low, ok := position(first)
		if !ok {
			return nil
		}
		high := low
		if isRange {
			if high, ok = position(last); !ok || high < low || high-low > mostPositions {
				return nil
			}
		}
		if low != math.Trunc(low) {
			named = append(named, low)
		}
		for position := math.Ceil(low); position <= high; position++ {
			named = append(named, position)
		}
		if high != math.Trunc(high) && high != low {
			named = append(named, high)
		}
		if len(named) > mostPositions {
			return nil
		}
	}
	return named
}

// omnibusReplaced reports whether an Omnibus can leave the reading list
// because the Series already holds its Books one by one. named is what the
// Omnibus range covers; single holds every Position with its own Book. A
// Reader takes individual Books over an Omnibus, so one Book of its range
// standing alone is enough, and an Omnibus without a range has no place in
// the reading order at all.
func omnibusReplaced(named []float64, single map[float64]bool) bool {
	return len(named) == 0 || slices.ContainsFunc(named, func(position float64) bool { return single[position] })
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
