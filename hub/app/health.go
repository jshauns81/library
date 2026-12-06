package app

import (
	"context"
	"fmt"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/poll"
)

// The hub reports on itself, so a fault shows without anyone opening a page:
// it fetches the cover of every Book the household holds, counts what it
// could not get and why, and says so in one log line and on /api/health.

const (
	coverWarmEvery = 15 * time.Minute
	coverWarmPause = 150 * time.Millisecond
	healthEvery    = 20 * time.Second
)

// count adds one cover lookup to the tally for its outcome.
func (c *coverShelf) count(outcome string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if c.tally == nil {
		c.tally = make(map[string]int)
	}
	c.tally[outcome]++
}

// coverHealth is where the household's covers stand after one pass over them.
type coverHealth struct {
	// Wanted is the Books the household holds; Kept, None and Later add up to it.
	Wanted int `json:"wanted"`
	Kept   int `json:"kept"`
	// None is the Books no source has a portrait cover for.
	None int `json:"none"`
	// Later is the Books whose cover could not be looked up, by reason.
	Later     int            `json:"later"`
	Reasons   map[string]int `json:"reasons,omitempty"`
	CheckedAt time.Time      `json:"checked_at"`
}

// ReasonList is the reasons as the Admin page shows them.
func (c coverHealth) ReasonList() string { return strings.ReplaceAll(c.reasons(), ",", ", ") }

func (c coverHealth) reasons() string {
	parts := make([]string, 0, len(c.Reasons))
	for reason, n := range c.Reasons {
		parts = append(parts, reason+":"+strconv.Itoa(n))
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// warmCovers looks for the cover of every Book the household holds, one at a
// time, and returns where they stand.
func (h *Server) warmCovers(ctx context.Context, pause time.Duration) (coverHealth, error) {
	health := coverHealth{Reasons: make(map[string]int)}
	matches, err := h.series.db.Matches(ctx)
	if err != nil {
		return health, err
	}
	ids := make([]int, 0, len(matches))
	for id := range matches {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	health.Wanted = len(ids)
	for _, id := range ids {
		if ctx.Err() != nil {
			return health, ctx.Err()
		}
		key := "h" + strconv.Itoa(id)
		fresh := h.covers.load(key) == nil
		switch _, outcome := h.obtainCover(ctx, key); outcome {
		case coverKept:
			health.Kept++
		case coverNone:
			health.None++
		default:
			health.Later++
			health.Reasons[outcome]++
		}
		if fresh && pause > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(pause):
			}
		}
	}
	health.CheckedAt = h.pageNow()
	return health, nil
}

// reportHealth writes the health line once the first pass over the covers is
// done, and again whenever it changes: a source that stops answering shows in
// the log within the interval.
func (h *Server) reportHealth(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	last := ""
	for {
		h.covers.mutex.Lock()
		health := h.covers.health
		h.covers.mutex.Unlock()
		if !health.CheckedAt.IsZero() {
			if line := healthLine(h.version, health, h.staleSources()); line != last {
				log.Print(line)
				last = line
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// keepCoversWarm runs warmCovers for as long as the hub runs. reportHealth
// logs each result.
func (h *Server) keepCoversWarm(ctx context.Context, clock poll.Clock) {
	poll.Schedule(ctx, clock, coverWarmEvery, nil, func(ctx context.Context) error {
		health, err := h.warmCovers(ctx, coverWarmPause)
		if err != nil {
			return err
		}
		h.covers.mutex.Lock()
		h.covers.health = health
		h.covers.mutex.Unlock()
		if health.Later > 0 {
			return fmt.Errorf("%d covers could not be looked up", health.Later)
		}
		return nil
	})
}

// healthLine is the one line scripts/live-check.sh reads. It names counts and
// reasons only: never a title, a Reader or an address.
func healthLine(version string, covers coverHealth, stale []string) string {
	return fmt.Sprintf("health version=%q covers_wanted=%d covers_kept=%d covers_none=%d covers_later=%d reasons=%q stale=%q",
		version, covers.Wanted, covers.Kept, covers.None, covers.Later, covers.reasons(), strings.Join(stale, ","))
}

// staleSources lists the sources whose last poll failed.
func (h *Server) staleSources() []string {
	var stale []string
	for id, interval := range h.intervals {
		if snapshot := h.poller.Get(id, interval); snapshot.Failure != nil {
			stale = append(stale, id)
		}
	}
	sort.Strings(stale)
	return stale
}

// hubHealth is what /api/health answers an Admin.
type hubHealth struct {
	Version string      `json:"version"`
	Covers  coverHealth `json:"covers"`
	// Lookups counts cover lookups by outcome since the hub started.
	Lookups map[string]int `json:"lookups"`
	// Stale lists the sources whose last poll failed.
	Stale []string `json:"stale"`
	OK    bool     `json:"ok"`
}

func (h *Server) health() hubHealth {
	result := hubHealth{Version: h.version, Lookups: make(map[string]int), Stale: h.staleSources()}
	if h.covers != nil {
		h.covers.mutex.Lock()
		result.Covers = h.covers.health
		for outcome, n := range h.covers.tally {
			result.Lookups[outcome] = n
		}
		h.covers.mutex.Unlock()
	}
	if result.Stale == nil {
		result.Stale = []string{}
	}
	result.OK = len(result.Stale) == 0 && result.Covers.Later == 0 && !result.Covers.CheckedAt.IsZero()
	return result
}
