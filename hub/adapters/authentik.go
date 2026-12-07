package adapters

import "time"

// Placeholder: package A (Join requests and Approve) replaces this file.

// Authentik calls the sign-on's API with a token, to read Join requests and
// to switch a person's sign-in on.
type Authentik struct {
	client
	token string
}

func NewAuthentik(base, token string, timeout time.Duration) (*Authentik, error) {
	c, err := newClient(base, timeout)
	return &Authentik{client: c, token: token}, err
}
