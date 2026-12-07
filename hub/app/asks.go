package app

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// Asking for Books. A Reader the hub has set up, and not marked young, may
// ask for a Book or a Series as an Admin does with Get it (ADR 0020). The
// hub remembers who asked: when a Format arrives in the household library
// the sharing pass shares it with them and tells them. The request to
// LazyLibrarian is the Admin's own, so the Keeper leaves it alone.

// serveAsk answers /case/ask and /case/ask-series.
func (h *Server) serveAsk(w http.ResponseWriter, r *http.Request, who reader) {
	if r.Method != http.MethodPost || h.sharing == nil || h.db == nil || h.series == nil {
		h.notFound(w, r, who)
		return
	}
	if !h.canAsk(who) {
		apiError(w, http.StatusForbidden, "not_allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	allowTime(w, 55*time.Second)
	name, now := readerName(who), h.pageNow().UTC()
	seriesID, _ := strconv.Atoi(r.PostForm.Get("series"))
	var err error
	switch r.URL.EscapedPath() {
	case "/case/ask":
		book, ok := caseBookID(r.PostForm.Get("book"))
		if !ok {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		id := caseHardcoverID(book)
		// Asking for a Book of a Series brings its shelf onto the Reader's
		// case, and has the hub match the Series, as an Admin's request does.
		member := 0
		if seriesID > 0 {
			if series, lookupErr := h.series.lookup(ctx, seriesID, false); lookupErr == nil {
				for _, entry := range series.Books {
					if entry.Book.ID != book {
						continue
					}
					member = seriesID
					h.shelf.remember(seriesCatalogBook(entry, series.SeriesInfo))
					if followErr := h.series.setFollowed(ctx, seriesID, true); followErr != nil {
						poll.LogFailure("follow a Series a Reader asked for a Book of", followErr)
					}
					if followErr := h.db.FollowAsReader(ctx, name, seriesID, now); followErr != nil {
						poll.LogFailure("keep a Series a Reader follows", followErr)
					}
					break
				}
			}
		}
		// The ask is kept first: a Book the household already holds is
		// Shared by the next pass whether or not LazyLibrarian answers.
		if err = h.db.AddBookAsk(ctx, store.BookAsk{Reader: name, BookID: book, SeriesID: member, AskedAt: now}); err != nil {
			shareFailed(w, "keep a Book a Reader asked for", err)
			return
		}
		err = h.caseGet(ctx, id)
		h.wakeLazy()
	case "/case/ask-series":
		if seriesID <= 0 {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		series, lookupErr := h.series.lookup(ctx, seriesID, false)
		if lookupErr != nil {
			err = lookupErr
			break
		}
		if err = h.db.FollowAsReader(ctx, name, seriesID, now); err != nil {
			shareFailed(w, "keep a Series a Reader follows", err)
			return
		}
		// The same Books an Admin's request for the Series asks for.
		for _, entry := range series.Books {
			if !isSeriesNovel(entry) || caseSoon(entry.Book.ReleaseDate, now) != "" {
				continue
			}
			if err = h.db.AddBookAsk(ctx, store.BookAsk{Reader: name, BookID: entry.Book.ID, SeriesID: seriesID, AskedAt: now}); err != nil {
				shareFailed(w, "keep a Book a Reader asked for", err)
				return
			}
		}
		err = h.caseGetSeries(ctx, seriesID)
	default:
		h.notFound(w, r, who)
		return
	}
	h.sharePass()
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrNotFound):
		apiError(w, http.StatusNotFound, "not_found")
	case errors.Is(err, errNotEnglish):
		send(w, http.StatusUnprocessableEntity, "text/plain", []byte("only English books"))
	default:
		poll.LogFailure("ask for a Book", err)
		send(w, http.StatusBadGateway, "text/plain", []byte("the request did not go through"))
	}
}
