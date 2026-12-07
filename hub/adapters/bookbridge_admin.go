package adapters

import "time"

// Placeholder: package A (Join requests and Approve) replaces this file.

// BookBridgeAdmin calls BookBridge's admin API with its token, to make a
// Reader there and to give it that Reader's logins.
type BookBridgeAdmin struct {
	client
	token string
}

func NewBookBridgeAdmin(base, token string, timeout time.Duration) (*BookBridgeAdmin, error) {
	c, err := newClient(base, timeout)
	return &BookBridgeAdmin{client: c, token: token}, err
}
