package poll

import (
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/match"
	"github.com/jshauns81/library/hub/store"
)

const (
	BookdropObserver  = "Bookdrop"
	SyncthingObserver = "Syncthing"
	HardcoverObserver = "Hardcover"
	BridgeObserver    = "BookBridge progress"
	observerGrace     = 3 // consecutive failures before dropping old observations
)

type ObserverHealth struct {
	mu       sync.RWMutex
	failures map[string]adapters.Failure
}

func (o *ObserverHealth) Record(name string, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err == nil || (name == HardcoverObserver && SafeFailure(err).Code == "series_not_found") {
		delete(o.failures, name)
		return
	}
	if o.failures == nil {
		o.failures = make(map[string]adapters.Failure)
	}
	o.failures[name] = LogFailure(name, err)
}

func (o *ObserverHealth) Failures() map[string]adapters.Failure {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return maps.Clone(o.failures)
}

type ObservationStore interface {
	RecordJourneyObservations(context.Context, string, string, time.Time, bool,
		func([]store.Journey) map[string]time.Time) (map[string]time.Time, error)
}

type BookdropQueue struct {
	Count    int
	OldestAt time.Time
}

type JourneyObservers struct {
	Bookdrop      func(context.Context) ([]adapters.BookdropFile, error)
	BookdropCount func(context.Context) (int, error)
	Syncthing     func(context.Context) ([]adapters.FolderTransfer, error)

	mu                sync.RWMutex
	bookdropQueue     *BookdropQueue
	pending           map[string]time.Time
	syncing           map[string]time.Time
	folders           []string
	bookdropFailures  int
	syncthingFailures int
}

func (o *JourneyObservers) BookdropQueue() (BookdropQueue, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	if o.bookdropQueue == nil {
		return BookdropQueue{}, false
	}
	return *o.bookdropQueue, true
}

func (o *JourneyObservers) PendingSince(id string) (time.Time, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	since, ok := o.pending[id]
	return since, ok
}

func (o *JourneyObservers) Active(j store.Journey) bool {
	o.mu.RLock()
	defer o.mu.RUnlock()
	switch j.Stage {
	case store.StageBookdrop:
		_, ok := o.pending[j.ID]
		return ok
	case store.StageSyncing:
		_, ok := o.syncing[j.ID]
		return ok
	}
	return false
}

func (o *JourneyObservers) SyncingFolders() []string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.folders
}

