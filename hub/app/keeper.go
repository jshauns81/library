package app

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

const (
	KeeperOff     = "off"
	KeeperObserve = "observe"
	KeeperAct     = "act"

	DefaultKeeperRefileAfter = 6 * time.Hour
	DefaultKeeperGiveUpAfter = 72 * time.Hour

	keeperHeld      = "already_held"
	keeperRefile    = "refile_author"
	keeperGaveUp    = "gave_up"
	keeperFetchNext = "fetch_next"
	// keeperPause records that a later pass paused an author a refile added.
	keeperPause = "pause_author"

	keeperObserved = "observed" // observe mode: what act mode would do
	keeperStarted  = "started"  // act mode: recorded before the first write
	keeperDone     = "done"
	keeperNoRoute  = "no_route"
	keeperWaiting  = "waiting" // nothing to act on yet; checked again
	keeperError    = "error"
	keeperRetried  = "retried" // an Admin asked for another search
	// An Admin dismissed the Format. The Keeper never wants it again.
	keeperDismissed = "dismissed"

	keeperNotFound = "not_found_anywhere"

	// A Reader is in a Book once past this fraction and not finished.
	keeperProgress = 0.05
	// Attempts allowed for an action that is one repeatable LazyLibrarian command.
	keeperAttempts = 3
	// Source searches allowed in one pass. Each can take the adapter timeout
	// while the poll holds the LazyLibrarian slot.
	keeperSearches = 2
	// Writes the Keeper may send to LazyLibrarian in one pass, and the time
	// after which a pass starts nothing new. The pass holds the LazyLibrarian
	// slot that an Admin's Want this and bookcase actions wait for.
	keeperWrites   = 5
	keeperPassTime = 60 * time.Second
	// A library catalogue older than this no longer proves a copy is held.
	keeperShelfAge = 3 * time.Hour
	// Requests a refile may lose to a failing source before it has no route,
	// and the wait after the first failure. The wait doubles up to the cap.
	keeperRefileTries = 6
	keeperBackoff     = 30 * time.Minute
	keeperBackoffCap  = 12 * time.Hour
	// How long the Keeper looks in the index for an author whose addAuthor
	// reply never arrived.
	keeperLostAuthorAge = 24 * time.Hour
)

// KeeperOptions configures the Keeper. The zero value turns it off.
type KeeperOptions struct {
	Mode                     string
	RefileAfter, GiveUpAfter time.Duration
}

func ValidKeeperMode(mode string) bool {
	return mode == KeeperOff || mode == KeeperObserve || mode == KeeperAct
}

func (o KeeperOptions) withDefaults() KeeperOptions {
	if !ValidKeeperMode(o.Mode) {
		o.Mode = KeeperOff
	}
	if o.RefileAfter <= 0 {
		o.RefileAfter = DefaultKeeperRefileAfter
	}
	if o.GiveUpAfter <= 0 {
		o.GiveUpAfter = DefaultKeeperGiveUpAfter
	}
	return o
}

func (o KeeperOptions) enabled() bool { return o.Mode == KeeperObserve || o.Mode == KeeperAct }

type libraryShelves struct {
	ebook, audiobook *match.Shelf
	at               time.Time
}

// shelve keeps what a library catalogue holds for the Keeper's next pass.
func (h *seriesHub) shelve(id string, entries []adapters.CatalogBook) {
	if !h.keeper.enabled() {
		return
	}
	shelves := libraryShelves{ebook: match.NewShelf(), audiobook: match.NewShelf(), at: poll.NowUTC(h.clock)}
	for _, entry := range entries {
		ref := id + ":" + entry.ID
		if entry.Ebook == "owned" {
			shelves.ebook.Add(ref, entry.Identity())
		}
		if entry.Audiobook == "owned" {
			shelves.audiobook.Add(ref, entry.Identity())
		}
	}
	h.shelfMutex.Lock()
	defer h.shelfMutex.Unlock()
	if h.shelves == nil {
		h.shelves = make(map[string]libraryShelves)
	}
	h.shelves[id] = shelves
}

// formatShelves returns the shelves for one Format. It reports false until
// every configured library has a recent catalogue.
func (h *seriesHub) formatShelves(format string, now time.Time) ([]*match.Shelf, bool) {
	h.shelfMutex.RLock()
	defer h.shelfMutex.RUnlock()
	var result []*match.Shelf
	for _, catalog := range h.catalogs {
		if catalog.id != absID && catalog.id != grimmoryID {
			continue
		}
		shelves, found := h.shelves[catalog.id]
		if !found || now.Sub(shelves.at) > keeperShelfAge {
			return nil, false
		}
		if format == "audiobook" {
			result = append(result, shelves.audiobook)
		} else {
			result = append(result, shelves.ebook)
		}
	}
	return result, true
}

