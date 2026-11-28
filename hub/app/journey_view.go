package app

import (
	"context"
	"strings"
	"time"
)

const (
	DefaultWantedLimit      = 72 * time.Hour
	DefaultDownloadingLimit = 24 * time.Hour
)

type journeyLimits struct {
	wanted, downloading time.Duration
}

func (l journeyLimits) stuck(j journey, now time.Time) bool {
	var limit time.Duration
	switch j.Stage {
	case stageWanted:
		limit = l.wanted
		if limit <= 0 {
			limit = DefaultWantedLimit
		}
	case stageDownloading:
		limit = l.downloading
		if limit <= 0 {
			limit = DefaultDownloadingLimit
		}
	}
	return !j.Hidden && limit > 0 && now.Sub(j.Since) > limit
}

type journeyCard struct {
	Title, Format, Stage, URL string
	Since                     time.Time
}

type attentionItem struct {
	Title, Problem, URL string
	Fix                 bookLink
}

type journeyTimeline struct {
	Format     string
	Current    string
	Steps      []journeyStep
	Unobserved []string
}

func stageLabel(stage, format string) string {
	switch stage {
	case stageWanted:
		return "Wanted"
	case stageDownloading:
		return "Downloading"
	case stageSyncing:
		return "Syncing"
	case stageInbox:
		if strings.EqualFold(format, "ebook") {
			return "Bookdrop"
		}
		return "Audiobook inbox"
	case stageLibrary:
		return "In the library"
	}
	return ""
}

func formatName(format string) string {
	if format == "ebook" {
		return "Ebook"
	}
	return "Audiobook"
}

type followedBook struct {
	SeriesID   int
	Title, URL string
}

func followedBooks(series []cachedSeries) map[int]followedBook {
	books := make(map[int]followedBook)
	for _, entry := range series {
		for _, member := range entry.Books {
			id := member.Book.ID
			if _, exists := books[id]; !exists {
				books[id] = followedBook{entry.ID, member.Book.Title, seriesBookPath(entry.ID, id)}
			}
		}
	}
	return books
}

func acquisitionBookPath(bookKey string) string { return "/books/acquisition/" + bookKey }

func (h *Server) journeyOverview(ctx context.Context, services []dashboardTile) ([]journeyCard, []attentionItem, error) {
	var cards []journeyCard
	var attention []attentionItem
	tiles := make(map[string]service, len(services))
	for _, tile := range services {
		tiles[tile.ID] = tile.service
		switch tile.State {
		case "Unavailable", "Stale", "Unreachable":
			problem := "Book Hoard could not reach this Service."
			if tile.State == "Stale" {
				problem = "This Service has Stale data since " + tile.StaleSince.UTC().Format("2 Jan 2006, 15:04 UTC") + "."
			}
			attention = append(attention, attentionItem{Title: tile.Name, Problem: problem, Fix: serviceFix(tile.service, "")})
		}
	}
	followed, err := h.series.db.followed(ctx)
	if err != nil {
		return cards, attention, err
	}
	books := followedBooks(followed)
	journeys, canonical, err := h.series.bookJourneys(ctx, followed)
	if err != nil {
		return cards, attention, err
	}
	now := h.poller.clock.Now()
	for _, j := range journeys {
		if j.Hidden || j.Stage == stageLibrary {
			continue
		}
		title, path := j.Book.Title, acquisitionBookPath(j.BookKey)
		if book, ok := books[canonical[j.ID]]; ok {
			title, path = book.Title, book.URL
		}
		if strings.TrimSpace(title) == "" {
			title = "Untitled Book"
		}
		format, stage := formatName(j.Format), stageLabel(j.Stage, j.Format)
		cards = append(cards, journeyCard{title, format, stage, path, j.Since})
		problem := ""
		switch {
		case j.Failed:
			problem = "LazyLibrarian’s latest download attempt for the " + strings.ToLower(format) + " failed or was rejected."
		case h.journeyLimits.stuck(j, now) && j.Stage == stageWanted:
			problem = "The " + strings.ToLower(format) + " has been Wanted past the wait limit."
		case h.journeyLimits.stuck(j, now):
			problem = "The " + strings.ToLower(format) + " has been Downloading past the wait limit without a Match in the library."
		}
		if problem != "" {
			attention = append(attention, attentionItem{title, problem, path, serviceFix(tiles[lazyLibrarianID], "/history")})
		}
	}
	issues, err := h.series.db.matchIssues(ctx)
	if err != nil {
		return cards, attention, err
	}
	for _, issue := range issues {
		book, ok := books[issue.BookID]
		tile := tiles[issue.Source]
		if !ok || tile.Name == "" {
			continue
		}
		problem := "A copy in " + tile.Name + " could not be matched to this Book. Check its identifiers and author."
		if issue.Reason == "ambiguous" {
			problem = "Book Hoard found more than one possible Match in " + tile.Name + ". Check the copies’ identifiers."
		}
		attention = append(attention, attentionItem{book.Title, problem, book.URL, serviceFix(tile, "")})
	}
	return cards, attention, nil
}

func serviceFix(tile service, path string) bookLink {
	if tile.Name == "" {
		return bookLink{}
	}
	link := serviceLink(tile, path)
	if link == "" {
		link = "/#service-" + tile.ID
	}
	name := "Open " + tile.Name
	if path == "/history" {
		name = "Open " + tile.Name + " history"
	}
	return bookLink{name, link}
}

func (h *seriesHub) bookJourneys(ctx context.Context, followed []cachedSeries) ([]journey, map[string]int, error) {
	journeys, err := readJourneys(ctx, h.db.db, h.journeySource, "")
	if err != nil || len(journeys) == 0 {
		return journeys, nil, err
	}
	matches, err := h.db.matches(ctx)
	if err != nil {
		return nil, nil, err
	}
	canonical := canonicalJourneys(journeys, indexSeries(followed), matches)
	return journeys, canonical, nil
}

func (s *snapshotDB) journeyTimelines(ctx context.Context, journeys []journey) ([]journeyTimeline, error) {
	var timelines []journeyTimeline
	for _, j := range journeys {
		steps, err := s.journeySteps(ctx, j.ID)
		if err != nil {
			return nil, err
		}
		timeline := journeyTimeline{Format: formatName(j.Format), Current: stageLabel(j.Stage, j.Format), Steps: steps}
		if j.Hidden {
			timeline.Current = "No longer Wanted or Downloading"
		}
		for _, stage := range journeyStages {
			observed := false
			for _, step := range steps {
				if step.Stage == stage {
					observed = true
					break
				}
			}
			if !observed {
				timeline.Unobserved = append(timeline.Unobserved, stageLabel(stage, j.Format))
			}
		}
		timelines = append(timelines, timeline)
	}
	return timelines, nil
}
