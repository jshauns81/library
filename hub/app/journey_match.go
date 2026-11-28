package app

import (
	"context"
	"slices"

	"github.com/jshauns81/library/hub/adapters"
)

type journeyTargets struct {
	index   matchIndex
	byAlias map[int][]journey
	byBook  map[int][]journey
}

func makeJourneyTargets(journeys []journey, index matchIndex, matches map[int][]bookMatch) journeyTargets {
	targets := journeyTargets{index: newMatchIndex(),
		byAlias: make(map[int][]journey), byBook: make(map[int][]journey)}
	canonical := canonicalJourneys(journeys, index, matches)
	aliases := make(map[string]int)
	for _, j := range journeys {
		if id := canonical[j.ID]; id != 0 {
			targets.byBook[id] = append(targets.byBook[id], j)
			continue
		}
		id, ok := aliases[j.BookKey]
		if !ok {
			id = -len(aliases) - 1
			aliases[j.BookKey] = id
		}
		targets.index.add(id, j.Book)
		targets.byAlias[id] = append(targets.byAlias[id], j)
	}
	return targets
}

func matchedLazyIDs(matches map[int][]bookMatch) map[string]int {
	byLazyID := make(map[string]int)
	for id, items := range matches {
		for _, item := range items {
			if item.Source != lazyLibrarianID {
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

func journeyHardcoverID(journeys []journey, lazyIDs map[string]int) int {
	for _, j := range journeys {
		if j.Book.HardcoverID != 0 {
			return j.Book.HardcoverID
		}
	}
	if len(journeys) == 0 {
		return 0
	}
	return lazyIDs[journeys[0].Book.ID]
}

func canonicalJourneys(journeys []journey, index matchIndex, matches map[int][]bookMatch) map[string]int {
	byLazyID := matchedLazyIDs(matches)
	result := make(map[string]int, len(journeys))
	for _, j := range journeys {
		id := byLazyID[j.Book.ID]
		if !index.byID[id] || (j.Book.HardcoverID != 0 && j.Book.HardcoverID != id) {
			id, _ = index.find(j.Book)
		}
		result[j.ID] = id
	}
	return result
}

type journeyLibraryMatch struct {
	ItemID           string
	Ebook, Audiobook bool
}

func (t journeyTargets) match(entry adapters.CatalogBook, bookID int, links map[string][]journeyLibraryMatch) {
	j := t.byBook[bookID]
	if bookID == 0 {
		alias, _ := t.index.find(entry)
		j = t.byAlias[alias]
	}
	for _, target := range j {
		links[target.ID] = append(links[target.ID], journeyLibraryMatch{
			ItemID: entry.ID, Ebook: entry.Ebook == "owned", Audiobook: entry.Audiobook == "owned",
		})
	}
}

func (h *seriesHub) journeyTargets(ctx context.Context, index matchIndex) (journeyTargets, error) {
	journeys, err := readJourneys(ctx, h.db.db, h.journeySource, "")
	if err != nil {
		return journeyTargets{}, err
	}
	journeys = slices.DeleteFunc(journeys, func(j journey) bool { return j.Stage == stageLibrary })
	if len(journeys) == 0 {
		return journeyTargets{}, nil
	}
	matches, err := h.db.matches(ctx)
	if err != nil {
		return journeyTargets{}, err
	}
	return makeJourneyTargets(journeys, index, matches), nil
}
