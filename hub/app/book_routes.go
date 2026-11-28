package app

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
)

func (h *Server) followedBookJourneys(ctx context.Context, bookID int) ([]journey, error) {
	followed, err := h.series.db.followed(ctx)
	if err != nil {
		return nil, err
	}
	journeys, canonical, err := h.series.bookJourneys(ctx, followed)
	if err != nil {
		return nil, err
	}
	var selected []journey
	for _, j := range journeys {
		if canonical[j.ID] == bookID {
			selected = append(selected, j)
		}
	}
	return selected, nil
}

func (h *Server) serveAcquisitionBook(w http.ResponseWriter, r *http.Request, who visitor) {
	if h.series == nil || !who.Admin || strings.TrimSpace(who.Username) == "" || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	key := strings.TrimPrefix(r.URL.EscapedPath(), "/books/acquisition/")
	if decoded, err := hex.DecodeString(key); err != nil || len(decoded) != 32 {
		http.NotFound(w, r)
		return
	}

	ctx := r.Context()
	journeys, err := readJourneys(ctx, h.series.db.db, h.series.journeySource, key)
	if err != nil {
		http.Error(w, "could not load Book", http.StatusInternalServerError)
		return
	}
	if len(journeys) == 0 {
		http.NotFound(w, r)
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
	links, err := h.series.db.journeyLinks(ctx, key)
	if err != nil {
		http.Error(w, "could not load Matches", http.StatusInternalServerError)
		return
	}
	timelines, err := h.series.db.journeyTimelines(ctx, journeys)
	if err != nil {
		http.Error(w, "could not load Journey history", http.StatusInternalServerError)
		return
	}

	catalog := journeys[0].Book
	id := catalog.HardcoverID
	reader.matches[id] = links
	book := seriesBookView{ID: id, Title: catalog.Title, Author: strings.Join(catalog.Authors, ", "),
		Kind: "Book", Links: owningLinks(links, visibleServices(cfg.Services, who))}
	if strings.TrimSpace(book.Title) == "" {
		book.Title = "Untitled Book"
	}
	book.State, book.StateClass, book.Percent = reader.reading(id)
	book.Ebook = badge("Ebook", journeyAvailability(links, journeys, "ebook"))
	book.Audio = badge("Audiobook", journeyAvailability(links, journeys, "audiobook"))
	renderTemplate(w, http.StatusOK, "book", seriesPage{pageIdentity: pageIdentity{Title: book.Title, Name: who.Name},
		Book: &book, Admin: true, Journeys: timelines})
}

func journeyAvailability(matches []bookMatch, journeys []journey, format string) string {
	value := availability(matches, format)
	if value == "owned" {
		return value
	}
	for _, j := range journeys {
		if j.Format != format || j.Hidden {
			continue
		}
		switch j.Stage {
		case stageDownloading:
			return "transit"
		case stageWanted:
			value = "wanted"
		}
	}
	return value
}

func readingBookPath(source, id string) string {
	return "/books/reading/" + source + "/" + url.PathEscape(id)
}

func (h *Server) serveReadingBook(w http.ResponseWriter, r *http.Request, who visitor) {
	if r.Method != http.MethodGet || strings.TrimSpace(who.Username) == "" {
		http.NotFound(w, r)
		return
	}
	source, rawID, ok := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/books/reading/"), "/")
	id, err := url.PathUnescape(rawID)
	if !ok || err != nil || id == "" || (source != absID && source != grimmoryID) ||
		readingBookPath(source, id) != r.URL.EscapedPath() {
		http.NotFound(w, r)
		return
	}
	cfg, err := loadConfig(h.configPath)
	if err != nil {
		http.Error(w, "could not load Services", http.StatusInternalServerError)
		return
	}
	for _, section := range h.continueSections(cfg, who, visibleServices(cfg.Services, who)) {
		if section.ID != source {
			continue
		}
		for _, item := range section.Items {
			if item.ID != id {
				continue
			}
			book := seriesBookView{Title: item.Title, Author: item.Author, Kind: "Book"}
			if item.URL != "" {
				book.Links = []bookLink{{Name: section.Name, URL: item.URL}}
			}
			if item.Percent > 0 {
				book.State, book.StateClass, book.Percent = "In progress", "progress", item.Percent
			}
			renderTemplate(w, http.StatusOK, "book", seriesPage{
				pageIdentity: pageIdentity{Title: book.Title, Name: who.Name}, Book: &book,
			})
			return
		}
	}
	http.NotFound(w, r)
}
