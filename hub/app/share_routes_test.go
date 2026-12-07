package app

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/jshauns81/library/hub/store"
)

// Placeholder: package B (Sharing and asking for Books) replaces this file with the tests of its own routes.

func TestSharingPlaceholder(t *testing.T) {
	h := familyServer(t)
	if h.sharing != nil {
		t.Fatal("Sharing is on")
	}
	for _, target := range []string{"/api/share", "/api/share?book=h12"} {
		if response := hubRequest(h, http.MethodGet, target, "admin-reader", true, nil); response.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d", target, response.Code)
		}
	}
	for _, target := range []string{"/share/give", "/share/take", "/case/ask", "/case/ask-series"} {
		if response := hubRequest(h, http.MethodPost, target, "admin-reader", true, nil); response.Code != http.StatusNotFound {
			t.Errorf("POST %s: %d", target, response.Code)
		}
	}
	h.sharePass() // asks for nothing, and does not wait

	// Until Sharing is built nobody asks for Books, and everything is here for everyone.
	who := reader{Username: "reader-one"}
	if h.canAsk(who) {
		t.Error("a Reader may ask for Books")
	}
	matches := []store.BookMatch{{Source: grimmoryID, ItemID: "12", Ebook: "owned"}, {Source: absID, ItemID: "item-1", Audiobook: "owned"}}
	for name, access := range map[string]readerAccess{"asked for": h.accessFor(t.Context(), config{}, who), "zero": {}} {
		if got := access.here(matches); !reflect.DeepEqual(got, matches) {
			t.Errorf("%s: here = %+v", name, got)
		}
		if !access.shelf(45, false) || !access.shelf(45, true) {
			t.Errorf("%s: a shelf is hidden", name)
		}
	}
}
