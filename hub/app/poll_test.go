package app

import (
	"context"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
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
				p := poll.New(clock)
				job := adapterJob{id: grimmoryID, sourceKey: "fixture", interval: DefaultLibraryInterval,
					fetch: func(context.Context) (adapters.Data, error) { return adapters.Data{}, refresh() }}
				poll.Schedule(ctx, clock, job.interval, nil, func(ctx context.Context) error {
					return p.Refresh(ctx, job.id, job.interval, job.fetch, nil)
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

func newTestPoller(clock poll.Clock, data map[string]poll.Snapshot) *poll.Poller {
	p := poll.New(clock)
	for id, value := range data {
		p.Seed(id, value)
	}
	return p
}

func testDB(t *testing.T, path string) *store.Store {
	t.Helper()
	db, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
