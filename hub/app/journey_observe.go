package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

const (
	bookdropObserver  = "Bookdrop"
	syncthingObserver = "Syncthing"
	hardcoverObserver = "Hardcover"
	bridgeObserver    = "BookBridge progress"
	observerGrace     = 3 // consecutive failures before dropping old observations
)

type observerHealth struct {
	mu       sync.RWMutex
	failures map[string]adapters.Failure
}

func (o *observerHealth) record(name string, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err == nil || (name == hardcoverObserver && safeFailure(err).Code == "series_not_found") {
		delete(o.failures, name)
		return
	}
	if o.failures == nil {
		o.failures = make(map[string]adapters.Failure)
	}
	o.failures[name] = logFailure(name, err)
}

type journeyObservations struct {
	bookdrop  func(context.Context) ([]adapters.BookdropFile, error)
	syncthing func(context.Context) ([]adapters.FolderTransfer, error)

	mu                sync.RWMutex
	pending           map[string]time.Time
	syncing           map[string]time.Time
	folders           []string
	bookdropFailures  int
	syncthingFailures int
}

func (o *journeyObservations) pendingSince(id string) (time.Time, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	since, ok := o.pending[id]
	return since, ok
}

func (o *journeyObservations) active(j journey) bool {
	o.mu.RLock()
	defer o.mu.RUnlock()
	switch j.Stage {
	case stageInbox:
		_, ok := o.pending[j.ID]
		return ok
	case stageSyncing:
		_, ok := o.syncing[j.ID]
		return ok
	}
	return false
}

func (o *journeyObservations) syncingFolders() []string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.folders
}

