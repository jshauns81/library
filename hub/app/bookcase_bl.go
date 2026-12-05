package app

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
)

// BL Catalog is the authority for Warhammer Series: their names, their order
// and which Series a Book belongs to. The bookcase asks it where each loose
// Book stands, and which Series a followed shelf really is. Answers are kept
// in memory and looked up in the background, so the page never waits on them.

const (
	blKnownFor   = 7 * 24 * time.Hour
	blUnknownFor = 24 * time.Hour
	blFailedFor  = 10 * time.Minute
	blBatch      = 80
	blSample     = 5
	blMinScore   = 0.9
	// Fewer loose Books of one Series than this stay on the shared shelf.
	blShelfSize = 3
)

// blPlace is where BL Catalog says a Book stands. A zero Series means the
// catalogue does not know the Book or files it under no Series of its own.
type blPlace struct {
	Series   int
	Name     string
	Position float64
	Work     string
	until    time.Time
}

type blWant struct {
	key, title, author string
}

type blShelves struct {
	mutex  sync.Mutex
	places map[string]blPlace
	busy   bool
}

func blKey(title, author string) string {
	names := surnames([]string{author})
	surname := ""
	if len(names) > 0 {
		surname = names[0]
	}
	return findKey(title) + "|" + surname
}

func firstAuthor(authors string) string {
	first, _, _ := strings.Cut(authors, ", ")
	return strings.TrimSpace(first)
}

func (s *blShelves) place(key string, now time.Time) (blPlace, bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	place, found := s.places[key]
	if found && now.After(place.until) {
		delete(s.places, key)
		return blPlace{}, false
	}
	return place, found
}

func (s *blShelves) keep(key string, place blPlace) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.places == nil {
		s.places = make(map[string]blPlace)
	}
	if len(s.places) > 20000 {
		clear(s.places)
	}
	s.places[key] = place
}

// blOwnSeries picks the Series a work belongs to, skipping the catch-all
// shelves every Warhammer Book also sits on.
func blOwnSeries(series []adapters.BLSeries) (adapters.BLSeries, bool) {
	var best adapters.BLSeries
	rank := -1
	for _, entry := range series {
		name := strings.ToLower(entry.Name)
		if entry.ID == 0 || name == "" || strings.HasPrefix(name, "warhammer") || strings.HasPrefix(name, "the black library") ||
			strings.HasPrefix(name, "black library") || strings.HasPrefix(name, "age of sigmar") || strings.Contains(name, "reading order") {
			continue
		}
		// The catalogue also files a work under the Series of its translated
		// editions, in no fixed order. A name in plain English letters and a
		// numbered place win, so every Book of a Series names the same one.
		score := 0
		if !strings.ContainsFunc(entry.Name, func(r rune) bool { return r > unicode.MaxASCII }) {
			score += 2
		}
		if entry.Position != nil {
			score++
		}
		if score > rank || score == rank && entry.ID > best.ID {
			best, rank = entry, score
		}
	}
	return best, rank >= 0
}

// blLookup asks BL Catalog where one Book stands.
func blLookup(ctx context.Context, catalog *adapters.BLCatalog, want blWant, now time.Time) blPlace {
	hits, err := catalog.FindTitle(ctx, strings.ReplaceAll(want.title, "’", "'"), want.author)
	if err != nil {
		return blPlace{until: now.Add(blFailedFor)}
	}
	if len(hits) == 0 || hits[0].Score < blMinScore || findKey(hits[0].Title) != findKey(want.title) {
		return blPlace{until: now.Add(blUnknownFor)}
	}
	work, err := catalog.Work(ctx, hits[0].ID)
	if err != nil {
		return blPlace{until: now.Add(blFailedFor)}
	}
	place := blPlace{Work: work.ID, until: now.Add(blKnownFor)}
	if series, found := blOwnSeries(work.Series); found {
		place.Series, place.Name = series.ID, series.Name
		if series.Position != nil {
			place.Position = *series.Position
		}
	}
	return place
}

