package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/store"
)

func matchActionPath(key copyKey, bookID int) string {
	return "/matches/" + key.source + "/" + url.PathEscape(key.id) + "/" + strconv.Itoa(bookID)
}

type matchEvidence struct {
	Service, Label, Provenance, Reader, UndoURL, UndoAction string
	Answer                                                  *store.MatchAnswer
}

func matchReason(provenance string) string {
	switch provenance {
	case match.Confirmed:
		return "Confirmed Match"
	case match.ModelAccepted:
		return "Proposed by model, accepted automatically"
	case match.Hardcover:
		return "Hardcover ID"
	case match.Edition:
		return "ISBN or ASIN"
	case match.TitleAuthor:
		return "Title and author"
	case match.NormalizedTitleAuthor:
		return "Normalised title and author"
	case match.AuthorOnly:
		return "Author only"
	case match.Ambiguous:
		return "Several candidates"
	case match.Conflict:
		return "Conflicting identifiers"
	default:
		return "Match evidence"
	}
}

func matchService(source string) string {
	switch source {
	case absID:
		return "Audiobookshelf"
	case grimmoryID:
		return "Grimmory"
	case lazyLibrarianID:
		return "LazyLibrarian"
	}
	return "Service"
}

func (h *Server) bookEvidence(ctx context.Context, id int, matched []store.BookMatch) ([]matchEvidence, error) {
	if id == 0 {
		return nil, nil
	}
	answers, err := h.series.db.MatchAnswers(ctx, "", id)
	if err != nil {
		return nil, err
	}
	var evidence []matchEvidence
	for _, copy := range matched {
		if copy.Provenance == match.Confirmed {
			continue
		}
		entry := matchEvidence{Service: matchService(copy.Source), Label: matchReason(copy.Provenance)}
		if copy.Provenance == match.ModelAccepted {
			entry.UndoAction = "undo-model"
			entry.UndoURL = matchActionPath(copyKey{copy.Source, copy.ItemID}, id) + "?confirm=" + entry.UndoAction
		}
		evidence = append(evidence, entry)
	}
	for i := range answers {
		answer := &answers[i]
		label, action := "Rejected pairing", "undo-rejection"
		if answer.Confirmed {
			label, action = "Confirmed Match", "undo-confirmation"
		}
		path := matchActionPath(copyKey{answer.Source, answer.ItemID}, id)
		evidence = append(evidence, matchEvidence{Service: matchService(answer.Source), Label: label,
			Provenance: matchReason(answer.Provenance), Reader: answer.Reader, Answer: answer, UndoURL: path + "?confirm=" + action, UndoAction: action})
	}
	return evidence, nil
}

func (h *Server) mayAnswer(cfg config, who reader, key copyKey) bool {
	if who.Admin {
		if snapshot, ok := h.snapshot(key.source, who); ok {
			for _, owner := range snapshot.Data.Readers {
				for _, item := range owner.Items {
					if item.ID == key.id {
						return true
					}
				}
			}
		}
		h.series.bridgeMutex.RLock()
		defer h.series.bridgeMutex.RUnlock()
		for _, positions := range h.series.bridgeCopies {
			for id, position := range positions {
				if !position.Finished && bridgeCopy(id) == key {
					return true
				}
			}
		}
		return false
	}
	for _, copy := range h.personalCopies(cfg, who, visibleServices(cfg.Services, who)) {
		if copy.Key == key {
			return true
		}
	}
	return false
}

