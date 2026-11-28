package poll

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

type tick struct {
	delay time.Duration
	fire  chan time.Time
}

type fakeClock struct {
	now   time.Time
	ticks chan tick
}

func (c *fakeClock) Now() time.Time { return c.now }
func (c *fakeClock) After(delay time.Duration) <-chan time.Time {
	timer := tick{delay: delay, fire: make(chan time.Time, 1)}
	c.ticks <- timer
	return timer.fire
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for test goroutine")
		var zero T
		return zero
	}
}

func TestScheduleSlowFailureAndZeroDelay(t *testing.T) {
	for _, tc := range []struct {
		name               string
		interval           time.Duration
		elapsed            time.Duration
		err                error
		minDelay, maxDelay time.Duration
	}{
		{"slow failed retry", time.Minute, 53 * time.Second, errors.New("fixture failure"), 30 * time.Second, 30 * time.Second},
		{"slow successful refresh", time.Minute, 53 * time.Second, nil, time.Second, 13 * time.Second},
		{"zero delay", 0, time.Nanosecond, nil, 0, 0},
		{"nanosecond interval", time.Nanosecond, 2 * time.Nanosecond, nil, time.Nanosecond, time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			clock := &fakeClock{ticks: make(chan tick, 1)}
			done := make(chan struct{})
			go func() {
				defer close(done)
				Schedule(ctx, clock, tc.interval, nil, func(context.Context) error {
					clock.now = clock.now.Add(tc.elapsed)
					return tc.err
				})
			}()
			timer := await(t, clock.ticks)
			if timer.delay < tc.minDelay || timer.delay > tc.maxDelay {
				t.Errorf("delay = %v, want %v–%v", timer.delay, tc.minDelay, tc.maxDelay)
			}
			cancel()
			await(t, done)
		})
	}
}

func TestScheduleIntervalsAndNoOverlap(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := time.Date(2024, 8, 1, 12, 0, 0, 0, time.UTC)
	for _, every := range []time.Duration{30 * time.Second, 5 * time.Minute} {
		t.Run(every.String(), func(t *testing.T) {
			clock := &fakeClock{now: now, ticks: make(chan tick, 2)}
			started := make(chan struct{}, 2)
			unblock := make(chan struct{}, 2)
			done := make(chan struct{})
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			go func() {
				defer close(done)
				Schedule(ctx, clock, every, nil, func(ctx context.Context) error {
					started <- struct{}{}
					select {
					case <-unblock:
					case <-ctx.Done():
					}
					return nil
				})
			}()
			await(t, started)
			select {
			case <-clock.ticks:
				t.Fatal("an interval was scheduled while its adapter was running")
			case <-started:
				t.Fatal("overlapping run")
			default:
			}
			unblock <- struct{}{}
			for range 2 {
				timer := await(t, clock.ticks)
				if timer.delay < 9*every/10 || timer.delay > 11*every/10 {
					t.Fatalf("delay %v outside jitter window around %v", timer.delay, every)
				}
				timer.fire <- now.Add(timer.delay)
				await(t, started)
				unblock <- struct{}{}
			}
			cancel()
			await(t, done)
		})
	}
}

func TestPollerStalenessAndRetainedData(t *testing.T) {
	clock := &fakeClock{now: time.Date(2024, 8, 1, 12, 0, 0, 0, time.FixedZone("Fixture", 3600))}
	p := New(clock)
	fetchErr := error(nil)
	const id = "abs"
	const interval = 5 * time.Minute
	fetch := func(context.Context) (adapters.Data, error) {
		if fetchErr != nil {
			return adapters.Data{}, fetchErr
		}
		return adapters.Data{Counts: []adapters.Count{{Label: "Books", Value: 12}}}, nil
	}
	var saved []Snapshot
	save := func(_ context.Context, data adapters.Data, at time.Time) error {
		saved = append(saved, Snapshot{Data: data, UpdatedAt: at})
		return nil
	}
	first := clock.Now()
	p.Refresh(t.Context(), id, interval, fetch, save)
	check := func(updated, stale time.Time, failure bool) {
		t.Helper()
		s := p.Get(id, interval)
		if s.UpdatedAt != updated.UTC() || s.StaleSince != stale.UTC() ||
			(s.Failure != nil) != failure || len(s.Data.Counts) != 1 || s.Data.Counts[0].Value != 12 {
			t.Fatalf("unexpected snapshot %+v", s)
		}
	}
	check(first, time.Time{}, false)

	clock.now = first.Add(time.Minute)
	fetchErr = adapters.Failure{Code: "timeout"}
	p.Refresh(t.Context(), id, interval, fetch, save)
	check(first, clock.Now(), true)
	if len(saved) != 1 || !saved[0].UpdatedAt.Equal(first) || saved[0].Failure != nil || saved[0].Data.Counts[0].Value != 12 {
		t.Fatalf("failed refresh overwrote saved snapshot: %+v", saved)
	}

	clock.now = first.Add(2 * time.Minute)
	fetchErr = nil
	p.Refresh(t.Context(), id, interval, fetch, save)
	second := clock.Now()
	check(second, time.Time{}, false)
	expiry := second.Add(3 * interval)
	clock.now = expiry
	check(second, time.Time{}, false)
	clock.now = expiry.Add(time.Nanosecond)
	check(second, expiry, false)
}
