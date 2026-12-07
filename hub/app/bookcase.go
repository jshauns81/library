package app

import (
	"cmp"
	"context"
	"hash/crc32"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// The bookcase is the whole Home page: one shelf per live Series, one shelf
// for live Books outside a Series, and the pile of finished Books. This file
// builds that read model from the hub's existing records. It writes nothing.

const (
	// A Series leaves the case when nothing in it has been touched for this long.
	caseQuietAfter = 120 * 24 * time.Hour
	// A Book outside a Series stays on the case this long after it arrives.
	caseArrivedFor = 14 * 24 * time.Hour
	// The page receives at most this many finished Books; the count is exact.
	casePileLimit = 600
	// A request made from the case shows as being looked for until
	// LazyLibrarian's own list catches up.
	caseAskedFor = 15 * time.Minute
	// Try again quiets the failure mark for this long.
	caseRetriedFor = 6 * time.Hour

	caseLooseShelf = "loose"
)

// Format states as the page draws them.
const (
	caseHave   = "have"
	caseLook   = "look"
	caseComing = "dl"
	caseNone   = "no"
)

type caseBook struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Spine    string    `json:"st"`
	Author   string    `json:"author,omitempty"`
	Num      string    `json:"num,omitempty"`
	Of       int       `json:"of,omitempty"`
	Pages    int       `json:"pages,omitempty"`
	Small    bool      `json:"small,omitempty"`
	Cover    string    `json:"cover,omitempty"`
	Ebook    string    `json:"e"`
	Audio    string    `json:"a"`
	Stage    int       `json:"dl,omitempty"`
	Reading  int       `json:"reading,omitempty"`
	Finished bool      `json:"finished,omitempty"`
	Soon     string    `json:"soon,omitempty"`
	Listen   string    `json:"listen,omitempty"`
	Read     string    `json:"read,omitempty"`
	Fail     string    `json:"fail,omitempty"`
	Ask      *caseAsk  `json:"ask,omitempty"`
	Offer    bool      `json:"offer,omitempty"`
	Series   string    `json:"series,omitempty"`
	Variety  int       `json:"v"`
	Last     time.Time `json:"last,omitzero"`
	// Lead is the Format the Reader last used: "a" or "e".
	Lead string `json:"lead,omitempty"`
	// Jacket is the spine a Book outside a Series wears, read from its cover.
	Jacket *jacket `json:"jacket,omitempty"`
	// Play is the Audiobookshelf item the app's own player opens for the
	// Book's Owned audiobook. It is empty when Listen stays a link.
	Play string `json:"play,omitempty"`
	// Open is the Grimmory record the app's own reader opens for the Book's
	// Owned ebook. It is empty when Read stays a link.
	Open string `json:"open,omitempty"`
}

type caseAsk struct {
	Say string `json:"say"`
	URL string `json:"url"`
}

type caseShelf struct {
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	Style     int       `json:"style"`
	Books     []string  `json:"books"`
	Visit     bool      `json:"visit,omitempty"`
	Connected string    `json:"connected,omitempty"`
	Last      time.Time `json:"-"`
}

type caseFinished struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Style int    `json:"style"`
	V     int    `json:"v"`
}

type caseView struct {
	Books     map[string]*caseBook `json:"books"`
	Shelves   []caseShelf          `json:"shelves"`
	Current   string               `json:"current,omitempty"`
	Pile      []caseFinished       `json:"pile"`
	PileTotal int                  `json:"pileTotal"`
	Down      []string             `json:"down,omitempty"`
	Admin     bool                 `json:"admin,omitempty"`
	Find      bool                 `json:"find,omitempty"`
	// Ask is set for a Reader who is not an Admin and may ask for Books.
	Ask bool `json:"ask,omitempty"`
	// Share is set when the page offers an Admin the Share sheet.
	Share bool `json:"share,omitempty"`
}

// caseMemory holds the short-lived effects of case actions that the Services
// have not reported back yet. It is deliberately not persisted: LazyLibrarian
// remains the record of what is being looked for.
type caseMemory struct {
	mutex    sync.Mutex
	asked    map[string]time.Time
	retried  map[string]time.Time
	visitors map[int]adapters.CatalogBook
	bl       blShelves
	// shown lists the copies standing on a case without a Hardcover Book.
	shown map[string]shownCopy
}

type shownCopy struct{ title, author string }

func (m *caseMemory) mark(set *map[string]time.Time, id string, at time.Time) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	if *set == nil {
		*set = make(map[string]time.Time)
	}
	(*set)[id] = at
}

func (m *caseMemory) forget(set *map[string]time.Time, id string) {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	delete(*set, id)
}

