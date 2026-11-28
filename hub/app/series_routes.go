package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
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
	if len(origins) == 0 || (len(origins) == 1 && origins[0] == "null") {
		// The no-referrer policy can hide the Origin of a browser form POST.
		// Fetch Metadata still identifies a navigation from this origin.
		sites := r.Header.Values("Sec-Fetch-Site")
		return len(sites) == 1 && sites[0] == "same-origin"
	}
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

type seriesSearchResult struct {
	adapters.SeriesInfo
	Followed bool
}

type seriesSearchPage struct {
	pageIdentity
	Query, Error string
	Results      []seriesSearchResult
	CanSearch    bool
}

func (h *Server) serveSeries(w http.ResponseWriter, r *http.Request, who visitor) {
	if h.series == nil || strings.TrimSpace(who.Username) == "" {
		h.renderPageError(w, who, http.StatusNotFound)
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
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	var bookID int
	if len(parts) == 3 {
		bookID, err = strconv.Atoi(parts[2])
		if err != nil || bookID <= 0 || strconv.Itoa(bookID) != parts[2] {
			h.renderPageError(w, who, http.StatusNotFound)
			return
		}
	}
	followed, err := h.series.db.follows(r.Context(), id)
	if err != nil {
		http.Error(w, "could not load series", http.StatusInternalServerError)
		return
	}
	if !followed && !who.Admin {
		h.renderPageError(w, who, http.StatusNotFound)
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
			}{pageIdentity: pageIdentity{Title: "Loading series", Name: who.Name, Version: h.version}, URL: novelsURL(r.URL.EscapedPath(), r.URL.Query().Get("novels") == "1")})
		case errors.Is(err, sql.ErrNoRows) || failure.Status == http.StatusNotFound:
			h.renderPageError(w, who, http.StatusNotFound)
		case failure.Code == "series_queue_full":
			h.renderPageError(w, who, http.StatusServiceUnavailable)
		default:
			h.renderPageError(w, who, http.StatusBadGateway)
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
			h.renderPageError(w, who, http.StatusNotFound)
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
	if !who.Admin {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	view := seriesSearchPage{
		pageIdentity: pageIdentity{Title: "Find a series", Name: who.Name, Version: h.version},
		Query:        query, CanSearch: h.series.source != nil,
	}
	followed, err := h.series.db.followed(r.Context())
	if err != nil {
		h.renderPageError(w, who, http.StatusServiceUnavailable)
		return
	}
	code := http.StatusOK
	switch {
	case query == "":
		for _, entry := range followed {
			view.Results = append(view.Results, seriesSearchResult{entry.SeriesInfo, true})
		}
	case len(query) > 150:
		view.Error, code = "Enter a shorter Series name.", http.StatusBadRequest
	case !view.CanSearch:
		h.renderPageError(w, who, http.StatusServiceUnavailable)
		return
	default:
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		results, err := h.series.source.Search(ctx, query)
		if r.Context().Err() == nil {
			h.series.observerHealth.record(hardcoverObserver, err)
		}
		if err != nil {
			h.renderPageError(w, who, http.StatusBadGateway)
			return
		}
		ids := make(map[int]bool, len(followed))
		for _, entry := range followed {
			ids[entry.ID] = true
		}
		for _, entry := range results {
			view.Results = append(view.Results, seriesSearchResult{entry, ids[entry.ID]})
		}
		if len(results) == 0 {
			view.Error = "No Series found."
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
	loadJourneys := who.Admin && (followed || member != nil) && h.series.journeySource != ""
	var entries []cachedSeries
	if member == nil || loadJourneys {
		entries, err = h.series.db.followed(r.Context())
		if err != nil {
			h.renderPageError(w, who, http.StatusServiceUnavailable)
			return
		}
	}
	if loadJourneys {
		journeyEntries := entries
		if !followed {
			journeyEntries = append(slices.Clone(entries), result)
		}
		if err := reader.loadJourneys(r.Context(), h.series, journeyEntries); err != nil {
			http.Error(w, "could not load Journeys", http.StatusInternalServerError)
			return
		}
	}
	view := seriesPage{Now: h.pageNow(), pageIdentity: pageIdentity{Title: result.Name, Name: who.Name, Version: h.version},
		ID: result.ID, Admin: who.Admin, Author: result.Author.Name, Description: result.Description, Followed: followed, CanFollow: who.Admin,
		CSRF: h.csrfToken(who), NovelsOnly: r.URL.Query().Get("novels") == "1"}
	canQueue := who.Admin && h.series.lazy != nil
	services := visibleServices(cfg.Services, who)
	if member != nil {
		book := reader.book(result.SeriesInfo, *member, followed, who.Admin, canQueue, services)
		view.Book = &book
		view.Title = book.Title
		if action := r.URL.Query().Get("confirm"); action != "" {
			confirmation, ok := confirmBook(book, action, view.NovelsOnly, r.URL.Query().Get("return") == "timeline", result.ID, view.CSRF)
			if !ok {
				h.renderPageError(w, who, http.StatusNotFound)
				return
			}
			view.Confirm = &confirmation
			renderTemplate(w, http.StatusOK, "book-confirm", view)
			return
		}
		if who.Admin {
			view.Journeys, err = h.journeyTimelines(r.Context(), reader.journeys[book.ID], services)
			if err != nil {
				http.Error(w, "could not load Journey history", http.StatusInternalServerError)
				return
			}
		}
		renderTemplate(w, http.StatusOK, "book", view)
		return
	}
	for _, entry := range entries {
		if entry.ID != result.ID {
			view.Switcher = append(view.Switcher, entry.SeriesInfo)
		}
	}
	for _, item := range result.Books {
		book := reader.book(result.SeriesInfo, item, followed, who.Admin, canQueue, services)
		if view.NovelsOnly && book.Short {
			continue
		}
		view.Books = append(view.Books, book)
		if followed && !book.Omnibus && book.State != "Read" && view.NextUnread == nil {
			view.NextUnread = &book
		}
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
	case "read", "unread", "want":
		if action == "want" && !who.Admin {
			http.Error(w, "book requests are restricted to administrators", http.StatusForbidden)
			return
		}
		if !followed || bookID == 0 {
			h.renderPageError(w, who, http.StatusNotFound)
			return
		}
		switch action {
		case "read", "unread":
			write := h.series.db.markRead
			if action == "unread" {
				write = h.series.db.markUnread
			}
			if err := write(ctx, strings.TrimSpace(who.Username), seriesID, bookID); err != nil {
				http.Error(w, "could not update reading state", http.StatusInternalServerError)
				return
			}
		case "want":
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
	novelsOnly := r.URL.Query().Get("novels") == "1"
	redirect := novelsURL(r.URL.EscapedPath(), novelsOnly)
	if bookID != 0 && r.PostForm.Get("return") == "timeline" {
		redirect = novelsURL(seriesPath(seriesID), novelsOnly) + "#book-" + strconv.Itoa(bookID)
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func renderTemplate(w http.ResponseWriter, code int, name string, data any) {
	if err := executeTemplate(w, code, name, data); err != nil {
		logFailure("render hub page", err)
		http.Error(w, "could not render page", http.StatusInternalServerError)
	}
}

func (h *Server) renderPageError(w http.ResponseWriter, who visitor, code int) {
	title, message := "Page unavailable", "Try opening the page again in a moment."
	switch code {
	case http.StatusNotFound:
		title, message = "Page not found", "This Book or Series may have moved or may be unavailable to you."
	case http.StatusBadGateway:
		title, message = "Hardcover unavailable", "Book Hoard could not load this Series from Hardcover. Try again in a moment."
	case http.StatusServiceUnavailable:
		title = "Book Hoard is busy"
	}
	renderTemplate(w, code, "page-error", struct {
		pageIdentity
		Message string
	}{pageIdentity{Title: title, Name: who.Name, Version: h.version}, message})
}
