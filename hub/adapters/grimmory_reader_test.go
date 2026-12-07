package adapters

import (
	"testing"
	"time"
)

// Placeholder: package D (Read) replaces this file with the tests of its own adapter.

func TestGrimmoryReaderPlaceholder(t *testing.T) {
	grimmory, err := NewGrimmory("http://grimmory.example.org", "hub", "fixture-password", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if reader := grimmory.AsReader("reader-one", "fixture-password"); reader.base != grimmory.base || reader.username != "reader-one" || reader.password == "" {
		t.Error("a Reader's client does not call the same Grimmory")
	}
}