func (m *caseMemory) recent(set *map[string]time.Time, id string, now time.Time, keep time.Duration) bool {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	at, found := (*set)[id]
	if found && now.Sub(at) > keep {
		delete(*set, id)
		return false
	}
	return found
}

func (m *caseMemory) wasAsked(id string, now time.Time) bool {
	return m.recent(&m.asked, id, now, caseAskedFor)
}

func (m *caseMemory) wasRetried(id string, now time.Time) bool {
	return m.recent(&m.retried, id, now, caseRetriedFor)
}

// caseTitle is a title as the case prints it: without edition decoration and
// with a typographic apostrophe.
func caseTitle(raw string) string {
	title := match.CleanTitle(raw, "")
	if title == "" {
		title = strings.TrimSpace(raw)
	}
	// A trailing bracket names an edition or a setting, never the Book.
	if open := strings.LastIndex(title, " ("); open > 0 && strings.HasSuffix(title, ")") {
		title = strings.TrimSpace(title[:open])
	}
	return strings.ReplaceAll(title, "'", "’")
}

func caseHardcoverID(id int) string { return "h" + strconv.Itoa(id) }
func caseLazyID(id string) string   { return "l" + id }
func caseCopyID(key copyKey) string { return "c" + key.source + ":" + key.id }

func caseVariety(text string) int { return int(crc32.ChecksumIEEE([]byte(text)) % 97) }

// caseStyles is the number of spine designs the page carries for Series.
const caseStyles = 8

func caseStyle(seriesID int) int {
	return int(crc32.ChecksumIEEE([]byte(strconv.Itoa(seriesID))) % caseStyles)
}

// spineTitle shortens a title for a spine on its own Series shelf: the shelf
// already carries the Series name.
func spineTitle(title, series string) string {
	title = strings.TrimSpace(title)
	if series == "" {
		return title
	}
	lower, name := strings.ToLower(title), strings.ToLower(series)
	if rest, found := strings.CutPrefix(lower, name+" and the "); found && rest != "" {
		return "The " + title[len(title)-len(rest):]
	}
	for _, separator := range []string{": ", " - ", " – "} {
		prefix, rest, found := strings.Cut(title, separator)
		if !found || strings.TrimSpace(rest) == "" {
			continue
		}
		if seriesMentions(name, prefix) {
			return strings.TrimSpace(rest)
		}
		if seriesMentions(name, rest) && len(prefix) > 3 {
			return strings.TrimSpace(prefix)
		}
	}
	return title
}

// seriesMentions reports whether every word of part appears in the Series name.
func seriesMentions(series, part string) bool {
	words := strings.FieldsFunc(strings.ToLower(part), func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '\''
	})
	if len(words) == 0 {
		return false
	}
	for _, word := range words {
		if !strings.Contains(series, word) {
			return false
		}
	}
	return true
}

func caseNumber(member adapters.SeriesBook) string {
	if member.Position == nil || *member.Position <= 0 {
		return ""
	}
	return strconv.FormatFloat(*member.Position, 'f', -1, 64)
}

func caseFormat(value string) string {
	switch value {
	case "owned":
		return caseHave
	case "transit":
		return caseComing
	case "wanted":
		return caseLook
	}
	return caseNone
}

// caseStage places a format on its way as a rough share of the trip, since no
// Service reports a download percentage.
func caseStage(journeys []store.Journey) int {
	best := 0
	for _, j := range journeys {
		if j.Hidden {
			continue
		}
		switch j.Stage {
		case store.StageDownloading:
			best = max(best, 35)
		case store.StageSyncing:
			best = max(best, 65)
		case store.StageBookdrop:
			best = max(best, 88)
		}
	}
	return best
}

var caseDayWords = []string{"", "a day", "two days", "three days", "four days", "five days", "six days", "a week",
	"eight days", "nine days", "ten days", "eleven days", "twelve days", "thirteen days", "two weeks"}

func caseWaited(since, now time.Time) string {
	days := int(now.Sub(since).Hours()/24 + 0.5)
	switch {
	case days < 1:
		return ""
	case days < len(caseDayWords):
		return " after " + caseDayWords[days]
	case days < 60:
		return " after " + strconv.Itoa(days/7) + " weeks"
	}
	return " after " + strconv.Itoa(days/30) + " months"
}

