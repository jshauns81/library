package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

type BookBridgeProgress struct {
	client
	readers    map[string]struct{}
	authHeader string
}

func NewBookBridgeProgress(base, readerList, authHeader string, timeout time.Duration) (*BookBridgeProgress, error) {
	bridge, err := NewBookBridge(base, timeout)
	if err != nil {
		return nil, err
	}
	return bridge.Progress(readerList, authHeader, timeout)
}

func (b *BookBridge) Progress(readerList, authHeader string, timeout time.Duration) (*BookBridgeProgress, error) {
	c := b.client
	c.timeout = timeout
	authHeader = strings.TrimSpace(authHeader)
	switch http.CanonicalHeaderKey(authHeader) {
	case "":
		authHeader = "X-authentik-username"
	case "Accept", "Cookie", "Cookie2":
		return nil, Failure{Code: "invalid_bridge_remote_auth_header"}
	}
	readers := make(map[string]struct{})
	for item := range strings.SplitSeq(readerList, ",") {
		reader := strings.ToLower(strings.TrimSpace(item))
		if _, exists := readers[reader]; reader == "" || exists {
			return nil, Failure{Code: "invalid_bridge_readers"}
		}
		readers[reader] = struct{}{}
	}
	return &BookBridgeProgress{client: c, readers: readers, authHeader: authHeader}, nil
}

func (b *BookBridgeProgress) Readers() []string {
	names := make([]string, 0, len(b.readers))
	for reader := range b.readers {
		names = append(names, reader)
	}
	slices.Sort(names)
	return names
}

// Positions reads the dashboard feed, which can return all matched positions
// without invoking device-sync bookkeeping or hash discovery.
func (b *BookBridgeProgress) Positions(ctx context.Context, reader string, ids map[string]int) (map[int]ReadPosition, error) {
	positions := make(map[int]ReadPosition)
	reader = strings.ToLower(strings.TrimSpace(reader))
	if _, ok := b.readers[reader]; !ok || len(ids) == 0 {
		return positions, nil
	}

	const path = "/api/status/progress"
	headers := http.Header{"Accept": {"application/json"}}
	// BookBridge can run with web login disabled, at which point the feed
	// returns shared data. Require authentication before using it for a reader.
	if _, err := b.progressFeed(ctx, path, headers); !statusIs(err, http.StatusUnauthorized) {
		if err != nil {
			return nil, err
		}
		return nil, Failure{Code: "bridge_web_auth_required"}
	}
	headers.Set(b.authHeader, reader)
	body, err := b.progressFeed(ctx, path, headers)
	if err != nil {
		var failure Failure
		if errors.As(err, &failure) && (failure.Status == http.StatusUnauthorized || failure.Status == http.StatusForbidden ||
			failure.Status >= 300 && failure.Status < 400) {
			return nil, Failure{Code: "bridge_remote_auth_refused", Status: failure.Status}
		}
		return nil, err
	}
	var status struct {
		Mappings []struct {
			ID     string `json:"abs_id"`
			States map[string]struct {
				Percent float64 `json:"percentage"`
			} `json:"states"`
		} `json:"mappings"`
	}
	if err := json.Unmarshal(body, &status); err != nil || status.Mappings == nil {
		return nil, invalidResponse()
	}
	for _, book := range status.Mappings {
		id, wanted := ids[book.ID]
		if !wanted {
			continue
		}
		for client, state := range book.States {
			if strings.EqualFold(client, "kosync") && state.Percent > 0 && state.Percent <= 100 {
				fraction := max(positions[id].Fraction, state.Percent/100)
				positions[id] = ReadPosition{Fraction: fraction, Finished: fraction == 1}
			}
		}
	}
	return positions, nil
}

func (b *BookBridgeProgress) progressFeed(ctx context.Context, path string, headers http.Header) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	return b.requestWithHeaders(ctx, http.MethodGet, path, "", nil, headers)
}
