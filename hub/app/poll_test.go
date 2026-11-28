package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

type tick struct {
	delay time.Duration
	fire  chan time.Time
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
				schedule(ctx, clock, tc.interval, nil, func(context.Context) error {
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
				schedule(ctx, clock, every, nil, func(ctx context.Context) error {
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

func TestLibraryAndMatchRefreshBackoff(t *testing.T) {
	for _, job := range []string{"library", "matches"} {
		t.Run(job, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			clock := &fakeClock{now: journeyTestTime, ticks: make(chan tick, 1)}
			h, db := setupSeries(t)
			h.series.journeySource = "synthetic-source"
			saveWantedBooks(t, db, clock.Now(), h.series.journeySource, adapters.WantedBook{State: "wanted", Format: "ebook",
				Book: adapters.CatalogBook{ID: "harbor", Title: "Harbor of Lanterns"}})
			calls := 0
			refresh := func() error {
				calls++
				if calls <= 4 || calls == 6 {
					return adapters.Failure{Code: "connection_error"}
				}
				return nil
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if job == "matches" {
					h.series.catalogs = []seriesCatalog{{id: grimmoryID, fetch: func(context.Context, matchIndex, func(adapters.CatalogBook)) error {
						return refresh()
					}}}
					h.series.run(ctx, clock, DefaultLibraryInterval)
					return
				}
				p := &poller{clock: clock, db: db, data: make(map[string]snapshot)}
				job := adapterJob{id: grimmoryID, sourceKey: "fixture", interval: DefaultLibraryInterval,
					fetch: func(context.Context) (adapters.Data, error) { return adapters.Data{}, refresh() }}
				schedule(ctx, clock, job.interval, nil, func(ctx context.Context) error {
					return p.refresh(ctx, job)
				})
			}()
			for _, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 0, 0, 30 * time.Second} {
				timer := await(t, clock.ticks)
				if want == 0 {
					if timer.delay < 9*DefaultLibraryInterval/10 || timer.delay > 11*DefaultLibraryInterval/10 {
						t.Fatalf("delay = %v, want normal interval", timer.delay)
					}
				} else if timer.delay != want {
					t.Fatalf("delay = %v, want %v", timer.delay, want)
				}
				timer.fire <- clock.now.Add(timer.delay)
			}
			cancel()
			await(t, done)
		})
	}
}

func TestPollerStalenessAndRetainedData(t *testing.T) {
	clock := &fakeClock{now: time.Date(2024, 8, 1, 12, 0, 0, 0, time.FixedZone("Fixture", 3600))}
	p := &poller{clock: clock, data: map[string]snapshot{}, db: testDB(t, filepath.Join(t.TempDir(), "hub.db"))}
	fetchErr := error(nil)
	job := adapterJob{id: absID, sourceKey: "fixture", interval: 5 * time.Minute, fetch: func(context.Context) (adapters.Data, error) {
		if fetchErr != nil {
			return adapters.Data{}, fetchErr
		}
		return adapters.Data{Counts: []adapters.Count{{Label: "Books", Value: 12}}}, nil
	}}
	first := clock.Now()
	p.refresh(t.Context(), job)
	check := func(updated, stale time.Time, failure bool) {
		t.Helper()
		s := p.get(job.id, job.interval)
		if s.updatedAt != updated.UTC() || s.staleSince != stale.UTC() ||
			(s.failure != nil) != failure || len(s.data.Counts) != 1 || s.data.Counts[0].Value != 12 {
			t.Fatalf("unexpected snapshot %+v", s)
		}
	}
	check(first, time.Time{}, false)

	clock.now = first.Add(time.Minute)
	fetchErr = adapters.Failure{Code: "timeout"}
	p.refresh(t.Context(), job)
	check(first, clock.Now(), true)
	stored, err := p.db.load(t.Context(), job)
	if err != nil || !stored.updatedAt.Equal(first) || stored.failure != nil || stored.data.Counts[0].Value != 12 {
		t.Fatalf("failed refresh overwrote saved snapshot: %+v, %v", stored, err)
	}

	clock.now = first.Add(2 * time.Minute)
	fetchErr = nil
	p.refresh(t.Context(), job)
	second := clock.Now()
	check(second, time.Time{}, false)
	expiry := second.Add(3 * job.interval)
	clock.now = expiry
	check(second, time.Time{}, false)
	clock.now = expiry.Add(time.Nanosecond)
	check(second, expiry, false)
}

func TestConfiguredAdapterIntervals(t *testing.T) {
	u := Upstreams{
		ABSURL: "https://audio.example.org", GrimmoryURL: "https://read.example.org",
		LazyLibrarianURL: "https://downloads.example.org", BookBridgeURL: "https://sync.example.org",
		LibraryInterval: 5 * time.Minute, DownloadInterval: 30 * time.Second,
	}
	jobs := u.connect().jobs
	if len(jobs) != 4 {
		t.Fatalf("made %d jobs, want 4", len(jobs))
	}
	for _, job := range jobs {
		want := u.DownloadInterval
		if job.id == absID || job.id == grimmoryID {
			want = u.LibraryInterval
		}
		if job.interval != want {
			t.Errorf("%s interval = %v, want %v", job.id, job.interval, want)
		}
	}
	if jobs := (Upstreams{}).connect().jobs; len(jobs) != 0 {
		t.Fatalf("empty URLs made %d jobs", len(jobs))
	}
}
