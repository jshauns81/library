package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// This file holds the Service calls only the bookcase page needs: cover
// images, the catalogue search behind the empty shelf, and the LazyLibrarian
// commands behind asking for a Book, trying again and letting one go.

// Cover returns an item's cover, resized by Audiobookshelf.
func (a *Audiobookshelf) Cover(ctx context.Context, id string) ([]byte, error) {
	if !validABSID(id) {
		return nil, Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	return a.request(ctx, http.MethodGet, "/api/items/"+url.PathEscape(id)+"/cover?width=640&format=jpeg", a.token, nil)
}

// Cover returns a Book's full cover from Grimmory.
func (g *Grimmory) Cover(ctx context.Context, id string) ([]byte, error) {
	if _, err := strconv.Atoi(id); err != nil || g.username == "" || g.password == "" {
		return nil, Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	g.mu.Lock()
	defer g.mu.Unlock()
	path := "/api/v1/media/book/" + id + "/cover"
	if g.token != "" {
		body, err := g.request(ctx, http.MethodGet, path, g.token, nil)
		if !statusIs(err, http.StatusUnauthorized) {
			return body, err
		}
		g.token = ""
	}
	credentials, err := json.Marshal(map[string]string{"username": g.username, "password": g.password})
	if err != nil {
		return nil, Failure{Code: "invalid_request"}
	}
	var login struct {
		Token string `json:"accessToken"`
	}
	if err := g.json(ctx, http.MethodPost, "/api/v1/auth/login", "", credentials, &login); err != nil {
		return nil, err
	}
	if login.Token == "" {
		return nil, invalidResponse()
	}
	g.token = login.Token
	return g.request(ctx, http.MethodGet, path, g.token, nil)
}

const coverQuery = `query BookCover($id: Int!) { books(where: {id: {_eq: $id}}, limit: 1) { image { url } } }`

// CoverURL returns the address of Hardcover's cover for a Book, or "".
func (h *Hardcover) CoverURL(ctx context.Context, id int) (string, error) {
	var result struct {
		Books []struct {
			Image *struct {
				URL string `json:"url"`
			} `json:"image"`
		} `json:"books"`
	}
	if err := h.query(ctx, coverQuery, map[string]any{"id": id}, &result); err != nil {
		return "", err
	}
	if len(result.Books) == 0 || result.Books[0].Image == nil {
		return "", nil
	}
	return result.Books[0].Image.URL, nil
}

const findBooksQuery = `query FindBooks($query: String!, $count: Int!) {
  search(query: $query, query_type: "Book", per_page: $count, page: 1) { ids }
}`

const booksByIDQuery = `query BooksByID($ids: [Int!]!) {
  books(where: {id: {_in: $ids}}) {` + bookFields + `
    book_series { position details compilation series { id name books_count canonical_id } }
  }
}`

// FindBooks searches the whole Hardcover catalogue by free text and returns
// the Books in the order Hardcover ranked them.
func (h *Hardcover) FindBooks(ctx context.Context, text string, count int) ([]Book, error) {
	var found struct {
		Search struct {
			IDs []json.Number `json:"ids"`
		} `json:"search"`
	}
	if err := h.query(ctx, findBooksQuery, map[string]any{"query": text, "count": count}, &found); err != nil {
		return nil, err
	}
	var ids []int
	for _, raw := range found.Search.IDs {
		if id, err := strconv.Atoi(strings.Trim(raw.String(), `"`)); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var result struct {
		Books []Book `json:"books"`
	}
	if err := h.query(ctx, booksByIDQuery, map[string]any{"ids": ids}, &result); err != nil {
		return nil, err
	}
	order := make(map[int]int, len(ids))
	for i, id := range ids {
		order[id] = i
	}
	books := make([]Book, len(ids))
	for _, book := range result.Books {
		if i, wanted := order[book.ID]; wanted {
			books[i] = book
		}
	}
	kept := books[:0]
	for _, book := range books {
		if book.ID != 0 {
			kept = append(kept, book)
		}
	}
	return kept, nil
}

// BLCatalog reads the Black Library catalogue service: the authority for
// Warhammer Books, their Series order, authors and covers.
type BLCatalog struct{ client }

func NewBLCatalog(base string, timeout time.Duration) (*BLCatalog, error) {
	c, err := newClient(base, timeout)
	return &BLCatalog{c}, err
}

type BLWork struct {
	ID      string
	Title   string
	Type    string
	Authors []string
	Series  []BLSeries
	// Hardcover lists every Hardcover Book ID the catalogue ties to the work.
	Hardcover []int
	HasCover  bool
}

type BLSeries struct {
	ID       int      `json:"id"`
	Name     string   `json:"name"`
	Position *float64 `json:"position"`
}

type blScalar struct {
	Value json.RawMessage `json:"value"`
}

func (s *blScalar) text() string {
	if s == nil {
		return ""
	}
	var text string
	_ = json.Unmarshal(s.Value, &text)
	return text
}

type blWork struct {
	ID      string    `json:"id"`
	Title   *blScalar `json:"title"`
	Type    *blScalar `json:"type"`
	Authors []struct {
		Name string `json:"name"`
		Role string `json:"role"`
	} `json:"authors"`
	Series      []BLSeries `json:"series"`
	Identifiers []struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	} `json:"identifiers"`
	Cover *struct {
		URL string `json:"url"`
	} `json:"cover"`
}

func (w *blWork) work() BLWork {
	result := BLWork{ID: w.ID, Title: w.Title.text(), Type: w.Type.text(), Series: w.Series, HasCover: w.Cover != nil}
	for _, author := range w.Authors {
		if author.Role == "author" && author.Name != "" {
			result.Authors = append(result.Authors, author.Name)
		}
	}
	for _, identifier := range w.Identifiers {
		if identifier.Kind == "hardcover" {
			if id, err := strconv.Atoi(identifier.Value); err == nil && id > 0 {
				result.Hardcover = append(result.Hardcover, id)
			}
		}
	}
	return result
}

func (b *BLCatalog) get(ctx context.Context, path string, dst any) error {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	return b.json(ctx, http.MethodGet, path, "", nil, dst)
}

// WorkByISBN returns the work an edition with this ISBN belongs to.
func (b *BLCatalog) WorkByISBN(ctx context.Context, isbn string) (BLWork, error) {
	var result struct {
		Work *blWork `json:"work"`
	}
	if err := b.get(ctx, "/v1/isbn/"+url.PathEscape(isbn), &result); err != nil {
		return BLWork{}, err
	}
	if result.Work == nil {
		return BLWork{}, Failure{Code: "http_error", Status: http.StatusNotFound}
	}
	return result.Work.work(), nil
}

// Work returns one work with its Series and identifiers.
func (b *BLCatalog) Work(ctx context.Context, id string) (BLWork, error) {
	var result struct {
		Work *blWork `json:"work"`
	}
	if err := b.get(ctx, "/v1/work/"+url.PathEscape(id), &result); err != nil {
		return BLWork{}, err
	}
	if result.Work == nil {
		return BLWork{}, invalidResponse()
	}
	return result.Work.work(), nil
}

// BLHit is one result of a free-text catalogue search.
type BLHit struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Type    string   `json:"type"`
	Authors []string `json:"authors"`
	Score   float64  `json:"score"`
}

// Find searches titles and authors.
func (b *BLCatalog) Find(ctx context.Context, text string, limit int) ([]BLHit, error) {
	var result struct {
		Results []BLHit `json:"results"`
	}
	query := url.Values{"q": {text}, "limit": {strconv.Itoa(limit)}}
	err := b.get(ctx, "/v1/search?"+query.Encode(), &result)
	return result.Results, err
}

// FindTitle searches by title and, when given, author.
func (b *BLCatalog) FindTitle(ctx context.Context, title, author string) ([]BLHit, error) {
	var result struct {
		Results []BLHit `json:"results"`
	}
	query := url.Values{"title": {title}, "limit": {"3"}}
	if author != "" {
		query.Set("author", author)
	}
	err := b.get(ctx, "/v1/search?"+query.Encode(), &result)
	return result.Results, err
}

// BLMember is one work of a Series in catalogue order.
type BLMember struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Type     string   `json:"type"`
	Authors  []string `json:"authors"`
	Flags    []string `json:"flags"`
	Position *float64 `json:"position"`
}

