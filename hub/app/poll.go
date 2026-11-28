package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

const (
	DefaultLibraryInterval  = 5 * time.Minute
	DefaultDownloadInterval = 30 * time.Second
	DefaultAdapterTimeout   = 20 * time.Second

	absID           = "abs"
	grimmoryID      = "grimmory"
	lazyLibrarianID = "lazylibrarian"
	bookBridgeID    = "bridge"
)

type Upstreams struct {
	ABSURL, ABSToken                           string
	GrimmoryURL, GrimmoryUsername              string
	GrimmoryPassword                           string
	GrimmoryBookdrop                           bool
	SyncthingURL, SyncthingAPIKey              string
	SyncthingFolders                           string
	LazyLibrarianURL, LazyAPIKey               string
	BookBridgeURL, BookBridgeProgressReaders   string
	BookBridgeRemoteAuthHeader, HardcoverToken string
	LibraryInterval, DownloadInterval, Timeout time.Duration
}

type adapterJob struct {
	id        string
	sourceKey string
	interval  time.Duration
	fetch     func(context.Context) (adapters.Data, error)
	observed  func(journey) bool
}

type upstreamClients struct {
	upstreams Upstreams
	jobs      []adapterJob
	abs       *adapters.Audiobookshelf
	grimmory  *adapters.Grimmory
	lazy      *adapters.LazyLibrarian
	bridge    *adapters.BookBridge
}

func (u Upstreams) connect() upstreamClients {
	if u.LibraryInterval <= 0 {
		u.LibraryInterval = DefaultLibraryInterval
	}
	if u.DownloadInterval <= 0 {
		u.DownloadInterval = DefaultDownloadInterval
	}
	if u.Timeout <= 0 {
		u.Timeout = DefaultAdapterTimeout
	}
	clients := upstreamClients{upstreams: u}
	add := func(id, key string, interval time.Duration, source adapters.Source, err error) {
		fetch := source.Fetch
		if err != nil {
			fetch = func(context.Context) (adapters.Data, error) { return adapters.Data{}, err }
		}
		clients.jobs = append(clients.jobs, adapterJob{id: id, sourceKey: key, interval: interval, fetch: fetch})
	}
	if u.ABSURL != "" {
		source, err := adapters.NewAudiobookshelf(u.ABSURL, u.ABSToken, u.Timeout)
		add(absID, sourceFingerprint(u.ABSURL), u.LibraryInterval, source, err)
		if err == nil {
			clients.abs = source
		}
	}
	if u.GrimmoryURL != "" {
		source, err := adapters.NewGrimmory(u.GrimmoryURL, u.GrimmoryUsername, u.GrimmoryPassword, u.Timeout)
		add(grimmoryID, sourceFingerprint(u.GrimmoryURL, u.GrimmoryUsername), u.LibraryInterval, source, err)
		if err == nil {
			clients.grimmory = source
		}
	}
	if u.LazyLibrarianURL != "" {
		source, err := adapters.NewLazyLibrarian(u.LazyLibrarianURL, u.LazyAPIKey, u.Timeout)
		add(lazyLibrarianID, sourceFingerprint(u.LazyLibrarianURL), u.DownloadInterval, source, err)
		if err == nil {
			clients.lazy = source
		}
	}
	if u.BookBridgeURL != "" {
		source, err := adapters.NewBookBridge(u.BookBridgeURL, probeTimeout)
		add(bookBridgeID, sourceFingerprint(u.BookBridgeURL), u.DownloadInterval, source, err)
		if err == nil {
			clients.bridge = source
		}
	}
	return clients
}

func sourceFingerprint(base string, identity ...string) string {
	return hashSource(strings.TrimRight(base, "/"), identity...)
}

func hashSource(base string, identity ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(append([]string{base}, identity...), "\x00"))))
}

func safeFailure(err error) adapters.Failure {
	var failure adapters.Failure
	if !errors.As(err, &failure) {
		var pointer *adapters.Failure
		if errors.As(err, &pointer) && pointer != nil {
			failure = *pointer
		}
	}
	switch failure.Code {
	case "invalid_base_url", "invalid_request", "invalid_response", "http_error",
		"response_too_large", "timeout", "canceled", "connection_error", "missing_credentials",
		"missing_credentials_or_folders", "invalid_bridge_remote_auth_header", "invalid_bridge_readers",
		"bridge_web_auth_required", "bridge_remote_auth_refused", "series_not_found", "queue_rejected",
		"bridge_configuration", "bookdrop_configuration":
		return failure
	default:
		return adapters.Failure{Code: "adapter_error"}
	}
}

func logFailure(name string, err error) adapters.Failure {
	failure := safeFailure(err)
	if failure.Code == "adapter_error" {
		log.Printf("%s error_class=%T", name, err)
	} else {
		log.Printf("%s code=%s status=%d", name, failure.Code, failure.Status)
	}
	return failure
}

type pollClock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func nowUTC(clock pollClock) time.Time {
	return clock.Now().UTC()
}

func jitter(interval time.Duration) time.Duration {
	spread := interval / 10
	return interval - spread + rand.N(2*spread+1)
}

// Each job owns its loop, so a refresh always finishes before another begins.
func schedule(ctx context.Context, clock pollClock, interval time.Duration, wake <-chan struct{}, run func(context.Context) error) {
	retries := [...]time.Duration{30 * time.Second, time.Minute, 2 * time.Minute}
	failures := 0
	for ctx.Err() == nil {
		started := nowUTC(clock)
		err := run(ctx)
		delay := jitter(interval)
		if err == nil {
			failures = 0
			if elapsed := nowUTC(clock).Sub(started); delay > 0 && elapsed > 0 {
				delay -= elapsed % delay
			}
		} else if failures < len(retries) {
			// Wait the full retry delay after the failed attempt finishes.
			delay = min(delay, retries[failures])
			failures++
		}
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-clock.After(delay):
		case <-wake:
		}
	}
}

type snapshot struct {
	data       adapters.Data
	updatedAt  time.Time
	staleSince time.Time
	failure    *adapters.Failure
}

type poller struct {
	clock pollClock
	db    *snapshotDB
	mu    sync.RWMutex
	data  map[string]snapshot
}

func (p *poller) refresh(ctx context.Context, job adapterJob) error {
	data, err := job.fetch(ctx)
	now := nowUTC(p.clock)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		value := snapshot{data: data, updatedAt: now}
		saveCtx, cancel := context.WithTimeout(ctx, databaseTimeout)
		defer cancel()
		err := p.db.save(saveCtx, job, value)
		if err != nil {
			logFailure("save snapshot "+job.id, err)
		}
		p.mu.Lock()
		p.data[job.id] = value
		p.mu.Unlock()
		return err
	}

	failure := logFailure(job.id, err)
	p.mu.Lock()
	value := p.data[job.id]
	if value.staleSince.IsZero() {
		// If the snapshot had already expired, preserve the earlier stale time.
		value = value.withAge(now, job.interval)
		if value.staleSince.IsZero() {
			value.staleSince = now
		}
	}
	value.failure = &failure
	p.data[job.id] = value
	p.mu.Unlock()
	return err
}

func (s snapshot) withAge(now time.Time, interval time.Duration) snapshot {
	if s.staleSince.IsZero() && !s.updatedAt.IsZero() {
		expiry := s.updatedAt.Add(3 * interval)
		if now.After(expiry) {
			s.staleSince = expiry
		}
	}
	return s
}

func (p *poller) get(id string, interval time.Duration) snapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.data[id].withAge(nowUTC(p.clock), interval)
}
