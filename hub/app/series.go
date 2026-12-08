package app

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

const (
	seriesRefresh     = 24 * time.Hour
	seriesPreviewTTL  = 7 * 24 * time.Hour
	seriesLoadTimeout = 2 * time.Minute
)

var errSeriesLoading = errors.New("series is loading")

type seriesLoad struct {
	err     error
	retryAt time.Time
}

type seriesDirectory interface {
	Search(context.Context, string) ([]adapters.SeriesInfo, error)
	Series(context.Context, int) (adapters.Series, error)
}

type seriesCatalog struct {
	id    string
	scan  bool
	fetch func(context.Context, matchIndex, func(adapters.CatalogBook)) error
}

type seriesHub struct {
	clock          poll.Clock
	journeySource  string
	db             *store.Store
	source         seriesDirectory
	catalogs       []seriesCatalog
	lazy           *adapters.LazyLibrarian
	keeper         KeeperOptions
	keeperPassTime time.Duration // zero means keeperPassTime
	shelfMutex     sync.RWMutex
	shelves        map[string]libraryShelves
	bridge         *adapters.BookBridgeProgress
	model          *modelService
	wake           chan struct{}
	lazyWake       chan struct{}
	lazySlot       chan struct{}
	// lazyWaiting counts the Admin requests waiting for the slot.
	lazyWaiting    atomic.Int32
	observations   poll.JourneyObservers
	observerHealth poll.ObserverHealth

	loads     chan int
	loadMutex sync.Mutex
	loading   map[int]seriesLoad

	matchMutex       sync.Mutex
	readingSnapshots func() map[string]adapters.Data
	bridgeSource     string
	readingCopies    map[copyKey]adapters.CatalogBook
	bridgeMutex      sync.RWMutex
	bridgeCopies     map[string]map[string]adapters.ReadPosition
	positions        map[string]map[int]adapters.ReadPosition

	// The bookcase reads these; see bookcase_routes.go.
	owned     ownedIndex
	refreshes atomic.Int64
	bl        *adapters.BLCatalog
	// lazyHardcoverIDs says LazyLibrarian names Books by Hardcover Book ID,
	// so a Book it has no record of yet can be added by that ID.
	lazyHardcoverIDs bool
}

