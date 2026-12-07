package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// Asking for Books. A Reader the hub has set up, and not marked young, may
// ask for a Book or a Series as an Admin does with Get it (ADR 0020). The
// hub remembers who asked: when a Format arrives in the household library
// after the ask, the sharing pass shares it with them and tells them. A
// Format the household held already is not Shared by asking: the ask waits
// on the Sharing page for an Admin. The request to LazyLibrarian is the
// Admin's own, so the Keeper leaves it alone.

// How much one Reader may ask for. An ask reaches LazyLibrarian and
// Hardcover with the household's own keys, so it is bounded.
const (
	// askMostOpen is how many Books a Reader may have asked for that are
	// not here yet, and askMostDaily how many they may ask for in a day.
	askMostOpen  = 30
	askMostDaily = 20
	// askAgainAfter is how long a Reader waits before asking again for a
	// Book they have asked for already.
	askAgainAfter = time.Minute
)

// askRefused answers an ask over a limit: the code as every route gives
// one, and what to tell the Reader in plain words.
func askRefused(w http.ResponseWriter, code, message string) {
	body, _ := json.Marshal(struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}{code, message})
	send(w, http.StatusTooManyRequests, "application/json", body)
}

// askAllowed reports whether a Reader may ask for some Books now, and
// answers the request when they may not. Books they have asked for already
// do not count again. Nothing outside the hub is called before it has said yes.
func (h *Server) askAllowed(ctx context.Context, w http.ResponseWriter, reader string, books []int, now time.Time) bool {
	asked, err := h.db.BookAsksBy(ctx, reader)
	if err != nil {
		shareFailed(w, "read the Books a Reader asked for", err)
		return false
	}
	fresh := 0
	for _, book := range books {
		if !slices.ContainsFunc(asked, func(ask store.BookAsk) bool { return ask.BookID == book }) {
			fresh++
		}
	}
	open, recent, err := h.db.CountBookAsks(ctx, reader, now.Add(-24*time.Hour))
	if err != nil {
		shareFailed(w, "count the Books a Reader asked for", err)
		return false
	}
	switch {
	case len(books) > 0 && fresh == 0:
		if !h.sharing.mayReask(reader, now) {
			askRefused(w, "asked_already", "You have asked for that already. Wait a minute before asking again.")
			return false
		}
	case open+fresh > askMostOpen || len(books) == 0 && open >= askMostOpen:
		askRefused(w, "too_many_asks", "You have asked for "+strconv.Itoa(askMostOpen)+" Books that are not here yet. Wait for some to arrive, or ask an Admin.")
		return false
	case recent+fresh > askMostDaily || len(books) == 0 && recent >= askMostDaily:
		askRefused(w, "too_many_today", "You can ask for "+strconv.Itoa(askMostDaily)+" Books a day. Ask again tomorrow, or ask an Admin.")
		return false
	}
	return true
}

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
	name, now := readerName(who), h.sharing.now().UTC()
	seriesID, _ := strconv.Atoi(r.PostForm.Get("series"))
	var err error
	switch r.URL.EscapedPath() {
	case "/case/ask":
		book, ok := caseBookID(r.PostForm.Get("book"))
		if !ok {
			apiError(w, http.StatusBadRequest, "invalid")
			return
		}
		if !h.askAllowed(ctx, w, name, []int{book}, now) {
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
		// The ask is kept first: it stands whether or not LazyLibrarian
		// answers. A Format the household holds already is not Shared by
		// it; an Admin sees the ask on the Sharing page.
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
		// A Reader at a limit is refused before the Series is read.
		if !h.askAllowed(ctx, w, name, nil, now) {
			return
		}
		series, lookupErr := h.series.lookup(ctx, seriesID, false)
		if lookupErr != nil {
			err = lookupErr
			break
		}
		// The same Books an Admin's request for the Series asks for.
		var books []int
		for _, entry := range series.Books {
			if isSeriesNovel(entry) && caseSoon(entry.Book.ReleaseDate, now) == "" && !slices.Contains(books, entry.Book.ID) {
				books = append(books, entry.Book.ID)
			}
		}
		if len(books) > 0 && !h.askAllowed(ctx, w, name, books, now) {
			return
		}
		if err = h.db.FollowAsReader(ctx, name, seriesID, now); err != nil {
			shareFailed(w, "keep a Series a Reader follows", err)
			return
		}
		for _, book := range books {
			if err = h.db.AddBookAsk(ctx, store.BookAsk{Reader: name, BookID: book, SeriesID: seriesID, AskedAt: now}); err != nil {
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
