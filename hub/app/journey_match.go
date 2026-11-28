package app

import (
	"context"
	"slices"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/store"
)

type journeyTargets struct {
	index   *match.Index[string]
	byAlias map[string][]store.Journey
	byBook  map[int][]store.Journey
}

func makeJourneyTargets(journeys []store.Journey, index matchIndex, matches map[int][]store.BookMatch) journeyTargets {
	targets := journeyTargets{index: match.NewIndex[string](),
		byAlias: make(map[string][]store.Journey), byBook: make(map[int][]store.Journey)}
	canonical := canonicalJourneys(journeys, index, matches)
	for _, j := range journeys {
		if id := canonical[j.ID]; id != 0 {
			targets.byBook[id] = append(targets.byBook[id], j)
			continue
		}
		targets.index.Add(j.BookKey, j.Book.Identity())
		targets.byAlias[j.BookKey] = append(targets.byAlias[j.BookKey], j)
	}
	return targets
}

func journeyHardcoverID(journeys []store.Journey, lazyIDs map[string]int) int {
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

func canonicalJourneys(journeys []store.Journey, index matchIndex, matches map[int][]store.BookMatch) map[string]int {
	byLazyID := store.HardcoverByWantedItem(matches)
	result := make(map[string]int, len(journeys))
	for _, j := range journeys {
		id := byLazyID[j.Book.ID]
		if id == 0 || !index.Contains(id) || (j.Book.HardcoverID != 0 && j.Book.HardcoverID != id) {
			id = index.Resolve(j.Book.Identity()).ID
		}
		result[j.ID] = id
	}
	return result
}

func (t journeyTargets) match(entry adapters.CatalogBook, bookID int, links map[string][]store.Arrival) {
	j := t.byBook[bookID]
	if bookID == 0 {
		if t.index == nil {
			return
		}
		j = t.byAlias[t.index.Resolve(entry.Identity()).ID]
	}
	for _, target := range j {
		links[target.ID] = append(links[target.ID], store.Arrival{
			ItemID: entry.ID, Ebook: entry.Ebook == "owned", Audiobook: entry.Audiobook == "owned",
		})
	}
}

func (h *seriesHub) journeyTargets(ctx context.Context, index matchIndex) (journeyTargets, error) {
	journeys, err := h.db.Journeys(ctx, h.journeySource, "")
	if err != nil {
		return journeyTargets{}, err
	}
	journeys = slices.DeleteFunc(journeys, func(j store.Journey) bool { return j.Stage == store.StageLibrary })
	if len(journeys) == 0 {
		return journeyTargets{}, nil
	}
	matches, err := h.db.Matches(ctx)
	if err != nil {
		return journeyTargets{}, err
	}
	return makeJourneyTargets(journeys, index, matches), nil
}