func newSeriesHub(ctx context.Context, db *store.Store, clients upstreamClients, clock poll.Clock) (*seriesHub, error) {
	h := &seriesHub{clock: clock, db: db, wake: make(chan struct{}, 1), lazySlot: make(chan struct{}, 1),
		lazyWake: make(chan struct{}, 1),
		loads:    make(chan int, 8), loading: make(map[int]seriesLoad),
		positions: make(map[string]map[int]adapters.ReadPosition), bridgeCopies: make(map[string]map[string]adapters.ReadPosition)}
	u := clients.upstreams
	h.bl = clients.bl
	h.lazyHardcoverIDs = u.LazyHardcoverIDs
	h.model = newModelService(u)
	if h.model != nil {
		health, err := db.ModelHealth(ctx, h.model.configKey)
		if err != nil {
			return nil, err
		}
		h.model.health.Store(&health)
	}
	if strings.TrimSpace(u.HardcoverToken) != "" {
		source, err := adapters.NewHardcover(adapters.HardcoverEndpoint, u.HardcoverToken, u.Timeout)
		if err == nil {
			h.source = source
		} else {
			h.observerHealth.Record(poll.HardcoverObserver, err)
		}
	}

	keys := make(map[string]string, len(clients.jobs))
	for _, job := range clients.jobs {
		keys[job.id] = job.sourceKey
	}
	register := func(id string, fetch func(context.Context, matchIndex, func(adapters.CatalogBook)) error) {
		h.catalogs = append(h.catalogs, seriesCatalog{id: id, fetch: fetch})
	}
	if a := clients.abs; a != nil {
		register(absID, func(ctx context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
			return a.Catalog(ctx, emit)
		})
	}
	if g := clients.grimmory; g != nil {
		register(grimmoryID, func(ctx context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
			return g.Catalog(ctx, emit)
		})
	}
	h.journeySource = keys[lazyLibrarianID]
	if u.GrimmoryBookdrop {
		switch {
		case u.GrimmoryURL == "":
			h.observerHealth.Record(poll.BookdropObserver, adapters.Failure{Code: "bookdrop_configuration"})
		case clients.grimmory == nil:
			h.observerHealth.Record(poll.BookdropObserver, adapters.Failure{Code: "invalid_base_url"})
		default:
			h.observations.Bookdrop = clients.grimmory.PendingBookdrop
			h.observations.BookdropCount = clients.grimmory.BookdropPendingCount
		}
	}
	if u.SyncthingURL != "" {
		s, err := adapters.NewSyncthing(u.SyncthingURL, u.SyncthingAPIKey, u.SyncthingFolders, u.Timeout)
		if err == nil {
			h.observations.Syncthing = s.Transfers
		} else {
			h.observerHealth.Record(poll.SyncthingObserver, err)
		}
	}
	if l := clients.lazy; l != nil {
		if u.LazyAPIKey != "" {
			h.lazy = l
		}
		register(lazyLibrarianID, func(ctx context.Context, index matchIndex, emit func(adapters.CatalogBook)) error {
			return l.Catalog(ctx, index.IncludesAuthor, emit)
		})
	}
	if u.BookBridgeProgressReaders != "" {
		var err error
		switch {
		case u.BookBridgeURL == "":
			err = adapters.Failure{Code: "bridge_configuration"}
		case clients.bridge == nil:
			err = adapters.Failure{Code: "invalid_base_url"}
		default:
			h.bridge, err = clients.bridge.Progress(u.BookBridgeProgressReaders, u.BookBridgeRemoteAuthHeader, u.Timeout)
			h.bridgeSource = hashSource(strings.TrimRight(u.BookBridgeURL, "/"), u.BookBridgeRemoteAuthHeader)
		}
		if err != nil {
			h.observerHealth.Record(poll.BridgeObserver, err)
		}
	}

	for _, source := range []struct {
		id, base string
		identity []string
	}{
		{id: absID, base: u.ABSURL},
		{id: grimmoryID, base: u.GrimmoryURL, identity: []string{u.GrimmoryUsername}},
		{id: lazyLibrarianID, base: u.LazyLibrarianURL},
	} {
		var legacy []string
		if source.base != "" {
			// Older series Matches hashed the URL before trimming a slash.
			legacy = []string{hashSource(source.base, source.identity...),
				hashSource(strings.TrimRight(source.base, "/")+"/", source.identity...)}
		}
		if err := db.CheckMatchSource(ctx, source.id, keys[source.id], legacy...); err != nil {
			return nil, err
		}
	}
	return h, nil
}

func (h *seriesHub) run(ctx context.Context, clock poll.Clock, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultLibraryInterval
	}
	attempts := make(map[int]time.Time)
	poll.Schedule(ctx, clock, min(interval, time.Hour), h.wake, func(ctx context.Context) error {
		err := h.refresh(ctx, func() time.Time { return poll.NowUTC(clock) }, attempts)
		if err != nil && ctx.Err() == nil {
			poll.LogFailure("refresh followed series", err)
		}
		return err
	})
}

func (h *seriesHub) signal() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (h *seriesHub) lookup(ctx context.Context, id int, allowFetch bool) (store.CachedSeries, error) {
	entry, err := h.db.GetSeries(ctx, id)
	if err == nil && allowFetch && h.source != nil && entry.Picking < adapters.SeriesPicking {
		// An earlier release chose these Books by another rule. Show the copy
		// while the current rule fetches the Series again in the background.
		_ = h.queueSeries(id)
	}
	if !errors.Is(err, store.ErrNotFound) || !allowFetch || h.source == nil {
		return entry, err
	}

	return entry, h.queueSeries(id)
}

// seriesStale reports whether a cached Series should be fetched again: it is a
// day old, or an earlier release chose its Books by another rule.
func seriesStale(entry store.CachedSeries, now time.Time) bool {
	return now.Sub(entry.FetchedAt) >= seriesRefresh || entry.Picking < adapters.SeriesPicking
}

