package app

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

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

func (h *Server) serveSeries(w http.ResponseWriter, r *http.Request, who reader) {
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
	followed, err := h.series.db.Follows(r.Context(), id)
	if err != nil {
		http.Error(w, "could not load series", http.StatusInternalServerError)
		return
	}
	preview := !followed && !who.Admin && r.Method == http.MethodGet && r.URL.Query().Get("weave") == "1"
	if !followed && !who.Admin && !preview {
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
		case errors.Is(err, store.ErrNotFound) || failure.Status == http.StatusNotFound:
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
		var book adapters.CatalogBook
		if member != nil {
			book = seriesCatalogBook(*member, result.SeriesInfo)
		}
		h.seriesAction(w, r, who, id, book, followed)
		return
	}
	h.renderSeries(w, r, who, result, member, followed)
}

func (h *Server) searchSeries(w http.ResponseWriter, r *http.Request, who reader) {
	if !who.Admin {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	view := seriesSearchPage{
		pageIdentity: pageIdentity{Title: "Find a series", Name: who.Name, Version: h.version},
		Query:        query, CanSearch: h.series.source != nil,
	}
	followed, err := h.series.db.Followed(r.Context())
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
			h.series.observerHealth.Record(poll.HardcoverObserver, err)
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

func (h *Server) renderSeries(w http.ResponseWriter, r *http.Request, who reader, result store.CachedSeries, member *adapters.SeriesBook, followed bool) {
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
	var entries []store.CachedSeries
	if member == nil || loadJourneys {
		entries, err = h.series.db.Followed(r.Context())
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
	viaWeave := r.URL.Query().Get("weave") == "1"
	view.Preview = !followed && viaWeave
	canQueue := who.Admin && h.series.lazy != nil
	services := visibleServices(cfg.Services, who)
	if member != nil {
		book := reader.book(result.SeriesInfo, *member, followed || viaWeave, who.Admin, followed && canQueue, services)
		view.Book = &book
		view.Title = book.Title
		if action := r.URL.Query().Get("confirm"); action != "" {
			if !followed {
				h.renderPageError(w, who, http.StatusNotFound)
				return
			}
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
			view.Evidence, err = h.bookEvidence(r.Context(), book.ID, reader.matches[book.ID])
			if err != nil {
				h.renderPageError(w, who, http.StatusServiceUnavailable)
				return
			}
			view.Journeys, err = h.journeyTimelines(r.Context(), reader.journeys[book.ID], services)
			if err != nil {
				http.Error(w, "could not load Journey history", http.StatusInternalServerError)
				return
			}
		}
		view.Weave = h.buildWeave(r, who, reader, result, member.Book)
		h.renderWeavePage(w, r, "book", view)
		return
	}
	for _, entry := range entries {
		if entry.ID != result.ID {
			view.Switcher = append(view.Switcher, entry.SeriesInfo)
		}
	}
	for _, item := range adapters.ReadingList(result.Books, reader.keeps) {
		book := reader.book(result.SeriesInfo, item, followed || viaWeave, who.Admin, followed && canQueue, services)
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
	view.Weave = h.buildWeave(r, who, reader, result, adapters.Book{})
	h.renderWeavePage(w, r, "series", view)
}

func (h *Server) seriesAction(w http.ResponseWriter, r *http.Request, who reader, seriesID int, book adapters.CatalogBook, followed bool) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	bookID := book.HardcoverID
	action := r.PostForm.Get("action")
	switch action {
	case "follow", "unfollow":
		if !who.Admin || bookID != 0 {
			http.Error(w, "series management is restricted to administrators", http.StatusForbidden)
			return
		}
		if err := h.series.setFollowed(ctx, seriesID, action == "follow"); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				http.Redirect(w, r, seriesPath(seriesID), http.StatusSeeOther)
				return
			}
			http.Error(w, "could not update followed series", http.StatusInternalServerError)
			return
		}
	case "read", "unread", "want":
		if action == "want" && !who.Admin {
			http.Error(w, "Want this is restricted to administrators", http.StatusForbidden)
			return
		}
		if !followed || bookID == 0 {
			h.renderPageError(w, who, http.StatusNotFound)
			return
		}
		switch action {
		case "read", "unread":
			var err error
			if action == "unread" {
				err = h.series.db.MarkUnread(ctx, who.Username, seriesID, bookID)
			} else {
				err = h.series.db.MarkRead(ctx, who.Username, seriesID, bookID, h.pageNow())
			}
			if err != nil {
				http.Error(w, "could not update reading state", http.StatusInternalServerError)
				return
			}
		case "want":
			format := r.PostForm.Get("format")
			if format != "ebook" && format != "audiobook" {
				http.Error(w, "invalid book format", http.StatusBadRequest)
				return
			}
			if code, err := h.series.want(ctx, seriesID, book, format); err != nil {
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
		poll.LogFailure("render hub page", err)
		http.Error(w, "could not render page", http.StatusInternalServerError)
	}
}

func (h *Server) renderPageError(w http.ResponseWriter, who reader, code int) {
	title, message := "Page unavailable", "Try opening the page again in a moment."
	switch code {
	case http.StatusUnauthorized:
		title, message = "Sign in to continue", "Sign in through Authentik to open Book Hoard."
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
