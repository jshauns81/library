package app

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	probeWorkers = 8
	probeTimeout = 4 * time.Second
	cacheTTL     = 20 * time.Second
)

type status struct {
	Up    bool   `json:"up"`
	Code  *int   `json:"code"`
	MS    *int64 `json:"ms"`
	Error string `json:"error,omitempty"`
}

type statusCache struct {
	mu        sync.RWMutex
	data      map[string]status
	updatedAt time.Time
}

func (c *statusCache) get() (map[string]status, time.Time) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.data, c.updatedAt
}

func (c *statusCache) refresh(ctx context.Context, client *http.Client, services []service) {
	results := make([]status, len(services))
	slots := make(chan struct{}, probeWorkers)
	var probes sync.WaitGroup
	for i, tile := range services {
		if tile.Health == "" {
			continue
		}
		slots <- struct{}{}
		probes.Go(func() {
			defer func() { <-slots }()
			results[i] = probe(ctx, client, tile.Health)
		})
	}
	probes.Wait()

	data := make(map[string]status)
	for i, tile := range services {
		if tile.Health != "" {
			data[tile.ID] = results[i]
		}
	}
	c.mu.Lock()
	c.data, c.updatedAt = data, time.Now().UTC()
	c.mu.Unlock()
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	const maxRedirects = 10
	if len(via) >= maxRedirects || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return http.ErrUseLastResponse
	}
	return nil
}

func probe(ctx context.Context, client *http.Client, target string) status {
	started := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return status{Error: "ValueError"}
	}
	req.Header.Set("User-Agent", "library-hub")

	resp, err := client.Do(req)
	if err != nil {
		// Keep the legacy API's error names and omit host or URL details.
		var networkError net.Error
		switch {
		case errors.As(err, &networkError) && networkError.Timeout():
			return status{Error: "TimeoutError"}
		case errors.Is(err, io.EOF):
			return status{Error: "RemoteDisconnected"}
		default:
			return status{Error: "URLError"}
		}
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	ms := int64(math.RoundToEven(float64(time.Since(started)) / float64(time.Millisecond)))
	return status{Up: code < http.StatusInternalServerError, Code: &code, MS: &ms}
}