// caseFailure is the one sentence shown for a Book the hub gave up on, or ""
// when nothing has failed.
func (h *Server) caseFailure(title string, journeys []store.Journey, ebook, audio string, now time.Time) string {
	var worst *store.Journey
	for i := range journeys {
		j := &journeys[i]
		if j.Hidden || j.Stage == store.StageLibrary || j.Stage == store.StageBookdrop {
			continue
		}
		if (j.Failed || h.journeyLimits.stuck(*j, now)) && (worst == nil || j.Since.Before(worst.Since)) {
			worst = j
		}
	}
	if worst == nil {
		return ""
	}
	what := title
	if worst.Format == "audiobook" && ebook == caseHave {
		what = "the audiobook of " + title
	} else if worst.Format == "ebook" && audio == caseHave {
		what = "the ebook of " + title
	}
	if worst.Stage == store.StageWanted {
		return "Couldn’t find " + what + caseWaited(worst.Since, now) + "."
	}
	return "Couldn’t get " + what + caseWaited(worst.Since, now) + "."
}

func caseSoon(release string, now time.Time) string {
	at, err := time.Parse(time.DateOnly, release)
	if err != nil || !at.After(now) {
		return ""
	}
	if at.Sub(now) < 200*24*time.Hour {
		return at.Format("2 Jan")
	}
	return strconv.Itoa(at.Year())
}

// formatLinks returns where to listen to and read a Book from its owned copies.
func formatLinks(copies []store.BookMatch, services []service) (listen, read string) {
	find := func(format string, order ...string) string {
		for _, source := range order {
			for _, tile := range services {
				if tile.ID != source {
					continue
				}
				for _, item := range copies {
					if item.Source == source && store.Availability([]store.BookMatch{item}, format) == "owned" {
						if link := itemLink(tile, item.ItemID); link != "" {
							return link
						}
					}
				}
			}
		}
		return ""
	}
	return find("audiobook", absID, grimmoryID), find("ebook", grimmoryID, absID)
}

type caseBuilder struct {
	h     *Server
	ctx   context.Context
	now   time.Time
	admin bool
	// visiting marks a shelf brought by a search: its Books may belong to a
	// Series the hub does not follow, so ownership comes from the title index.
	visiting bool
	// repeated holds the titles that stand more than once on a visiting shelf,
	// where a copy matched by title alone could be any of them.
	repeated map[string]bool
	services []service
	reader   seriesReader
	view     caseView
	reading  map[int]continueCard
	held     map[[2]string]store.BookMatch
	heldRead bool
	// play is set when this Reader can Listen in the app's own player.
	play bool
	// access says which copies are here for this Reader. Its zero value
	// allows everything.
	access readerAccess
}

// playItem names the Audiobookshelf item the player opens: the first Owned
// audiobook among a Book's copies, the one the Listen link also points at.
func (b *caseBuilder) playItem(copies []store.BookMatch) string {
	if !b.play {
		return ""
	}
	for _, item := range copies {
		if item.Source == absID && item.Audiobook == "owned" && listenItem(item.ItemID) {
			return item.ItemID
		}
	}
	return ""
}

// playCopy names the item for a copy the Reader is part-way through.
func (b *caseBuilder) playCopy(copy *readingCopy) string {
	if !b.play || copy.Kind != "Audiobook" || copy.Key.source != absID || !listenItem(copy.Key.id) {
		return ""
	}
	return copy.Key.id
}

// keeperHeld lists the library copies the Keeper stopped a search for, by
// LazyLibrarian Book and Format. A copy counts while its library lists it.
func (b *caseBuilder) keeperHeld() map[[2]string]store.BookMatch {
	series := b.h.series
	if b.heldRead || series == nil || series.journeySource == "" {
		return b.held
	}
	b.heldRead = true
	decisions, err := series.db.KeeperDecisions(b.ctx, series.journeySource)
	if err != nil {
		poll.LogFailure("load Keeper decisions for the bookcase", err)
		return nil
	}
	for key, d := range decisions {
		source, item, found := strings.Cut(strings.TrimPrefix(d.Detail, "copy="), ":")
		if key.Action != keeperHeld || d.Mode != KeeperAct || d.Outcome != keeperDone || !found ||
			!series.owned.holds(source, item, key.Format) {
			continue
		}
		copy := store.BookMatch{Source: source, ItemID: item, Provenance: d.Reason}
		if key.Format == "audiobook" {
			copy.Audiobook = "owned"
		} else {
			copy.Ebook = "owned"
		}
		if b.held == nil {
			b.held = make(map[[2]string]store.BookMatch)
		}
		b.held[[2]string{key.BookID, key.Format}] = copy
	}
	return b.held
}

