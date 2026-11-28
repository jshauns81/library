package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jshauns81/library/hub/adapters"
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
	id, fingerprint string
	fetch           func(context.Context, matchIndex, func(adapters.CatalogBook)) error
}

type seriesHub struct {
	journeySource string
	db            *snapshotDB
	source        seriesDirectory
	catalogs      []seriesCatalog
	lazy          *adapters.LazyLibrarian
	bridge        *adapters.BookBridgeProgress
	wake          chan struct{}
	lazySlot      chan struct{}
	observations  journeyObservations

	loads     chan int
	loadMutex sync.Mutex
	loading   map[int]seriesLoad

	bridgeMutex sync.RWMutex
	positions   map[string]map[int]adapters.ReadPosition
}

func newSeriesHub(ctx context.Context, db *snapshotDB, u Upstreams) (*seriesHub, error) {
	h := &seriesHub{db: db, wake: make(chan struct{}, 1), lazySlot: make(chan struct{}, 1),
		loads: make(chan int, 8), loading: make(map[int]seriesLoad),
		positions: make(map[string]map[int]adapters.ReadPosition)}
	timeout := u.Timeout
	if timeout <= 0 {
		timeout = DefaultAdapterTimeout
	}
	if strings.TrimSpace(u.HardcoverToken) != "" {
		source, err := adapters.NewHardcover(adapters.HardcoverEndpoint, u.HardcoverToken, timeout)
		if err != nil {
			return nil, fmt.Errorf("configure Hardcover: %w", err)
		}
		h.source = source
	}
	register := func(id, base string, fetch func(context.Context, matchIndex, func(adapters.CatalogBook)) error) {
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte(base)))
		h.catalogs = append(h.catalogs, seriesCatalog{id, hash, fetch})
	}
	if u.ABSURL != "" {
		a, err := adapters.NewAudiobookshelf(u.ABSURL, u.ABSToken, timeout)
		if err == nil {
			register(absID, u.ABSURL, func(ctx context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
				return a.Catalog(ctx, emit)
			})
		}
	}
	if u.GrimmoryURL != "" {
		g, err := adapters.NewGrimmory(u.GrimmoryURL, u.GrimmoryUsername, u.GrimmoryPassword, timeout)
		if err == nil {
			if u.GrimmoryBookdrop {
				h.observations.bookdrop = g.PendingBookdrop
			}
			register(grimmoryID, u.GrimmoryURL+"\x00"+u.GrimmoryUsername, func(ctx context.Context, _ matchIndex, emit func(adapters.CatalogBook)) error {
				return g.Catalog(ctx, emit)
			})
		}
	}
	if u.SyncthingURL != "" && u.SyncthingAPIKey != "" && u.SyncthingFolders != "" {
		s, err := adapters.NewSyncthing(u.SyncthingURL, u.SyncthingAPIKey, u.SyncthingFolders, timeout)
		if err != nil {
			return nil, fmt.Errorf("configure Syncthing: %w", err)
		}
		h.observations.syncthing = s.Transfers
	}
	if u.LazyLibrarianURL != "" {
		h.journeySource = sourceFingerprint(u.LazyLibrarianURL)
		l, err := adapters.NewLazyLibrarian(u.LazyLibrarianURL, u.LazyAPIKey, timeout)
		if err == nil {
			if u.LazyAPIKey != "" {
				h.lazy = l
			}
			register(lazyLibrarianID, u.LazyLibrarianURL, func(ctx context.Context, index matchIndex, emit func(adapters.CatalogBook)) error {
				return l.Catalog(ctx, func(author string) bool { return index.surnames[surname(author)] }, emit)
			})
		}
	}
	if u.BookBridgeURL != "" && u.BookBridgeProgressReaders != "" {
		bridge, err := adapters.NewBookBridgeProgress(u.BookBridgeURL, u.BookBridgeProgressReaders, u.BookBridgeRemoteAuthHeader, timeout)
		if err != nil {
			return nil, fmt.Errorf("configure BookBridge progress: %w", err)
		}
		h.bridge = bridge
	}
	configured := make(map[string]string, len(h.catalogs))
	for _, job := range h.catalogs {
		configured[job.id] = job.fingerprint
	}
	for _, id := range []string{absID, grimmoryID, lazyLibrarianID} {
		if err := db.checkMatchSource(ctx, id, configured[id]); err != nil {
			return nil, err
		}
	}
	return h, nil
}

