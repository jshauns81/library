package app

import (
	"net/http"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// Placeholder: package D (Read) replaces this file.

// readHub holds what Read needs. The Server's is nil while Read is off.
type readHub struct{}

// startRead switches Read on when its settings are given.
func (h *Server) startRead(opts Options, clients upstreamClients, clock poll.Clock) {}

// serveRead answers /api/read and the routes under it.
func (h *Server) serveRead(w http.ResponseWriter, r *http.Request, who reader) {
	h.notFound(w, r, who)
}

// openItem names the Grimmory record the app's reader opens for a Book: the
// Reader's own record of an Owned EPUB among its copies. It is empty when
// Read stays a link.
func (b *caseBuilder) openItem(matches []store.BookMatch) string { return "" }