// SeriesMembers returns the Series name and every member work.
func (b *BLCatalog) SeriesMembers(ctx context.Context, id int) (string, []BLMember, error) {
	var result struct {
		Series struct {
			Name string `json:"name"`
		} `json:"series"`
		Works []BLMember `json:"works"`
	}
	err := b.get(ctx, "/v1/series/"+strconv.Itoa(id), &result)
	return result.Series.Name, result.Works, err
}

// Cover returns a work's best cover image.
func (b *BLCatalog) Cover(ctx context.Context, workID string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	return b.request(ctx, http.MethodGet, "/v1/work/"+url.PathEscape(workID)+"/cover", "", nil)
}

func (l *LazyLibrarian) command(ctx context.Context, command, id, kind string) ([]byte, error) {
	if l.key == "" {
		return nil, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()
	return l.request(ctx, http.MethodGet, l.apiPath(command, id, kind), "", nil)
}

func lazyKind(format string) (string, bool) {
	switch format {
	case "ebook":
		return "eBook", true
	case "audiobook":
		return "AudioBook", true
	}
	return "", false
}

// AddBook adds a Book LazyLibrarian does not know yet by its catalogue ID.
// LazyLibrarian must use Hardcover as its book source for a Hardcover ID.
func (l *LazyLibrarian) AddBook(ctx context.Context, id string) error {
	_, err := l.command(ctx, "addBook", id, "")
	return err
}

// Search starts a search for one Format of one Book now.
func (l *LazyLibrarian) Search(ctx context.Context, id, format string) error {
	kind, ok := lazyKind(format)
	if !ok {
		return Failure{Code: "invalid_request"}
	}
	_, err := l.command(ctx, "searchBook", id, kind)
	return err
}

// Unqueue stops LazyLibrarian looking for one Format of one Book.
func (l *LazyLibrarian) Unqueue(ctx context.Context, id, format string) error {
	kind, ok := lazyKind(format)
	if !ok {
		return Failure{Code: "invalid_request"}
	}
	_, err := l.command(ctx, "unqueueBook", id, kind)
	return err
}

// NotFound reports whether a Service answered that it does not have the item.
func NotFound(err error) bool {
	var failure Failure
	return errors.As(err, &failure) && failure.Status == http.StatusNotFound
}
