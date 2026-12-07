package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
)

// listenManifest is everything the player needs to open one Book.
type listenManifest struct {
	Item     string          `json:"item"`
	Title    string          `json:"title"`
	Author   string          `json:"author"`
	Cover    string          `json:"cover"`
	Duration float64         `json:"duration"`
	Chapters []listenChapter `json:"chapters"`
	Position float64         `json:"position"`
	Finished bool            `json:"finished"`
	Updated  int64           `json:"updated"`
	// Now is the hub's clock in milliseconds since the epoch, so the page
	// can put its own times beside Updated.
	Now    int64        `json:"now"`
	Stream listenStream `json:"stream"`
	CSRF   string       `json:"csrf"`
}

type listenChapter struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Title string  `json:"title"`
}

// listenError answers a Listen route with a code the page can act on.
func listenError(w http.ResponseWriter, status int, code string) {
	body, _ := json.Marshal(struct {
		Error string `json:"error"`
	}{code})
	send(w, status, "application/json", body)
}

// listenFailure turns what went wrong into the route's answer. A Book that
// Audiobookshelf refuses this Reader looks the same as one that is not there.
func listenFailure(w http.ResponseWriter, r *http.Request, err error) {
	var failure adapters.Failure
	switch {
	case errors.Is(err, errNoAccount):
		listenError(w, http.StatusConflict, "no_account")
	case errors.Is(err, errStreamChanged):
		listenError(w, http.StatusConflict, "changed")
	case errors.As(err, &failure) && (failure.Status == http.StatusForbidden || failure.Status == http.StatusNotFound):
		listenError(w, http.StatusNotFound, "not_found")
	default:
		if r.Context().Err() == nil {
			poll.LogFailure("listen", err)
		}
		listenError(w, http.StatusBadGateway, "service")
	}
}

// listenItem reports whether text can be an Audiobookshelf item id.
func listenItem(text string) bool {
	return text != "" && len(text) <= 64 && !strings.ContainsFunc(text, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_')
	})
}

// serveListen answers /api/listen and the routes under it.
func (h *Server) serveListen(w http.ResponseWriter, r *http.Request, who reader) {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/api/listen")
	get := r.Method == http.MethodGet
	// A GET here makes a Reader's key and can start a join, so one sent from
	// a page on another site is refused. A browser too old to say where a
	// request comes from is let in, as before.
	if get && strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		listenError(w, http.StatusForbidden, "cross_site")
		return
	}
	if rest == "" && get {
		// The page asks this on load, and again for a fresh token after a 403.
		sendJSON(w, struct {
			Enabled bool   `json:"enabled"`
			Reader  string `json:"reader"`
			CSRF    string `json:"csrf"`
		}{h.listen != nil, readerName(who), h.csrfToken(who)})
		return
	}
	item, action, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
	if !listenItem(item) {
		listenError(w, http.StatusNotFound, "not_found")
		return
	}
	if h.listen == nil {
		listenError(w, http.StatusServiceUnavailable, "off")
		return
	}
	switch {
	case action == "" && get && !strings.HasSuffix(rest, "/"):
		h.serveListenManifest(w, r, who, item)
	case action == "stream" && get:
		h.serveListenStream(w, r, who, item)
	case action == "progress" && !get:
		h.serveListenProgress(w, r, who, item)
	default:
		listenError(w, http.StatusNotFound, "not_found")
	}
}

func (h *Server) serveListenManifest(w http.ResponseWriter, r *http.Request, who reader, item string) {
	l, ctx := h.listen, r.Context()
	var book adapters.ABSBook
	var progress adapters.ABSProgress
	var stream listenStream
	err := l.asReader(ctx, who, func(abs *adapters.ABSReader) error {
		var err error
		if book, err = abs.Book(ctx, item); err != nil {
			return err
		}
		if progress, err = abs.Progress(ctx, item); err != nil {
			return err
		}
		stream = l.stream(book, abs)
		return nil
	})
	if err != nil {
		listenFailure(w, r, err)
		return
	}
	duration := listenDuration(book)
	manifest := listenManifest{Item: item, Title: book.Title, Author: book.Author,
		Cover:    "/covers/" + caseCopyID(copyKey{absID, item}),
		Duration: duration, Chapters: []listenChapter{},
		Position: max(0, min(progress.CurrentTime, duration)), Finished: progress.Finished, Updated: progress.LastUpdate,
		Now: l.now().UnixMilli(), Stream: stream, CSRF: h.csrfToken(who)}
	for _, chapter := range book.Chapters {
		manifest.Chapters = append(manifest.Chapters, listenChapter(chapter))
	}
	sendJSON(w, manifest)
}