func (h *seriesHub) queueSeries(id int) error {
	h.loadMutex.Lock()
	defer h.loadMutex.Unlock()
	now := poll.NowUTC(h.clock)
	for key, state := range h.loading {
		if !state.retryAt.IsZero() && !now.Before(state.retryAt) {
			delete(h.loading, key)
		}
	}
	if state, ok := h.loading[id]; ok {
		return state.err
	}
	select {
	case h.loads <- id:
		h.loading[id] = seriesLoad{err: errSeriesLoading}
		return errSeriesLoading
	default:
		return adapters.Failure{Code: "series_queue_full", Status: http.StatusServiceUnavailable}
	}
}

func (h *seriesHub) loadPreviews(ctx context.Context) {
	for ctx.Err() == nil && h.loadNextPreview(ctx) {
	}
}

func (h *seriesHub) loadNextPreview(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case id := <-h.loads:
		fetchCtx, cancel := context.WithTimeout(ctx, seriesLoadTimeout)
		err := h.loadPreview(fetchCtx, id)
		cancel()
		h.loadMutex.Lock()
		if err == nil {
			delete(h.loading, id)
		} else {
			h.loading[id] = seriesLoad{err: err, retryAt: poll.NowUTC(h.clock).Add(10 * time.Second)}
		}
		h.loadMutex.Unlock()
		return true
	}
}

func (h *seriesHub) loadPreview(ctx context.Context, id int) error {
	// Recheck freshness after the request that queued this load.
	now := poll.NowUTC(h.clock)
	entry, err := h.db.GetSeries(ctx, id)
	if err == nil && !seriesStale(entry, now) ||
		err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	value, err := h.source.Series(ctx, id)
	if ctx.Err() == nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		h.observerHealth.Record(poll.HardcoverObserver, err)
	}
	if err != nil {
		return err
	}
	err = h.db.SaveSeries(ctx, value, now)
	if err != nil && ctx.Err() == nil {
		poll.LogFailure("save series preview", err)
	}
	return err
}

func (h *seriesHub) refresh(ctx context.Context, observedAt func() time.Time, attempts map[int]time.Time) error {
	now := observedAt()
	if err := h.db.ExpireJourneys(ctx, now); err != nil {
		return err
	}
	if err := h.db.ExpireSeriesPreviews(ctx, now.Add(-seriesPreviewTTL)); err != nil {
		return err
	}
	followed, err := h.db.Followed(ctx)
	if err != nil {
		return err
	}
	var bridgeErr error
	if h.bridge != nil {
		bridgeErr = h.pollBridge(ctx, observedAt)
	}
	var nearby map[copyKey][]adapters.Book
	if h.model != nil {
		nearby = make(map[copyKey][]adapters.Book)
	}
	prepared, discovered, discoveryErr := h.discoverReading(ctx, followed, nearby, now)
	observedHardcover := discovered != nil || discoveryErr != nil
	hardcoverErr := discoveryErr
	defer func() {
		if observedHardcover && ctx.Err() == nil {
			h.observerHealth.Record(poll.HardcoverObserver, hardcoverErr)
		}
	}()
	if len(discovered) != 0 {
		followed, err = h.db.Followed(ctx)
		if err != nil {
			return err
		}
	}
	for i := range followed {
		entry := &followed[i]
		if h.source == nil || !seriesStale(*entry, now) || now.Sub(attempts[entry.ID]) < time.Hour {
			continue
		}
		attempts[entry.ID] = now
		fetchCtx, cancel := context.WithTimeout(ctx, seriesLoadTimeout)
		value, err := h.source.Series(fetchCtx, entry.ID)
		cancel()
		observedHardcover = true
		if err != nil && poll.SafeFailure(err).Code != "series_not_found" {
			hardcoverErr = errors.Join(hardcoverErr, err)
		}
		if err != nil {
			continue
		}
		if err := h.db.SaveSeries(ctx, value, now); err != nil {
			return err
		}
		entry.Series = value
	}
	index := indexSeries(followed)
	for _, book := range discovered {
		indexReadingBook(index, book)
	}
	targets, err := h.journeyTargets(ctx, index)
	if err != nil {
		return err
	}
	var modelBooks *modelCatalogue
	if h.model != nil {
		active := make(map[copyKey]bool)
		for key := range h.activeCopies() {
			active[key] = true
		}
		modelBooks = proposalCatalogue(followed, nearby, active)
	}
	var workers sync.WaitGroup
	var failed atomic.Bool
	for _, catalog := range h.catalogs {
		if cached, ok := prepared[catalog.id]; ok {
			catalog = cached
		}
		workers.Go(func() {
			if err := h.refreshMatches(ctx, catalog, index, targets, modelBooks, observedAt); err != nil && ctx.Err() == nil {
				poll.LogFailure("match followed series "+catalog.id, err)
				failed.Store(true)
			}
		})
	}
	workers.Wait()
	h.refreshes.Add(1)
	var matchErr error
	if failed.Load() {
		matchErr = errors.New("could not refresh Matches")
	}
	if h.bridge != nil && ctx.Err() == nil {
		bridgeErr = errors.Join(bridgeErr, h.matchBridge(ctx))
		h.observerHealth.Record(poll.BridgeObserver, bridgeErr)
	}
	return errors.Join(matchErr, bridgeErr, discoveryErr, ctx.Err())
}

