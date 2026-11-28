package app

import (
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
	client *http.Client

	mu        sync.Mutex
	expiresAt time.Time
	data      map[string]status
}

func (c *statusCache) statuses(services []service) map[string]status {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.expiresAt) {
		return c.data
	}

	results := make([]status, len(services))
	slots := make(chan struct{}, probeWorkers)
	var probes sync.WaitGroup
	for i, tile := range services {
		if tile.Health == "" {
			continue
		}
		slots <- struct{}{}
		probes.Add(1)
		go func() {
			defer probes.Done()
			defer func() { <-slots }()
			results[i] = probe(c.client, tile.Health)
		}()
	}
	probes.Wait()

	data := make(map[string]status)
	for i, tile := range services {
		if tile.Health != "" {
			data[tile.ID] = results[i]
		}
	}
	c.data = data
	c.expiresAt = time.Now().Add(cacheTTL)
	return data
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	const maxRedirects = 10
	if len(via) >= maxRedirects || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return http.ErrUseLastResponse
	}
	return nil
}

func probe(client *http.Client, target string) status {
	started := time.Now()
	req, err := http.NewRequest(http.MethodGet, target, nil)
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
