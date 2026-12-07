package app

import (
	"context"
	"net/http"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// Placeholder: package C (Notices) replaces this file.

// noticeHub holds what Notices need. The Server's is nil while they are off.
type noticeHub struct{}

// startNotices switches Notices on when their settings are given.
func (h *Server) startNotices(opts Options, clock poll.Clock) {}

// serveNotices answers /api/notices and the routes under /notices/.
func (h *Server) serveNotices(w http.ResponseWriter, r *http.Request, who reader) {
	h.notFound(w, r, who)
}

// notify keeps a Notice for a Reader, or for the Admins when its Reader is
// store.NoticeAdmins. The same news is kept once. It never fails its caller:
// what goes wrong is logged.
func (h *Server) notify(ctx context.Context, n store.Notice) {
	if h.db == nil {
		return
	}
	if _, err := h.db.AddNotice(ctx, n); err != nil {
		poll.LogFailure("keep a Notice", err)
	}
}
