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
	"github.com/jshauns81/library/hub/store"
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
	Evidence            []matchEvidence
	Book                *seriesBookView
	Weave               *weaveMap
	Preview             bool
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
	matches  map[int][]store.BookMatch
	journeys map[int][]store.Journey
	manual   map[int]time.Time
	abs      map[string]adapters.ReadPosition
	bridge   map[int]adapters.ReadPosition
}

func (v *seriesReader) loadJourneys(ctx context.Context, h *seriesHub, series []store.CachedSeries) error {
	journeys, err := h.db.Journeys(ctx, h.journeySource, "")
	if err != nil || len(journeys) == 0 {
		return err
	}
	canonical := canonicalJourneys(journeys, indexSeries(series), v.matches)
	v.journeys = make(map[int][]store.Journey)
	for _, j := range journeys {
		if id := canonical[j.ID]; id != 0 {
			v.journeys[id] = append(v.journeys[id], j)
		}
	}
	return nil
}

func (h *Server) newSeriesReader(ctx context.Context, cfg config, who reader) (seriesReader, error) {
	var value seriesReader
	var err error
	value.matches, err = h.series.db.Matches(ctx)
	if err != nil {
		return value, err
	}
	value.manual, err = h.series.db.ManualReads(ctx, strings.TrimSpace(who.Username))
	if err != nil {
		return value, err
	}
	if data, ok := h.snapshot(absID, who); ok && who.Username != "" {
		if reader := matchReader(data.Data.Readers, who, cfg.IdentityMappings[absID]); reader != nil {
			value.abs = reader.SeriesProgress
		}
	}
	h.series.bridgeMutex.RLock()
	value.bridge = h.series.positions[strings.ToLower(strings.TrimSpace(who.Username))]
	h.series.bridgeMutex.RUnlock()
	return value, nil
}

func (v seriesReader) position(bookID int) adapters.ReadPosition {
	position := v.bridge[bookID]
	for _, item := range v.matches[bookID] {
		if item.Source == absID {
			position = combinedPosition(position, v.abs[item.ItemID])
		}
	}
	if at, manual := v.manual[bookID]; manual {
		position = combinedPosition(position, adapters.ReadPosition{Finished: true, At: at})
	}
	return position
}

// keeps holds a Book in the reading list even when the Series has it another
// way: the Reader has a copy of it, wants it or has started it.
func (v seriesReader) keeps(member adapters.SeriesBook) bool {
	id := member.Book.ID
	if position := v.position(id); position.Finished || position.Fraction > 0 {
		return true
	}
	for _, format := range []string{"ebook", "audiobook"} {
		if state := journeyAvailability(v.matches[id], v.journeys[id], format); state == "owned" || state == "transit" || state == "wanted" {
			return true
		}
	}
	return false
}

func (v seriesReader) reading(bookID int) (string, string, int) {
	position := v.position(bookID)
	if position.Finished {
		return "Read", "read", 0
	}
	fraction := position.Fraction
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
	_, result.ManualRead = v.manual[id]
	ebook := journeyAvailability(v.matches[id], v.journeys[id], "ebook")
	audio := journeyAvailability(v.matches[id], v.journeys[id], "audiobook")
	result.Ebook = visibleFormatBadge("Ebook", ebook, admin)
	result.Audio = visibleFormatBadge("Audiobook", audio, admin)
	if canQueue && store.WantedItem(v.matches[id]) != "" {
		result.QueueEbook, result.QueueAudio = ebook == "missing", audio == "missing"
	}
	result.Links = owningLinks(v.matches[id], services)
	return result
}

func owningLinks(matches []store.BookMatch, services []service) []bookLink {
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

func (h *Server) homeSeries(r *http.Request, cfg config, who reader) ([]nextSeries, map[string]string, error) {
	if h.series == nil || strings.TrimSpace(who.Username) == "" {
		return nil, nil, nil
	}
	ctx := r.Context()
	followed, err := h.series.db.Followed(ctx)
	if err != nil || len(followed) == 0 {
		return nil, nil, err
	}
	reader, err := h.newSeriesReader(ctx, cfg, who)
	if err != nil {
		return nil, nil, err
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
				book := reader.book(entry.SeriesInfo, member, true, false, false, nil)
				card.Book = &book
			}
		}
		result = append(result, card)
	}
	slices.SortStableFunc(result, func(a, b nextSeries) int {
		return cmp.Compare(a.rank(), b.rank())
	})
	return result, links, nil
}

func continueWithSeriesLinks(sections []continueSection, links map[string]string) []continueSection {
	if len(links) == 0 {
		return sections
	}
	sections = slices.Clone(sections)
	for s := range sections {
		sections[s].Items = slices.Clone(sections[s].Items)
		for i := range sections[s].Items {
			item := &sections[s].Items[i]
			if path := links[sections[s].ID+"\x00"+item.ID]; path != "" {
				item.BookURL = path
				series, _, _ := strings.Cut(path, "/books/")
				item.TimelineURL = series + "#book-" + strings.TrimPrefix(path, series+"/books/")
			}
		}
	}
	return sections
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
