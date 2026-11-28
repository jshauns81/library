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
	} `json:"page"`
	Content []struct {
		ID       int       `json:"id"`
		Title    string    `json:"title"`
		AddedOn  time.Time `json:"addedOn"`
		Physical bool      `json:"isPhysical"`
		Metadata struct {
			Title   string   `json:"title"`
			Authors []string `json:"authors"`
		} `json:"metadata"`
	} `json:"content"`
}

func (g *Grimmory) Fetch(ctx context.Context) (Data, error) {
	if g.username == "" || g.password == "" {
		return Data{}, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	g.mu.Lock()
	defer g.mu.Unlock()

	query := url.Values{"size": {strconv.Itoa(recentLimit)}, "sort": {"-addedOn"}}
	path := "/api/v1/books/page?" + query.Encode()
	var page grimmoryPage
	if g.token != "" {
		err := g.json(ctx, http.MethodGet, path, g.token, nil, &page)
		if !statusIs(err, http.StatusUnauthorized) {
			return page.data(err)
		}
		g.token = ""
	}

	body, err := json.Marshal(map[string]string{"username": g.username, "password": g.password})
	if err != nil {
		return Data{}, Failure{Code: "invalid_request"}
	}
	var login struct {
		Token string `json:"accessToken"`
	}
	if err := g.json(ctx, http.MethodPost, "/api/v1/auth/login", "", body, &login); err != nil {
		return Data{}, err
	}
	if login.Token == "" {
		return Data{}, invalidResponse()
	}
	g.token = login.Token
	return page.data(g.json(ctx, http.MethodGet, path, g.token, nil, &page))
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