// withHeld adds those copies to a Book's evidence, so the Format shows as
// here, and leaves out the search the Keeper ended, which LazyLibrarian
// reports until its next poll. A request an Admin made stays.
func (b *caseBuilder) withHeld(matches []store.BookMatch, journeys []store.Journey) ([]store.BookMatch, []store.Journey) {
	held := b.keeperHeld()
	if len(held) == 0 {
		return matches, journeys
	}
	var copies []store.BookMatch
	seen := make(map[[2]string]bool)
	add := func(id, format string) {
		key := [2]string{id, format}
		if copy, found := held[key]; found && !seen[key] {
			seen[key] = true
			copies = append(copies, copy)
		}
	}
	for _, item := range matches {
		if item.Source == lazyLibrarianID {
			add(item.ItemID, "ebook")
			add(item.ItemID, "audiobook")
		}
	}
	for _, j := range journeys {
		add(j.Book.ID, j.Format)
	}
	if len(copies) == 0 {
		return matches, journeys
	}
	kept := make([]store.Journey, 0, len(journeys))
	for _, j := range journeys {
		if seen[[2]string{j.Book.ID, j.Format}] && j.Stage == store.StageWanted && j.Origin != store.WantedByAdmin {
			continue
		}
		kept = append(kept, j)
	}
	return append(slices.Clone(matches), copies...), kept
}

func (b *caseBuilder) member(series store.CachedSeries, member adapters.SeriesBook, of int) *caseBook {
	id := member.Book.ID
	key := caseHardcoverID(id)
	name := caseSeriesName(series.Name)
	book := &caseBook{ID: key, Title: caseTitle(member.Book.Title), Author: strings.Join(memberAuthors(member, series.SeriesInfo), ", "),
		Num: caseNumber(member), Of: of, Pages: member.Book.Pages, Small: member.Book.Category == 2 || member.Book.Category == 3,
		Series: strconv.Itoa(series.ID), Variety: caseVariety(member.Book.Title)}
	if book.Title == "" {
		book.Title = member.Book.Title
	}
	book.Spine = spineTitle(book.Title, name)
	b.fill(book, id)
	if book.Ebook != caseHave && book.Audio != caseHave {
		book.Soon = caseSoon(member.Book.ReleaseDate, b.now)
	}
	return book
}

// fill sets everything that depends on the Reader and the Services for a
// Hardcover Book.
func (b *caseBuilder) fill(book *caseBook, id int) {
	matches, journeys := b.reader.matches[id], b.reader.journeys[id]
	if b.visiting && len(matches) == 0 && b.h.series != nil && !b.repeated[findKey(book.Title)] {
		matches = b.h.series.owned.find(book.Title, strings.Split(book.Author, ", "))
	}
	// Asked again after the Keeper's copies are added, so none of them
	// stands for a Reader it is not here for.
	matches = b.access.here(matches)
	matches, journeys = b.withHeld(matches, journeys)
	matches = b.access.here(matches)
	book.Ebook = caseFormat(journeyAvailability(matches, journeys, "ebook"))
	book.Audio = caseFormat(journeyAvailability(matches, journeys, "audiobook"))
	book.Stage = caseStage(journeys)
	book.Listen, book.Read = formatLinks(matches, b.services)
	book.Play = b.playItem(matches)
	book.Open = b.openItem(matches)
	book.Cover = "/covers/" + book.ID
	position := b.reader.position(id)
	book.Finished, book.Last = position.Finished, position.At
	if card, reading := b.reading[id]; reading && !position.Finished {
		book.Reading = max(1, card.Main.Percent)
		book.Last = card.At
		book.Lead = "e"
		if card.Main.Kind == "Audiobook" {
			book.Lead = "a"
		}
		if card.Main.Kind == "Audiobook" && book.Listen == "" {
			book.Listen, book.Play = card.Main.URL, b.playCopy(card.Main)
		} else if card.Main.Kind != "Audiobook" && book.Read == "" {
			book.Read = card.Main.URL
		}
		if book.Listen != "" {
			book.Audio = caseHave
		}
		if book.Read != "" {
			book.Ebook = caseHave
		}
	}
	if b.admin {
		if !b.h.shelf.wasRetried(book.ID, b.now) {
			book.Fail = b.h.caseFailure(book.Title, journeys, book.Ebook, book.Audio, b.now)
		}
		if b.h.shelf.wasAsked(book.ID, b.now) {
			if book.Ebook == caseNone {
				book.Ebook = caseLook
			}
			if book.Audio == caseNone {
				book.Audio = caseLook
			}
		}
	}
}

func (book *caseBook) arriving() bool {
	return book.Ebook == caseLook || book.Ebook == caseComing || book.Audio == caseLook || book.Audio == caseComing
}

// caseSeriesName is the Series name as a shelf label: the shortest form that
// still names it.
func caseSeriesName(name string) string {
	name = strings.TrimSpace(name)
	if first, _, found := strings.Cut(name, ": "); found && len(first) > 3 {
		name = first
	}
	return name
}

