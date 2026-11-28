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

func TestParseTrustedProxies(t *testing.T) {
	got, err := parseTrustedProxies(" 192.0.2.10, 198.51.100.0/24 ,,2001:db8::1 ")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.0.2.10/32", "198.51.100.0/24", "2001:db8::1/128"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("prefix %d = %s, want %s", i, got[i], want[i])
		}
	}
	if empty, err := parseTrustedProxies(""); err != nil || len(empty) != 0 {
		t.Errorf("empty value: %v %v", empty, err)
	}
	if _, err := parseTrustedProxies("proxy.example.org"); err == nil {
		t.Error("a hostname was accepted")
	}
}
