package app

import (
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
)

type freshness struct {
	UpdatedAt  *time.Time        `json:"updated_at"`
	StaleSince *time.Time        `json:"stale_since,omitempty"`
	Failure    *adapters.Failure `json:"error,omitempty"`
}

func snapshotFreshness(s poll.Snapshot) freshness {
	return freshness{timeOrNil(s.UpdatedAt), timeOrNil(s.StaleSince), s.Failure}
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

type dashboardItem struct {
	adapters.Item
	URL         string `json:"url,omitempty"`
	BookURL     string `json:"-"`
	Service     string `json:"-"`
	TimelineURL string `json:"-"`
	Percent     int    `json:"-"`
}

type continueSection struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Mode  string          `json:"mode"`
	Items []dashboardItem `json:"items"`
	freshness
}

type dashboardTile struct {
	service `json:"-"`
	ID      string           `json:"id"`
	Counts  []adapters.Count `json:"counts,omitempty"`
	Probe   *poll.Status     `json:"health,omitempty"`
	Badge   string           `json:"badge"`
	State   string           `json:"state,omitempty"`
	freshness
	bookdropQueue poll.BookdropQueue
}

func (h *Server) continueSections(cfg config, who reader, services []service) []continueSection {
	sections := make([]continueSection, 0, 2)
	for _, tile := range services {
		if tile.ID != absID && tile.ID != grimmoryID {
			continue
		}
		value, enabled := h.snapshot(tile.ID, who)
		if !enabled {
			continue
		}
		section := continueSection{ID: tile.ID, Name: tile.Name, Mode: "recent", freshness: snapshotFreshness(value)}
		account := matchReader(value.Data.Readers, who, cfg.IdentityMappings[tile.ID])
		items := recentFor(tile.ID, value.Data.Recent, account, who)
		if account != nil && len(account.Items) > 0 {
			section.Mode = "continue"
			items = account.Items
		}
		section.Items = make([]dashboardItem, 0, len(items))
		for _, item := range items {
			item.Library = ""
			entry := dashboardItem{Item: item, URL: itemLink(tile, item.ID), Service: tile.Name}
			if strings.TrimSpace(who.Username) != "" {
				entry.BookURL = readingBookPath(section.ID, item.ID)
			}
			if item.Progress != nil {
				entry.Percent = min(99, max(1, int(*item.Progress*100+0.5)))
			}
			section.Items = append(section.Items, entry)
		}
		sections = append(sections, section)
	}
	return sections
}

// recentFor returns the recently added Books of a Service that one Reader may
// be shown. The hub reads each Service with an account that opens every
// library, so what that account sees is never passed on as it is.
//
// Audiobookshelf tells the hub which libraries each of its accounts can open:
// a Reader is shown Books from those libraries, and a Reader with no account
// there is shown none. Grimmory tells its Service account nothing about other
// accounts, so its recently added Books are shown to Admins only.
func recentFor(serviceID string, recent []adapters.Item, account *adapters.Reader, who reader) []adapters.Item {
	var shown []adapters.Item
	switch serviceID {
	case absID:
		if account == nil {
			return nil
		}
		for _, item := range recent {
			if account.AllLibraries || item.Library != "" && slices.Contains(account.Libraries, item.Library) {
				shown = append(shown, item)
			}
		}
	case grimmoryID:
		if who.Admin {
			shown = slices.Clone(recent)
		}
	}
	return shown[:min(len(shown), adapters.RecentLimit)]
}

func itemLink(tile service, id string) string {
	return serviceLink(tile, itemPath(tile.ID, id))
}

func serviceLink(tile service, path string) string {
	for _, base := range []string{tile.URL, tile.LAN} {
		u, err := url.Parse(base)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
			continue
		}
		u.Fragment, u.RawFragment, u.RawQuery, u.ForceQuery = "", "", "", false
		return strings.TrimRight(u.String(), "/") + path
	}
	return ""
}

func itemPath(serviceID, id string) string {
	if serviceID == absID {
		return "/item/" + url.PathEscape(id)
	}
	return "/book/" + url.PathEscape(id)
}

func (h *Server) snapshot(id string, who reader) (poll.Snapshot, bool) {
	if !who.Admin && (id == lazyLibrarianID || id == bookBridgeID) {
		return poll.Snapshot{}, false
	}
	interval, enabled := h.intervals[id]
	if !enabled {
		return poll.Snapshot{}, false
	}
	return h.poller.Get(id, interval), true
}

func (h *Server) dashboardTiles(who reader, services []service) []dashboardTile {
	probes, probedAt := h.cache.Get()
	tiles := make([]dashboardTile, 0, len(services))
	for _, tile := range services {
		entry := dashboardTile{service: tile, ID: tile.ID, Badge: "neutral"}
		if health, ok := probes[tile.ID]; ok {
			entry.Probe = &health
			entry.UpdatedAt = timeOrNil(probedAt)
			entry.Badge, entry.State = "down", "Unreachable"
			if health.Up {
				entry.Badge, entry.State = "up", "Reachable"
			}
		}
		if value, enabled := h.snapshot(tile.ID, who); enabled {
			entry.freshness = snapshotFreshness(value)
			entry.Counts = value.Data.Counts
			switch {
			case entry.StaleSince != nil && entry.UpdatedAt == nil:
				// Never fetched successfully: nothing is stale yet, the service is just unavailable.
				entry.Badge, entry.State = "down", "Unavailable"
			case entry.StaleSince != nil:
				entry.Badge, entry.State = "down", "Stale"
			case entry.UpdatedAt != nil && entry.Badge != "down":
				entry.Badge, entry.State = "up", "Up to date"
			case entry.UpdatedAt == nil && entry.Badge != "down":
				entry.Badge, entry.State = "neutral", "Waiting for data"
			}
		}
		if tile.ID == grimmoryID && who.Admin && strings.TrimSpace(who.Username) != "" && h.series != nil {
			if queue, ok := h.series.observations.BookdropQueue(); ok {
				entry.bookdropQueue = queue
				entry.Counts = append(slices.Clone(entry.Counts), adapters.Count{Label: "Pending in Bookdrop", Value: queue.Count})
			}
		}
		tiles = append(tiles, entry)
	}
	if who.Admin && who.Username != "" && h.series != nil && h.series.model != nil {
		entry := dashboardTile{service: service{Name: "Ollama", Admin: true}, ID: ollamaID, Badge: "neutral", State: "Checking"}
		if health := h.series.model.health.Load(); health != nil && !health.CheckedAt.IsZero() {
			entry.UpdatedAt = timeOrNil(health.CheckedAt)
			entry.Probe = &poll.Status{Up: health.UnavailableSince.IsZero()}
			entry.Badge, entry.State = "up", "Reachable"
			if !health.UnavailableSince.IsZero() {
				entry.Badge, entry.State = "down", "Unavailable"
			}
		}
		tiles = append(tiles, entry)
	}
	return tiles
}

type continueShelf struct {
	Recent    []dashboardItem
	Freshness []continueSection
}

func homeContinue(sections []continueSection) continueShelf {
	var shelf continueShelf
	for _, section := range sections {
		if section.StaleSince != nil {
			shelf.Freshness = append(shelf.Freshness, section)
		}
		shelf.Recent = append(shelf.Recent, section.Items...)
	}
	slices.SortStableFunc(shelf.Recent, func(a, b dashboardItem) int { return b.Time.Compare(a.Time) })
	return shelf
}
