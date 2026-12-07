package app

import (
	_ "embed"
	"html/template"
	"net/http"

	"github.com/jshauns81/library/hub/poll"
)

// Placeholder: package A (Join requests and Approve) replaces this file.

//go:embed readers.html
var readersHTML string

//go:embed setup.html
var setupHTML string

// joinPages holds the Readers page ("readers") and the page a person sees
// until their library is ready ("setup").
var joinPages = template.Must(template.Must(template.New("join").Funcs(template.FuncMap{"asset": assetURL}).Parse(readersHTML)).Parse(setupHTML))

// joinHub holds what Join requests and Approve need. The Server's is nil while they are off.
type joinHub struct{}

// startJoin switches Join requests and Approve on when their settings are given.
func (h *Server) startJoin(opts Options, clients upstreamClients, clock poll.Clock) {}

// serveReaders answers /readers, the routes under it, /api/readers, /join and /api/setup.
func (h *Server) serveReaders(w http.ResponseWriter, r *http.Request, who reader) {
	h.notFound(w, r, who)
}

// serveGate answers a page path for a person whose library is not ready, and
// reports whether it did. It is asked for every request, signed in or not.
func (h *Server) serveGate(w http.ResponseWriter, r *http.Request, who reader, path string) bool {
	return false
}
