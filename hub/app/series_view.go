package app

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

type pageIdentity struct {
	Title        string
	Name         string
	Version      string
	CacheSeconds int
}

type seriesPage struct {
	pageIdentity
	Now                 time.Time
	ID, Total, Read     int
	Admin               bool
	Journeys            []journeyTimeline
	Description, Author string
	Followed, CanFollow bool
	CSRF                string
	Books               []seriesBookView
	NovelsOnly          bool
	NextUnread          *seriesBookView
	Switcher            []adapters.SeriesInfo
	Confirm             *bookConfirmation
	Book                *seriesBookView
}

type seriesBookView struct {
	ID, Year                                           int
	Title, Position, Kind, Author, URL                 string
	Omnibus, Short, QueueEbook, QueueAudio, ManualRead bool
	Ebook, Audio                                       formatBadge
	State, StateClass                                  string
	Percent                                            int
	Links                                              []bookLink
}

type bookLink struct {
	Name string
	URL  string
}

type formatBadge struct {
	Format, Value, Label string
}

type nextSeries struct {
	ID          int
	Name        string
	Book        *seriesBookView
	Total, Read int
	HasProgress bool
}

type seriesReader struct {
	matches  map[int][]bookMatch
	journeys map[int][]journey
	manual   map[int]bool
	abs      map[string]adapters.ReadPosition
	bridge   map[int]adapters.ReadPosition
}

func (v *seriesReader) loadJourneys(ctx context.Context, h *seriesHub, series []cachedSeries) error {
	journeys, err := readJourneys(ctx, h.db.db, h.journeySource, "")
	if err != nil || len(journeys) == 0 {
		return err
	}
	canonical := canonicalJourneys(journeys, indexSeries(series), v.matches)
	v.journeys = make(map[int][]journey)
	for _, j := range journeys {
		if id := canonical[j.ID]; id != 0 {
			v.journeys[id] = append(v.journeys[id], j)
		}
	}
	return nil
}

func (h *Server) newSeriesReader(ctx context.Context, cfg config, who visitor) (seriesReader, error) {
	var value seriesReader
	var err error
	value.matches, err = h.series.db.matches(ctx)
	if err != nil {
		return value, err
	}
	value.manual, err = h.series.db.manualReads(ctx, strings.TrimSpace(who.Username))
	if err != nil {
		return value, err
	}
	if data, ok := h.snapshot(absID, who); ok && who.Username != "" {
		if reader := matchReader(data.data.Readers, who, cfg.IdentityMappings[absID]); reader != nil {
			value.abs = reader.SeriesProgress
		}
	}
	h.series.bridgeMutex.RLock()
	value.bridge = h.series.positions[strings.ToLower(strings.TrimSpace(who.Username))]
	h.series.bridgeMutex.RUnlock()
	return value, nil
}

func (v seriesReader) reading(bookID int) (string, string, int) {
	bridge := v.bridge[bookID]
	if v.manual[bookID] || bridge.Finished {
		return "Read", "read", 0
	}
	fraction := bridge.Fraction
	for _, item := range v.matches[bookID] {
		if item.Source == absID {
			position := v.abs[item.ItemID]
			if position.Finished {
				return "Read", "read", 0
			}
			fraction = max(fraction, position.Fraction)
		}
	}
	if fraction > 0 {
		return "In progress", "progress", min(99, max(1, int(fraction*100+0.5)))
	}
	return "Unread", "unread", 0
}

func (v seriesReader) book(series adapters.SeriesInfo, member adapters.SeriesBook, followed, admin, canQueue bool, services []service) seriesBookView {
	id := member.Book.ID
	result := seriesBookView{ID: id, Title: member.Book.Title, Year: member.Book.ReleaseYear,
		Author: strings.Join(memberAuthors(member, series), ", "),
		URL:    seriesBookPath(series.ID, id), Kind: "Novel"}
	if member.Position != nil {
		result.Position = strconv.FormatFloat(*member.Position, 'f', -1, 64)
	}
	switch {
	case member.Compilation:
		result.Kind, result.Omnibus = "Omnibus", true
		if member.Details != "" {
			result.Position = member.Details
		}
	case member.Book.Category == 2:
		result.Kind, result.Short = "Novella", true
	case member.Book.Category == 3:
		result.Kind, result.Short = "Short story", true
	case member.Book.Category != 1:
		result.Kind = "Book"
	}
	if !followed {
		return result
	}
	result.State, result.StateClass, result.Percent = v.reading(id)
	result.ManualRead = v.manual[id]
	ebook := journeyAvailability(v.matches[id], v.journeys[id], "ebook")
	audio := journeyAvailability(v.matches[id], v.journeys[id], "audiobook")
	result.Ebook = visibleFormatBadge("Ebook", ebook, admin)
	result.Audio = visibleFormatBadge("Audiobook", audio, admin)
	if canQueue && queueItem(v.matches[id]) != "" {
		result.QueueEbook, result.QueueAudio = ebook == "missing", audio == "missing"
	}
	result.Links = owningLinks(v.matches[id], services)
	return result
}