func (h *seriesHub) run(ctx context.Context, clock pollClock, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultLibraryInterval
	}
	attempts := make(map[int]time.Time)
	schedule(ctx, clock, min(interval, time.Hour), h.wake, func(ctx context.Context) error {
		err := h.refresh(ctx, clock.Now, attempts)
		if err != nil && ctx.Err() == nil {
			log.Print("could not refresh followed series")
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

func (h *seriesHub) lookup(ctx context.Context, id int, allowFetch bool) (cachedSeries, error) {
	entry, err := h.db.getSeries(ctx, id)
	if !errors.Is(err, sql.ErrNoRows) || !allowFetch || h.source == nil {
		return entry, err
	}

	h.loadMutex.Lock()
	defer h.loadMutex.Unlock()
	now := time.Now()
	for key, state := range h.loading {
		if !state.retryAt.IsZero() && !now.Before(state.retryAt) {
			delete(h.loading, key)
		}
	}
	if state, ok := h.loading[id]; ok {
		return cachedSeries{}, state.err
	}
	select {
	case h.loads <- id:
		h.loading[id] = seriesLoad{err: errSeriesLoading}
		return cachedSeries{}, errSeriesLoading
	default:
		return cachedSeries{}, adapters.Failure{Code: "series_queue_full", Status: http.StatusServiceUnavailable}
	}
}

func (h *seriesHub) loadPreviews(ctx context.Context) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case id := <-h.loads:
			fetchCtx, cancel := context.WithTimeout(ctx, seriesLoadTimeout)
			err := h.loadPreview(fetchCtx, id)
			cancel()
			h.loadMutex.Lock()
			if err == nil {
				delete(h.loading, id)
			} else {
				h.loading[id] = seriesLoad{err: err, retryAt: time.Now().Add(10 * time.Second)}
			}
			h.loadMutex.Unlock()
		}
	}
}

func (h *seriesHub) loadPreview(ctx context.Context, id int) error {
	// A request may have missed the cache just before an earlier load saved it.
	if _, err := h.db.getSeries(ctx, id); !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	value, err := h.source.Series(ctx, id)
	if err != nil {
		return err
	}
	return h.db.saveSeries(ctx, value, time.Now())
}

func (h *seriesHub) refresh(ctx context.Context, observedAt func() time.Time, attempts map[int]time.Time) error {
	now := observedAt()
	if err := h.db.expireJourneys(ctx, now); err != nil {
		return err
	}
	if err := h.db.expireSeriesPreviews(ctx, now.Add(-seriesPreviewTTL)); err != nil {
		return err
	}
	followed, err := h.db.followed(ctx)
	if err != nil {
		return err
	}
	for i := range followed {
		entry := &followed[i]
		if h.source == nil || now.Sub(entry.fetchedAt) < seriesRefresh || now.Sub(attempts[entry.ID]) < time.Hour {
			continue
		}
		attempts[entry.ID] = now
		fetchCtx, cancel := context.WithTimeout(ctx, seriesLoadTimeout)
		value, err := h.source.Series(fetchCtx, entry.ID)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				log.Print("could not refresh Hardcover series")
			}
			continue
		}
		if err := h.db.saveSeries(ctx, value, now); err != nil {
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
				log.Printf("could not match followed series for %s", catalog.id)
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
		return errors.Join(matchErr, h.refreshBridge(ctx, index))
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
	var matches []bookMatch
	seen := make(map[string]bool)
	issues := make(map[matchIssue]bool)
	var arrivals map[string][]journeyLibraryMatch
	if library {
		arrivals = make(map[string][]journeyLibraryMatch)
	}
	if len(index.byID) != 0 || (library && len(targets.byAlias)+len(targets.byBook) != 0) {
		err := catalog.fetch(ctx, index, func(entry adapters.CatalogBook) {
			match := index.resolve(entry)
			if match.id != 0 && !seen[entry.ID] {
				matches = append(matches, bookMatch{match.id, catalog.id, entry.ID, entry.Ebook, entry.Audiobook, match.provenance})
				seen[entry.ID] = true
			}
			for candidate := range match.candidates {
				issues[matchIssue{candidate, catalog.id, match.issue}] = true
			}
			if library && match.issue != "ambiguous" {
				targets.match(entry, match.id, arrivals)
			}
		})
		if err != nil {
			return err
		}
	}
	return h.db.replaceMatchResults(ctx, catalog.id, matches, issues, arrivals, observedAt())
}