// caseSeriesLength is the highest whole number a novel of the Series carries.
func caseSeriesLength(series store.CachedSeries) int {
	of := 0
	for _, member := range series.Books {
		if !member.Compilation && member.Position != nil && *member.Position == float64(int(*member.Position)) {
			of = max(of, int(*member.Position))
		}
	}
	return of
}

func (h *Server) bookcase(r *http.Request, cfg config, who reader, services []service) (caseView, error) {
	ctx := r.Context()
	b := caseBuilder{h: h, ctx: ctx, now: h.pageNow(), services: services, reading: make(map[int]continueCard),
		play: h.canListen(cfg, who), access: h.accessFor(ctx, cfg, who),
		view: caseView{Books: make(map[string]*caseBook), Shelves: []caseShelf{}, Pile: []caseFinished{}}}
	// A Service goes on listing a Reader's place in a Book that is no longer
	// Shared with them; only copies still here for them stand.
	copies := b.access.mine(h.personalCopies(cfg, who, services))
	if h.series == nil {
		b.loose(buildContinue(copies, seriesReader{}, nil, nil, services), nil, nil, nil)
		b.standing(nil, nil)
		return b.finish(nil), nil
	}
	var err error
	if b.reader, err = h.newSeriesReader(ctx, cfg, who); err != nil {
		return b.view, err
	}
	followed, err := h.series.db.Followed(ctx)
	if err != nil {
		return b.view, err
	}
	directory, err := h.series.db.ReadingBooks(ctx)
	if err != nil {
		return b.view, err
	}
	proposals, err := h.series.db.MatchProposals(ctx)
	if err != nil {
		return b.view, err
	}
	b.admin = who.Admin && strings.TrimSpace(who.Username) != ""
	b.view.Admin = b.admin
	b.view.Ask = h.canAsk(who)
	b.view.Share = b.admin && h.sharing != nil
	b.view.Find = (b.admin || b.view.Ask) && h.series.source != nil
	var journeys []store.Journey
	canonical := map[string]int{}
	if b.admin && h.series.journeySource != "" {
		if journeys, canonical, err = h.series.bookJourneys(ctx, followed); err != nil {
			return b.view, err
		}
		b.reader.journeys = make(map[int][]store.Journey)
		for _, j := range journeys {
			if id := canonical[j.ID]; id != 0 {
				b.reader.journeys[id] = append(b.reader.journeys[id], j)
			}
		}
	}
	titles := titlesByBook(followed, directory)
	cards := buildContinue(copies, b.reader, titles, proposals, services)
	for _, card := range cards {
		if card.BookID != 0 {
			b.reading[card.BookID] = card
		}
	}

	// The Books that stand for a Reader the hub set up whether or not they
	// have opened them: their Personal library and what is Shared by name.
	theirs := make(map[int]bool)
	if len(b.access.stand) > 0 {
		matched := matchesByCopy(b.reader.matches)
		for _, copy := range b.access.stand {
			theirs[matched[copyKey{copy.Source, copy.ItemID}].BookID] = true
		}
	}
	shelved := make(map[int]bool)
	for _, series := range followed {
		shelf := caseShelf{ID: strconv.Itoa(series.ID), Name: caseSeriesName(series.Name), Style: caseStyle(series.ID)}
		of := caseSeriesLength(series)
		live, unfinished, held, waiting := false, false, false, false
		var members []*caseBook
		for _, member := range series.Books {
			if _, reading := b.reading[member.Book.ID]; member.Compilation && !reading || !member.Book.English() {
				continue
			}
			book := b.member(series, member, of)
			members = append(members, book)
			if book.Last.After(shelf.Last) {
				shelf.Last = book.Last
			}
			live = live || book.Reading > 0 || book.Fail != "" || (book.Soon == "" && book.arriving())
			unfinished = unfinished || (!book.Finished && book.Soon == "")
			here := book.Ebook == caseHave || book.Audio == caseHave
			held = held || here
			waiting = waiting || here && !book.Finished && theirs[member.Book.ID]
		}
		if !b.access.shelf(series.ID, held) {
			continue
		}
		// A Book put there for a Reader, and not finished, stands whether or
		// not they have opened it.
		if !live && !waiting && !(unfinished && !shelf.Last.IsZero() && b.now.Sub(shelf.Last) < caseQuietAfter) {
			continue
		}
		if b.access.limited && !b.access.follows[series.ID] {
			// Of a Series they do not follow, only what is theirs: the rest
			// of it is not here for them.
			members = slices.DeleteFunc(members, func(book *caseBook) bool {
				return book.Ebook != caseHave && book.Audio != caseHave && book.Reading == 0 && !book.arriving()
			})
		}
		if b.admin {
			shelf.Connected = weaveURL(seriesPath(series.ID), true) + "#weave"
		}
		for _, book := range members {
			// A Book in two live Series stands on the first; the page keys Books by ID.
			if _, exists := b.view.Books[book.ID]; exists {
				continue
			}
			b.view.Books[book.ID] = book
			shelf.Books = append(shelf.Books, book.ID)
		}
		for _, member := range series.Books {
			shelved[member.Book.ID] = true
		}
		b.view.Shelves = append(b.view.Shelves, shelf)
	}
	b.loose(cards, journeys, canonical, shelved)
	b.directory(directory, shelved)
	b.standing(followed, shelved)
	b.blackLibrary()
	return b.finish(followed), nil
}

