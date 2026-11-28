package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"
)

type BookBridgeProgress struct {
	client
	accounts map[string]string
}

func NewBookBridgeProgress(base, credentials string, timeout time.Duration) (*BookBridgeProgress, error) {
	c, err := newClient(base, timeout)
	if err != nil {
		return nil, err
	}
	var configured map[string]struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal([]byte(credentials), &configured); err != nil || len(configured) == 0 {
		return nil, Failure{Code: "invalid_bridge_accounts"}
	}
	accounts := make(map[string]string, len(configured))
	seen := make(map[string]bool)
	for name, account := range configured {
		reader := strings.ToLower(name)
		cookie := http.Cookie{Name: "session", Value: account.Session}
		if name == "" || name != strings.TrimSpace(name) || accounts[reader] != "" ||
			account.Session == "" || cookie.Valid() != nil || seen[account.Session] {
			return nil, Failure{Code: "invalid_bridge_accounts"}
		}
		accounts[reader] = account.Session
		seen[account.Session] = true
	}
	return &BookBridgeProgress{client: c, accounts: accounts}, nil
}

func (b *BookBridgeProgress) Readers() []string {
	names := make([]string, 0, len(b.accounts))
	for reader := range b.accounts {
		names = append(names, reader)
	}
	slices.Sort(names)
	return names
}

// Positions reads the dashboard feed, which can return all matched positions
// without invoking device-sync bookkeeping or hash discovery.
func (b *BookBridgeProgress) Positions(ctx context.Context, reader string, ids map[string]int) (map[int]ReadPosition, error) {
	positions := make(map[int]ReadPosition)
	session, ok := b.accounts[strings.ToLower(reader)]
	if !ok || len(ids) == 0 {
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
	headers.Set("Cookie", (&http.Cookie{Name: "session", Value: session}).String())
	body, err := b.progressFeed(ctx, path, headers)
	if err != nil {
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