func (h *seriesHub) refreshMatches(ctx context.Context, catalog seriesCatalog, index matchIndex, targets journeyTargets, modelBooks *modelCatalogue, observedAt func() time.Time) error {
	library := catalog.id == absID || catalog.id == grimmoryID
	if catalog.id == lazyLibrarianID {
		if err := h.acquireLazy(ctx); err != nil {
			return err
		}
		defer h.releaseLazy()
	}
	var entries []adapters.CatalogBook
	answers, err := h.db.MatchAnswers(ctx, catalog.id, 0)
	if err != nil {
		return err
	}
	scanned := catalog.scan || index.Len() != 0 || len(answers) != 0 ||
		(library && (len(targets.byAlias)+len(targets.byBook) != 0 || h.keeper.enabled()))
	if scanned {
		if err := catalog.fetch(ctx, index, func(book adapters.CatalogBook) { entries = append(entries, book) }); err != nil {
			return err
		}
		h.owned.note(catalog.id, entries)
		if library {
			h.shelve(catalog.id, entries)
		}
	}

	// An answer may have been submitted while the Service catalogue was loading.
	h.matchMutex.Lock()
	defer h.matchMutex.Unlock()
	answers, err = h.db.MatchAnswers(ctx, catalog.id, 0)
	if err != nil {
		return err
	}
	rules := rulesByCopy(answers)
	var matches []store.BookMatch
	var proposals []store.MatchProposal
	var modelEvaluations []store.ModelEvaluation
	var modelUndos map[string]map[int]bool
	if library && modelBooks != nil {
		modelUndos, err = h.db.ModelUndos(ctx, catalog.id)
		if err != nil {
			return err
		}
	}
	seen := make(map[string]bool)
	issues := make(map[store.MatchIssue]bool)
	var arrived map[string][]string
	var arrivals map[string][]store.Arrival
	if library && scanned {
		arrived, err = h.db.ArrivedCopies(ctx, h.journeySource, catalog.id)
		if err != nil {
			return err
		}
		arrivals = make(map[string][]store.Arrival)
	}
	for _, entry := range entries {
		if seen[entry.ID] {
			continue
		}
		seen[entry.ID] = true
		key := copyKey{catalog.id, entry.ID}
		rule := rules[key]
		decision := rule.resolve(index, entry.Identity())
		var modelKey string
		var preferred int
		var modelWaiting bool
		ruleCandidates := maps.Clone(decision.Candidates)
		if library && modelBooks != nil && decision.ID == 0 {
			evidence := modelBooks.evidence(key, entry, rule, decision)
			var evaluated store.ModelEvaluation
			decision, evaluated, preferred, err = h.model.decision(ctx, h.db, key, evidence, decision, modelUndos[entry.ID])
			if err != nil {
				return err
			}
			modelKey, modelWaiting = evaluated.Proposal.Key, evaluated.Pending
			if modelKey != "" {
				modelEvaluations = append(modelEvaluations, evaluated)
			}
		}
		if library && decision.ID == 0 && len(decision.Candidates) == 0 && !modelWaiting {
			decision = authorOnly(index, entry.Authors, rule)
		}
		copy := store.BookMatch{BookID: decision.ID, Source: catalog.id, ItemID: entry.ID,
			Ebook: entry.Ebook, Audiobook: entry.Audiobook, Provenance: decision.Provenance}
		if decision.ID != 0 {
			matches = append(matches, copy)
		}
		for candidate := range decision.Candidates {
			// A model pick added to a rule issue did not cause that issue.
			if decision.Issue != "" && ruleCandidates[candidate] {
				issues[store.MatchIssue{BookID: candidate, Source: catalog.id, Reason: decision.Issue}] = true
			}
			if library {
				proposal := copy
				proposal.BookID, proposal.Provenance = candidate, decision.Evidence
				proposals = append(proposals, store.MatchProposal{BookMatch: proposal, Title: entry.Title,
					Author: strings.Join(entry.Authors, ", "), ModelKey: modelKey, Preferred: candidate == preferred})
			}
		}
		for _, id := range arrived[entry.ID] {
			arrivals[id] = append(arrivals[id], store.Arrival{ItemID: entry.ID, Ebook: entry.Ebook == "owned", Audiobook: entry.Audiobook == "owned"})
		}
		if library && decision.Issue != match.Ambiguous && (decision.ID != 0 || (len(rule.rejected) == 0 && !modelWaiting && preferred == 0)) {
			targets.match(entry, decision.ID, arrivals)
		}
	}
	err = h.db.SaveMatchResults(ctx, catalog.id, store.MatchResults{
		Items: matches, Issues: issues, Journeys: arrivals, Proposals: proposals, Evaluated: index.IDs(),
		ModelEnabled: library && modelBooks != nil, ModelEvaluations: modelEvaluations,
	}, observedAt())
	if err == nil && len(modelEvaluations) != 0 {
		if health := h.model.health.Load(); health == nil || health.UnavailableSince.IsZero() {
			h.model.signal()
		}
	}
	return err
}

