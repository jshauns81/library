package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jshauns81/library/hub/store"
)

// What Join requests, Sharing, Notices and Read share: the sealed logins the
// hub keeps to act as a Reader in a Service (ADR 0020), and how their routes
// answer.

// errNoVault is the answer to sealing without HUB_SECRET_KEY.
var errNoVault = errors.New("HUB_SECRET_KEY is not set")

// sealCredential keeps what the hub needs to act as one Reader in one
// Service, replacing what it kept for them there. plain is sealed to the
// Reader, the Service and the account together, so the row opens for no
// other. keyID names the credential in the Service, where it has a name.
func (h *Server) sealCredential(ctx context.Context, reader, service, account, keyID string, plain []byte) error {
	if h.vault == nil {
		return errNoVault
	}
	sealed, err := h.vault.seal(credentialAAD(reader, service, account), plain)
	if err != nil {
		return err
	}
	at := h.pageNow().UTC()
	return h.db.SaveReaderCredential(ctx, store.ReaderCredential{Reader: reader, Service: service, Account: account,
		KeyID: keyID, Sealed: sealed, CreatedAt: at, CheckedAt: at})
}

// openCredential returns what the hub keeps for one Reader in one Service
// and the account it is for. It answers store.ErrNotFound when there is
// none; a row that does not open, such as one sealed under an earlier secret
// or moved from another Reader, counts as none.
func (h *Server) openCredential(ctx context.Context, reader, service string) (account string, plain []byte, err error) {
	if h.vault == nil {
		return "", nil, store.ErrNotFound
	}
	row, err := h.db.ReaderCredential(ctx, reader, service)
	if err != nil {
		return "", nil, err
	}
	plain, err = h.vault.open(credentialAAD(reader, service, row.Account), row.Sealed)
	if err != nil {
		return "", nil, store.ErrNotFound
	}
	return row.Account, plain, nil
}

// apiError answers a route with a code the page can act on: {"error":code}.
func apiError(w http.ResponseWriter, status int, code string) {
	body, _ := json.Marshal(struct {
		Error string `json:"error"`
	}{code})
	send(w, status, "application/json", body)
}

// crossSite reports whether a GET was sent by a page on another site. A
// browser too old to say where a request comes from is let in, as Listen
// lets it in.
func crossSite(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site")
}

// notFound answers a route that is not there the way the hub always has:
// the error page for a page, plain words for anything else.
func (h *Server) notFound(w http.ResponseWriter, r *http.Request, who reader) {
	if path := r.URL.Path; r.Method != http.MethodGet || path == "/api" || strings.HasPrefix(path, "/api/") {
		send(w, http.StatusNotFound, "text/plain", []byte("not found"))
		return
	}
	h.renderPageError(w, who, http.StatusNotFound)
}
