package app

import (
	"context"
	"log"
	"strconv"
	"time"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// The bookcase's Try again and I'll find it myself run here, so an Admin's
// answer and the Keeper's record of it cannot drift apart. The caller holds
// the LazyLibrarian slot.

// retryHeld queues and searches one Format again. With a Wanted Journey it
// also clears the Keeper's gave-up mark and restarts the wait before the
// Keeper may give up again.
func (h *seriesHub) retryHeld(ctx context.Context, lazyID, format string, journey store.Journey) error {
	if err := h.lazy.Queue(ctx, lazyID, format); err != nil {
		return err
	}
	if err := h.lazy.SearchBook(ctx, lazyID, format); err != nil {
		return err
	}
	if journey.ID != "" {
		now := poll.NowUTC(h.clock)
		// Without an earlier gave_up decision this one starts the wait.
		d := store.KeeperDecision{BookID: lazyID, Format: format, Action: keeperGaveUp, Title: journey.Book.Title,
			Reason: keeperNotFound, Mode: "admin", Outcome: keeperRetried,
			Detail: "since=" + journey.Since.UTC().Format(time.RFC3339)}
		if err := h.db.RetryJourney(ctx, h.journeySource, journey.ID, d, now); err != nil {
			return err
		}
	}
	log.Printf("keeper action=retry format=%s mode=admin outcome=%s book=%q", format, keeperDone, lazyID)
	return nil
}

// dropHeld stops LazyLibrarian looking for one Format, settles the Keeper's
// fetch_next decision so no later pass wants the Format again, and hides the
// Journey. An Admin can still ask for the Book.
func (h *seriesHub) dropHeld(ctx context.Context, lazyID string, hardcoverID int, title, format string, journey store.Journey) error {
	if err := h.lazy.Unqueue(ctx, lazyID, format); err != nil {
		return err
	}
	// The next Match refresh reads the Format as no longer Wanted.
	defer h.signal()
	if h.journeySource != "" {
		now := poll.NowUTC(h.clock)
		if err := h.dismissFetchNext(ctx, lazyID, hardcoverID, title, format, now); err != nil {
			return err
		}
		if journey.ID != "" {
			if err := h.db.HideJourney(ctx, journey.ID, now); err != nil {
				return err
			}
		}
	}
	log.Printf("keeper action=dismiss format=%s mode=admin outcome=%s book=%q", format, keeperDone, lazyID)
	return nil
}

func (h *seriesHub) dismissFetchNext(ctx context.Context, lazyID string, hardcoverID int, title, format string, now time.Time) error {
	if hardcoverID == 0 {
		matches, err := h.db.Matches(ctx)
		if err != nil {
			return err
		}
		hardcoverID = store.HardcoverByWantedItem(matches)[lazyID]
	}
	if hardcoverID == 0 {
		// fetch_next wants only Books the hub has matched to Hardcover.
		return nil
	}
	return h.db.RecordKeeperDecision(ctx, h.journeySource, store.KeeperDecision{
		BookID: "hardcover:" + strconv.Itoa(hardcoverID), Format: format, Action: keeperFetchNext, Title: title,
		Reason: "admin_dismissed", Mode: "admin", Outcome: keeperDismissed}, now)
}
