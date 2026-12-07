package app

import (
	"context"
	"net/http"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// Placeholder: package B (Sharing and asking for Books) replaces this file.

// shareHub holds what Sharing needs. The Server's is nil while Sharing is off.
type shareHub struct{}

// startSharing switches Sharing on when its settings are given.
func (h *Server) startSharing(opts Options, clients upstreamClients, clock poll.Clock) {}

// serveShare answers /api/share and the routes under /share/.
func (h *Server) serveShare(w http.ResponseWriter, r *http.Request, who reader) {
	h.notFound(w, r, who)
}

// serveAsk answers /case/ask and /case/ask-series.
func (h *Server) serveAsk(w http.ResponseWriter, r *http.Request, who reader) {
	h.notFound(w, r, who)
}

// canAsk reports whether a Reader who is not an Admin may ask for Books.
func (h *Server) canAsk(who reader) bool { return false }

// sharePass asks for a sharing pass soon. It never waits for one.
func (h *Server) sharePass() {}

// readerAccess says which copies are here for one Reader. The zero value
// allows everything, which is what a Reader the hub does not manage gets.
type readerAccess struct{}

// accessFor returns what is here for a Reader.
func (h *Server) accessFor(ctx context.Context, cfg config, who reader) readerAccess {
	return readerAccess{}
}

// here returns the copies among matches that are here for the Reader.
// The bookcase may ask twice about the same copies.
func (a readerAccess) here(matches []store.BookMatch) []store.BookMatch { return matches }

// shelf reports whether a followed Series stands on the Reader's case. held
// says whether any of its Books is here for them.
func (a readerAccess) shelf(seriesID int, held bool) bool { return true }
