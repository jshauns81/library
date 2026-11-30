package adapters

import (
	"context"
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
	if len(ids) == 0 {
		return positions, nil
	}
	copies, err := b.CopyPositions(ctx, reader)
	if err != nil {
		return nil, err
	}
	for copyID, position := range copies {
		if id, exists := ids[copyID]; exists && position.Fraction > positions[id].Fraction {
			positions[id] = position
		}
	}
	return positions, nil
}

func (b *BookBridgeProgress) CopyPositions(ctx context.Context, reader string) (map[string]ReadPosition, error) {
	positions := make(map[string]ReadPosition)
	reader = strings.ToLower(strings.TrimSpace(reader))
	if _, ok := b.readers[reader]; !ok {
		return positions, nil
	}

	const path = "/api/status/progress"
	headers := http.Header{"Accept": {"application/json"}}
	// BookBridge can run with web login disabled, at which point the feed
	// returns shared data. Require authentication before using it for a reader.
	anonymous, cancel := context.WithTimeout(ctx, b.timeout)
	_, err := b.requestWithHeaders(anonymous, http.MethodGet, path, "", nil, headers)
	cancel()
	if !statusIs(err, http.StatusUnauthorized) {
		if err != nil {
			return nil, err
		}
		return nil, Failure{Code: "bridge_web_auth_required"}
	}
	headers.Set(b.authHeader, reader)
	var status struct {
		Mappings []struct {
			ID     string `json:"abs_id"`
			States map[string]struct {
				Percent float64 `json:"percentage"`
			} `json:"states"`
		} `json:"mappings"`
	}
	authenticated, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	err = b.jsonWithHeaders(authenticated, http.MethodGet, path, "", nil, headers, &status)
	if err != nil {
		var failure Failure
		if errors.As(err, &failure) && (failure.Status == http.StatusUnauthorized || failure.Status == http.StatusForbidden ||
			failure.Status >= 300 && failure.Status < 400) {
			return nil, Failure{Code: "bridge_remote_auth_refused", Status: failure.Status}
		}
		return nil, err
	}
	if status.Mappings == nil {
		return nil, invalidResponse()
	}
	for _, book := range status.Mappings {
		if book.ID == "" {
			continue
		}
		for client, state := range book.States {
			if strings.EqualFold(client, "kosync") && state.Percent > 0 && state.Percent <= 100 {
				fraction := max(positions[book.ID].Fraction, state.Percent/100)
				positions[book.ID] = ReadPosition{Fraction: fraction, Finished: fraction == 1}
			}
		}
	}
	return positions, nil
}
