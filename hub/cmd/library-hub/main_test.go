package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidPort(t *testing.T) {
	for port, want := range map[string]bool{"8080": true, "1": true, "65535": true, "0": false, "65536": false, "-1": false, "": false, "http": false} {
		if got := validPort(port); got != want {
			t.Errorf("validPort(%q) = %v, want %v", port, got, want)
		}
	}
}

func TestBookBridgeAccountsFile(t *testing.T) {
	const accounts = `{"reader":{"session":"synthetic"}}`
	path := filepath.Join(t.TempDir(), "accounts.json")
	if err := os.WriteFile(path, []byte(accounts), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := bookBridgeAccounts("", path); err != nil || got != accounts {
		t.Fatalf("private file was not loaded: %v", err)
	}
	if _, err := bookBridgeAccounts(accounts, path); err == nil {
		t.Error("accepted conflicting account sources")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := bookBridgeAccounts("", path); err == nil {
		t.Error("accepted a non-private accounts file")
	}
}