func owningLinks(matches []bookMatch, services []service) []bookLink {
	var links []bookLink
	for _, tile := range services {
		if tile.ID != absID && tile.ID != grimmoryID {
			continue
		}
		for _, match := range matches {
			if match.Source == tile.ID && (match.Ebook == "owned" || match.Audiobook == "owned") {
				if link := itemLink(tile, match.ItemID); link != "" {
					links = append(links, bookLink{tile.Name, link})
					break
				}
			}
		}
	}
	return links
}

func visibleFormatBadge(format, value string, admin bool) formatBadge {
	if !admin && value != "owned" {
		return formatBadge{}
	}
	return badge(format, value)
}

func badge(format, value string) formatBadge {
	labels := map[string]string{"owned": "Owned", "wanted": "Wanted", "transit": "On the way", "missing": "Missing"}
	return formatBadge{format, value, labels[value]}
}

func availability(items []bookMatch, format string) string {
	best := "missing"
	for _, item := range items {
		state := item.Ebook
		if format == "audiobook" {
			state = item.Audiobook
		}
		if state == "owned" {
			return "owned"
		}
		if state == "transit" || (state == "wanted" && best == "missing") {
			best = state
		}
	}
	return best
}

func queueItem(items []bookMatch) string {
	ranks := map[string]int{"hardcover_id": 3, "isbn_asin": 2, "title_author": 1}
	best, id := 0, ""
	for _, item := range items {
		if item.Source != lazyLibrarianID {
			continue
		}
		rank := ranks[item.Provenance]
		switch {
		case rank > best:
			best, id = rank, item.ItemID
		case rank == best:
			id = ""
		}
	}
	return id
}

func (h *Server) homeSeries(r *http.Request, cfg config, who visitor, sections []continueSection) ([]nextSeries, error) {
	if h.series == nil || strings.TrimSpace(who.Username) == "" {
		return nil, nil
	}
	ctx := r.Context()
	followed, err := h.series.db.followed(ctx)
	if err != nil || len(followed) == 0 {
		return nil, err
	}
	reader, err := h.newSeriesReader(ctx, cfg, who)
	if err != nil {
		return nil, err
	}
	if who.Admin {
		if err := reader.loadJourneys(ctx, h.series, followed); err != nil {
			return nil, err
		}
	}
	result := make([]nextSeries, 0, len(followed))
	links := make(map[string]string)
	for _, entry := range followed {
		card := nextSeries{ID: entry.ID, Name: entry.Name}
		for _, member := range entry.Books {
			id := member.Book.ID
			for _, match := range reader.matches[id] {
				key := match.Source + "\x00" + match.ItemID
				if links[key] == "" {
					links[key] = seriesBookPath(entry.ID, id)
				}
			}
			if member.Compilation {
				continue
			}
			card.Total++
			state, _, percent := reader.reading(id)
			card.HasProgress = card.HasProgress || percent > 0
			if state == "Read" {
				card.Read++
			} else if card.Book == nil {
				book := reader.book(entry.SeriesInfo, member, true, who.Admin, false, nil)
				card.Book = &book
			}
		}
		result = append(result, card)
	}
	for s := range sections {
		for i := range sections[s].Items {
			item := &sections[s].Items[i]
			if path := links[sections[s].ID+"\x00"+item.ID]; path != "" {
				item.BookURL = path
				series, _, _ := strings.Cut(path, "/books/")
				item.TimelineURL = series + "#book-" + strings.TrimPrefix(path, series+"/books/")
			}
		}
	}
	slices.SortStableFunc(result, func(a, b nextSeries) int {
		return cmp.Compare(a.rank(), b.rank())
	})
	return result, nil
}

func (s nextSeries) rank() int {
	switch {
	case s.Book != nil && (s.Read > 0 || s.HasProgress):
		return 0
	case s.Book != nil:
		return 1
	default:
		return 2
	}
}

func (s nextSeries) Complete() bool { return s.Total > 0 && s.Book == nil }

func collapseCompleted(entries []nextSeries) bool {
	return len(entries) > 6 && slices.ContainsFunc(entries, nextSeries.Complete)
}

func novelsURL(path string, novels bool) string {
	if novels {
		return path + "?novels=1"
	}
	return path
}

func seriesPath(id int) string { return "/series/" + strconv.Itoa(id) }

func seriesBookPath(seriesID, bookID int) string {
	return seriesPath(seriesID) + "/books/" + strconv.Itoa(bookID)
}
