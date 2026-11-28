package app

import (
	"context"

	"github.com/jshauns81/library/hub/poll"
)

func (h *seriesHub) refreshBookdrop(ctx context.Context, clock poll.Clock) error {
	err := h.observations.RefreshBookdrop(ctx, clock, h.db, h.journeySource)
	if ctx.Err() == nil {
		h.observerHealth.Record(poll.BookdropObserver, err)
	}
	return err
}

func (h *seriesHub) refreshSyncthing(ctx context.Context, clock poll.Clock) error {
	err := h.observations.RefreshSyncthing(ctx, clock, h.db, h.journeySource)
	if ctx.Err() == nil {
		h.observerHealth.Record(poll.SyncthingObserver, err)
	}
	return err
}