func (h *seriesHub) refreshBookdrop(ctx context.Context, clock pollClock) error {
	files, err := h.observations.bookdrop(ctx)
	var pending map[string]time.Time
	if err == nil {
		pending, err = h.recordJourneyObservations(ctx, stageInbox, nowUTC(clock), true, func(journeys []journey) map[string]time.Time {
			return matchBookdrop(journeys, files)
		})
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	o := &h.observations
	o.mu.Lock()
	if err == nil {
		o.pending, o.bookdropFailures = pending, 0
	} else {
		o.bookdropFailures = min(o.bookdropFailures+1, observerGrace)
		if o.bookdropFailures == observerGrace {
			o.pending = nil
		}
	}
	o.mu.Unlock()
	h.observerHealth.record(bookdropObserver, err)
	return err
}

func (h *seriesHub) refreshSyncthing(ctx context.Context, clock pollClock) error {
	transfers, fetchErr := h.observations.syncthing(ctx)
	now := nowUTC(clock)
	var folders []string
	syncing, err := h.recordJourneyObservations(ctx, stageSyncing, now, fetchErr == nil, func(journeys []journey) map[string]time.Time {
		var matches map[string]time.Time
		matches, folders = matchTransfers(journeys, transfers, now)
		return matches
	})
	err = errors.Join(fetchErr, err)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	o := &h.observations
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
	h.observerHealth.record(syncthingObserver, err)
	return err
}

func matchBookdrop(journeys []journey, files []adapters.BookdropFile) map[string]time.Time {
	index := newMatchIndex()
	for i, j := range journeys {
		if j.Format == "ebook" {
			index.add(i+1, j.Book)
		}
	}
	pending := make(map[string]time.Time)
	for _, file := range files {
		// Grimmory also queues audiobooks in Bookdrop.
		switch strings.ToLower(path.Ext(file.FileName)) {
		case ".pdf", ".epub", ".cbz", ".cbr", ".cb7", ".mobi", ".azw3", ".azw", ".fb2":
		default:
			continue
		}

		// Abstain when equally strong metadata identifies different Books.
		const (
			surnameOnly = iota + 1
			fullAuthor
			edition
			hardcover
		)
		var strongest int
		candidates := make(map[int]bool)
		for _, metadata := range file.Metadata {
			add := func(id, strength int) {
				if known := index.hardcover[id]; known > 0 && metadata.HardcoverID > 0 && known != metadata.HardcoverID {
					return
				}
				if strength > strongest {
					clear(candidates)
					strongest = strength
				}
				if strength == strongest {
					candidates[id] = true
				}
			}
			for id := range index.byHardcover[metadata.HardcoverID] {
				add(id, hardcover)
			}
			for _, isbn := range metadata.ISBNs {
				for id := range index.byEdition[isbnKey(isbn)] {
					add(id, edition)
				}
			}
			if strongest >= edition {
				continue
			}
			for _, author := range metadata.Authors {
				last, name := surname(author), pathAuthor(author)
				for id := range index.byTitle[titleNameKey(metadata.Title, last)] {
					for _, journeyAuthor := range journeys[id-1].Book.Authors {
						other := pathAuthor(journeyAuthor)
						switch {
						case name == other:
							strength := surnameOnly
							if strings.Contains(name, " ") {
								strength = fullAuthor
							}
							add(id, strength)
						case (!strings.Contains(name, " ") || !strings.Contains(other, " ")) && last == surname(journeyAuthor):
							add(id, surnameOnly)
						}
					}
				}
			}
		}
		if len(candidates) != 1 {
			continue
		}
		for candidate := range candidates {
			id := journeys[candidate-1].ID
			if previous := pending[id]; previous.IsZero() || (!file.CreatedAt.IsZero() && file.CreatedAt.Before(previous)) {
				pending[id] = file.CreatedAt
			}
		}
	}
	return pending
}

func matchTransfers(journeys []journey, transfers []adapters.FolderTransfer, now time.Time) (map[string]time.Time, []string) {
	type pathKey struct{ format, author, title string }
	index := make(map[pathKey]string)
	for _, j := range journeys {
		if j.Hidden && j.Stage == stageWanted {
			continue
		}
		title := strings.Join(normalizedWords(j.Book.Title), " ")
		for _, author := range j.Book.Authors {
			key := pathKey{j.Format, pathAuthor(author), title}
			if key.title == "" || key.author == "" {
				continue
			}
			if previous, exists := index[key]; exists && previous != j.ID {
				index[key] = ""
			} else {
				index[key] = j.ID
			}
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
			format := transferFormat(ext)
			files[i] = transferFile{dir, ext, format}
			if format == "audiobook" {
				audioDirs[dir] = true
			}
		}
		unmatched := len(files) == 0
		for _, file := range files {
			if file.ext == ".pdf" && audioDirs[file.dir] {
				continue
			}
			var id string
			if file.format != "" {
				key := pathKey{file.format, pathAuthor(file.dir.author), strings.Join(normalizedWords(file.dir.title), " ")}
				id = index[key]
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

func pathAuthor(name string) string {
	words := normalizedWords(name)
	slices.Sort(words)
	return strings.Join(words, " ")
}

func transferFormat(ext string) string {
	switch strings.ToLower(ext) {
	case ".epub", ".mobi", ".azw", ".azw3", ".pdf", ".fb2", ".kepub", ".cbz", ".cbr":
		return "ebook"
	case ".m4b", ".mp3", ".m4a", ".flac", ".opus", ".ogg", ".aac", ".wav":
		return "audiobook"
	}
	return ""
}

func (h *seriesHub) recordJourneyObservations(ctx context.Context, stage string, now time.Time, complete bool,
	match func([]journey) map[string]time.Time) (map[string]time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, databaseTimeout)
	defer cancel()
	tx, err := h.db.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	journeys, err := readJourneys(ctx, tx, h.journeySource, "")
	if err != nil {
		return nil, err
	}
	open := slices.DeleteFunc(journeys, func(j journey) bool { return j.Stage == stageLibrary })
	matches := match(open)
	var active map[string]bool
	for _, j := range open {
		if j.Stage == stageInbox && stage == stageSyncing {
			continue
		}
		observed, found := matches[j.ID]
		switch {
		case found:
			if err := recordJourneyObservation(ctx, tx, j, stage, now, observed); err != nil {
				return nil, err
			}
		case complete && j.Stage == stage && !j.Hidden:
			if active == nil {
				active, err = activeAcquisitions(ctx, tx, h.journeySource)
				if err != nil {
					return nil, err
				}
			}
			if !active[j.ID] {
				if _, err := tx.ExecContext(ctx, "UPDATE book_journeys SET hidden_at = ? WHERE id = ?",
					now.UTC().Format(time.RFC3339), j.ID); err != nil {
					return nil, err
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return matches, nil
}

func recordJourneyObservation(ctx context.Context, tx *sql.Tx, j journey, stage string, now, observed time.Time) error {
	if j.Stage == stage {
		if j.Hidden {
			_, err := tx.ExecContext(ctx, "UPDATE book_journeys SET hidden_at = NULL WHERE id = ?", j.ID)
			return err
		}
		return nil
	}
	if observed.IsZero() || observed.After(now) {
		observed = now
	}
	if observed.Before(j.Since) {
		observed = j.Since
	}
	at := observed.UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx, `
		UPDATE book_journeys SET stage = ?, updated_at = ?, hidden_at = NULL, failed = 0 WHERE id = ?
	`, stage, at, j.ID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO book_journey_stages (journey_id, stage, observed_at) VALUES (?, ?, ?)", j.ID, stage, at)
	return err
}

func activeAcquisitions(ctx context.Context, tx *sql.Tx, source string) (map[string]bool, error) {
	active := make(map[string]bool)
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT payload FROM adapter_snapshots WHERE adapter = ? AND source = ?",
		lazyLibrarianID, source).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return active, nil
	}
	if err != nil {
		return nil, err
	}
	var data adapters.Data
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil, err
	}
	for _, wanted := range data.WantedBooks {
		if journeyStage(wanted.State) != "" {
			active[journeyBookKey(source, wanted.Book.ID)+":"+wanted.Format] = true
		}
	}
	return active, nil
}
