package adapters

import (
	"context"
	"net/http"
	"strings"
	"time"
)

type BookBridge struct{ client }

func NewBookBridge(base string, timeout time.Duration) (*BookBridge, error) {
	c, err := newClient(base, timeout)
	return &BookBridge{client: c}, err
}

func (b *BookBridge) Fetch(ctx context.Context) (Data, error) {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	body, err := b.request(ctx, http.MethodGet, "/healthcheck", "", nil)
	if err != nil {
		return Data{}, err
	}
	if strings.TrimSpace(string(body)) != "OK" {
		return Data{}, invalidResponse()
	}
	return Data{}, nil
}
