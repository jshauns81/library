package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Grimmory struct {
	client
	username, password string
	mu                 sync.Mutex
	token              string
}

func NewGrimmory(base, username, password string, timeout time.Duration) (*Grimmory, error) {
	c, err := newClient(base, timeout)
	return &Grimmory{client: c, username: username, password: password}, err
}

type grimmoryPage struct {
	Metadata *struct {
		Total int `json:"totalElements"`
		Pages int `json:"totalPages"`
	} `json:"page"`
	Content []struct {
		ID          int            `json:"id"`
		Title       string         `json:"title"`
		AddedOn     time.Time      `json:"addedOn"`
		Physical    bool           `json:"isPhysical"`
		PrimaryFile *grimmoryFile  `json:"primaryFile"`
		Files       []grimmoryFile `json:"alternativeFormats"`
		Metadata    struct {
			Title            string          `json:"title"`
			SeriesName       string          `json:"seriesName"`
			SeriesNumber     json.RawMessage `json:"seriesNumber"`
			PageCount        int             `json:"pageCount"`
			Authors          []string        `json:"authors"`
			ISBN10           string          `json:"isbn10"`
			ISBN13           string          `json:"isbn13"`
			ASIN             string          `json:"asin"`
			HardcoverBookID  json.RawMessage `json:"hardcoverBookId"`
			HardcoverSnakeID json.RawMessage `json:"hardcover_book_id"`
		} `json:"metadata"`
	} `json:"content"`
}

type grimmoryFile struct {
	Type string `json:"bookType"`
}

func (g *Grimmory) Fetch(ctx context.Context) (Data, error) {
	if g.username == "" || g.password == "" {
		return Data{}, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	query := url.Values{"size": {strconv.Itoa(RecentLimit)}, "sort": {"-addedOn"}}
	var page grimmoryPage
	return page.data(g.fetchPage(ctx, query, &page))
}

func (g *Grimmory) fetchPage(ctx context.Context, query url.Values, page *grimmoryPage) error {
	return g.get(ctx, "/api/v1/books/page?"+query.Encode(), page)
}

func (g *Grimmory) get(ctx context.Context, path string, dst any) error {
	token, err := g.session(ctx, "")
	if err != nil {
		return err
	}
	if err = g.json(ctx, http.MethodGet, path, token, nil, dst); !statusIs(err, http.StatusUnauthorized) {
		return err
	}
	if token, err = g.session(ctx, token); err != nil {
		return err
	}
	return g.json(ctx, http.MethodGet, path, token, nil, dst)
}

// session returns the token Grimmory gave at sign-in, signing in when there
// is none or when stale, the one Grimmory just refused, is still the one
// held. The lock covers the sign-in alone, so one slow answer from Grimmory
// never holds up the calls beside it.
func (g *Grimmory) session(ctx context.Context, stale string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.token != "" && g.token != stale {
		return g.token, nil
	}
	g.token = ""
	body, err := json.Marshal(map[string]string{"username": g.username, "password": g.password})
	if err != nil {
		return "", Failure{Code: "invalid_request"}
	}
	var login struct {
		Token string `json:"accessToken"`
	}
	if err := g.json(ctx, http.MethodPost, "/api/v1/auth/login", "", body, &login); err != nil {
		return "", err
	}
	if login.Token == "" {
		return "", invalidResponse()
	}
	g.token = login.Token
	return g.token, nil
}

func (p *grimmoryPage) data(err error) (Data, error) {
	if err != nil {
		return Data{}, err
	}
	if p.Metadata == nil || p.Metadata.Total < 0 || p.Content == nil {
		return Data{}, invalidResponse()
	}
	result := Data{Counts: []Count{{Label: "Books", Value: p.Metadata.Total}}}
	for _, entry := range p.Content {
		title := entry.Metadata.Title
		if title == "" {
			title = entry.Title
		}
		if entry.ID <= 0 || title == "" {
			continue
		}
		kind := "Book"
		if entry.Physical {
			kind = "Print book"
		}
		result.Recent = append(result.Recent, Item{
			ID: strconv.Itoa(entry.ID), Title: title, Author: strings.Join(entry.Metadata.Authors, ", "),
			Kind: kind, Time: entry.AddedOn.UTC(),
		})
	}
	return result, nil
}