func (h *seriesHub) refreshBridge(ctx context.Context, index matchIndex) error {
	matches, err := h.db.matches(ctx)
	if err != nil {
		return err
	}
	ids := make(map[string]int)
	for bookID, items := range matches {
		if !index.byID[bookID] {
			continue
		}
		for _, item := range items {
			if key := bridgeItemID(item); key != "" {
				ids[key] = bookID
			}
		}
	}
	journeys, err := readJourneys(ctx, h.db.db, h.journeySource, "")
	if err != nil {
		return err
	}
	if len(journeys) > 0 {
		links, err := readJourneyLinks(ctx, h.db.db, h.journeySource, "")
		if err != nil {
			return err
		}
		byKey := make(map[string][]journey)
		for _, j := range journeys {
			byKey[j.BookKey] = append(byKey[j.BookKey], j)
		}
		lazyIDs := matchedLazyIDs(matches)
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
	for _, reader := range h.bridge.Readers() {
		positions, err := h.bridge.Positions(ctx, reader, ids)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("could not refresh BookBridge positions: %v", err)
			}
			continue
		}
		h.bridgeMutex.Lock()
		h.positions[reader] = positions
		h.bridgeMutex.Unlock()
	}
	return nil
}

func bridgeItemID(match bookMatch) string {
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
	if err := h.db.setFollowed(ctx, id, follow); err != nil {
		return err
	}
	h.signal()
	return nil
}

func (h *seriesHub) want(ctx context.Context, seriesID, bookID int, format string) (int, error) {
	if h.lazy == nil {
		return http.StatusServiceUnavailable, errors.New("LazyLibrarian is unavailable")
	}
	if err := h.acquireLazy(ctx); err != nil {
		return http.StatusServiceUnavailable, errors.New("LazyLibrarian is busy")
	}
	defer h.releaseLazy()
	followed, err := h.db.follows(ctx, seriesID)
	if err != nil {
		return http.StatusInternalServerError, errors.New("could not load followed series")
	}
	if !followed {
		return http.StatusNotFound, errors.New("series is not followed")
	}
	matches, err := h.db.matches(ctx)
	if err != nil {
		return http.StatusInternalServerError, errors.New("could not load matches")
	}
	formatState := availability(matches[bookID], format)
	if formatState != "missing" {
		return http.StatusSeeOther, nil
	}
	itemID := queueItem(matches[bookID])
	if itemID == "" {
		return http.StatusConflict, errors.New("no unambiguous LazyLibrarian match for this book")
	}
	if h.journeySource != "" {
		journeys, err := readJourneys(ctx, h.db.db, h.journeySource, journeyBookKey(h.journeySource, itemID))
		if err != nil {
			return http.StatusInternalServerError, errors.New("could not load Journeys")
		}
		if journeyAvailability(nil, journeys, format) != "missing" {
			return http.StatusSeeOther, nil
		}
	}
	if err := h.lazy.Queue(ctx, itemID, format); err != nil {
		return http.StatusBadGateway, errors.New("LazyLibrarian did not confirm the request")
	}
	if err := h.db.recordWanted(ctx, bookID, itemID, format); err != nil {
		log.Print("could not save queued format")
		h.signal()
	}
	return http.StatusSeeOther, nil
}