func (o *JourneyObservers) RefreshBookdrop(ctx context.Context, clock Clock, db ObservationStore, source string) error {
	files, err := o.Bookdrop(ctx)
	var queue *BookdropQueue
	if err == nil {
		queue = &BookdropQueue{Count: len(files)}
		for _, file := range files {
			if !file.CreatedAt.IsZero() && (queue.OldestAt.IsZero() || file.CreatedAt.Before(queue.OldestAt)) {
				queue.OldestAt = file.CreatedAt
			}
		}
		if o.BookdropCount != nil {
			// The complete pending list also supplies a count if the notification endpoint is unavailable.
			if count, countErr := o.BookdropCount(ctx); countErr == nil {
				queue.Count = count
			}
		}
	}
	var pending map[string]time.Time
	if err == nil && source != "" {
		pending, err = db.RecordJourneyObservations(ctx, source, store.StageBookdrop, NowUTC(clock), true, func(journeys []store.Journey) map[string]time.Time {
			return matchBookdrop(journeys, files)
		})
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	o.mu.Lock()
	o.bookdropQueue = queue
	if err == nil {
		o.pending, o.bookdropFailures = pending, 0
	} else {
		o.bookdropFailures = min(o.bookdropFailures+1, observerGrace)
		if o.bookdropFailures == observerGrace {
			o.pending = nil
		}
	}
	o.mu.Unlock()
	return err
}

func (o *JourneyObservers) RefreshSyncthing(ctx context.Context, clock Clock, db ObservationStore, source string) error {
	transfers, fetchErr := o.Syncthing(ctx)
	now := NowUTC(clock)
	var folders []string
	syncing, err := db.RecordJourneyObservations(ctx, source, store.StageSyncing, now, fetchErr == nil, func(journeys []store.Journey) map[string]time.Time {
		var matches map[string]time.Time
		matches, folders = matchTransfers(journeys, transfers, now)
		return matches
	})
	err = errors.Join(fetchErr, err)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	o.mu.Lock()
	if err == nil {
		o.syncthingFailures = 0
	} else {
		o.syncthingFailures = min(o.syncthingFailures+1, observerGrace)
		if o.syncthingFailures < observerGrace {
			// A partial response can add observations during the grace window.
			retained := make(map[string]time.Time, len(o.syncing)+len(syncing))
			maps.Copy(retained, o.syncing)
			maps.Copy(retained, syncing)
			syncing = retained
			folders = slices.Concat(o.folders, folders)
			slices.Sort(folders)
			folders = slices.Compact(folders)
		}
	}
	o.folders, o.syncing = folders, syncing
	o.mu.Unlock()
	return err
}

func matchBookdrop(journeys []store.Journey, files []adapters.BookdropFile) map[string]time.Time {
	index := match.NewIndex[string]()
	for _, j := range journeys {
		if j.Format == match.Ebook {
			index.Add(j.ID, j.Book.Identity())
		}
	}
	pending := make(map[string]time.Time)
	for _, file := range files {
		if match.FileFormat(path.Ext(file.FileName)) != match.Ebook {
			continue
		}
		alternatives := make([]match.Identity, 0, len(file.Metadata))
		for _, metadata := range file.Metadata {
			alternatives = append(alternatives, metadata.Identity())
		}
		id := index.Resolve(alternatives...).ID
		if id != "" {
			if previous := pending[id]; previous.IsZero() || (!file.CreatedAt.IsZero() && file.CreatedAt.Before(previous)) {
				pending[id] = file.CreatedAt
			}
		}
	}
	return pending
}

func matchTransfers(journeys []store.Journey, transfers []adapters.FolderTransfer, now time.Time) (map[string]time.Time, []string) {
	indexes := map[string]*match.PathIndex[string]{
		match.Ebook: match.NewPathIndex[string](), match.Audiobook: match.NewPathIndex[string](),
	}
	for _, j := range journeys {
		if j.Hidden && j.Stage == store.StageWanted {
			continue
		}
		if index := indexes[j.Format]; index != nil {
			index.Add(j.ID, j.Book.Title, j.Book.Authors)
		}
	}
	matches := make(map[string]time.Time)
	var folders []string
	type directory struct{ author, title string }
	type transferFile struct {
		dir    directory
		ext    string
		format string
	}
	for _, transfer := range transfers {
		files := make([]transferFile, len(transfer.Paths))
		audioDirs := make(map[directory]bool)
		for i, name := range transfer.Paths {
			parts := strings.Split(strings.ReplaceAll(name, "\\", "/"), "/")
			if len(parts) < 3 {
				continue
			}
			dir := directory{parts[0], parts[1]}
			ext := strings.ToLower(path.Ext(parts[len(parts)-1]))
			format := match.FileFormat(ext)
			files[i] = transferFile{dir, ext, format}
			if format == match.Audiobook {
				audioDirs[dir] = true
			}
		}
		unmatched := len(files) == 0
		for _, file := range files {
			if file.ext == ".pdf" && audioDirs[file.dir] {
				continue
			}
			var id string
			if index := indexes[file.format]; index != nil {
				id = index.Find(file.dir.title, file.dir.author)
			}
			if id == "" {
				unmatched = true
			} else {
				matches[id] = now
			}
		}
		if unmatched {
			folders = append(folders, transfer.Folder)
		}
	}
	return matches, folders
}