func (h *seriesHub) refreshBridge(ctx context.Context, _ matchIndex) error {
	return errors.Join(h.pollBridge(ctx, func() time.Time { return poll.NowUTC(h.clock) }), h.matchBridge(ctx))
}

func (h *seriesHub) matchBridge(ctx context.Context) error {
	matches, err := h.db.Matches(ctx)
	if err != nil {
		return err
	}
	ids := make(map[string]int)
	for bookID, items := range matches {
		for _, item := range items {
			if key := bridgeItemID(item); key != "" {
				ids[key] = bookID
			}
		}
	}
	journeys, err := h.db.Journeys(ctx, h.journeySource, "")
	if err != nil {
		return err
	}
	if len(journeys) > 0 {
		links, err := h.db.JourneyLinksByBook(ctx, h.journeySource)
		if err != nil {
			return err
		}
		byKey := make(map[string][]store.Journey)
		for _, j := range journeys {
			byKey[j.BookKey] = append(byKey[j.BookKey], j)
		}
		lazyIDs := store.HardcoverByWantedItem(matches)
		for key, copies := range links {
			id := journeyHardcoverID(byKey[key], lazyIDs)
			if id == 0 {
				continue
			}
			for _, copy := range copies {
				if item := bridgeItemID(copy); item != "" && ids[item] == 0 {
					ids[item] = id
				}
			}
		}
	}
	h.bridgeMutex.Lock()
	defer h.bridgeMutex.Unlock()
	if h.positions == nil {
		h.positions = make(map[string]map[int]adapters.ReadPosition)
	}
	for reader, copies := range h.bridgeCopies {
		positions := make(map[int]adapters.ReadPosition)
		for copy, position := range copies {
			id := ids[copy]
			if id != 0 {
				positions[id] = combinedPosition(positions[id], position)
			}
		}
		h.positions[reader] = positions
	}
	return nil
}

func combinedPosition(a, b adapters.ReadPosition) adapters.ReadPosition {
	a.Fraction = max(a.Fraction, b.Fraction)
	a.Finished = a.Finished || b.Finished
	if b.At.After(a.At) {
		a.At = b.At
	}
	if !b.Since.IsZero() && (a.Since.IsZero() || b.Since.Before(a.Since)) {
		a.Since = b.Since
	}
	return a
}

