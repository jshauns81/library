package app

import (
	"net/http"
	"testing"

	"github.com/jshauns81/library/hub/store"
)

// Placeholder: package C (Notices) replaces this file with the tests of its own routes.

func TestNoticesPlaceholder(t *testing.T) {
	h := familyServer(t)
	if h.notices != nil {
		t.Fatal("Notices are on")
	}
	if response := hubRequest(h, http.MethodGet, "/api/notices", "reader-one", false, nil); response.Code != http.StatusNotFound {
		t.Errorf("GET /api/notices: %d", response.Code)
	}
	for _, target := range []string{"/notices/seen", "/notices/subscribe", "/notices/unsubscribe", "/notices/test"} {
		if response := hubRequest(h, http.MethodPost, target, "reader-one", false, nil); response.Code != http.StatusNotFound {
			t.Errorf("POST %s: %d", target, response.Code)
		}
	}

	// notify keeps the Notice, once, and a hub with no database does not fall over.
	notice := store.Notice{Reader: store.NoticeAdmins, Kind: "join_request", Subject: "new-reader", Title: "new-reader asks to join", Body: "Open Readers to answer.", URL: "/readers"}
	h.notify(t.Context(), notice)
	h.notify(t.Context(), notice)
	if added, err := h.db.AddNotice(t.Context(), notice); err != nil || added {
		t.Errorf("the Notice was not kept by notify: added = %v, error = %v", added, err)
	}
	(&Server{}).notify(t.Context(), notice)
}
