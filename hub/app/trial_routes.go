package app

import (
	"bytes"
	_ "embed"
	"html/template"
	"log"
	"net/http"
	"time"

	"github.com/jshauns81/library/hub/poll"
)

//go:embed trial.html
var trialHTML string

// trialPage is the sign-in trial of the installable app. It is its own
// template, apart from the pages in server.go, and nothing links to it.
var trialPage = template.Must(template.New("trial").Funcs(template.FuncMap{"asset": assetURL}).Parse(trialHTML))

// serveTrial answers /trial, the page a Reader opens on a phone to see whether
// sign-in lasts inside the home-screen app, and /api/trial, which that page
// asks to learn whether the Reader is still signed in. A lapsed sign-in never
// reaches either: the sign-on proxy answers first.
func (h *Server) serveTrial(w http.ResponseWriter, r *http.Request, who reader) {
	if r.Method != http.MethodGet {
		send(w, http.StatusNotImplemented, "text/plain", []byte("unsupported method"))
		return
	}
	if r.URL.Path == "/trial" {
		var body bytes.Buffer
		if err := trialPage.Execute(&body, struct{ Name, Version string }{who.Name, h.version}); err != nil {
			poll.LogFailure("render trial page", err)
			http.Error(w, "could not render page", http.StatusInternalServerError)
			return
		}
		send(w, http.StatusOK, "text/html; charset=utf-8", body.Bytes())
		return
	}
	standalone := r.URL.Query().Get("standalone")
	if standalone != "0" && standalone != "1" {
		send(w, http.StatusBadRequest, "text/plain", []byte("standalone must be 0 or 1"))
		return
	}
	// The line says that a check arrived and from which kind of window. Hub
	// logs name no Reader, so this one does not either.
	log.Printf("trial sign-in check standalone=%s", standalone)
	sendJSON(w, struct {
		Reader string `json:"reader"`
		Name   string `json:"name"`
		At     string `json:"at"`
	}{who.Username, who.Name, h.pageNow().UTC().Format(time.RFC3339)})
}