// blResolve looks up the wanted Books in the background, one batch at a time.
func (h *Server) blResolve(wants []blWant) {
	catalog := h.series.bl
	if catalog == nil || len(wants) == 0 {
		return
	}
	shelves := &h.shelf.bl
	shelves.mutex.Lock()
	if shelves.busy {
		shelves.mutex.Unlock()
		return
	}
	shelves.busy = true
	shelves.mutex.Unlock()
	wants = wants[:min(len(wants), blBatch)]
	started := false
	defer func() {
		if !started {
			shelves.mutex.Lock()
			shelves.busy = false
			shelves.mutex.Unlock()
		}
	}()
	h.background(func() {
		started = true
		defer func() {
			shelves.mutex.Lock()
			shelves.busy = false
			shelves.mutex.Unlock()
		}()
		ctx, cancel := context.WithTimeout(h.runContext(), 3*time.Minute)
		defer cancel()
		failures := 0
		for _, want := range wants {
			if ctx.Err() != nil || failures >= 3 {
				return
			}
			place := blLookup(ctx, catalog, want, poll.NowUTC(h.series.clock))
			if place.Work == "" && place.until.Sub(poll.NowUTC(h.series.clock)) <= blFailedFor {
				failures++
			}
			shelves.keep(want.key, place)
		}
	})
}

// blSeriesOf names the Series most of the sampled Books agree on.
func blSeriesOf(places []blPlace) (int, string) {
	votes := make(map[int]int)
	names := make(map[int]string)
	for _, place := range places {
		if place.Series != 0 {
			votes[place.Series]++
			names[place.Series] = place.Name
		}
	}
	best := 0
	for id, count := range votes {
		if count > votes[best] || count == votes[best] && id < best {
			best = id
		}
	}
	if best == 0 || votes[best] < 2 || votes[best]*2 <= len(places) {
		return 0, ""
	}
	return best, names[best]
}

func caseNumberOf(position float64) string {
	if position <= 0 {
		return ""
	}
	return strconv.FormatFloat(position, 'f', -1, 64)
}

func caseNumberValue(number string) float64 {
	value, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return 0
	}
	return value
}

// blackLibrary gives Warhammer shelves their catalogue names and stands loose
// Warhammer Books on the shelf of their Series, in catalogue order.
func (b *caseBuilder) blackLibrary() {
	h := b.h
	if h.series == nil || h.series.bl == nil {
		return
	}
	var wants []blWant
	lookup := func(book *caseBook) (blPlace, bool) {
		author := firstAuthor(book.Author)
		key := blKey(book.Title, author)
		place, found := h.shelf.bl.place(key, b.now)
		if !found {
			wants = append(wants, blWant{key, book.Title, author})
		}
		return place, found
	}
	defer func() { h.blResolve(wants) }()

	owner := make(map[int]int) // BL Series → index of the live shelf that is it
	for i := range b.view.Shelves {
		shelf := &b.view.Shelves[i]
		if shelf.ID == caseLooseShelf {
			continue
		}
		var places []blPlace
		for _, id := range shelf.Books {
			if len(places) >= blSample {
				break
			}
			if book := b.view.Books[id]; book != nil && book.Num != "" {
				if place, found := lookup(book); found {
					places = append(places, place)
				}
			}
		}
		if series, name := blSeriesOf(places); series != 0 {
			shelf.Name = caseSeriesName(name)
			if _, taken := owner[series]; !taken {
				owner[series] = i
			}
			// The catalogue's numbers replace Hardcover's on its own Series.
			for _, id := range shelf.Books {
				if book := b.view.Books[id]; book != nil {
					if place, found := lookup(book); found && place.Series == series && place.Position > 0 {
						book.Num = caseNumberOf(place.Position)
					}
					book.Spine = spineTitle(book.Title, shelf.Name)
				}
			}
		}
	}

	var looseIndex = -1
	for i := range b.view.Shelves {
		if b.view.Shelves[i].ID == caseLooseShelf {
			looseIndex = i
		}
	}
	if looseIndex < 0 {
		return
	}
	type stray struct {
		id    string
		place blPlace
	}
	groups := make(map[int][]stray)
	var order []int
	for _, id := range b.view.Shelves[looseIndex].Books {
		book := b.view.Books[id]
		if book == nil || strings.HasPrefix(id, "c") {
			continue
		}
		place, found := lookup(book)
		if !found || place.Series == 0 {
			continue
		}
		if _, seen := groups[place.Series]; !seen {
			order = append(order, place.Series)
		}
		groups[place.Series] = append(groups[place.Series], stray{id, place})
	}
	moved := make(map[string]bool)
	for _, series := range order {
		group := groups[series]
		index, live := owner[series]
		if !live {
			if len(group) < blShelfSize {
				continue
			}
			b.view.Shelves = append(b.view.Shelves, caseShelf{ID: "bl" + strconv.Itoa(series), Name: caseSeriesName(group[0].place.Name), Style: caseStyle(series)})
			index = len(b.view.Shelves) - 1
		}
		shelf := &b.view.Shelves[index]
		of := 0
		if len(shelf.Books) > 0 {
			if first := b.view.Books[shelf.Books[0]]; first != nil {
				of = first.Of
			}
		}
		for _, entry := range group {
			book := b.view.Books[entry.id]
			moved[entry.id] = true
			book.Series, book.Of = shelf.ID, of
			book.Num = caseNumberOf(entry.place.Position)
			book.Spine = spineTitle(book.Title, shelf.Name)
			if book.Last.After(shelf.Last) {
				shelf.Last = book.Last
			}
			b.stand(shelf, book)
		}
	}
	for _, index := range owner {
		b.inOrder(&b.view.Shelves[index])
	}
	if len(moved) > 0 {
		loose := &b.view.Shelves[looseIndex]
		loose.Books = slices.DeleteFunc(loose.Books, func(id string) bool { return moved[id] })
	}
}

