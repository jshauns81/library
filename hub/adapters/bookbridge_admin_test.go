package adapters

import (
	"testing"
	"time"
)

// Placeholder: package A (Join requests and Approve) replaces this file with the tests of its own adapter.

func TestBookBridgeAdminPlaceholder(t *testing.T) {
	if bridge, err := NewBookBridgeAdmin("http://bridge.example.org", "fixture-token", time.Second); err != nil || bridge.base == "" || bridge.token == "" {
		t.Errorf("BookBridge admin client: %v", err)
	}
	if _, err := NewBookBridgeAdmin("bridge.example.org", "fixture-token", time.Second); err == nil {
		t.Error("a base that is no address was accepted")
	}
}