func (h *seriesHub) pollBridge(ctx context.Context, now func() time.Time) error {
	var failures []error
	for _, reader := range h.bridge.Readers() {
		positions, err := h.bridge.CopyPositions(ctx, reader)
		if err == nil {
			err = h.db.SaveBridgePositions(ctx, h.bridgeSource, reader, positions, now())
		}
		if err == nil {
			positions, err = h.db.BridgePositions(ctx, h.bridgeSource, reader)
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		h.bridgeMutex.Lock()
		if h.bridgeCopies == nil {
			h.bridgeCopies = make(map[string]map[string]adapters.ReadPosition)
		}
		h.bridgeCopies[reader] = positions
		h.bridgeMutex.Unlock()
	}
	return errors.Join(failures...)
}

func bridgeItemID(match store.BookMatch) string {
	switch match.Source {
	case absID:
		return match.ItemID
	case grimmoryID:
		return "booklore:" + match.ItemID
	default:
		return ""
	}
}

func (h *seriesHub) acquireLazy(ctx context.Context) error {
	select {
	case h.lazySlot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *seriesHub) releaseLazy() { <-h.lazySlot }

// acquireLazyAdmin takes the slot for an Admin's request. A Keeper pass that
// holds the slot starts nothing new while a request waits.
func (h *seriesHub) acquireLazyAdmin(ctx context.Context) error {
	h.lazyWaiting.Add(1)
	defer h.lazyWaiting.Add(-1)
	return h.acquireLazy(ctx)
}

func (h *seriesHub) setFollowed(ctx context.Context, id int, follow bool) error {
	// Refresh uses a snapshot of the followed IDs. Waking it schedules a
	// fresh snapshot even when the current pass is still matching books.
	if err := h.db.SetFollowed(ctx, id, follow); err != nil {
		return err
	}
	h.signal()
	return nil
}

func (h *seriesHub) want(ctx context.Context, seriesID int, book adapters.CatalogBook, format string) (int, error) {
	if h.lazy == nil {
		return http.StatusServiceUnavailable, errors.New("LazyLibrarian is unavailable")
	}
	if err := h.acquireLazyAdmin(ctx); err != nil {
		return http.StatusServiceUnavailable, errors.New("LazyLibrarian is busy")
	}
	defer h.releaseLazy()
	return h.wantHeld(ctx, seriesID, book, format, store.WantedByAdmin)
}

// wantHeld queues one Format while the caller holds the LazyLibrarian slot.
// The origin records who asked, an Admin or the Keeper.
func (h *seriesHub) wantHeld(ctx context.Context, seriesID int, book adapters.CatalogBook, format, origin string) (int, error) {
	if !adapters.EnglishISBNs(book.ISBNs...) {
		// The library holds English ebooks and audiobooks only.
		return http.StatusUnprocessableEntity, errors.New("only English Books are wanted")
	}
	followed, err := h.db.Follows(ctx, seriesID)
	if err != nil {
		return http.StatusInternalServerError, errors.New("could not load followed series")
	}
	if !followed {
		return http.StatusNotFound, errors.New("series is not followed")
	}
	matches, err := h.db.Matches(ctx)
	if err != nil {
		return http.StatusInternalServerError, errors.New("could not load matches")
	}
	formatState := store.Availability(matches[book.HardcoverID], format)
	if formatState != "missing" {
		return http.StatusSeeOther, nil
	}
	itemID := store.WantedItem(matches[book.HardcoverID])
	if itemID == "" {
		return http.StatusConflict, errors.New("no unambiguous LazyLibrarian match for this book")
	}
	if h.journeySource != "" {
		journeys, err := h.db.Journeys(ctx, h.journeySource, store.JourneyBookKey(h.journeySource, itemID))
		if err != nil {
			return http.StatusInternalServerError, errors.New("could not load Journeys")
		}
		if journeyAvailability(nil, journeys, format) != "missing" {
			return http.StatusSeeOther, nil
		}
	}
	if err := h.lazy.Queue(ctx, itemID, format); err != nil {
		poll.LogFailure("queue "+lazyLibrarianID, err)
		return http.StatusBadGateway, errors.New("LazyLibrarian did not confirm Want this")
	}
	book.ID = itemID
	want := adapters.WantedBook{Book: book, Format: format, State: store.StageWanted}
	if err := h.db.RecordWanted(ctx, h.journeySource, want, origin, poll.NowUTC(h.clock)); err != nil {
		poll.LogFailure("save queued format "+lazyLibrarianID, err)
		h.signal()
	}
	select {
	case h.lazyWake <- struct{}{}:
	default:
	}
	return http.StatusSeeOther, nil
}