// listenDuration is the length of a Book in seconds as Audiobookshelf states
// it, or the sum of its files when it states none.
func listenDuration(book adapters.ABSBook) float64 {
	if book.Duration > 0 {
		return book.Duration
	}
	var total float64
	for _, file := range book.Files {
		total += file.Duration
	}
	return total
}

// A place is kept from Audiobookshelf only when Audiobookshelf took it more
// than progressTolerance after the device recorded its own, and the two are
// more than progressSame seconds apart. The tolerance covers the clocks of
// the hub and Audiobookshelf and a save made a moment before another.
const (
	progressTolerance = 5 * time.Second
	progressSame      = 1.0
)

// serveListenProgress saves how far the Reader has listened. The newer
// record wins: a place Audiobookshelf took later, from this or any other
// player, is kept and sent back instead.
//
// The device says when it recorded the place as an age: how many
// milliseconds before sending. That needs no clock the hub can trust, only
// one that counts. A device that sends no age sends its own time, at.
func (h *Server) serveListenProgress(w http.ResponseWriter, r *http.Request, who reader, item string) {
	l, ctx := h.listen, r.Context()
	seconds := func(name string) (float64, bool) {
		value, err := strconv.ParseFloat(r.PostForm.Get(name), 64)
		return value, err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
	}
	position, okPosition := seconds("position")
	length, okLength := seconds("duration")
	finished := r.PostForm.Get("finished")
	now := l.now().UnixMilli()
	var recorded int64
	var err error
	if text := r.PostForm.Get("age"); text != "" {
		var age int64
		if age, err = strconv.ParseInt(text, 10, 64); err == nil && age < 0 {
			err = strconv.ErrRange
		}
		recorded = now - age
	} else {
		var at int64
		if at, err = strconv.ParseInt(r.PostForm.Get("at"), 10, 64); err == nil && at <= 0 {
			err = strconv.ErrRange
		}
		// A device clock that runs ahead must not outrank every later record.
		recorded = min(at, now)
	}
	if !okPosition || !okLength || err != nil || (finished != "" && finished != "0" && finished != "1") {
		listenError(w, http.StatusBadRequest, "invalid")
		return
	}

	type answer struct {
		Applied  bool    `json:"applied"`
		Position float64 `json:"position"`
		Finished bool    `json:"finished"`
		Updated  int64   `json:"updated"`
	}
	var result answer
	err = l.asReader(ctx, who, func(abs *adapters.ABSReader) error {
		// Asking for the Book first lets Audiobookshelf refuse one outside
		// the Reader's libraries, and gives the length it plays at.
		book, err := abs.Book(ctx, item)
		if err != nil {
			return err
		}
		if stated := listenDuration(book); stated > 0 {
			length = stated
		}
		if length <= 0 {
			return adapters.Failure{Code: "invalid_response"}
		}
		current, err := abs.Progress(ctx, item)
		if err != nil {
			return err
		}
		place := adapters.ABSProgress{CurrentTime: min(position, length), Duration: length, Finished: finished == "1"}
		// Opening a finished Book sends its beginning as the place. That is
		// not listening, and must not start the Book again.
		reopened := current.Finished && !place.Finished && place.CurrentTime <= progressSame
		newer := current.LastUpdate > recorded+progressTolerance.Milliseconds() &&
			math.Abs(current.CurrentTime-place.CurrentTime) > progressSame
		if reopened || newer {
			result = answer{false, current.CurrentTime, current.Finished, current.LastUpdate}
			return nil
		}
		place.Progress = place.CurrentTime / length
		if err := abs.SaveProgress(ctx, item, place); err != nil {
			return err
		}
		result = answer{true, place.CurrentTime, place.Finished, now}
		return nil
	})
	if err != nil {
		listenFailure(w, r, err)
		return
	}
	sendJSON(w, result)
}

// startListen builds what Listen needs, or nothing when it is off: without a
// secret the hub cannot keep a Reader's key, and without Audiobookshelf there
// is nothing to play.
func (h *Server) startListen(opts Options, secret *vault, abs *adapters.Audiobookshelf, clock poll.Clock) {
	if secret == nil || abs == nil {
		return
	}
	now := func() time.Time { return poll.NowUTC(clock) }
	h.listen = &listenHub{db: h.db, abs: abs, vault: secret, configPath: opts.ConfigPath, now: now,
		streamsPerReader: listenStreamsPerReader, streamsOverall: listenStreamsOverall, stall: listenStall,
		joins: newJoinShelf(opts.DBPath, opts.ListenJoinBytes, opts.ListenJoinKeep, now),
		background: func(work func(context.Context)) {
			h.background(func() { work(h.runContext()) })
		}}
}
