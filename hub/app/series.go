package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jshauns81/library/hub/adapters"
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
	fetch func(context.Context, matchIndex, func(adapters.CatalogBook)) error
}

type seriesHub struct {
	clock          poll.Clock
	journeySource  string
	db             *store.Store
	source         seriesDirectory
	catalogs       []seriesCatalog
	lazy           *adapters.LazyLibrarian
	bridge         *adapters.BookBridgeProgress
	wake           chan struct{}
	lazyWake       chan struct{}
	lazySlot       chan struct{}
	observations   poll.JourneyObservers
	observerHealth poll.ObserverHealth

	loads     chan int
	loadMutex sync.Mutex
	loading   map[int]seriesLoad

	bridgeMutex sync.RWMutex
	positions   map[string]map[int]adapters.ReadPosition
}

func newSeriesHub(ctx context.Context, db *store.Store, clients upstreamClients, clock poll.Clock) (*seriesHub, error) {
	h := &seriesHub{clock: clock, db: db, wake: make(chan struct{}, 1), lazySlot: make(chan struct{}, 1),
		lazyWake: make(chan struct{}, 1),
		loads:    make(chan int, 8), loading: make(map[int]seriesLoad),
		positions: make(map[string]map[int]adapters.ReadPosition)}
	u := clients.upstreams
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
		h.catalogs = append(h.catalogs, seriesCatalog{id, fetch})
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
	if !errors.Is(err, store.ErrNotFound) || !allowFetch || h.source == nil {
		return entry, err
	}

	h.loadMutex.Lock()
	defer h.loadMutex.Unlock()
	now := poll.NowUTC(h.clock)
	for key, state := range h.loading {
		if !state.retryAt.IsZero() && !now.Before(state.retryAt) {
			delete(h.loading, key)
		}
	}
	if state, ok := h.loading[id]; ok {
		return store.CachedSeries{}, state.err
	}
	select {
	case h.loads <- id:
		h.loading[id] = seriesLoad{err: errSeriesLoading}
		return store.CachedSeries{}, errSeriesLoading
	default:
		return store.CachedSeries{}, adapters.Failure{Code: "series_queue_full", Status: http.StatusServiceUnavailable}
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
	// A request may have missed the cache just before an earlier load saved it.
	if _, err := h.db.GetSeries(ctx, id); !errors.Is(err, store.ErrNotFound) {
		return err
	}
	value, err := h.source.Series(ctx, id)
	if ctx.Err() == nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		h.observerHealth.Record(poll.HardcoverObserver, err)
	}
	if err != nil {
		return err
	}
	err = h.db.SaveSeries(ctx, value, poll.NowUTC(h.clock))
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
	for i := range followed {
		entry := &followed[i]
		if h.source == nil || now.Sub(entry.FetchedAt) < seriesRefresh || now.Sub(attempts[entry.ID]) < time.Hour {
			continue
		}
		attempts[entry.ID] = now
		fetchCtx, cancel := context.WithTimeout(ctx, seriesLoadTimeout)
		value, err := h.source.Series(fetchCtx, entry.ID)
		cancel()
		if ctx.Err() == nil {
			h.observerHealth.Record(poll.HardcoverObserver, err)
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
	targets, err := h.journeyTargets(ctx, index)
	if err != nil {
		return err
	}
	var workers sync.WaitGroup
	var failed atomic.Bool
	for _, catalog := range h.catalogs {
		workers.Go(func() {
			if err := h.refreshMatches(ctx, catalog, index, targets, observedAt); err != nil && ctx.Err() == nil {
				poll.LogFailure("match followed series "+catalog.id, err)
				failed.Store(true)
			}
		})
	}
	workers.Wait()
	var matchErr error
	if failed.Load() {
		matchErr = errors.New("could not refresh Matches")
	}
	if h.bridge != nil && ctx.Err() == nil {
		err := h.refreshBridge(ctx, index)
		if ctx.Err() == nil {
			h.observerHealth.Record(poll.BridgeObserver, err)
		}
		return errors.Join(matchErr, err)
	}
	return errors.Join(matchErr, ctx.Err())
}

func (h *seriesHub) refreshMatches(ctx context.Context, catalog seriesCatalog, index matchIndex, targets journeyTargets, observedAt func() time.Time) error {
	library := catalog.id == absID || catalog.id == grimmoryID
	if catalog.id == lazyLibrarianID {
		if err := h.acquireLazy(ctx); err != nil {
			return err
		}
		defer h.releaseLazy()
	}
	var matches []store.BookMatch
	seen := make(map[string]bool)
	issues := make(map[store.MatchIssue]bool)
	var arrivals map[string][]store.Arrival
	if index.Len() != 0 || (library && len(targets.byAlias)+len(targets.byBook) != 0) {
		var arrived map[string][]string
		if library {
			var err error
			arrived, err = h.db.ArrivedCopies(ctx, h.journeySource, catalog.id)
			if err != nil {
				return err
			}
			arrivals = make(map[string][]store.Arrival)
		}
		err := catalog.fetch(ctx, index, func(entry adapters.CatalogBook) {
			decision := index.Resolve(entry.Identity())
			if decision.ID != 0 && !seen[entry.ID] {
				matches = append(matches, store.BookMatch{
					BookID: decision.ID, Source: catalog.id, ItemID: entry.ID,
					Ebook: entry.Ebook, Audiobook: entry.Audiobook, Provenance: decision.Provenance,
				})
				seen[entry.ID] = true
			}
			for candidate := range decision.Candidates {
				issues[store.MatchIssue{BookID: candidate, Source: catalog.id, Reason: decision.Issue}] = true
			}
			for _, id := range arrived[entry.ID] {
				arrivals[id] = append(arrivals[id], store.Arrival{ItemID: entry.ID, Ebook: entry.Ebook == "owned", Audiobook: entry.Audiobook == "owned"})
			}
			if library && decision.Issue != "ambiguous" {
				targets.match(entry, decision.ID, arrivals)
			}
		})
		if err != nil {
			return err
		}
	}
	return h.db.ReplaceMatchResults(ctx, catalog.id, matches, issues, arrivals, observedAt())
}

func (h *seriesHub) refreshBridge(ctx context.Context, index matchIndex) error {
	matches, err := h.db.Matches(ctx)
	if err != nil {
		return err
	}
	ids := make(map[string]int)
	for bookID, items := range matches {
		if !index.Contains(bookID) {
			continue
		}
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
	var failures []error
	for _, reader := range h.bridge.Readers() {
		positions, err := h.bridge.Positions(ctx, reader, ids)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		h.bridgeMutex.Lock()
		h.positions[reader] = positions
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
	if err := h.acquireLazy(ctx); err != nil {
		return http.StatusServiceUnavailable, errors.New("LazyLibrarian is busy")
	}
	defer h.releaseLazy()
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
	if err := h.db.RecordWanted(ctx, h.journeySource, want, poll.NowUTC(h.clock)); err != nil {
		poll.LogFailure("save queued format "+lazyLibrarianID, err)
		h.signal()
	}
	select {
	case h.lazyWake <- struct{}{}:
	default:
	}
	return http.StatusSeeOther, nil
}
