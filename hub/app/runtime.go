package app

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/netip"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

type Options struct {
	ConfigPath                                   string
	Title, Version                               string
	AdminGroup                                   string
	DBPath                                       string
	Upstreams                                    Upstreams
	WantedLimit, DownloadingLimit, BookdropLimit time.Duration
	Keeper                                       KeeperOptions
	// TrustedProxies limits which peers may send requests (and so the
	// X-authentik-* identity headers). Empty allows only 127.0.0.1 and ::1.
	TrustedProxies []netip.Prefix
	AllowAnyPeer   bool
	// SecretKey is HUB_SECRET_KEY: 32 bytes in base64 that seal what the hub
	// keeps to act as each Reader. Empty leaves Listen off.
	SecretKey string
	// ListenJoinBytes and ListenJoinKeep limit the joined audiobooks kept
	// beside the database: the most space they may take, and how long one
	// stays after it was last played.
	ListenJoinBytes int64
	ListenJoinKeep  time.Duration
	// ReaderGroup is the sign-on group Approve adds a Reader to, and JoinPath
	// the sign-on user path a Join request is filed under.
	ReaderGroup, JoinPath string
	// PersonalEbookRoot and PersonalAudioRoot hold each Reader's Personal
	// library, as Grimmory and Audiobookshelf see the folders: a Reader's is
	// <root>/<reader>.
	PersonalEbookRoot, PersonalAudioRoot string
	// PushSubject is the https: or mailto: address the hub names itself by
	// to a phone's push service. Empty leaves Notices in the app only.
	PushSubject string
}

// Part is one of the hub's parts that runs only when its settings are given.
type Part struct {
	Name string
	On   bool
}

// Parts reports which of Join requests, Sharing, Notices and Read are on.
func (h *Server) Parts() []Part {
	return []Part{
		{"Join requests", h.join != nil},
		{"Sharing", h.sharing != nil},
		{"Notices", h.notices != nil},
		{"Read", h.read != nil},
	}
}

