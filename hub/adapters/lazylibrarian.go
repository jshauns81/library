package adapters

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type LazyLibrarian struct {
	client
	key string
}

func NewLazyLibrarian(base, key string, timeout time.Duration) (*LazyLibrarian, error) {
	c, err := newClient(base, timeout)
	return &LazyLibrarian{client: c, key: key}, err
}

func (l *LazyLibrarian) Fetch(ctx context.Context) (Data, error) {
	if l.key == "" {
		return Data{}, Failure{Code: "missing_credentials"}
	}
	ctx, cancel := context.WithTimeout(ctx, l.timeout)
	defer cancel()

	var data Data
	for _, state := range []string{"Wanted", "Snatched"} {
		books := make(map[string]struct{})
		// The upstream status columns track ebook and audio independently.
		for _, format := range []string{"status", "audiostatus"} {
			query := url.Values{"cmd": {"getAllBooks"}, "apikey": {l.key}, format: {state}}
			var entries []struct {
				ID string `json:"BookID"`
			}
			if err := l.json(ctx, http.MethodGet, "/api?"+query.Encode(), "", nil, &entries); err != nil {
				return Data{}, err
			}
			if entries == nil {
				return Data{}, invalidResponse()
			}
			for _, entry := range entries {
				if entry.ID == "" {
					return Data{}, invalidResponse()
				}
				books[entry.ID] = struct{}{}
			}
		}
		data.Counts = append(data.Counts, Count{Label: state, Value: len(books)})
	}
	return data, nil
}
