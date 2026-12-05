// Package poll schedules refreshes and tracks the freshness of observations.
package poll

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

func SafeFailure(err error) adapters.Failure {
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
		"bridge_web_auth_required", "bridge_remote_auth_refused", "series_not_found", "command_rejected",
		"bridge_configuration", "bookdrop_configuration":
		return failure
	default:
		return adapters.Failure{Code: "adapter_error"}
	}
}

func LogFailure(name string, err error) adapters.Failure {
	failure := SafeFailure(err)
	if failure.Code == "adapter_error" {
		log.Printf("%s error_class=%T", name, err)
	} else {
		log.Printf("%s code=%s status=%d", name, failure.Code, failure.Status)
	}
	return failure
}

type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type WallClock struct{}

func (WallClock) Now() time.Time                         { return time.Now() }
func (WallClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func NowUTC(clock Clock) time.Time {
	return clock.Now().UTC()
}

func jitter(interval time.Duration) time.Duration {
	spread := interval / 10
	return interval - spread + rand.N(2*spread+1)
}

// Each job owns its loop, so a refresh always finishes before another begins.
func Schedule(ctx context.Context, clock Clock, interval time.Duration, wake <-chan struct{}, run func(context.Context) error) {
	retries := [...]time.Duration{30 * time.Second, time.Minute, 2 * time.Minute}
	failures := 0
	for ctx.Err() == nil {
		started := NowUTC(clock)
		err := run(ctx)
		delay := jitter(interval)
		if err == nil {
			failures = 0
			if elapsed := NowUTC(clock).Sub(started); delay > 0 && elapsed > 0 {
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

type Snapshot struct {
	Data       adapters.Data
	UpdatedAt  time.Time
	StaleSince time.Time
	Failure    *adapters.Failure
}

type Poller struct {
	clock Clock
	mu    sync.RWMutex
	data  map[string]Snapshot
}

func New(clock Clock) *Poller {
	return &Poller{clock: clock, data: make(map[string]Snapshot)}
}

// Seed installs an initial snapshot loaded by the caller.
func (p *Poller) Seed(id string, value Snapshot) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.data[id] = value
}

func (p *Poller) Refresh(ctx context.Context, id string, interval time.Duration,
	fetch func(context.Context) (adapters.Data, error), save func(context.Context, adapters.Data, time.Time) error) error {
	data, err := fetch(ctx)
	now := NowUTC(p.clock)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		value := Snapshot{Data: data, UpdatedAt: now}
		if save != nil {
			err = save(ctx, data, now)
			if err != nil {
				LogFailure("save snapshot "+id, err)
			}
		}
		p.Seed(id, value)
		return err
	}

	failure := LogFailure(id, err)
	p.mu.Lock()
	value := p.data[id]
	if value.StaleSince.IsZero() {
		// If the snapshot had already expired, preserve the earlier stale time.
		value = value.withAge(now, interval)
		if value.StaleSince.IsZero() {
			value.StaleSince = now
		}
	}
	value.Failure = &failure
	p.data[id] = value
	p.mu.Unlock()
	return err
}

func (s Snapshot) withAge(now time.Time, interval time.Duration) Snapshot {
	if s.StaleSince.IsZero() && !s.UpdatedAt.IsZero() {
		expiry := s.UpdatedAt.Add(3 * interval)
		if now.After(expiry) {
			s.StaleSince = expiry
		}
	}
	return s
}

func (p *Poller) Now() time.Time { return NowUTC(p.clock) }

func (p *Poller) Get(id string, interval time.Duration) Snapshot {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.data[id].withAge(NowUTC(p.clock), interval)
}
