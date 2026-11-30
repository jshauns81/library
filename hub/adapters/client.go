// Package adapters reads the upstream services and retains only dashboard data.
package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const recentLimit = 6

type Item struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Author   string    `json:"author,omitempty"`
	Kind     string    `json:"kind"`
	Time     time.Time `json:"time"`
	Progress *float64  `json:"progress,omitempty"`
}

type Reader struct {
	Username       string                  `json:"username"`
	Email          string                  `json:"email,omitempty"`
	Items          []Item                  `json:"items,omitempty"`
	SeriesProgress map[string]ReadPosition `json:"series_progress,omitempty"`
}

type ReadPosition struct {
	Fraction  float64
	Finished  bool
	At, Since time.Time `json:",omitzero"`
}

type Count struct {
	Label string `json:"label"`
	Value int    `json:"value"`
}

type Data struct {
	Counts      []Count      `json:"counts,omitempty"`
	Recent      []Item       `json:"recent,omitempty"`
	Readers     []Reader     `json:"readers,omitempty"`
	WantedBooks []WantedBook `json:"wanted_books,omitempty"`
}

type Source interface {
	Fetch(context.Context) (Data, error)
}

// Failure contains only information that's safe to retain or send to a viewer.
type Failure struct {
	Code   string `json:"code"`
	Status int    `json:"status,omitempty"`
}

func (e Failure) Error() string { return e.Code }

func invalidResponse() error { return Failure{Code: "invalid_response"} }

type client struct {
	base    string
	timeout time.Duration
	http    *http.Client
}

func newClient(base string, timeout time.Duration) (client, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return client{}, Failure{Code: "invalid_base_url"}
	}
	return client{
		base: strings.TrimRight(u.String(), "/"), timeout: timeout,
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}, nil
}

func (c client) request(ctx context.Context, method, path, token string, body []byte) ([]byte, error) {
	return c.requestWithHeaders(ctx, method, path, token, body, nil)
}

func (c client) requestWithHeaders(ctx context.Context, method, path, token string, body []byte, headers http.Header) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, Failure{Code: "invalid_request"}
	}
	req.Header.Set("Accept", "application/json, text/plain")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for key, values := range headers {
		req.Header.Del(key)
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, requestFailure(ctx)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, Failure{Code: "http_error", Status: resp.StatusCode}
	}
	const maxBody = 16 << 20
	result, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, requestFailure(ctx)
	}
	if len(result) > maxBody {
		return nil, Failure{Code: "response_too_large"}
	}
	return result, nil
}

func requestFailure(ctx context.Context) Failure {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return Failure{Code: "timeout"}
	case context.Canceled:
		return Failure{Code: "canceled"}
	default:
		return Failure{Code: "connection_error"}
	}
}

func (c client) json(ctx context.Context, method, path, token string, body []byte, dst any) error {
	return c.jsonWithHeaders(ctx, method, path, token, body, nil, dst)
}

func (c client) jsonWithHeaders(ctx context.Context, method, path, token string, body []byte, headers http.Header, dst any) error {
	result, err := c.requestWithHeaders(ctx, method, path, token, body, headers)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(result, dst); err != nil {
		return invalidResponse()
	}
	return nil
}

func statusIs(err error, status int) bool {
	var failure Failure
	return errors.As(err, &failure) && failure.Status == status
}
