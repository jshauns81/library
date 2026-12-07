package app

import "net/http"

// serveTrial answers /trial and /api/trial, the sign-in trial of the
// installable app. It is a placeholder until that work lands.
func (h *Server) serveTrial(w http.ResponseWriter, _ *http.Request, _ reader) {
	send(w, http.StatusNotFound, "text/plain", []byte("not found"))
}
