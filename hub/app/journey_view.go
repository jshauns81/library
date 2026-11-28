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

type journeyWarning struct {
	Label, Class string
	Fix          bookLink
}

type journeyRailStep struct {
	Label, State, Marker string
}

type journeyCard struct {
	Title, Format, Stage, URL string
	Since                     time.Time
	Rail                      []journeyRailStep
	Warning                   journeyWarning
}

type attentionItem struct {
	Title, Problem, URL, Category, Class string
	Since                                *time.Time
	Fix                                  bookLink
}

type journeyTimeline struct {
	Format     string
	Current    string
	Steps      []journeyStep
	Unobserved []string
	Warning    journeyWarning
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
			item := attentionItem{Title: tile.Name, Category: tile.State, Class: "stale", Fix: serviceFix(tile.service, "")}
			if tile.State == "Stale" {
				item.Since = tile.StaleSince
			} else {
				item.Problem = "Book Hoard could not reach this Service."
			}
			attention = append(attention, item)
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
		warning := h.journeyWarning(j, now, tiles[lazyLibrarianID])
		cards = append(cards, journeyCard{title, format, stage, path, j.Since, journeyRail(j), warning})
		problem := ""
		switch {
		case j.Failed:
			problem = "LazyLibrarian’s latest download attempt for the " + strings.ToLower(format) + " failed or was rejected."
		case warning.Label == "Stuck" && j.Stage == stageWanted:
			problem = "The " + strings.ToLower(format) + " has been Wanted past the wait limit."
		case warning.Label == "Stuck":
			problem = "The " + strings.ToLower(format) + " has been Downloading past the wait limit without a Match in the library."
		}
		if problem != "" {
			category := warning.Label
			if category == "Stuck" {
				category = "Wait limit"
			}
			attention = append(attention, attentionItem{Title: title, Problem: problem, URL: path,
				Category: category, Class: warning.Class, Fix: warning.Fix})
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
		attention = append(attention, attentionItem{Title: book.Title, Problem: problem, URL: book.URL, Category: "Match", Class: "match", Fix: serviceFix(tile, "")})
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

func (h *Server) journeyTimelines(ctx context.Context, journeys []journey, services []service) ([]journeyTimeline, error) {
	var lazy service
	for _, tile := range services {
		if tile.ID == lazyLibrarianID {
			lazy = tile
			break
		}
	}
	now := h.poller.clock.Now()
	var timelines []journeyTimeline
	for _, j := range journeys {
		steps, err := h.series.db.journeySteps(ctx, j.ID)
		if err != nil {
			return nil, err
		}
		timeline := journeyTimeline{Format: formatName(j.Format), Current: stageLabel(j.Stage, j.Format), Steps: steps, Warning: h.journeyWarning(j, now, lazy)}
		if j.Hidden {
			timeline.Current = "No longer Wanted or Downloading"
		}
		for _, stage := range []string{stageSyncing, stageInbox} {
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

func (h *Server) journeyWarning(j journey, now time.Time, lazy service) journeyWarning {
	if j.Hidden || j.Stage == stageLibrary {
		return journeyWarning{}
	}
	var warning journeyWarning
	switch {
	case j.Failed:
		warning.Label, warning.Class = "Failed", "failed"
	case h.journeyLimits.stuck(j, now):
		warning.Label, warning.Class = "Stuck", "waiting"
	default:
		return warning
	}
	warning.Fix = serviceFix(lazy, "/history")
	if warning.Fix.URL != "" {
		warning.Fix.Name = "Fix in LazyLibrarian"
	}
	return warning
}

func journeyRail(j journey) []journeyRailStep {
	rail := make([]journeyRailStep, 0, 4)
	current := false
	for _, stage := range []string{stageWanted, stageDownloading, stageSyncing, stageLibrary} {
		step := journeyRailStep{Label: stageLabel(stage, j.Format), State: "next", Marker: "Next"}
		switch {
		case stage == j.Stage:
			step.State, step.Marker = "current", "Current"
			current = true
		case stage == stageSyncing:
			step.State, step.Marker = "unobserved", "Unobserved"
		case !current:
			step.State, step.Marker = "done", "Passed"
		}
		rail = append(rail, step)
	}
	return rail
}
