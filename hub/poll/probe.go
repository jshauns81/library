package poll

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
	probeWorkers  = 8
	ProbeTimeout  = 4 * time.Second
	ProbeInterval = 20 * time.Second
)

type Status struct {
	Up    bool   `json:"up"`
	Code  *int   `json:"code"`
	MS    *int64 `json:"ms"`
	Error string `json:"error,omitempty"`
}

type ProbeTarget struct {
	ID, Health string
}

type Probes struct {
	mu        sync.RWMutex
	data      map[string]Status
	updatedAt time.Time
}

func (c *Probes) Get() (map[string]Status, time.Time) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.data, c.updatedAt
}

func (c *Probes) Refresh(ctx context.Context, client *http.Client, targets []ProbeTarget, clock Clock) {
	results := make([]Status, len(targets))
	slots := make(chan struct{}, probeWorkers)
	var probes sync.WaitGroup
	for i, tile := range targets {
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

	data := make(map[string]Status)
	for i, tile := range targets {
		if tile.Health != "" {
			data[tile.ID] = results[i]
		}
	}
	c.mu.Lock()
	c.data, c.updatedAt = data, NowUTC(clock)
	c.mu.Unlock()
}

func CheckRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func probe(ctx context.Context, client *http.Client, target string) Status {
	started := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Status{Error: "ValueError"}
	}
	req.Header.Set("User-Agent", "library-hub")

	resp, err := client.Do(req)
	if err != nil {
		// Keep the legacy API's error names and omit host or URL details.
		var networkError net.Error
		switch {
		case errors.As(err, &networkError) && networkError.Timeout():
			return Status{Error: "TimeoutError"}
		case errors.Is(err, io.EOF):
			return Status{Error: "RemoteDisconnected"}
		default:
			return Status{Error: "URLError"}
		}
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	ms := int64(math.RoundToEven(float64(time.Since(started)) / float64(time.Millisecond)))
	return Status{Up: code < http.StatusInternalServerError, Code: &code, MS: &ms}
}
