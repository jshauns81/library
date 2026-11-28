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
}

func (u Upstreams) jobs() []adapterJob {
	if u.LibraryInterval <= 0 {
		u.LibraryInterval = DefaultLibraryInterval
	}
	if u.DownloadInterval <= 0 {
		u.DownloadInterval = DefaultDownloadInterval
	}
	if u.Timeout <= 0 {
		u.Timeout = DefaultAdapterTimeout
	}
	var jobs []adapterJob
	add := func(id, base string, interval time.Duration, source adapters.Source, err error) {
		fetch := source.Fetch
		if err != nil {
			fetch = func(context.Context) (adapters.Data, error) { return adapters.Data{}, err }
		}
		sourceKey := sourceFingerprint(base)
		jobs = append(jobs, adapterJob{id, sourceKey, interval, fetch})
	}
	if u.ABSURL != "" {
		source, err := adapters.NewAudiobookshelf(u.ABSURL, u.ABSToken, u.Timeout)
		add(absID, u.ABSURL, u.LibraryInterval, source, err)
	}
	if u.GrimmoryURL != "" {
		source, err := adapters.NewGrimmory(u.GrimmoryURL, u.GrimmoryUsername, u.GrimmoryPassword, u.Timeout)
		add(grimmoryID, strings.TrimRight(u.GrimmoryURL, "/")+"\x00"+u.GrimmoryUsername, u.LibraryInterval, source, err)
	}
	if u.LazyLibrarianURL != "" {
		source, err := adapters.NewLazyLibrarian(u.LazyLibrarianURL, u.LazyAPIKey, u.Timeout)
		add(lazyLibrarianID, u.LazyLibrarianURL, u.DownloadInterval, source, err)
	}
	if u.BookBridgeURL != "" {
		source, err := adapters.NewBookBridge(u.BookBridgeURL, probeTimeout)
		add(bookBridgeID, u.BookBridgeURL, u.DownloadInterval, source, err)
	}
	return jobs
}

func sourceFingerprint(base string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimRight(base, "/"))))
}

type pollClock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type wallClock struct{}

func (wallClock) Now() time.Time                         { return time.Now() }
func (wallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func jitter(interval time.Duration) time.Duration {
	spread := interval / 10
	return interval - spread + rand.N(2*spread+1)
}

// Each job owns its loop, so a refresh always finishes before another begins.
func schedule(ctx context.Context, clock pollClock, interval time.Duration, wake <-chan struct{}, run func(context.Context) error) {
	retries := [...]time.Duration{30 * time.Second, time.Minute, 2 * time.Minute}
	failures := 0
	for ctx.Err() == nil {
		started := clock.Now()
		err := run(ctx)
		delay := jitter(interval)
		if elapsed := clock.Now().Sub(started); elapsed > 0 {
			delay -= elapsed % delay
		}
		if err == nil {
			failures = 0
		} else if failures < len(retries) {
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
	now := p.clock.Now().UTC()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		value := snapshot{data: data, updatedAt: now}
		saveCtx, cancel := context.WithTimeout(ctx, databaseTimeout)
		defer cancel()
		err := p.db.save(saveCtx, job, value)
		if err != nil {
			log.Printf("could not save snapshot for %s", job.id)
		}
		p.mu.Lock()
		p.data[job.id] = value
		p.mu.Unlock()
		return err
	}

	failure := adapters.Failure{Code: "adapter_error"}
	_ = errors.As(err, &failure)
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
	return p.data[id].withAge(p.clock.Now(), interval)
}
