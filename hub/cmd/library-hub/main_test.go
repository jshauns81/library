package main

import "testing"

func TestValidPort(t *testing.T) {
	for port, want := range map[string]bool{"8080": true, "1": true, "65535": true, "0": false, "65536": false, "-1": false, "": false, "http": false} {
		if got := validPort(port); got != want {
			t.Errorf("validPort(%q) = %v, want %v", port, got, want)
		}
	}
}
