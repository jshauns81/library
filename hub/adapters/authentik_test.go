package adapters

import (
	"testing"
	"time"
)

// Placeholder: package A (Join requests and Approve) replaces this file with the tests of its own adapter.

func TestAuthentikPlaceholder(t *testing.T) {
	if sso, err := NewAuthentik("http://sso.example.org", "fixture-token", time.Second); err != nil || sso.base == "" || sso.token == "" {
		t.Errorf("sign-on client: %v", err)
	}
	if _, err := NewAuthentik("sso.example.org", "fixture-token", time.Second); err == nil {
		t.Error("a base that is no address was accepted")
	}
}
