package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

// BookBridgeAdmin calls BookBridge's admin API with its token, to make a
// Reader there and to give it that Reader's logins. BookBridge answers 404
// on every route of the API unless it was started with the same token.
type BookBridgeAdmin struct {
	client
	token string
}

func NewBookBridgeAdmin(base, token string, timeout time.Duration) (*BookBridgeAdmin, error) {
	c, err := newClient(base, timeout)
	return &BookBridgeAdmin{client: c, token: token}, err
}

// BridgeUser is an account as BookBridge lists it.
type BridgeUser struct {
	// ID is BookBridge's own number for the account. A reader removed and
	// made again under the same name gets another.
	ID             int
	Username, Role string
	Active         bool
}

// Users lists every BookBridge account.
func (b *BookBridgeAdmin) Users(ctx context.Context) ([]BridgeUser, error) {
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	var listed struct {
		Users []struct {
			ID       int    `json:"id"`
			Username string `json:"username"`
			Role     string `json:"role"`
			Active   bool   `json:"active"`
		} `json:"users"`
	}
	if err := b.json(ctx, http.MethodGet, "/api/v1/admin/users", b.token, nil, &listed); err != nil {
		return nil, err
	}
	if listed.Users == nil {
		return nil, invalidResponse()
	}
	users := make([]BridgeUser, 0, len(listed.Users))
	for _, user := range listed.Users {
		if user.Username == "" {
			return nil, invalidResponse()
		}
		users = append(users, BridgeUser{ID: user.ID, Username: user.Username, Role: user.Role, Active: user.Active})
	}
	return users, nil
}

func bridgeUserPath(username string) string {
	return "/api/v1/admin/users/" + url.PathEscape(username)
}

// PutUser makes a BookBridge reader that can sign in with this password, or
// gives the one that is there this password. BookBridge refuses to change an
// admin of its own, with status 403.
func (b *BookBridgeAdmin) PutUser(ctx context.Context, username, password string) error {
	if username == "" || password == "" {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	body, err := json.Marshal(map[string]any{"password": password, "active": true})
	if err != nil {
		return Failure{Code: "invalid_request"}
	}
	_, err = b.request(ctx, http.MethodPut, bridgeUserPath(username), b.token, body)
	return err
}

// SetIntegrations sets some of a reader's own settings in BookBridge, such as
// ABS_ENABLED (true or false) and ABS_KEY (text). Only the fields given change.
func (b *BookBridgeAdmin) SetIntegrations(ctx context.Context, username string, fields map[string]any) error {
	if username == "" || len(fields) == 0 {
		return Failure{Code: "invalid_request"}
	}
	ctx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	body, err := json.Marshal(fields)
	if err != nil {
		return Failure{Code: "invalid_request"}
	}
	_, err = b.request(ctx, http.MethodPatch, bridgeUserPath(username)+"/integrations", b.token, body)
	return err
}
