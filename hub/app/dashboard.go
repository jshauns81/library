package app

import (
	"net/url"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

type freshness struct {
	UpdatedAt  *time.Time        `json:"updated_at"`
	StaleSince *time.Time        `json:"stale_since,omitempty"`
	Failure    *adapters.Failure `json:"error,omitempty"`
}

func (s snapshot) freshness() freshness {
	return freshness{timeOrNil(s.updatedAt), timeOrNil(s.staleSince), s.failure}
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
	Probe   *status          `json:"health,omitempty"`
	Badge   string           `json:"badge"`
	State   string           `json:"state,omitempty"`
	freshness
}

func (h *Server) continueSections(cfg config, who visitor, services []service) []continueSection {
	sections := make([]continueSection, 0, 2)
	for _, tile := range services {
		if tile.ID != absID && tile.ID != grimmoryID {
			continue
		}
		value, enabled := h.snapshot(tile.ID, who)
		if !enabled {
			continue
		}
		section := continueSection{ID: tile.ID, Name: tile.Name, Mode: "recent", freshness: value.freshness()}
		items := value.data.Recent
		if reader := matchReader(value.data.Readers, who, cfg.IdentityMappings[tile.ID]); reader != nil && len(reader.Items) > 0 {
			section.Mode = "continue"
			items = reader.Items
		}
		section.Items = make([]dashboardItem, 0, len(items))
		for _, item := range items {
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

func (h *Server) snapshot(id string, who visitor) (snapshot, bool) {
	if !who.Admin && (id == lazyLibrarianID || id == bookBridgeID) {
		return snapshot{}, false
	}
	interval, enabled := h.intervals[id]
	if !enabled {
		return snapshot{}, false
	}
	return h.poller.get(id, interval), true
}

func (h *Server) dashboardTiles(who visitor, services []service) []dashboardTile {
	probes, probedAt := h.cache.get()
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
			entry.freshness = value.freshness()
			entry.Counts = value.data.Counts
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
		tiles = append(tiles, entry)
	}
	return tiles
}

type continueShelf struct {
	Personal, Recent []dashboardItem
	Freshness        []continueSection
}

func homeContinue(sections []continueSection) continueShelf {
	var shelf continueShelf
	for _, section := range sections {
		if section.StaleSince != nil {
			shelf.Freshness = append(shelf.Freshness, section)
		}
		if section.Mode == "continue" {
			shelf.Personal = append(shelf.Personal, section.Items...)
		} else {
			shelf.Recent = append(shelf.Recent, section.Items...)
		}
	}
	return shelf
}