type keeperPass struct {
	h         *seriesHub
	ctx       context.Context
	mode      string
	now       time.Time
	decisions map[store.KeeperKey]store.KeeperDecision
	matches   map[int][]store.BookMatch
	lazyIDs   map[string]int
	rules     map[copyKey]copyRules

	found         map[[2]string]bool
	wantedAuthors map[string]string
	followed      []store.CachedSeries
	followedRead  bool
	searches      int
	lazyFailed    bool
	// writes counts the requests of this pass that change LazyLibrarian.
	writes   int
	deadline time.Time
	deferred string
}

// room reports whether the pass may still send a number of writes. Work that
// does not fit waits for the next pass.
func (p *keeperPass) room(writes int) bool {
	if p.writes+writes > keeperWrites {
		p.deferred = "write_limit"
		return false
	}
	return true
}

// spent reports whether the pass must start nothing new. It reads the wall
// clock: the limit is on the time the LazyLibrarian slot is really held.
func (p *keeperPass) spent() bool {
	if p.ctx.Err() != nil {
		return true
	}
	if p.h.lazyWaiting.Load() > 0 {
		// An Admin's request is waiting for the slot this pass holds.
		p.deferred = "admin_waiting"
		return true
	}
	if !time.Now().Before(p.deadline) {
		p.deferred = "time_limit"
		return true
	}
	return false
}

// keep runs the Keeper after a LazyLibrarian poll. The caller holds the
// LazyLibrarian slot, so no other write reaches the Service meanwhile.
func (h *seriesHub) keep(ctx context.Context, wanted []adapters.WantedBook) {
	if h.lazy == nil || h.journeySource == "" {
		return
	}
	limit := h.keeperPassTime
	if limit <= 0 {
		limit = keeperPassTime
	}
	p := &keeperPass{h: h, ctx: ctx, mode: h.keeper.Mode, now: poll.NowUTC(h.clock), deadline: time.Now().Add(limit)}
	if !ValidKeeperMode(p.mode) {
		p.mode = KeeperOff
	}
	defer func() {
		if p.deferred != "" {
			log.Printf("keeper pass deferred work reason=%s writes=%d", p.deferred, p.writes)
		}
	}()
	failed := func(err error) bool {
		if err != nil && ctx.Err() == nil {
			poll.LogFailure("keeper", err)
		}
		return err != nil
	}
	var err error
	if p.decisions, err = h.db.KeeperDecisions(ctx, h.journeySource); failed(err) {
		return
	}
	// An author the Keeper added must not stay active, whatever the mode is now.
	p.recoverAuthors(ctx)
	if !h.keeper.enabled() || failed(p.load(ctx)) {
		return
	}
	journeys, err := h.db.Journeys(ctx, h.journeySource, "")
	if failed(err) {
		return
	}
	byID := make(map[string]store.Journey, len(journeys))
	for _, j := range journeys {
		byID[j.ID] = j
	}
	seen := make(map[store.KeeperKey]bool)
	for _, book := range wanted {
		key := store.KeeperKey{BookID: book.Book.ID, Format: book.Format}
		if p.spent() {
			break
		}
		if book.State != store.StageWanted || book.Book.ID == "" || seen[key] {
			continue
		}
		seen[key] = true
		p.wanted(ctx, book, byID[store.JourneyBookKey(h.journeySource, book.Book.ID)+":"+book.Format])
	}
	if !p.spent() {
		if err := p.fetchNext(ctx); err != nil && ctx.Err() == nil {
			poll.LogFailure("keeper fetch next", err)
		}
	}
}

func (p *keeperPass) load(ctx context.Context) error {
	var err error
	if p.matches, err = p.h.db.Matches(ctx); err != nil {
		return err
	}
	p.lazyIDs = store.HardcoverByWantedItem(p.matches)
	answers, err := p.h.db.MatchAnswers(ctx, "", 0)
	p.rules = rulesByCopy(answers)
	return err
}