// stand puts a Book on a shelf at its number. A Book the shelf already holds
// under the same title is one Book: the copy that is here wins.
func (b *caseBuilder) stand(shelf *caseShelf, book *caseBook) {
	key := findKey(book.Title)
	for i, id := range shelf.Books {
		held := b.view.Books[id]
		if held == nil || findKey(held.Title) != key {
			continue
		}
		if held.Ebook == caseNone && held.Audio == caseNone && held.Reading == 0 && !held.Finished {
			if book.Num == "" {
				book.Num = held.Num
			}
			shelf.Books[i] = book.ID
			delete(b.view.Books, id)
		} else {
			// The copy that is here stays; what the stray was waiting for,
			// or failed at, is still shown on it.
			if held.Ebook == caseNone {
				held.Ebook = book.Ebook
			}
			if held.Audio == caseNone {
				held.Audio = book.Audio
			}
			if held.Fail == "" {
				held.Fail = book.Fail
			}
			held.Stage = max(held.Stage, book.Stage)
			delete(b.view.Books, book.ID)
		}
		return
	}
	at := len(shelf.Books)
	if number := caseNumberValue(book.Num); number > 0 {
		for i, id := range shelf.Books {
			if held := b.view.Books[id]; held != nil && caseNumberValue(held.Num) > number {
				at = i
				break
			}
		}
	}
	shelf.Books = slices.Insert(shelf.Books, at, book.ID)
}

// blName returns the catalogue's name for a Series from a few of its Books,
// asking BL Catalog directly. Search uses it; the page itself never waits.
func (h *Server) blName(ctx context.Context, books []*caseBook) string {
	if h.series == nil || h.series.bl == nil {
		return ""
	}
	now := poll.NowUTC(h.series.clock)
	var places []blPlace
	for _, book := range books {
		if len(places) >= 3 {
			break
		}
		if book.Num == "" {
			continue
		}
		author := firstAuthor(book.Author)
		key := blKey(book.Title, author)
		place, found := h.shelf.bl.place(key, now)
		if !found {
			place = blLookup(ctx, h.series.bl, blWant{key, book.Title, author}, now)
			h.shelf.bl.keep(key, place)
		}
		if place.Work == "" {
			// Not a Black Library Book: do not spend more lookups on this Series.
			return ""
		}
		places = append(places, place)
	}
	_, name := blSeriesOf(places)
	return caseSeriesName(name)
}

// inOrder sorts a shelf by number. Books without one keep their side: those
// that led the shelf still lead it, the rest follow the numbered Books.
func (b *caseBuilder) inOrder(shelf *caseShelf) {
	var lead, numbered, rest []string
	highest := 0.0
	for _, id := range shelf.Books {
		number := 0.0
		if book := b.view.Books[id]; book != nil {
			number = caseNumberValue(book.Num)
		}
		switch {
		case number > 0:
			numbered = append(numbered, id)
			highest = max(highest, number)
		case len(numbered) == 0:
			lead = append(lead, id)
		default:
			rest = append(rest, id)
		}
	}
	slices.SortStableFunc(numbered, func(x, y string) int {
		return cmp.Compare(caseNumberValue(b.view.Books[x].Num), caseNumberValue(b.view.Books[y].Num))
	})
	shelf.Books = append(append(lead, numbered...), rest...)
	for _, id := range shelf.Books {
		if book := b.view.Books[id]; book != nil && float64(book.Of) < highest {
			book.Of = 0
		}
	}
}
