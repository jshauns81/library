package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func (h *Server) csrfToken(who visitor) string {
	mac := hmac.New(sha256.New, h.csrfKey[:])
	mac.Write([]byte(strings.TrimSpace(who.Username)))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return false
	}
	origin, err := url.Parse(origins[0])
	if err != nil || origin.User != nil || origin.Opaque != "" || origin.Path != "" ||
		origin.RawQuery != "" || origin.Fragment != "" || origin.ForceQuery || origin.Hostname() == "" {
		return false
	}
	scheme := "http"
	forwardedProto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(forwardedProto), "https") {
		scheme = "https"
	}
	return origin.Scheme == scheme && strings.EqualFold(origin.Host, r.Host)
}

func (h *Server) validPost(w http.ResponseWriter, r *http.Request, who visitor) bool {
	if strings.TrimSpace(who.Username) == "" {
		http.Error(w, "sign in to continue", http.StatusUnauthorized)
		return false
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if !sameOrigin(r) || contentType != "application/x-www-form-urlencoded" {
		http.Error(w, "invalid form origin", http.StatusForbidden)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return false
	}
	values := r.PostForm["csrf"]
	if len(values) != 1 || !hmac.Equal([]byte(values[0]), []byte(h.csrfToken(who))) {
		http.Error(w, "invalid form token", http.StatusForbidden)
		return false
	}
	return true
}

type seriesSearchPage struct {
	pageIdentity
	Query, Error string
	Results      []adapters.SeriesInfo
}

func (h *Server) serveSeries(w http.ResponseWriter, r *http.Request, who visitor) {
	if h.series == nil || strings.TrimSpace(who.Username) == "" {
		http.NotFound(w, r)
		return
	}
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/series/")
	if path == "search" && r.Method == http.MethodGet {
		h.searchSeries(w, r, who)
		return
	}

	parts := strings.Split(path, "/")
	id, err := strconv.Atoi(parts[0])
	if err != nil || seriesPath(id) != "/series/"+parts[0] || id <= 0 ||
		(len(parts) != 1 && (len(parts) != 3 || parts[1] != "books")) {
		http.NotFound(w, r)
		return
	}
	var bookID int
	if len(parts) == 3 {
		bookID, err = strconv.Atoi(parts[2])
		if err != nil || bookID <= 0 || strconv.Itoa(bookID) != parts[2] {
			http.NotFound(w, r)
			return
		}
	}
	followed, err := h.series.db.follows(r.Context(), id)
	if err != nil {
		http.Error(w, "could not load series", http.StatusInternalServerError)
		return
	}
	if !followed && !who.Admin {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	result, err := h.series.lookup(ctx, id, who.Admin && r.Method == http.MethodGet)
	if err != nil {
		var failure adapters.Failure
		errors.As(err, &failure)
		switch {
		case errors.Is(err, errSeriesLoading):
			w.Header().Set("Retry-After", "2")
			renderTemplate(w, http.StatusAccepted, "series-loading", struct {
				pageIdentity
				URL string
			}{pageIdentity: pageIdentity{Title: "Loading series", Name: who.Name}, URL: r.URL.EscapedPath()})
		case errors.Is(err, sql.ErrNoRows) || failure.Status == http.StatusNotFound:
			http.NotFound(w, r)
		case failure.Code == "series_queue_full":
			http.Error(w, "series loader is busy", http.StatusServiceUnavailable)
		default:
			http.Error(w, "series is unavailable", http.StatusBadGateway)
		}
		return
	}

	var member *adapters.SeriesBook
	if bookID != 0 {
		for i := range result.Books {
			if result.Books[i].Book.ID == bookID {
				member = &result.Books[i]
				break
			}
		}
		if member == nil {
			http.NotFound(w, r)
			return
		}
	}
	if r.Method == http.MethodPost {
		h.seriesAction(w, r, who, id, bookID, followed)
		return
	}
	h.renderSeries(w, r, who, result, member, followed)
}

func (h *Server) searchSeries(w http.ResponseWriter, r *http.Request, who visitor) {
	if !who.Admin || h.series.source == nil {
		http.NotFound(w, r)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	view := seriesSearchPage{pageIdentity: pageIdentity{Title: "Find a series", Name: who.Name}, Query: query}
	code := http.StatusOK
	switch {
	case len(query) > 150:
		view.Error, code = "Enter a shorter series name.", http.StatusBadRequest
	case query != "":
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		results, err := h.series.source.Search(ctx, query)
		if err != nil {
			view.Error, code = "Hardcover search is unavailable.", http.StatusBadGateway
		} else {
			view.Results = results
			if len(results) == 0 {
				view.Error = "No series found."
			}
		}
	}
	renderTemplate(w, code, "search", view)
}

func (h *Server) renderSeries(w http.ResponseWriter, r *http.Request, who visitor, result cachedSeries, member *adapters.SeriesBook, followed bool) {
	cfg, err := loadConfig(h.configPath)
	if err != nil {
		http.Error(w, "could not load services", http.StatusInternalServerError)
		return
	}
	reader, err := h.newSeriesReader(r.Context(), cfg, who)
	if err != nil {
		http.Error(w, "could not load reading state", http.StatusInternalServerError)
		return
	}
	if who.Admin && (followed || member != nil) && h.series.journeySource != "" {
		entries, err := h.series.db.followed(r.Context())
		if err != nil {
			http.Error(w, "could not load Journeys", http.StatusInternalServerError)
			return
		}
		if !followed {
			entries = append(entries, result)
		}
		if err := reader.loadJourneys(r.Context(), h.series, entries); err != nil {
			http.Error(w, "could not load Journeys", http.StatusInternalServerError)
			return
		}
	}
	view := seriesPage{pageIdentity: pageIdentity{Title: result.Name, Name: who.Name},
		ID: result.ID, Admin: who.Admin, Author: result.Author.Name, Description: result.Description, Followed: followed, CanFollow: who.Admin,
		CSRF: h.csrfToken(who)}
	canQueue := who.Admin && h.series.lazy != nil
	services := visibleServices(cfg.Services, who)
	if member != nil {
		book := reader.book(result.SeriesInfo, *member, followed, who.Admin, canQueue, services)
		view.Book = &book
		view.Title = book.Title
		if who.Admin {
			view.Journeys, err = h.series.db.journeyTimelines(r.Context(), reader.journeys[book.ID])
			if err != nil {
				http.Error(w, "could not load Journey history", http.StatusInternalServerError)
				return
			}
		}
		renderTemplate(w, http.StatusOK, "book", view)
		return
	}
	for _, item := range result.Books {
		book := reader.book(result.SeriesInfo, item, followed, who.Admin, canQueue, nil)
		view.Books = append(view.Books, book)
		if !book.Omnibus {
			view.Total++
			if book.State == "Read" {
				view.Read++
			}
		}
	}
	renderTemplate(w, http.StatusOK, "series", view)
}

func (h *Server) seriesAction(w http.ResponseWriter, r *http.Request, who visitor, seriesID, bookID int, followed bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	action := r.PostForm.Get("action")
	switch action {
	case "follow", "unfollow":
		if !who.Admin || bookID != 0 {
			http.Error(w, "series management is restricted to administrators", http.StatusForbidden)
			return
		}
		if err := h.series.setFollowed(ctx, seriesID, action == "follow"); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				http.Redirect(w, r, seriesPath(seriesID), http.StatusSeeOther)
				return
			}
			http.Error(w, "could not update followed series", http.StatusInternalServerError)
			return
		}
	case "read", "want":
		if action == "want" && !who.Admin {
			http.Error(w, "book requests are restricted to administrators", http.StatusForbidden)
			return
		}
		if !followed || bookID == 0 {
			http.NotFound(w, r)
			return
		}
		if action == "read" {
			if err := h.series.db.markRead(ctx, strings.TrimSpace(who.Username), seriesID, bookID); err != nil {
				http.Error(w, "could not mark book as read", http.StatusInternalServerError)
				return
			}
		} else {
			format := r.PostForm.Get("format")
			if format != "ebook" && format != "audiobook" {
				http.Error(w, "invalid book format", http.StatusBadRequest)
				return
			}
			if code, err := h.series.want(ctx, seriesID, bookID, format); err != nil {
				http.Error(w, err.Error(), code)
				return
			}
		}
	default:
		http.Error(w, "invalid series action", http.StatusBadRequest)
		return
	}
	redirect := r.URL.EscapedPath()
	if bookID != 0 && r.PostForm.Get("return") == "timeline" {
		redirect = seriesPath(seriesID) + "#book-" + strconv.Itoa(bookID)
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func renderTemplate(w http.ResponseWriter, code int, name string, data any) {
	if err := executeTemplate(w, code, name, data); err != nil {
		log.Print("could not render hub page")
		http.Error(w, "could not render page", http.StatusInternalServerError)
	}
}
