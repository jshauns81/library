package app

import (
	"context"
	"errors"
	"strings"

	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// The bookcase reads every library with the hub's own accounts, which open
// everything, so the hub decides here what it draws for each Reader: the
// copies in their Personal library and the copies Shared with them, from its
// own tables. The Services still refuse everything else on their own; a
// fault here shows a title and opens nothing.

// readerAccess says which copies are here for one Reader. The zero value
// allows everything: it is what an Admin gets, and a Reader the hub has
// never set up, whose bookcase stays as it was.
type readerAccess struct {
	// limited is set for a Reader the hub keeps a record of. Only what the
	// other fields name is then here for them.
	limited bool
	// copies holds the copies that are here, by Service and id.
	copies map[[2]string]bool
	// follows holds the Series the Reader follows, and asked the Books they
	// asked for, which may show as being looked for.
	follows, asked map[int]bool
	// stand lists the copies that stand on the case unopened: the Reader's
	// Personal library, and each Book or Series Shared with them.
	stand []store.StandingCopy
}

// accessFor returns what is here for a Reader. It has no error to return:
// when the hub cannot read what a Reader it has set up may see, nothing is
// here for them until it can.
func (h *Server) accessFor(ctx context.Context, cfg config, who reader) readerAccess {
	name := readerName(who)
	if h == nil || h.db == nil || name == "" || who.Admin {
		return readerAccess{}
	}
	record, err := h.db.ReaderRecord(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return readerAccess{}
	}
	access := readerAccess{limited: true}
	if err != nil {
		poll.LogFailure("read a Reader's record for the bookcase", err)
		return access
	}
	if record.State != store.ReaderReady {
		// Asked, being set up or declined: nothing is theirs yet.
		return access
	}
	if access.copies, err = h.db.ReaderCopies(ctx, name, record.ABSLibrary, record.GrimmoryLibrary); err != nil {
		poll.LogFailure("read what is here for a Reader", err)
		return readerAccess{limited: true}
	}
	if access.stand, err = h.db.ReaderStanding(ctx, name, record.ABSLibrary, record.GrimmoryLibrary); err != nil {
		poll.LogFailure("read what stands on a Reader's bookcase", err)
		return readerAccess{limited: true}
	}
	if access.follows, err = h.db.ReaderFollows(ctx, name); err != nil {
		poll.LogFailure("read the Series a Reader follows", err)
		return readerAccess{limited: true}
	}
	asks, err := h.db.BookAsksBy(ctx, name)
	if err != nil {
		poll.LogFailure("read the Books a Reader asked for", err)
		return readerAccess{limited: true}
	}
	access.asked = make(map[int]bool, len(asks))
	for _, ask := range asks {
		access.asked[ask.BookID] = true
	}
	return access
}

// libraryCopy reports whether a Match is a copy a library Service holds.
func libraryCopy(source string) bool { return source == absID || source == grimmoryID }

// here returns the copies among matches that are here for the Reader. It
// answers the same when asked again about its own answer, and leaves the
// list it was given as it was.
func (a readerAccess) here(matches []store.BookMatch) []store.BookMatch {
	if !a.limited {
		return matches
	}
	var kept []store.BookMatch
	for _, item := range matches {
		switch {
		case libraryCopy(item.Source):
			if a.copies[[2]string{item.Source, item.ItemID}] {
				kept = append(kept, item)
			}
		case a.asked[item.BookID]:
			// The search for a Book the Reader asked for. It may say the Book
			// is being looked for or on its way, never that it is here: only
			// a copy in a library says that.
			if item.Ebook == "owned" {
				item.Ebook = ""
			}
			if item.Audiobook == "owned" {
				item.Audiobook = ""
			}
			kept = append(kept, item)
		}
	}
	return kept
}

// shelf reports whether a followed Series stands on the Reader's case. held
// says whether any of its Books is here for them.
func (a readerAccess) shelf(seriesID int, held bool) bool {
	return !a.limited || held || a.follows[seriesID]
}

// mine returns the copies a Reader is part-way through that are still here
// for them. A Service goes on listing a Reader's place in a Book after the
// Book is un-shared, so its own list is not enough.
func (a readerAccess) mine(copies []readingCopy) []readingCopy {
	if !a.limited {
		return copies
	}
	var kept []readingCopy
	for _, copy := range copies {
		if !libraryCopy(copy.Key.source) || a.copies[[2]string{copy.Key.source, copy.Key.id}] {
			kept = append(kept, copy)
		}
	}
	return kept
}

// canAsk reports whether a Reader who is not an Admin may ask for Books:
// Sharing is on, LazyLibrarian can be asked, and the hub has set the Reader
// up and not marked them young.
func (h *Server) canAsk(who reader) bool {
	name := readerName(who)
	if h == nil || h.sharing == nil || h.db == nil || h.series == nil || h.series.lazy == nil || who.Admin || name == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(h.runContext(), store.Timeout)
	defer cancel()
	record, err := h.db.ReaderRecord(ctx, name)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			poll.LogFailure("read a Reader's record", err)
		}
		return false
	}
	return record.State == store.ReaderReady && !record.Young && strings.TrimSpace(record.Reader) != ""
}
