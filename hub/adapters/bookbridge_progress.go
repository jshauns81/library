package adapters

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type BookBridgeProgress struct {
	client
	accounts map[string]bridgeAccount
}

type bridgeAccount struct {
	Username string `json:"username"`
	Key      string `json:"key"`
}

func NewBookBridgeProgress(base, credentials string, timeout time.Duration) (*BookBridgeProgress, error) {
	c, err := newClient(base, timeout)
	if err != nil {
		return nil, err
	}
	var accounts map[string]bridgeAccount
	if err := json.Unmarshal([]byte(credentials), &accounts); err != nil || len(accounts) == 0 {
		return nil, Failure{Code: "invalid_bridge_accounts"}
	}
	seen := make(map[string]bool)
	for user, account := range accounts {
		bridgeUser := strings.ToLower(account.Username)
		if user == "" || user != strings.TrimSpace(user) || strings.TrimSpace(account.Username) == "" ||
			strings.TrimSpace(account.Key) == "" || seen[bridgeUser] {
			return nil, Failure{Code: "invalid_bridge_accounts"}
		}
		seen[bridgeUser] = true
	}
	return &BookBridgeProgress{client: c, accounts: accounts}, nil
}

func (b *BookBridgeProgress) Readers() []string {
	names := make([]string, 0, len(b.accounts))
	for user := range b.accounts {
		names = append(names, user)
	}
	return names
}

// Positions fetches KOSync positions only for BookBridge IDs matched to followed books.
func (b *BookBridgeProgress) Positions(ctx context.Context, reader string, ids map[string]int) (map[int]ReadPosition, error) {
	positions := make(map[int]ReadPosition)
	if len(ids) == 0 {
		return positions, nil
	}
	account, ok := b.accounts[reader]
	if !ok {
		return positions, nil
	}
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	headers := http.Header{"X-Auth-User": {account.Username}, "X-Auth-Key": {account.Key}}
	var manifest struct {
		Books []struct {
			ID   string `json:"abs_id"`
			Hash string `json:"content_hash"`
		} `json:"books"`
	}
	if err := b.bridgeJSON(ctx, "/device-sync/manifest", headers, &manifest); err != nil {
		return nil, err
	}
	if manifest.Books == nil {
		return nil, invalidResponse()
	}
	for _, book := range manifest.Books {
		id, wanted := ids[book.ID]
		decoded, err := hex.DecodeString(book.Hash)
		if !wanted || err != nil || (len(decoded) != 16 && len(decoded) != 32) {
			continue
		}
		var progress struct {
			Fraction float64 `json:"percentage"`
		}
		err = b.bridgeJSON(ctx, "/syncs/progress/"+url.PathEscape(book.Hash), headers, &progress)
		if statusIs(err, http.StatusNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if progress.Fraction > 0 && progress.Fraction <= 1 {
			fraction := max(positions[id].Fraction, progress.Fraction)
			positions[id] = ReadPosition{Fraction: fraction, Finished: fraction == 1}
		}
	}
	return positions, nil
}

func (b *BookBridgeProgress) bridgeJSON(ctx context.Context, path string, headers http.Header, dest any) error {
	body, err := b.requestWithHeaders(ctx, http.MethodGet, path, "", nil, headers)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, dest); err != nil {
		return invalidResponse()
	}
	return nil
}