// directory fills in Books being read that Hardcover knows but no live shelf holds.
func (b *caseBuilder) directory(directory map[int]adapters.Book, shelved map[int]bool) {
	loose := b.shelf(caseLooseShelf)
	ids := slices.Sorted(maps.Keys(b.reading))
	slices.SortStableFunc(ids, func(x, y int) int { return b.reading[y].At.Compare(b.reading[x].At) })
	for _, id := range ids {
		card := b.reading[id]
		if shelved[id] {
			continue
		}
		key := caseHardcoverID(id)
		if _, exists := b.view.Books[key]; exists {
			continue
		}
		book := &caseBook{ID: key, Title: caseTitle(card.Title), Author: card.Author, Variety: caseVariety(card.Title)}
		if entry, found := directory[id]; found {
			book.Pages = entry.Pages
		}
		book.Spine = book.Title
		b.fill(book, id)
		b.view.Books[key] = book
		loose.Books = append(loose.Books, key)
	}
}

// standing stands the Books that are here for a Reader the hub set up and
// that no shelf holds yet: a Book outside every followed Series, and a copy
// the hub has not tied to a Hardcover Book. The two Formats of such a copy
// are one Book when their titles and authors agree.
func (b *caseBuilder) standing(followed []store.CachedSeries, shelved map[int]bool) {
	if len(b.access.stand) == 0 {
		return
	}
	inSeries := make(map[int]bool)
	for _, series := range followed {
		for _, member := range series.Books {
			inSeries[member.Book.ID] = true
		}
	}
	titled := make(map[string]*caseBook)
	name := func(title, author string) string {
		return findKey(title) + "\x00" + strings.ToLower(strings.TrimSpace(author))
	}
	for id, book := range b.view.Books {
		if strings.HasPrefix(id, "c") {
			titled[name(book.Title, book.Author)] = book
		}
	}
	matched := matchesByCopy(b.reader.matches)
	var ids []string
	for _, copy := range b.access.stand {
		if id := matched[copyKey{copy.Source, copy.ItemID}].BookID; id != 0 {
			key := caseHardcoverID(id)
			// A Book of a followed Series stands on its shelf, or is finished.
			if _, exists := b.view.Books[key]; exists || shelved[id] || inSeries[id] {
				continue
			}
			book := &caseBook{ID: key, Title: caseTitle(copy.Title), Author: copy.Author, Variety: caseVariety(copy.Title)}
			if entry, found := b.h.caseCatalogBook(b.ctx, id); found {
				book.Title, book.Author, book.Pages = caseTitle(entry.Title), strings.Join(entry.Authors, ", "), entry.Pages
				book.Variety = caseVariety(entry.Title)
			}
			if book.Title == "" {
				continue
			}
			book.Spine = book.Title
			b.fill(book, id)
			if book.Finished || book.Ebook != caseHave && book.Audio != caseHave {
				continue
			}
			b.view.Books[key] = book
			ids = append(ids, key)
			continue
		}
		title := caseTitle(copy.Title)
		if title == "" {
			if title = strings.TrimSpace(copy.Title); title == "" {
				continue
			}
		}
		key := caseCopyID(copyKey{copy.Source, copy.ItemID})
		if _, exists := b.view.Books[key]; exists {
			continue
		}
		book := titled[name(title, copy.Author)]
		if book == nil {
			book = &caseBook{ID: key, Title: title, Spine: title, Author: copy.Author, Ebook: caseNone, Audio: caseNone,
				Variety: caseVariety(copy.Title), Cover: "/covers/" + key}
			b.h.shelf.show(key, copy.Title, copy.Author)
			titled[name(title, copy.Author)] = book
			b.view.Books[key] = book
			ids = append(ids, key)
		}
		link := ""
		for _, tile := range b.services {
			if tile.ID == copy.Source {
				link = itemLink(tile, copy.ReaderItem)
			}
		}
		switch {
		case copy.Source == absID && book.Audio != caseHave:
			book.Audio, book.Listen = caseHave, link
			book.Play = b.playItem([]store.BookMatch{{Source: absID, ItemID: copy.ItemID, Audiobook: "owned"}})
		case copy.Source == grimmoryID && book.Ebook != caseHave:
			book.Ebook, book.Read = caseHave, link
			book.Open = b.openItem([]store.BookMatch{{Source: grimmoryID, ItemID: copy.ItemID, Ebook: "owned"}})
		}
	}
	if len(ids) > 0 {
		shelf := b.shelf(caseLooseShelf)
		shelf.Books = append(shelf.Books, ids...)
	}
}

