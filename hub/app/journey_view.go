package app

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

const (
	DefaultWantedLimit      = 72 * time.Hour
	DefaultDownloadingLimit = 24 * time.Hour
	DefaultBookdropLimit    = time.Hour
)

type journeyLimits struct {
	wanted, downloading, bookdrop time.Duration
}

func (l journeyLimits) bookdropLimit() time.Duration {
	if l.bookdrop > 0 {
		return l.bookdrop
	}
	return DefaultBookdropLimit
}

func (l journeyLimits) stuck(j store.Journey, now time.Time) bool {
	var limit time.Duration
	switch j.Stage {
	case store.StageWanted:
		limit = l.wanted
		if limit <= 0 {
			limit = DefaultWantedLimit
		}
	case store.StageDownloading:
		limit = l.downloading
		if limit <= 0 {
			limit = DefaultDownloadingLimit
		}
	case store.StageBookdrop:
		if j.Format == "ebook" {
			limit = l.bookdropLimit()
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
	Question                             *continueQuestion
}

type journeyTimeline struct {
	Format     string
	Current    string
	Steps      []store.JourneyStep
	Unobserved []string
	Warning    journeyWarning
}

func stageLabel(stage, format string) string {
	switch stage {
	case store.StageWanted:
		return "Wanted"
	case store.StageDownloading:
		return "Downloading"
	case store.StageSyncing:
		return "Syncing"
	case store.StageBookdrop:
		if strings.EqualFold(format, "ebook") {
			return "Bookdrop"
		}
		return "Audiobook inbox"
	case store.StageLibrary:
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

func followedBooks(series []store.CachedSeries) map[int]followedBook {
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

func failureHint(id, name string, failure adapters.Failure) string {
	var credentials, endpoint string
	switch id {
	case absID:
		credentials, endpoint = "ABS_TOKEN", "ABS_URL"
	case grimmoryID, poll.BookdropObserver:
		credentials, endpoint = "GRIMMORY_USERNAME and GRIMMORY_PASSWORD", "GRIMMORY_URL"
	case lazyLibrarianID:
		credentials, endpoint = "LAZYLIBRARIAN_API_KEY", "LAZYLIBRARIAN_URL"
	case bookBridgeID, poll.BridgeObserver:
		endpoint = "BOOKBRIDGE_URL"
	case poll.HardcoverObserver:
		credentials = "HARDCOVER_TOKEN"
	case poll.SyncthingObserver:
		credentials, endpoint = "SYNCTHING_API_KEY", "SYNCTHING_URL"
	}
	switch failure.Code {
	case "bridge_remote_auth_refused":
		refused := "BookBridge refused the hub’s Reader sign-in"
		if failure.Status != 0 {
			refused += fmt.Sprintf(" (%d)", failure.Status)
		}
		return refused + ". Check BookBridge’s trusted proxies and BOOKBRIDGE_REMOTE_AUTH_HEADER."
	case "bridge_web_auth_required":
		return "BookBridge progress requires web login. Enable it in BookBridge."
	case "bridge_configuration":
		return "Set BOOKBRIDGE_URL to read BookBridge progress."
	case "invalid_bridge_readers":
		return "Check BOOKBRIDGE_PROGRESS_READERS for missing or repeated Reader names."
	case "invalid_bridge_remote_auth_header":
		return "Check BOOKBRIDGE_REMOTE_AUTH_HEADER."
	case "bookdrop_configuration":
		return "Set GRIMMORY_URL to observe Bookdrop."
	case "missing_credentials_or_folders":
		return "Check SYNCTHING_API_KEY and SYNCTHING_FOLDERS."
	case "missing_credentials":
		if credentials != "" {
			return "Set " + credentials + "."
		}
	case "invalid_base_url":
		if endpoint != "" {
			return "Check " + endpoint + " for a valid Service address."
		}
	case "timeout":
		return name + " took too long to answer."
	case "connection_error":
		return "Book Hoard could not connect to " + name + "."
	case "invalid_response", "response_too_large":
		return name + " sent a response Book Hoard could not use."
	}
	switch failure.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		message := fmt.Sprintf("%s refused the hub’s sign-in (%d).", name, failure.Status)
		if credentials != "" {
			return message + " Check " + credentials + "."
		}
		return message + " Check the Service’s access settings."
	case http.StatusTooManyRequests:
		return name + " is limiting requests (429). Book Hoard will try again."
	default:
		if failure.Status != 0 {
			return fmt.Sprintf("%s returned HTTP %d. Check the Service.", name, failure.Status)
		}
	}
	return "Book Hoard could not refresh " + name + "."
}

func observerAttention(failures map[string]adapters.Failure, tiles map[string]service) []attentionItem {
	var items []attentionItem
	for _, name := range []string{poll.BookdropObserver, poll.SyncthingObserver, poll.HardcoverObserver, poll.BridgeObserver} {
		if failure, ok := failures[name]; ok {
			item := attentionItem{Title: name, Problem: failureHint(name, name, failure), Category: "Refresh", Class: "stale"}
			switch name {
			case poll.BookdropObserver:
				item.Fix = serviceFix(tiles[grimmoryID], "/bookdrop")
			case poll.BridgeObserver:
				item.Fix = serviceFix(tiles[bookBridgeID], "")
			}
			items = append(items, item)
		}
	}
	return items
}

func (h *Server) journeyOverview(ctx context.Context, services []dashboardTile) ([]journeyCard, []attentionItem, error) {
	var cards []journeyCard
	var attention []attentionItem
	if h.allowAnyPeer {
		attention = append(attention, attentionItem{Title: "Trusted proxies", Category: "Configuration", Class: "stale",
			Problem: "HUB_ALLOW_ANY_PEER=true. Book Hoard accepts sign-in headers from any peer. Disable it and set HUB_TRUSTED_PROXIES to the sign-in proxy’s address."})
	}
	tiles := make(map[string]service, len(services))
	now := h.pageNow()
	for _, tile := range services {
		if tile.ID == ollamaID {
			continue
		}
		tiles[tile.ID] = tile.service
		queue := tile.bookdropQueue
		if queue.Count > 0 && !queue.OldestAt.IsZero() && now.Sub(queue.OldestAt) > h.journeyLimits.bookdropLimit() {
			books := "books"
			if queue.Count == 1 {
				books = "book"
			}
			attention = append(attention, attentionItem{
				Title:    fmt.Sprintf("%d %s waiting in Bookdrop", queue.Count, books),
				Category: "Bookdrop queue", Class: "waiting", Fix: serviceFix(tile.service, "/bookdrop"),
			})
		}
		switch tile.State {
		case "Unavailable", "Stale", "Unreachable":
			item := attentionItem{Title: tile.Name, Category: tile.State, Class: "stale", Fix: serviceFix(tile.service, "")}
			if tile.State == "Stale" {
				item.Since = tile.StaleSince
			}
			if tile.Failure != nil {
				item.Problem = failureHint(tile.ID, tile.Name, *tile.Failure)
			} else if tile.State != "Stale" {
				item.Problem = "Book Hoard could not reach this Service."
			}
			attention = append(attention, item)
		}
	}
	attention = append(attention, observerAttention(h.series.observerHealth.Failures(), tiles)...)
	followed, err := h.series.db.Followed(ctx)
	if err != nil {
		return cards, attention, err
	}
	books := followedBooks(followed)
	journeys, canonical, err := h.series.bookJourneys(ctx, followed)
	if err != nil {
		return cards, attention, err
	}
	for _, j := range journeys {
		if j.Hidden || j.Stage == store.StageLibrary {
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
		j, pending := h.withPendingSince(j, now)
		warning := h.journeyWarning(j, now, tiles[lazyLibrarianID], tiles[grimmoryID], pending)
		steps, err := h.series.db.JourneySteps(ctx, j.ID)
		if err != nil {
			return cards, attention, err
		}
		cards = append(cards, journeyCard{title, format, stage, path, j.Since, journeyRail(j, steps), warning})
		problem := ""
		switch {
		case j.FailedReason != "":
			problem = "The Keeper found no route to the " + strings.ToLower(format) + " within the wait limit and stopped trying."
		case j.Failed:
			problem = "LazyLibrarian’s latest download attempt for the " + strings.ToLower(format) + " failed or was rejected."
		case warning.Label == "Stuck" && j.Stage == store.StageWanted:
			problem = "The " + strings.ToLower(format) + " has been Wanted past the wait limit."
		case warning.Label == "Stuck" && j.Stage == store.StageBookdrop:
			problem = "Waiting in Bookdrop. Open Grimmory to review it."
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
	issues, err := h.series.db.MatchIssues(ctx)
	if err != nil {
		return cards, attention, err
	}
	for _, issue := range issues {
		if issue.Reason == "ambiguous" && issue.Source != lazyLibrarianID {
			continue
		}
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
	unmatched, err := h.unmatchedCopies(ctx, followed, tiles)
	return cards, append(attention, unmatched...), err
}

// unmatchedCopies asks an Admin which Book a library copy is when only its
// author tied it to a Followed series. Candidates sharing title words with
// the copy come first; the order is a hint, never an answer.
func (h *Server) unmatchedCopies(ctx context.Context, followed []store.CachedSeries, tiles map[string]service) ([]attentionItem, error) {
	proposals, err := h.series.db.MatchProposals(ctx)
	if err != nil {
		return nil, err
	}
	byCopy := make(map[copyKey][]store.MatchProposal)
	var keys []copyKey
	for _, proposal := range proposals {
		key := copyKey{proposal.Source, proposal.ItemID}
		if proposal.Provenance != match.AuthorOnly || tiles[key.source].Name == "" {
			continue
		}
		if byCopy[key] == nil {
			keys = append(keys, key)
		}
		byCopy[key] = append(byCopy[key], proposal)
	}
	if len(keys) == 0 {
		return nil, nil
	}
	directory, err := h.series.db.ReadingBooks(ctx)
	if err != nil {
		return nil, err
	}
	titles := titlesByBook(followed, directory)
	var items []attentionItem
	for _, key := range keys {
		candidates := byCopy[key]
		copyTitle := candidates[0].Title
		slices.SortStableFunc(candidates, func(a, b store.MatchProposal) int {
			return cmp.Compare(sharedTitleWords(copyTitle, titles[b.BookID].Title), sharedTitleWords(copyTitle, titles[a.BookID].Title))
		})
		format := "ebook"
		if candidates[0].Audiobook == "owned" {
			format = "audiobook"
		}
		copy := readingCopy{dashboardItem: dashboardItem{Item: adapters.Item{ID: key.id, Title: copyTitle, Kind: formatName(format)}}, Key: key}
		question := questionForCopy(copy, candidates, titles)
		if question == nil {
			continue
		}
		by := ""
		if author := candidates[0].Author; author != "" {
			by = " by " + author
		}
		tile := tiles[key.source]
		items = append(items, attentionItem{Title: copyTitle, Category: "Match", Class: "match", Question: question,
			Problem: "A copy in " + tile.Name + by + " matches no Book by name. Which Book in a Followed series is it?",
			Fix:     serviceFix(tile, "")})
	}
	return items, nil
}

func sharedTitleWords(a, b string) int {
	words := make(map[string]bool)
	for _, word := range strings.Fields(strings.ToLower(a)) {
		if word = strings.Trim(word, ".,:;!?()[]’'\"-"); len(word) > 2 {
			words[word] = true
		}
	}
	shared := 0
	for _, word := range strings.Fields(strings.ToLower(b)) {
		if word = strings.Trim(word, ".,:;!?()[]’'\"-"); words[word] {
			shared++
			delete(words, word)
		}
	}
	return shared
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
	switch path {
	case "/history":
		name = "Open " + tile.Name + " history"
	case "/bookdrop":
		name = "Review in Grimmory"
	}
	return bookLink{name, link}
}

func (h *seriesHub) bookJourneys(ctx context.Context, followed []store.CachedSeries) ([]store.Journey, map[string]int, error) {
	journeys, err := h.db.Journeys(ctx, h.journeySource, "")
	if err != nil || len(journeys) == 0 {
		return journeys, nil, err
	}
	matches, err := h.db.Matches(ctx)
	if err != nil {
		return nil, nil, err
	}
	canonical := canonicalJourneys(journeys, indexSeries(followed), matches)
	return journeys, canonical, nil
}

func (h *Server) journeyTimelines(ctx context.Context, journeys []store.Journey, services []service) ([]journeyTimeline, error) {
	var lazy, grimmory service
	for _, tile := range services {
		if tile.ID == lazyLibrarianID {
			lazy = tile
		}
		if tile.ID == grimmoryID {
			grimmory = tile
		}
	}
	now := h.pageNow()
	var timelines []journeyTimeline
	for _, j := range journeys {
		steps, err := h.series.db.JourneySteps(ctx, j.ID)
		if err != nil {
			return nil, err
		}
		j, pending := h.withPendingSince(j, now)
		if pending && len(steps) > 0 && steps[len(steps)-1].Stage == store.StageBookdrop {
			steps[len(steps)-1].At = j.Since
		}
		timeline := journeyTimeline{Format: formatName(j.Format), Current: stageLabel(j.Stage, j.Format), Steps: steps,
			Warning: h.journeyWarning(j, now, lazy, grimmory, pending)}
		if j.Hidden {
			timeline.Current = "Last observed stage was " + timeline.Current
		}
		for _, stage := range []string{store.StageSyncing, store.StageBookdrop} {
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

func (h *Server) withPendingSince(j store.Journey, now time.Time) (store.Journey, bool) {
	if j.Hidden || j.Stage != store.StageBookdrop {
		return j, false
	}
	since, pending := h.series.observations.PendingSince(j.ID)
	if pending && !since.IsZero() && !since.After(now) {
		j.Since = since
	}
	return j, pending
}

func (h *Server) journeyWarning(j store.Journey, now time.Time, lazy, grimmory service, pending bool) journeyWarning {
	if j.Hidden || j.Stage == store.StageLibrary {
		return journeyWarning{}
	}
	if j.Stage == store.StageBookdrop {
		if pending && h.journeyLimits.stuck(j, now) {
			return journeyWarning{Label: "Stuck", Class: "waiting", Fix: serviceFix(grimmory, "/bookdrop")}
		}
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

func journeyRail(j store.Journey, steps []store.JourneyStep) []journeyRailStep {
	stages := []string{store.StageWanted, store.StageDownloading, store.StageSyncing, store.StageBookdrop, store.StageLibrary}
	rail := make([]journeyRailStep, 0, len(stages))
	observed := make(map[string]bool, len(steps))
	for _, step := range steps {
		observed[step.Stage] = true
	}
	current := false
	for _, stage := range stages {
		step := journeyRailStep{Label: stageLabel(stage, j.Format), State: "next", Marker: "Next"}
		switch {
		case stage == j.Stage:
			step.State, step.Marker = "current", "Current"
			current = true
		case !current && observed[stage]:
			step.State, step.Marker = "done", "Passed"
		case !current || stage == store.StageSyncing || stage == store.StageBookdrop:
			step.State, step.Marker = "unobserved", "Unobserved"
		}
		rail = append(rail, step)
	}
	return rail
}