// settled reports whether the action must not run again for this Book and
// Format. Anything done in act mode stays done across restarts. A decision
// that was only observed is settled until the Keeper is allowed to act. An
// action that is one repeatable command may be sent again, a few times, when
// it failed or the hub stopped before the reply.
func (p *keeperPass) settled(key store.KeeperKey, repeatable bool) bool {
	d, found := p.decisions[key]
	switch {
	case !found, d.Outcome == keeperWaiting:
		return false
	case d.Outcome == keeperDismissed:
		return true
	case d.Mode == KeeperAct:
		unfinished := d.Outcome == keeperError || d.Outcome == keeperStarted
		return !(repeatable && p.mode == KeeperAct && unfinished && d.Attempts < keeperAttempts)
	default:
		return p.mode != KeeperAct
	}
}

// followedSeries reads the Followed series once in each pass.
func (p *keeperPass) followedSeries(ctx context.Context) ([]store.CachedSeries, error) {
	if !p.followedRead {
		followed, err := p.h.db.Followed(ctx)
		if err != nil {
			return nil, err
		}
		p.followed, p.followedRead = followed, true
	}
	return p.followed, nil
}

// record saves a decision made in the current mode and logs it once. An
// unchanged decision is neither saved nor logged again.
func (p *keeperPass) record(d store.KeeperDecision) error {
	d.Mode = p.mode
	return p.save(d, d.Outcome != keeperStarted)
}

// save stores a decision with the mode it carries.
func (p *keeperPass) save(d store.KeeperDecision, logged bool) error {
	previous, found := p.decisions[d.Key()]
	if found && previous.Mode == d.Mode && previous.Outcome == d.Outcome && previous.Reason == d.Reason &&
		previous.Detail == d.Detail && previous.Attempts == d.Attempts {
		return nil
	}
	// A shutdown must not lose the record of a write LazyLibrarian already took.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(p.ctx), store.Timeout)
	defer cancel()
	if err := p.h.db.RecordKeeperDecision(ctx, p.h.journeySource, d, p.now); err != nil {
		poll.LogFailure("save keeper decision", err)
		return err
	}
	d.UpdatedAt = p.now
	p.decisions[d.Key()] = d
	if logged {
		log.Printf("keeper action=%s format=%s mode=%s outcome=%s reason=%s book=%q",
			d.Action, d.Format, d.Mode, d.Outcome, d.Reason, d.BookID)
	}
	return nil
}

// fail records a write that LazyLibrarian did not confirm.
func (p *keeperPass) fail(d store.KeeperDecision, step string, err error) {
	failure := poll.LogFailure("keeper "+step, err)
	d.Outcome = keeperError
	d.Detail = strings.TrimSpace(d.Detail + " " + step + "=" + failure.Code)
	_ = p.record(d)
}

func (p *keeperPass) wanted(ctx context.Context, book adapters.WantedBook, journey store.Journey) {
	bookID, strong := p.hardcoverID(book, journey)
	ref, evidence, known := p.held(book.Book.Identity(), book.Format, bookID, strong)
	if !known {
		return
	}
	// An Admin who used Want this for a Format the library holds asked for
	// another copy. The Keeper leaves that request alone.
	if ref != "" && journey.Origin != store.WantedByAdmin {
		p.alreadyHeld(ctx, book, ref, evidence)
		return
	}
	if journey.ID == "" || journey.Hidden || journey.Stage != store.StageWanted {
		return
	}
	age := p.now.Sub(journey.Since)
	if book.Format == "ebook" && age > p.h.keeper.RefileAfter {
		p.refile(ctx, book, journey)
	}
	if age > p.h.keeper.GiveUpAfter {
		p.giveUp(ctx, book, journey)
	}
}

// hardcoverID returns the Hardcover Book a wanted record stands for. It is
// strong when LazyLibrarian names the Book itself or the hub matched the
// record on an identifier, and weak when the Match rests on title and author.
func (p *keeperPass) hardcoverID(book adapters.WantedBook, journey store.Journey) (id int, strong bool) {
	if id := book.Book.HardcoverID; id != 0 {
		return id, true
	}
	if id := journey.Book.HardcoverID; id != 0 {
		return id, true
	}
	id = p.lazyIDs[book.Book.ID]
	for _, item := range p.matches[id] {
		if item.Source == lazyLibrarianID && item.ItemID == book.Book.ID && match.StrongProvenance(item.Provenance) {
			return id, true
		}
	}
	return id, false
}

// ruledOut reports whether an answer about a library copy says it is not the
// Book: a Rejected pairing with it, or a Confirmed match to another Book.
func (p *keeperPass) ruledOut(source, item string, bookID int) bool {
	rule := p.rules[copyKey{source, item}]
	return bookID != 0 && (rule.rejected[bookID] || (rule.confirmed != 0 && rule.confirmed != bookID))
}