func (b *caseBuilder) shelf(id string) *caseShelf {
	for i := range b.view.Shelves {
		if b.view.Shelves[i].ID == id {
			return &b.view.Shelves[i]
		}
	}
	b.view.Shelves = append(b.view.Shelves, caseShelf{ID: id, Style: -1})
	return &b.view.Shelves[len(b.view.Shelves)-1]
}

// loose stands up the live Books that belong to no live Series: copies being
// read that the hub has not tied to a Hardcover Book, and Books on their way.
func (b *caseBuilder) loose(cards []continueCard, journeys []store.Journey, canonical map[string]int, shelved map[int]bool) {
	var ids []string
	for _, card := range cards {
		if card.BookID != 0 || card.Main == nil {
			continue
		}
		key := caseCopyID(card.Main.Key)
		b.h.shelf.show(key, card.Title, card.Author)
		book := &caseBook{ID: key, Title: caseTitle(card.Title), Author: card.Author, Reading: max(1, card.Main.Percent),
			Ebook: caseNone, Audio: caseNone, Variety: caseVariety(card.Title), Last: card.At, Cover: "/covers/" + key, Lead: "e"}
		if card.Main.Kind == "Audiobook" {
			book.Lead = "a"
		}
		if book.Title == "" {
			book.Title = card.Title
		}
		book.Spine = book.Title
		for _, copy := range []*readingCopy{card.Main, card.Other} {
			if copy == nil || copy.URL == "" {
				continue
			}
			if copy.Kind == "Audiobook" {
				book.Listen, book.Audio, book.Play = copy.URL, caseHave, b.playCopy(copy)
			} else {
				book.Read, book.Ebook = copy.URL, caseHave
			}
		}
		if q := card.Question; q != nil && len(q.Candidates) > 0 {
			candidate := q.Candidates[0]
			path, _, _ := strings.Cut(candidate.Yes, "?")
			what := "the ebook"
			if q.Format == "audiobook" {
				what = "the audiobook"
			}
			book.Ask = &caseAsk{Say: "Is this " + what + " of " + candidate.Title + "?", URL: path}
		}
		b.view.Books[key] = book
		ids = append(ids, key)
	}

	grouped := make(map[string][]store.Journey)
	var order []string
	for _, j := range journeys {
		if j.Hidden || canonical[j.ID] != 0 && shelved[canonical[j.ID]] {
			continue
		}
		if _, seen := grouped[j.BookKey]; !seen {
			order = append(order, j.BookKey)
		}
		grouped[j.BookKey] = append(grouped[j.BookKey], j)
	}
	var links map[string][]store.BookMatch
	for _, bookKey := range order {
		held, group := b.withHeld(nil, grouped[bookKey])
		if len(group) == 0 {
			continue
		}
		first := group[0]
		active := false
		var latest time.Time
		for _, j := range group {
			active = active || j.Stage != store.StageLibrary
			if j.Since.After(latest) {
				latest = j.Since
			}
		}
		if !active && b.now.Sub(latest) > caseArrivedFor {
			continue
		}
		key := caseLazyID(first.Book.ID)
		if id := canonical[first.ID]; id != 0 {
			key = caseHardcoverID(id)
		}
		if _, exists := b.view.Books[key]; exists {
			continue
		}
		title := caseTitle(first.Book.Title)
		if title == "" {
			title = first.Book.Title
		}
		if strings.TrimSpace(title) == "" {
			continue
		}
		book := &caseBook{ID: key, Title: title, Spine: title, Author: strings.Join(first.Book.Authors, ", "), Pages: first.Book.Pages,
			Ebook: caseNone, Audio: caseNone, Variety: caseVariety(title), Last: latest, Cover: "/covers/" + key}
		for _, format := range []string{"ebook", "audiobook"} {
			state := caseNone
			for _, j := range group {
				if j.Format != format {
					continue
				}
				switch j.Stage {
				case store.StageLibrary:
					state = caseHave
				case store.StageWanted:
					state = caseLook
				default:
					state = caseComing
				}
			}
			if store.Availability(held, format) == "owned" {
				state = caseHave
			}
			if format == "ebook" {
				book.Ebook = state
			} else {
				book.Audio = state
			}
		}
		book.Stage = caseStage(group)
		if book.Ebook == caseHave || book.Audio == caseHave {
			if links == nil && b.h.series != nil {
				links, _ = b.h.series.db.JourneyLinksByBook(b.ctx, b.h.series.journeySource)
			}
			book.Listen, book.Read = formatLinks(append(held, links[bookKey]...), b.services)
			book.Play = b.playItem(append(held, links[bookKey]...))
		}
		if b.admin && !b.h.shelf.wasRetried(key, b.now) {
			book.Fail = b.h.caseFailure(title, group, book.Ebook, book.Audio, b.now)
		}
		b.view.Books[key] = book
		ids = append(ids, key)
	}
	if len(ids) == 0 {
		return
	}
	// Failures first, then what is being read, then by how recently anything moved.
	rank := func(book *caseBook) int {
		switch {
		case book.Fail != "":
			return 0
		case book.Reading > 0:
			return 1
		case book.arriving():
			return 2
		}
		return 3
	}
	slices.SortStableFunc(ids, func(x, y string) int {
		a, c := b.view.Books[x], b.view.Books[y]
		if order := cmp.Compare(rank(a), rank(c)); order != 0 {
			return order
		}
		return c.Last.Compare(a.Last)
	})
	shelf := b.shelf(caseLooseShelf)
	shelf.Books = append(shelf.Books, ids...)
}

