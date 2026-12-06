package app

import (
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"

	"github.com/jshauns81/library/hub/store"
)

func (h *Server) serveAcquisitionBook(w http.ResponseWriter, r *http.Request, who reader) {
	if h.series == nil || !who.Admin || strings.TrimSpace(who.Username) == "" || r.Method != http.MethodGet {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	key := strings.TrimPrefix(r.URL.EscapedPath(), "/books/acquisition/")
	if decoded, err := hex.DecodeString(key); err != nil || len(decoded) != 32 {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}

	ctx := r.Context()
	journeys, err := h.series.db.Journeys(ctx, h.series.journeySource, key)
	if err != nil {
		http.Error(w, "could not load Book", http.StatusInternalServerError)
		return
	}
	if len(journeys) == 0 {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	cfg, err := loadConfig(h.configPath)
	if err != nil {
		http.Error(w, "could not load Services", http.StatusInternalServerError)
		return
	}
	reader, err := h.newSeriesReader(ctx, cfg, who)
	if err != nil {
		http.Error(w, "could not load reading state", http.StatusInternalServerError)
		return
	}
	links, err := h.series.db.JourneyLinks(ctx, h.series.journeySource, key)
	if err != nil {
		http.Error(w, "could not load Matches", http.StatusInternalServerError)
		return
	}
	services := visibleServices(cfg.Services, who)
	timelines, err := h.journeyTimelines(ctx, journeys, services)
	if err != nil {
		http.Error(w, "could not load Journey history", http.StatusInternalServerError)
		return
	}

	catalog := journeys[0].Book
	id := journeyHardcoverID(journeys, store.HardcoverByWantedItem(reader.matches))
	links = append(links, reader.matches[id]...)
	reader.matches[id] = links
	book := seriesBookView{ID: id, Title: catalog.Title, Author: strings.Join(catalog.Authors, ", "),
		Kind: "Book", Links: owningLinks(links, services)}
	if strings.TrimSpace(book.Title) == "" {
		book.Title = "Untitled Book"
	}
	book.State, book.StateClass, book.Percent = reader.reading(id)
	book.Ebook = badge("Ebook", journeyAvailability(links, journeys, "ebook"))
	book.Audio = badge("Audiobook", journeyAvailability(links, journeys, "audiobook"))
	evidence, err := h.bookEvidence(ctx, id, reader.matches[id])
	if err != nil {
		h.renderPageError(w, who, http.StatusServiceUnavailable)
		return
	}
	view := seriesPage{Now: h.pageNow(), pageIdentity: pageIdentity{Title: book.Title, Name: who.Name, Version: h.version},
		Book: &book, Admin: true, Journeys: timelines, Evidence: evidence, CSRF: h.csrfToken(who)}
	if id > 0 {
		if member, err := h.series.db.ReadingBook(ctx, id); err == nil {
			view.Weave = h.buildWeave(r, who, reader, store.CachedSeries{}, member)
		} else if entries, err := h.series.db.Followed(ctx); err == nil {
			for _, entry := range entries {
				if members := weaveWindow(entry.Books, id, 1); len(members) > 0 {
					view.Weave = h.buildWeave(r, who, reader, entry, members[0].Book)
					break
				}
			}
		}
	}
	h.renderWeavePage(w, r, "book", view)
}

func journeyAvailability(matches []store.BookMatch, journeys []store.Journey, format string) string {
	value := store.Availability(matches, format)
	if value == "owned" {
		return value
	}
	wanted := false
	for _, j := range journeys {
		if j.Format != format || j.Hidden {
			continue
		}
		switch j.Stage {
		case store.StageDownloading, store.StageSyncing, store.StageBookdrop:
			return "transit"
		case store.StageWanted:
			wanted = true
		}
	}
	if wanted {
		return "wanted"
	}
	return value
}

func readingBookPath(source, id string) string {
	return "/books/reading/" + source + "/" + url.PathEscape(id)
}

func (h *Server) serveReadingBook(w http.ResponseWriter, r *http.Request, who reader) {
	if r.Method != http.MethodGet || strings.TrimSpace(who.Username) == "" {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	source, rawID, ok := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/books/reading/"), "/")
	id, err := url.PathUnescape(rawID)
	if !ok || err != nil || id == "" || (source != absID && source != grimmoryID) ||
		readingBookPath(source, id) != r.URL.EscapedPath() {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	cfg, err := loadConfig(h.configPath)
	if err != nil {
		http.Error(w, "could not load Services", http.StatusInternalServerError)
		return
	}
	for _, item := range h.personalCopies(cfg, who, visibleServices(cfg.Services, who)) {
		if item.Key != (copyKey{source, id}) || item.Title == "" {
			continue
		}
		book := seriesBookView{Title: item.Title, Author: item.Author, Kind: "Book"}
		if item.URL != "" {
			book.Links = []bookLink{{Name: item.Service, URL: item.URL}}
		}
		if item.Percent > 0 {
			book.State, book.StateClass, book.Percent = "In progress", "progress", item.Percent
		}
		renderTemplate(w, http.StatusOK, "book", seriesPage{
			Now: h.pageNow(), pageIdentity: pageIdentity{Title: book.Title, Name: who.Name, Version: h.version}, Book: &book,
		})
		return
	}
	services := visibleServices(cfg.Services, who)
	for _, section := range h.homeRecents(cfg, h.continueSections(cfg, who, services), who, services, nil).Recent {
		if section.BookURL == readingBookPath(source, id) {
			book := seriesBookView{Title: section.Title, Author: section.Author, Kind: "Book"}
			if section.URL != "" {
				book.Links = []bookLink{{Name: section.Service, URL: section.URL}}
			}
			renderTemplate(w, http.StatusOK, "book", seriesPage{
				Now: h.pageNow(), pageIdentity: pageIdentity{Title: book.Title, Name: who.Name, Version: h.version}, Book: &book,
			})
			return
		}
	}
	h.renderPageError(w, who, http.StatusNotFound)
}
