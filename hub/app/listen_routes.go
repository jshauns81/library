package app

import "net/http"

// listenHub will hold what the hub needs to act as the Reader for Listen.
// It is a placeholder until that work lands.
type listenHub struct{}

// serveListen answers /api/listen and the routes under it.
func (h *Server) serveListen(w http.ResponseWriter, _ *http.Request, _ reader) {
	if h.listen == nil {
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}
	send(w, http.StatusNotFound, "text/plain", []byte("not found"))
}
