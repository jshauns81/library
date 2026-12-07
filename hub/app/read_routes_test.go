package app

import (
	"net/http"
	"testing"

	"github.com/jshauns81/library/hub/store"
)

// Placeholder: package D (Read) replaces this file with the tests of its own routes.

func TestReadPlaceholder(t *testing.T) {
	h := familyServer(t)
	if h.read != nil {
		t.Fatal("Read is on")
	}
	for _, target := range []string{"/api/read", "/api/read/12", "/api/read/12/file/OEBPS/chapter-1.xhtml?v=ab12cd34ef56ab78"} {
		if response := hubRequest(h, http.MethodGet, target, "reader-one", false, nil); response.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", target, response.Code)
		}
	}
	if response := hubRequest(h, http.MethodPost, "/api/read/12/progress", "reader-one", false, nil); response.Code != http.StatusNotFound {
		t.Errorf("POST progress: %d", response.Code)
	}
	b := caseBuilder{h: h}
	if open := b.openItem([]store.BookMatch{{Source: grimmoryID, ItemID: "12", Ebook: "owned"}}); open != "" {
		t.Errorf("the bookcase names %q for the reader before there is one", open)
	}
}