// held finds a library copy of one Format of a Book. It checks the library
// catalogues directly, then the Matches the hub already has, and counts a
// Match only when both the wanted record and the copy were matched to the
// Book on an identifier. The last result is false while a library catalogue
// is missing or old: nothing is known then, whatever the stored Matches say.
func (p *keeperPass) held(book match.Identity, format string, bookID int, strong bool) (ref, evidence string, known bool) {
	shelves, ready := p.h.formatShelves(format, p.now)
	if !ready {
		return "", "", false
	}
	skip := func(ref string) bool {
		source, item, _ := strings.Cut(ref, ":")
		return p.ruledOut(source, item, bookID)
	}
	for _, shelf := range shelves {
		if ref, evidence := shelf.Holds(book, skip); ref != "" {
			return ref, evidence, true
		}
	}
	if bookID == 0 || !strong {
		return "", "", true
	}
	for _, copy := range p.matches[bookID] {
		state := copy.Ebook
		if format == "audiobook" {
			state = copy.Audiobook
		}
		if state == "owned" && copy.Source != lazyLibrarianID && match.StrongProvenance(copy.Provenance) &&
			!p.ruledOut(copy.Source, copy.ItemID, bookID) {
			return copy.Source + ":" + copy.ItemID, "matched_copy", true
		}
	}
	return "", "", true
}

func (p *keeperPass) alreadyHeld(ctx context.Context, book adapters.WantedBook, ref, evidence string) {
	d := store.KeeperDecision{BookID: book.Book.ID, Format: book.Format, Action: keeperHeld,
		Title: book.Book.Title, Reason: evidence, Detail: "copy=" + ref}
	if p.settled(d.Key(), true) {
		return
	}
	if p.mode != KeeperAct {
		d.Outcome = keeperObserved
		_ = p.record(d)
		return
	}
	if !p.room(1) {
		return
	}
	if previous := p.decisions[d.Key()]; previous.Mode == KeeperAct {
		d.Attempts = previous.Attempts
	}
	d.Outcome, d.Attempts = keeperStarted, d.Attempts+1
	if p.record(d) != nil {
		return
	}
	p.writes++
	if err := p.h.lazy.Unqueue(ctx, book.Book.ID, book.Format); err != nil {
		p.fail(d, "unqueue", err)
		return
	}
	d.Outcome = keeperDone
	_ = p.record(d)
}

// giveUp marks the Journey as failed once every route has been tried. It
// writes only to the hub. It happens once for each time the Format stays
// Wanted: a Format that was found, failed and became Wanted again starts a
// new wait, and the Keeper may give up on it again.
func (p *keeperPass) giveUp(ctx context.Context, book adapters.WantedBook, journey store.Journey) {
	d := store.KeeperDecision{BookID: book.Book.ID, Format: book.Format, Action: keeperGaveUp,
		Title: book.Book.Title, Reason: keeperNotFound, Detail: "since=" + journey.Since.UTC().Format(time.RFC3339)}
	switch previous := p.decisions[d.Key()]; {
	case previous.Outcome == keeperRetried:
		if p.now.Sub(previous.UpdatedAt) <= p.h.keeper.GiveUpAfter {
			return
		}
	case previous.Detail != d.Detail:
		// The earlier decision was about an earlier wait.
	case p.settled(d.Key(), false):
		return
	}
	if book.Format == "ebook" {
		refile, tried := p.decisions[store.KeeperKey{BookID: d.BookID, Format: d.Format, Action: keeperRefile}]
		// A refile that waits for its source has not been tried yet.
		if !tried || refile.Outcome == keeperWaiting || (p.mode == KeeperAct && refile.Mode != KeeperAct) {
			return
		}
		// A refile gets the same wait the first search had.
		if (refile.Outcome == keeperDone || refile.Outcome == keeperObserved) && p.now.Sub(refile.UpdatedAt) <= p.h.keeper.RefileAfter {
			return
		}
	}
	if p.mode != KeeperAct {
		d.Outcome = keeperObserved
		_ = p.record(d)
		return
	}
	if err := p.h.db.GiveUpJourney(ctx, journey.ID, keeperNotFound); err != nil {
		poll.LogFailure("keeper give up", err)
		return
	}
	d.Outcome = keeperDone
	_ = p.record(d)
}