// finish orders the shelves, picks the Book the Reader is in and stacks the
// finished pile.
func (b *caseBuilder) finish(followed []store.CachedSeries) caseView {
	view := &b.view
	b.wear()
	var newest time.Time
	for _, book := range view.Books {
		if book.Reading > 0 && (view.Current == "" || book.Last.After(newest)) {
			view.Current, newest = book.ID, book.Last
		}
	}
	shelves := view.Shelves[:0]
	for _, shelf := range view.Shelves {
		if len(shelf.Books) > 0 {
			shelves = append(shelves, shelf)
		}
	}
	view.Shelves = shelves
	holds := func(shelf caseShelf) bool { return view.Current != "" && slices.Contains(shelf.Books, view.Current) }
	slices.SortStableFunc(view.Shelves, func(x, y caseShelf) int {
		switch {
		case holds(x) != holds(y):
			if holds(x) {
				return -1
			}
			return 1
		case (x.ID == caseLooseShelf) != (y.ID == caseLooseShelf):
			if x.ID == caseLooseShelf {
				return 1
			}
			return -1
		}
		return cmp.Or(y.Last.Compare(x.Last), strings.Compare(x.ID, y.ID))
	})

	type finished struct {
		caseFinished
		at time.Time
	}
	var pile []finished
	seen := make(map[int]bool)
	for _, series := range followed {
		for _, member := range series.Books {
			id := member.Book.ID
			if seen[id] || member.Compilation {
				continue
			}
			if position := b.reader.position(id); position.Finished {
				seen[id] = true
				title := caseTitle(member.Book.Title)
				pile = append(pile, finished{caseFinished{caseHardcoverID(id), spineTitle(title, caseSeriesName(series.Name)),
					caseStyle(series.ID), caseVariety(member.Book.Title)}, position.At})
			}
		}
	}
	slices.SortStableFunc(pile, func(x, y finished) int { return y.at.Compare(x.at) })
	view.PileTotal = len(pile)
	for _, entry := range pile[:min(len(pile), casePileLimit)] {
		view.Pile = append(view.Pile, entry.caseFinished)
	}
	return *view
}

// caseDown names the Services that are not answering, for the one small
// indicator the case shows Admins.
func caseDown(tiles []dashboardTile) []string {
	var down []string
	for _, tile := range tiles {
		switch tile.State {
		case "Unavailable", "Stale", "Unreachable":
			down = append(down, tile.Name)
		}
	}
	return down
}

func (h *Server) serveCase(w http.ResponseWriter, r *http.Request, cfg config, who reader, services []service) (caseView, bool) {
	view, err := h.bookcase(r, cfg, who, services)
	if err != nil {
		poll.LogFailure("build the bookcase", err)
		http.Error(w, "could not load the bookcase", http.StatusServiceUnavailable)
		return view, false
	}
	if view.Admin {
		view.Down = caseDown(h.dashboardTiles(who, services))
	}
	return view, true
}