func Open(ctx context.Context, opts Options) (*Server, error) {
	if opts.Version == "" {
		opts.Version = "dev"
	}
	secret, err := newVault(opts.SecretKey)
	if err != nil {
		return nil, err
	}
	startup, done := context.WithTimeout(ctx, store.Timeout)
	defer done()
	db, err := store.Open(startup, opts.DBPath)
	if err != nil {
		return nil, err
	}
	clock := poll.WallClock{}
	h := &Server{
		configPath: opts.ConfigPath, title: opts.Title, version: opts.Version, adminGroup: opts.AdminGroup, trusted: opts.TrustedProxies,
		allowAnyPeer:  opts.AllowAnyPeer,
		poller:        poll.New(clock),
		db:            db,
		intervals:     make(map[string]time.Duration),
		journeyLimits: journeyLimits{opts.WantedLimit, opts.DownloadingLimit, opts.BookdropLimit},
		vault:         secret,
	}
	clients := opts.Upstreams.connect()
	h.series, err = newSeriesHub(startup, db, clients, clock)
	if err != nil {
		db.Close()
		return nil, err
	}
	h.series.keeper = opts.Keeper.withDefaults()
	if secret != nil {
		// Tokens made from the secret outlive a restart, so a page kept on a
		// device can still post when it comes back.
		h.csrfKey = secret.csrf
	} else {
		rand.Read(h.csrfKey[:])
	}
	h.startListen(opts, secret, clients.abs, clock)
	h.covers = newCoverShelf(opts.DBPath, clients)
	jobs := clients.jobs
	for _, job := range jobs {
		data, at, err := db.LoadSnapshot(startup, job.id, job.sourceKey)
		if err != nil {
			poll.LogFailure("load snapshot "+job.id, err)
		}
		h.poller.Seed(job.id, poll.Snapshot{Data: data, UpdatedAt: at, StaleSince: at})
		h.intervals[job.id] = job.interval
	}

	h.series.readingSnapshots = func() map[string]adapters.Data {
		result := make(map[string]adapters.Data)
		for _, id := range []string{absID, grimmoryID} {
			if interval, enabled := h.intervals[id]; enabled {
				result[id] = h.poller.Get(id, interval).Data
			}
		}
		return result
	}
	if h.series.bridge != nil {
		for _, username := range h.series.bridge.Readers() {
			positions, err := db.BridgePositions(startup, h.series.bridgeSource, username)
			if err != nil {
				poll.LogFailure("load BookBridge positions", err)
				continue
			}
			h.series.bridgeCopies[username] = positions
		}
		if err := h.series.matchBridge(startup); err != nil {
			poll.LogFailure("match saved BookBridge positions", err)
		}
	}

	runCtx, stop := context.WithCancel(ctx)
	h.stop = stop
	h.run = runCtx
	// Each part decides from its settings whether it is on, and may start workers.
	h.startNotices(opts, clock)
	h.startJoin(opts, clients, clock)
	h.startSharing(opts, clients, clock)
	h.startRead(opts, clients, clock)
	h.workers.Go(func() { h.series.run(runCtx, clock, opts.Upstreams.LibraryInterval) })
	h.workers.Go(func() { h.keepCoversWarm(runCtx, clock) })
	h.workers.Go(func() { h.reportHealth(runCtx, healthEvery) })
	if h.listen != nil && h.listen.joins != nil {
		h.workers.Go(func() { h.listen.joins.sweep(runCtx, clock) })
	}
	if h.series.model != nil {
		h.workers.Go(func() { h.series.runModel(runCtx) })
	}
	if h.series.source != nil {
		h.workers.Go(func() { h.series.loadPreviews(runCtx) })
	}
	for _, job := range jobs {
		var wake <-chan struct{}
		if job.id == lazyLibrarianID {
			wake = h.series.lazyWake
		}
		h.workers.Go(func() {
			poll.Schedule(runCtx, clock, job.interval, wake, func(ctx context.Context) error {
				if job.id == lazyLibrarianID && h.series.lazy != nil {
					// Keep an in-flight observation from hiding a newly queued Journey.
					if err := h.series.acquireLazy(ctx); err != nil {
						return err
					}
					defer h.series.releaseLazy()
				}
				var wanted []adapters.WantedBook
				saved := false
				err := h.poller.Refresh(ctx, job.id, job.interval, job.fetch, func(ctx context.Context, data adapters.Data, at time.Time) error {
					ctx, cancel := context.WithTimeout(ctx, store.Timeout)
					defer cancel()
					if job.id == lazyLibrarianID {
						err := db.SaveAcquisition(ctx, job.sourceKey, data, at, h.series.observations.Active)
						wanted, saved = data.WantedBooks, err == nil
						return err
					}
					return db.SaveSnapshot(ctx, job.id, job.sourceKey, data, at)
				})
				if saved {
					// The Keeper acts on the poll just saved, inside the same slot.
					h.series.keep(ctx, wanted)
				}
				return err
			})
		})
	}
	h.workers.Go(func() {
		client := &http.Client{Timeout: poll.ProbeTimeout, CheckRedirect: poll.CheckRedirect}
		poll.Schedule(runCtx, clock, poll.ProbeInterval, nil, func(ctx context.Context) error {
			cfg, err := loadConfig(h.configPath)
			if err == nil {
				h.cache.Refresh(ctx, client, cfg.probeTargets(), clock)
			} else if ctx.Err() == nil {
				poll.LogFailure("load services configuration", err)
			}
			return err
		})
	})
	startObserver := func(refresh func(context.Context, poll.Clock) error) {
		h.workers.Go(func() {
			poll.Schedule(runCtx, clock, clients.upstreams.DownloadInterval, nil, func(ctx context.Context) error {
				return refresh(ctx, clock)
			})
		})
	}
	if h.series.observations.Bookdrop != nil {
		startObserver(h.series.refreshBookdrop)
	}
	if h.series.observations.Syncthing != nil {
		startObserver(h.series.refreshSyncthing)
	}
	return h, nil
}

// ListenEnabled reports whether the hub plays audiobooks in its own player.
func (h *Server) ListenEnabled() bool { return h.listen != nil }

func (h *Server) EnabledSources() []string {
	var names []string
	for _, id := range []string{absID, grimmoryID, lazyLibrarianID, bookBridgeID} {
		if _, ok := h.intervals[id]; ok {
			names = append(names, id)
		}
	}
	if h.series.observations.Bookdrop != nil {
		names = append(names, poll.BookdropObserver)
	}
	if h.series.observations.Syncthing != nil {
		names = append(names, poll.SyncthingObserver)
	}
	if h.series.source != nil {
		names = append(names, poll.HardcoverObserver)
	}
	if h.series.bridge != nil {
		names = append(names, poll.BridgeObserver)
	}
	if h.series.model != nil {
		names = append(names, "Ollama")
	}
	return names
}

func (h *Server) Close() error {
	h.closing.Lock()
	h.closed = true
	h.closing.Unlock()
	h.stop()
	h.workers.Wait()
	return h.db.Close()
}