func (h *Server) serveMatchAction(w http.ResponseWriter, r *http.Request, who reader) {
	parts := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/matches/"), "/")
	if h.series == nil || len(parts) != 3 || (parts[0] != absID && parts[0] != grimmoryID) {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	id, itemErr := url.PathUnescape(parts[1])
	bookID, bookErr := strconv.Atoi(parts[2])
	key := copyKey{parts[0], id}
	path := matchActionPath(key, bookID)
	if itemErr != nil || bookErr != nil || id == "" || bookID < 1 || path != r.URL.EscapedPath() {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}

	action := r.URL.Query().Get("confirm")
	if r.Method == http.MethodPost {
		action = r.PostForm.Get("action")
	}
	ctx := r.Context()
	titles, err := h.bookTitles(ctx)
	if err != nil {
		h.renderPageError(w, who, http.StatusServiceUnavailable)
		return
	}
	title := titles[bookID]
	confirmation := bookConfirmation{Action: action, URL: path, Cancel: "/", CSRF: h.csrfToken(who)}
	if r.Method == http.MethodPost {
		h.series.matchMutex.Lock()
		defer h.series.matchMutex.Unlock()
	}
	switch action {
	case "match-yes", "match-no":
		cfg, err := loadConfig(h.configPath)
		if err != nil {
			h.renderPageError(w, who, http.StatusServiceUnavailable)
			return
		}
		proposals, err := h.series.db.MatchProposals(ctx)
		if err != nil {
			h.renderPageError(w, who, http.StatusServiceUnavailable)
			return
		}
		var proposal *store.MatchProposal
		for i := range proposals {
			if candidate := &proposals[i]; candidate.Source == key.source && candidate.ItemID == key.id && candidate.BookID == bookID {
				proposal = candidate
				break
			}
		}
		// Needs attention asks Admins about copies nobody is reading.
		adminQuestion := who.Admin && proposal != nil && proposal.Provenance == match.AuthorOnly
		if title.Title == "" || !adminQuestion && !h.mayAnswer(cfg, who, key) {
			h.renderPageError(w, who, http.StatusNotFound)
			return
		}
		if r.Method == http.MethodPost {
			err = h.series.db.AnswerMatch(ctx, key.source, key.id, bookID, who.Username, action == "match-yes", h.pageNow())
			h.finishMatchAction(w, r, who, err, confirmation.Cancel)
			return
		}
		if proposal != nil {
			confirmation.Label, confirmation.Heading, confirmation.Description = matchConfirmation(action, proposal.Title, title.Title)
		}
	case "undo-model":
		if !who.Admin || title.URL == "" {
			h.renderPageError(w, who, http.StatusNotFound)
			return
		}
		confirmation.Cancel = title.URL
		if r.Method == http.MethodPost {
			err := h.series.db.UndoModelMatch(ctx, key.source, key.id, bookID, h.pageNow())
			h.finishMatchAction(w, r, who, err, confirmation.Cancel)
			return
		}
		matches, err := h.series.db.Matches(ctx)
		if err != nil {
			h.renderPageError(w, who, http.StatusServiceUnavailable)
			return
		}
		for _, matched := range matches[bookID] {
			if matched.Source == key.source && matched.ItemID == key.id && matched.Provenance == match.ModelAccepted {
				confirmation.Label, confirmation.Heading, confirmation.Description = matchConfirmation(action, "", title.Title)
				break
			}
		}
	case "undo-confirmation", "undo-rejection":
		if !who.Admin {
			h.renderPageError(w, who, http.StatusNotFound)
			return
		}
		if title.URL != "" {
			confirmation.Cancel = title.URL
		}
		confirmed := action == "undo-confirmation"
		if r.Method == http.MethodPost {
			err := h.series.db.UndoMatch(ctx, key.source, key.id, bookID, confirmed, h.pageNow())
			h.finishMatchAction(w, r, who, err, confirmation.Cancel)
			return
		}
		answers, err := h.series.db.MatchAnswers(ctx, key.source, bookID)
		if err != nil {
			h.renderPageError(w, who, http.StatusServiceUnavailable)
			return
		}
		for _, answer := range answers {
			if answer.ItemID == key.id && answer.Confirmed == confirmed {
				if title.Title == "" {
					title.Title = answer.CopyTitle
				}
				if title.Title == "" {
					title.Title = "Book " + strconv.Itoa(bookID)
				}
				confirmation.Label, confirmation.Heading, confirmation.Description = matchConfirmation(action, "", title.Title)
				break
			}
		}
	}
	if confirmation.Heading == "" {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	renderTemplate(w, http.StatusOK, "book-confirm", seriesPage{
		pageIdentity: pageIdentity{Title: title.Title, Name: who.Name, Version: h.version}, Confirm: &confirmation,
	})
}

func matchConfirmation(action, copy, book string) (label, heading, description string) {
	switch action {
	case "match-yes":
		return "Yes", "Confirm this Match?", "Match “" + copy + "” to “" + book + "” in Book Hoard."
	case "match-no":
		return "No", "Reject this pairing?", "Stop proposing “" + copy + "” for “" + book + "”."
	case "undo-model":
		return "Undo", "Undo this automatic Match?", "Re-evaluate the Match for “" + book + "”."
	case "undo-confirmation":
		return "Undo", "Undo this Confirmed Match?", "Re-evaluate the Match for “" + book + "”."
	default:
		return "Undo", "Undo this Rejected pairing?", "Re-evaluate the Match for “" + book + "”."
	}
}

func (h *Server) finishMatchAction(w http.ResponseWriter, r *http.Request, who reader, err error, redirect string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		h.renderPageError(w, who, http.StatusNotFound)
	case err != nil:
		h.renderPageError(w, who, http.StatusServiceUnavailable)
	default:
		h.series.signal()
		http.Redirect(w, r, redirect, http.StatusSeeOther)
	}
}

func (h *Server) serveCatalogBook(w http.ResponseWriter, r *http.Request, who reader) {
	id, err := strconv.Atoi(strings.TrimPrefix(r.URL.EscapedPath(), "/books/catalog/"))
	if err != nil || id <= 0 || catalogBookPath(id) != r.URL.EscapedPath() || r.Method != http.MethodGet || h.series == nil {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	ctx := r.Context()
	member, err := h.series.db.ReadingBook(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		h.renderPageError(w, who, http.StatusNotFound)
		return
	}
	cfg, cfgErr := loadConfig(h.configPath)
	reader, stateErr := h.newSeriesReader(ctx, cfg, who)
	if errors.Join(err, cfgErr, stateErr) != nil {
		h.renderPageError(w, who, http.StatusServiceUnavailable)
		return
	}
	book := reader.book(adapters.SeriesInfo{}, adapters.SeriesBook{Book: member}, true, who.Admin, false, visibleServices(cfg.Services, who))
	book.URL = catalogBookPath(id)
	view := seriesPage{Now: h.pageNow(), pageIdentity: pageIdentity{Title: book.Title, Name: who.Name, Version: h.version},
		Book: &book, Admin: who.Admin, CSRF: h.csrfToken(who)}
	if who.Admin {
		view.Evidence, err = h.bookEvidence(ctx, id, reader.matches[id])
		if err != nil {
			h.renderPageError(w, who, http.StatusServiceUnavailable)
			return
		}
	}
	view.Weave = h.buildWeave(r, who, reader, store.CachedSeries{}, member)
	h.renderWeavePage(w, r, "book", view)
}
