package store

import "github.com/jshauns81/library/hub/match"

type BookMatch struct {
	BookID           int
	Source, ItemID   string
	Ebook, Audiobook string
	Provenance       string
}

type Arrival struct {
	ItemID           string
	Ebook, Audiobook bool
}

func HardcoverByWantedItem(matches map[int][]BookMatch) map[string]int {
	byLazyID := make(map[string]int)
	for id, items := range matches {
		for _, item := range items {
			if item.Source != LazyLibrarianID {
				continue
			}
			if previous, exists := byLazyID[item.ItemID]; exists && previous != id {
				byLazyID[item.ItemID] = 0
			} else {
				byLazyID[item.ItemID] = id
			}
		}
	}
	return byLazyID
}

func Availability(items []BookMatch, format string) string {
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

func WantedItem(items []BookMatch) string {
	best, id := 0, ""
	for _, item := range items {
		if item.Source != LazyLibrarianID {
			continue
		}
		rank := match.ProvenanceRank(item.Provenance)
		switch {
		case rank > best:
			best, id = rank, item.ItemID
		case rank == best:
			id = ""
		}
	}
	return id
}
