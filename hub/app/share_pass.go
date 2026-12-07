package app

import (
	"cmp"
	"context"
	"errors"
	"log"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
	"github.com/jshauns81/library/hub/store"
)

// The sharing pass makes the Services agree with what the hub's tables say
// is Shared. It runs after a give or a take and on the library interval, one
// at a time, and every step of it can be repeated: a pass with nothing to
// change only reads.
//
// Three rules are kept here and nowhere else.
//   - In Audiobookshelf, tags are written before a user is changed, so a
//     Reader never stands on the allow-list ahead of the tags that open their
//     own Books (the sharing trial's first failure mode). The one exception
//     is a user that opens more than the hub would let it when the tags
//     cannot be written: it is narrowed anyway, and opens too little until
//     they are.
//   - Un-sharing takes a library or a tag away from the Reader. The hub never
//     deletes a Share library, which would delete every Reader's place in its
//     Books, and never deletes a Book (ADR 0023).
//   - A Reader who holds a household library whole is never also assigned a
//     Share library made inside it.

// shareRescanAfter is how long the hub waits for Grimmory to scan a Share
// library before it asks for the scan again.
const shareRescanAfter = 30 * time.Second

// shareSoon is how long the hub waits before it looks again for a record
// Grimmory is still scanning, and shareSoonTries how often in a row.
const (
	shareSoon      = 5 * time.Second
	shareSoonTries = 24
)

// shareEmptyAfter is how long a library that held copies must go on listing
// none before the hub believes it. A Service that is starting, or scanning a
// library again, can list a library as empty for a moment; taking that as
// the truth would take every Book in it away from the Readers it is Shared with.
const shareEmptyAfter = 2 * time.Minute

type itemKey struct {
	share        int64
	source, item string
}

// wantedItem is one household copy a share that stands should open, and
// what this pass made of it.
type wantedItem struct {
	share store.Share
	copy  store.LibraryCopy
	// decided is set once a Service's part of the pass has ruled on the copy.
	decided                   bool
	state, readerItem, detail string
	// unanswered is set when the Service did not answer what the hub asked
	// about the copy. It is no ruling: a copy that was applied stays so.
	unanswered bool
}

type sharePass struct {
	h   *Server
	s   *shareHub
	ctx context.Context
	now time.Time
	w   *shareWorld

	wanted map[itemKey]*wantedItem
	order  []itemKey
	// done names the Services whose part of the pass ran to its end.
	done map[string]bool
	// records are the records of each Grimmory library, as listed at the start.
	records map[int][]adapters.GrimmoryCopy
	// waiting is set when Grimmory has yet to scan a record the hub needs.
	waiting bool
	wholeOf map[string]map[libraryKey]bool
	// before holds every copy of every share as the last pass left it.
	before map[itemKey]store.ShareItem
	// unlisted names the audiobooks the hub remembers from a library that
	// listed none at this pass (see holdOver).
	unlisted map[string]bool
}

// whole lists the libraries a Reader holds whole, read once in a pass.
func (p *sharePass) whole(reader string) map[libraryKey]bool {
	if p.wholeOf == nil {
		p.wholeOf = make(map[string]map[libraryKey]bool)
	}
	if p.wholeOf[reader] == nil {
		p.wholeOf[reader] = p.w.whole(reader)
	}
	return p.wholeOf[reader]
}

// runSharePass runs one sharing pass.
func (h *Server) runSharePass(ctx context.Context) error {
	s := h.sharing
	if s == nil || h.db == nil {
		return nil
	}
	s.passing.Lock()
	defer s.passing.Unlock()
	p := &sharePass{h: h, s: s, ctx: ctx, now: s.now().UTC(), wanted: make(map[itemKey]*wantedItem), done: make(map[string]bool)}

	// 1. Where each Service files each copy now.
	absErr := p.readAudiobookshelf()
	grimmoryErr := p.readGrimmory()
	var err error
	if p.w, err = h.shareWorld(ctx); err != nil {
		return err
	}
	// 2. What should be open: asked Books that arrived, then each share's copies.
	if err := p.expand(); err != nil {
		return err
	}
	p.tellOfAsks()
	// 3. Audiobookshelf, then Grimmory. A Service that could not be read is left as it is.
	if absErr == nil {
		absErr = p.applyAudiobookshelf()
	}
	if grimmoryErr == nil {
		grimmoryErr = p.applyGrimmory()
	}
	if err := p.finish(); err != nil {
		return err
	}
	if p.waiting {
		s.again(h)
	} else {
		s.settled()
	}
	for name, err := range map[string]error{"Audiobookshelf": absErr, "Grimmory": grimmoryErr} {
		if err != nil && ctx.Err() == nil {
			poll.LogFailure("sharing pass: "+name, err)
		}
	}
	return errors.Join(absErr, grimmoryErr)
}

// readAudiobookshelf lists every Book of every Audiobookshelf library.
func (p *sharePass) readAudiobookshelf() error {
	libraries, err := p.s.abs.Libraries(p.ctx)
	if err != nil {
		return err
	}
	var copies []store.LibraryCopy
	known := make(map[libraryKey]knownLibrary)
	for _, library := range libraries {
		known[libraryKey{absID, library.ID}] = knownLibrary{name: library.Name, paths: library.Folders}
		listed, err := p.s.abs.LibraryCopies(p.ctx, library.ID)
		if err != nil {
			return err
		}
		for _, copy := range listed {
			copies = append(copies, store.LibraryCopy{Source: absID, ItemID: copy.ID, Library: copy.Library, Folder: copy.Folder, Tags: copy.Tags,
				Title: copy.Title, Author: copy.Author, Explicit: copy.Explicit})
		}
	}
	copies, held, err := p.holdOver(absID, copies, known)
	if err != nil {
		return err
	}
	for _, kept := range held {
		for _, copy := range kept {
			if p.unlisted == nil {
				p.unlisted = make(map[string]bool)
			}
			p.unlisted[copy.ItemID] = true
		}
	}
	if err := p.h.db.ReplaceLibraryCopies(p.ctx, absID, copies, p.now); err != nil {
		return err
	}
	p.s.know(absID, known)
	return nil
}

// holdOver keeps the copies of a library that held some at the last pass
// and lists none now, whether the Service lists the library as empty or does
// not list it at all. One such listing is not believed: the copies stand,
// and with them everything Shared from the library, until the library has
// listed none on a later pass at least shareEmptyAfter after the first. It
// returns the listing with those copies put back, and the copies by library.
func (p *sharePass) holdOver(source string, listed []store.LibraryCopy, known map[libraryKey]knownLibrary) ([]store.LibraryCopy, map[string][]store.LibraryCopy, error) {
	before, err := p.h.db.LibraryCopies(p.ctx)
	if err != nil {
		return nil, nil, err
	}
	had := make(map[string][]store.LibraryCopy)
	for _, copy := range before {
		if copy.Source == source {
			had[copy.Library] = append(had[copy.Library], copy)
		}
	}
	has := make(map[string]bool)
	for _, copy := range listed {
		has[copy.Library] = true
	}
	named := p.s.knownLibraries()
	held := make(map[string][]store.LibraryCopy)
	for _, library := range slices.Sorted(maps.Keys(had)) {
		key := libraryKey{source, library}
		if has[library] {
			p.s.listsCopies(key)
			continue
		}
		if !p.s.doubtEmpty(key, p.now) {
			log.Print("sharing: a library that held Books has gone on listing none, and is taken to hold none")
			continue
		}
		log.Print("sharing: a library that held Books lists none; what it held is kept until it has listed none for a while")
		held[library] = had[library]
		listed = append(listed, had[library]...)
		if _, there := known[key]; !there {
			if old, was := named[key]; was {
				known[key] = old
			}
		}
	}
	return listed, held, nil
}

// readGrimmory lists every record of every Grimmory library, Share libraries included.
func (p *sharePass) readGrimmory() error {
	libraries, err := p.s.grimmory.Libraries(p.ctx)
	if err != nil {
		return err
	}
	var copies []store.LibraryCopy
	known := make(map[libraryKey]knownLibrary)
	records := make(map[int][]adapters.GrimmoryCopy)
	for _, library := range libraries {
		id := strconv.Itoa(library.ID)
		known[libraryKey{grimmoryID, id}] = knownLibrary{name: library.Name, paths: library.Paths}
		listed, err := p.s.grimmory.LibraryBooks(p.ctx, library.ID)
		if err != nil {
			return err
		}
		records[library.ID] = listed
		for _, copy := range listed {
			folder := ""
			if copy.File != "" {
				folder = path.Dir(copy.File)
			}
			copies = append(copies, store.LibraryCopy{Source: grimmoryID, ItemID: strconv.Itoa(copy.ID), Library: id, Folder: folder, File: copy.File,
				Title: copy.Title, Author: strings.Join(copy.Authors, ", ")})
		}
	}
	copies, held, err := p.holdOver(grimmoryID, copies, known)
	if err != nil {
		return err
	}
	// The records of a library whose empty listing is not believed yet are
	// the ones it listed last.
	for library, kept := range held {
		id, err := strconv.Atoi(library)
		if err != nil {
			continue
		}
		for _, copy := range kept {
			if record, err := strconv.Atoi(copy.ItemID); err == nil {
				records[id] = append(records[id], adapters.GrimmoryCopy{ID: record, Library: id, File: copy.File, Title: copy.Title})
			}
		}
	}
	if err := p.h.db.ReplaceLibraryCopies(p.ctx, grimmoryID, copies, p.now); err != nil {
		return err
	}
	p.records = records
	p.s.know(grimmoryID, known)
	return nil
}

// tellOfAsks tells the Admins of each ask that waits for one of them: a
// Book the household held before the Reader asked. An ask is told of once.
// The Notice is kept under the ask's own number, so a later pass, or a hub
// that starts again, keeps none beside it.
func (p *sharePass) tellOfAsks() {
	waiting, err := p.h.waitingAsks(p.ctx, p.w)
	if err != nil {
		poll.LogFailure("read the Books Readers asked for", err)
		return
	}
	for _, ask := range waiting {
		if !p.s.tellOnce(ask.ID) {
			continue
		}
		p.h.notify(p.ctx, store.Notice{Reader: store.NoticeAdmins, Kind: "ask_waiting", Subject: strconv.FormatInt(ask.ID, 10),
			Title: ask.Name + " asked for " + ask.Title, Body: "The household has it already. Open Sharing to share it with them.", URL: "/share/"})
	}
}

// expand shares the asked Books that have arrived, then lists the copies
// each share that stands should open.
func (p *sharePass) expand() error {
	p.before = make(map[itemKey]store.ShareItem)
	for _, items := range p.w.items {
		for _, item := range items {
			p.before[itemKey{item.ShareID, item.Source, item.ItemID}] = item
		}
	}
	asks, err := p.h.db.OpenBookAsks(p.ctx)
	if err != nil {
		return err
	}
	added := false
	for _, ask := range asks {
		record, ready := p.w.ready(ask.Reader)
		if !ready || record.Young {
			continue
		}
		for _, format := range []string{formatEbook, formatAudiobook} {
			if at := ask.EbookAt; format == formatEbook && !at.IsZero() || format == formatAudiobook && !ask.AudioAt.IsZero() {
				continue
			}
			if len(p.w.bookCopies(ask.BookID, format)) == 0 {
				continue
			}
			// Asking shares only what arrives after the ask. A Format the
			// household held already stays an ask: the Sharing page shows
			// it to an Admin, who alone decides what a Reader may open.
			if p.w.heldBefore(ask.BookID, format, ask.AskedAt) {
				continue
			}
			if _, _, err := p.h.db.AddShare(p.ctx, store.Share{Reader: ask.Reader, Kind: store.ShareBook, Format: format, BookID: ask.BookID,
				SeriesID: 0, GivenBy: ask.Reader, Reason: store.ShareAsked, CreatedAt: p.now}); err != nil {
				return err
			}
			if err := p.h.db.StampBookAsk(p.ctx, ask.ID, format, p.now); err != nil {
				return err
			}
			added = true
		}
	}
	if added {
		if p.w.shares, err = p.h.db.Shares(p.ctx); err != nil {
			return err
		}
	}
	for _, share := range p.w.shares {
		if !share.EndedAt.IsZero() {
			continue
		}
		if _, ready := p.w.ready(share.Reader); !ready {
			continue
		}
		for _, copy := range p.shareCopies(share) {
			key := itemKey{share.ID, copy.Source, copy.ItemID}
			if p.wanted[key] == nil {
				p.wanted[key] = &wantedItem{share: share, copy: copy}
				p.order = append(p.order, key)
			}
		}
	}
	return nil
}

// shareCopies lists the household copies one share opens.
func (p *sharePass) shareCopies(share store.Share) []store.LibraryCopy {
	switch share.Kind {
	case store.ShareBook:
		return p.w.shareOf(share)
	case store.ShareSeries:
		_, books, err := p.h.seriesBooks(p.ctx, share.SeriesID)
		if err != nil {
			return nil
		}
		var copies []store.LibraryCopy
		for _, book := range books {
			copies = append(copies, p.w.bookCopies(book, share.Format)...)
		}
		return copies
	case store.ShareWholeLibrary:
		if !p.w.household(share.Source, share.Library) {
			return nil
		}
		return p.w.inLibrary[libraryKey{share.Source, share.Library}]
	case store.ShareAll:
		var copies []store.LibraryCopy
		for _, key := range p.w.householdLibraries() {
			copies = append(copies, p.w.inLibrary[key]...)
		}
		return copies
	}
	return nil
}

// each calls visit for every wanted copy one Service holds, in a fixed order.
func (p *sharePass) each(source string, visit func(*wantedItem)) {
	for _, key := range p.order {
		if key.source == source {
			visit(p.wanted[key])
		}
	}
}

func (item *wantedItem) decide(state, readerItem, detail string) {
	item.decided, item.state, item.readerItem, item.detail = true, state, readerItem, detail
}

// readyReaders lists the Readers the hub has finished setting up, by name.
func (p *sharePass) readyReaders() []store.ReaderRecord {
	var ready []store.ReaderRecord
	for _, record := range p.w.records {
		if record.State == store.ReaderReady {
			ready = append(ready, record)
		}
	}
	slices.SortFunc(ready, func(a, b store.ReaderRecord) int { return strings.Compare(a.Reader, b.Reader) })
	return ready
}

func sortedKeys(set map[string]bool) []string {
	return slices.Sorted(maps.Keys(set))
}

func sameStrings(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// applyAudiobookshelf writes the tags and then sets what each Reader's user
// may open. Tags first, users second, always.
func (p *sharePass) applyAudiobookshelf() error {
	// A Service that does not answer rules on nothing. The copies it was
	// asked about are left undecided, so one that was applied stays applied.
	fail := func(err error) error {
		p.each(absID, func(item *wantedItem) {
			if !item.decided {
				item.unanswered = true
			}
		})
		return err
	}
	users, err := p.s.abs.Users(p.ctx)
	if err != nil {
		return fail(err)
	}
	type plan struct {
		record          store.ReaderRecord
		user            adapters.ABSUser
		libraries, tags map[string]bool
		failed          bool
	}
	plans := make(map[string]*plan)
	var order []string
	readerTags := make(map[string]string)
	wide := make(map[string]string)
	for _, record := range p.readyReaders() {
		user, state := absUser(users, record)
		if state == absUserWide {
			wide[record.Reader] = user.Type
		}
		if state != absUserFound {
			continue
		}
		tag := p.s.readerTag(record.Reader)
		if other, taken := readerTags[tag]; taken && other != record.Reader {
			return fail(adapters.Failure{Code: shareWhyTags})
		}
		readerTags[tag] = record.Reader
		entry := &plan{record: record, user: user, libraries: make(map[string]bool), tags: map[string]bool{tag: true}}
		for key := range p.whole(record.Reader) {
			if key[0] == absID {
				entry.libraries[key[1]] = true
				entry.tags[p.s.libraryTag(key[1])] = true
			}
		}
		plans[record.Reader] = entry
		order = append(order, record.Reader)
	}
	p.s.setWide(wide)
	// noUser rules on a copy Shared with a Reader the hub narrows no user of.
	noUser := func(item *wantedItem) {
		if _, is := wide[item.share.Reader]; is {
			item.decide(store.ShareItemFailed, "", shareWhyWide)
			return
		}
		item.decide(store.ShareItemFailed, "", shareWhyAccount)
	}
	if len(plans) == 0 {
		// Nobody is on the allow-list, so no tag opens or closes anything:
		// Audiobookshelf is left exactly as it is.
		p.each(absID, noUser)
		p.done[absID] = true
		return nil
	}
	// Two libraries must never share a tag: one would open the other.
	libraryTags := make(map[string]string)
	for key := range p.w.libraries {
		if key[0] != absID {
			continue
		}
		tag := p.s.libraryTag(key[1])
		if other, taken := libraryTags[tag]; taken && other != key[1] {
			return fail(adapters.Failure{Code: shareWhyTags})
		}
		libraryTags[tag] = key[1]
	}

	// The tags each Book should carry: its library's, and one for each
	// Reader it is Shared with by itself.
	shared := make(map[string]map[string]bool)
	p.each(absID, func(item *wantedItem) {
		entry := plans[item.share.Reader]
		if entry == nil {
			noUser(item)
			return
		}
		if entry.record.Young && item.copy.Explicit {
			// Audiobookshelf hides it from them whatever it is tagged, so it
			// gets no tag of theirs and is never said to be here.
			item.decide(store.ShareItemFailed, "", shareWhyExplicit)
			return
		}
		entry.libraries[item.copy.Library] = true
		if p.whole(item.share.Reader)[libraryKey{absID, item.copy.Library}] {
			return // the library's own tag opens it
		}
		if shared[item.copy.ItemID] == nil {
			shared[item.copy.ItemID] = make(map[string]bool)
		}
		shared[item.copy.ItemID][p.s.readerTag(item.share.Reader)] = true
	})
	// setUser sets what a Reader's user may open. The allow-list is exactly
	// the hub's own tags: a tag an Admin put on the user by hand would open
	// every Book that carries it, in every library the user is given, so it
	// is not kept. The tags on the Books themselves are.
	setUser := func(entry *plan) error {
		want := adapters.ABSUser{ID: entry.user.ID, Libraries: sortedKeys(entry.libraries), Tags: sortedKeys(entry.tags), Explicit: !entry.record.Young}
		if !entry.user.AllLibraries && !entry.user.AllTags && entry.user.Explicit == want.Explicit &&
			sameStrings(entry.user.Libraries, want.Libraries) && sameStrings(entry.user.Tags, want.Tags) {
			return nil
		}
		if err := p.s.abs.UpdateUser(p.ctx, want); err != nil {
			entry.failed = true
			return err
		}
		log.Print("sharing: set what a Reader's Audiobookshelf user may open")
		return nil
	}
	var changes []adapters.ABSTags
	for _, key := range slices.SortedFunc(maps.Keys(p.w.inLibrary), func(a, b libraryKey) int { return strings.Compare(a[1], b[1]) }) {
		if key[0] != absID {
			continue
		}
		copies := slices.Clone(p.w.inLibrary[key])
		slices.SortFunc(copies, func(a, b store.LibraryCopy) int { return strings.Compare(a.ItemID, b.ItemID) })
		for _, copy := range copies {
			// A Book its library did not list at this pass is one the hub
			// only remembers. Its tags are not known and it may be gone, and
			// Audiobookshelf refuses a whole write that names a Book it does
			// not have: it is written when its library lists it again.
			if p.unlisted[copy.ItemID] {
				continue
			}
			// A Book's other tags are kept, in the order it had them.
			var tags []string
			for _, tag := range copy.Tags {
				if !ownTag(tag) {
					tags = append(tags, tag)
				}
			}
			own := map[string]bool{p.s.libraryTag(copy.Library): true}
			maps.Copy(own, shared[copy.ItemID])
			tags = append(tags, sortedKeys(own)...)
			if !sameStrings(tags, copy.Tags) {
				changes = append(changes, adapters.ABSTags{ID: copy.ItemID, Tags: tags})
			}
		}
	}
	if len(changes) > 0 {
		if err := p.s.abs.TagItems(p.ctx, changes); err != nil {
			// No user is given anything on tags that may not be there. A
			// user that opens more than the hub would let it, every
			// library or every tag or one the hub does not name, is
			// narrowed all the same: until the tags are written it opens
			// less than it should, and never more.
			problems := []error{err}
			for _, name := range order {
				entry := plans[name]
				wider := entry.user.AllLibraries || entry.user.AllTags ||
					slices.ContainsFunc(entry.user.Libraries, func(library string) bool { return !entry.libraries[library] }) ||
					slices.ContainsFunc(entry.user.Tags, func(tag string) bool { return !entry.tags[tag] })
				if wider {
					if err := setUser(entry); err != nil {
						problems = append(problems, err)
					}
				}
			}
			return fail(errors.Join(problems...))
		}
		log.Printf("sharing: wrote the tags of %d audiobook(s)", len(changes))
	}

	var problems []error
	for _, name := range order {
		if err := setUser(plans[name]); err != nil {
			problems = append(problems, err)
		}
	}
	p.each(absID, func(item *wantedItem) {
		if item.decided {
			return
		}
		if plans[item.share.Reader].failed {
			// Audiobookshelf did not take the change: nothing is ruled.
			item.unanswered = true
			return
		}
		item.decide(store.ShareItemApplied, item.copy.ItemID, "")
	})
	if len(problems) == 0 {
		p.done[absID] = true
	}
	return errors.Join(problems...)
}

// seriesFolder returns the one folder that holds a Series' ebooks in a
// household library and nothing else, when there is one.
func (p *sharePass) seriesFolder(copies []store.LibraryCopy, members map[string]bool) (string, bool) {
	if len(copies) == 0 {
		return "", false
	}
	folder := path.Dir(copies[0].Folder)
	for _, copy := range copies {
		if path.Dir(copy.Folder) != folder {
			return "", false
		}
	}
	if p.w.libraryRoot(copies[0].Library, folder) {
		return "", false
	}
	for _, other := range p.w.inLibrary[libraryKey{grimmoryID, copies[0].Library}] {
		if !members[other.ItemID] && under(folder, other.Folder) {
			return "", false
		}
	}
	return folder, true
}

// shareLibraryName names a Share library by the last two folders of its path.
func shareLibraryName(folder string) string {
	name := path.Base(folder)
	if parent := path.Base(path.Dir(folder)); parent != "." && parent != "/" {
		name = parent + " / " + name
	}
	return "Share: " + name
}

// shareLibrary returns the Share library of a folder, making it when the hub
// has none. It never makes a second library of a folder.
func (p *sharePass) shareLibrary(folder, parent, kind string, seriesID int) (store.ShareLibrary, error) {
	for _, library := range p.w.shareLibs {
		if library.Folder == folder {
			return library, nil
		}
	}
	entry := store.ShareLibrary{Parent: parent, Folder: folder, Kind: kind, SeriesID: seriesID, CreatedAt: p.now, ScannedAt: p.now}
	// A library Grimmory already has of exactly this folder is taken up, as
	// one the hub made and lost its note of.
	for key, known := range p.w.libraries {
		if key[0] == grimmoryID && len(known.paths) == 1 && path.Clean(known.paths[0]) == folder && key[1] != parent &&
			!p.w.marked[key] && p.w.markable(grimmoryID, key[1]) == "" {
			entry.Library = key[1]
		}
	}
	if entry.Library == "" {
		name := shareLibraryName(folder)
		if kind == shareEmpty {
			name = shareEmptyName
		}
		made, err := p.s.grimmory.CreateLibrary(p.ctx, name, folder)
		if err != nil {
			return store.ShareLibrary{}, err
		}
		entry.Library = strconv.Itoa(made.ID)
		log.Print("sharing: made a Share library in Grimmory")
	}
	if err := p.h.db.SaveShareLibrary(p.ctx, entry); err != nil {
		return store.ShareLibrary{}, err
	}
	p.w.shareLibs[entry.Library] = entry
	return entry, nil
}

// shareEmpty is the kind of the one library the hub keeps with no Book in
// it, and shareEmptyName what Grimmory calls it.
const (
	shareEmpty     = "empty"
	shareEmptyName = "Book Hoard: nothing Shared"
)

// emptyLibrary returns the library that holds nothing, making it when it
// is not there. Grimmory refuses to leave a user with no library at all, so
// a Reader whose last library is taken away is assigned this one in its
// place: a folder of the hub's own name that no Book is ever filed in. It
// is kept among the Share libraries, so it is never the household's and is
// never offered to be Shared.
func (p *sharePass) emptyLibrary() (int, error) {
	folder := path.Join("/", p.s.roots[grimmoryID], ".book-hoard-nothing-shared")
	for _, library := range p.w.shareLibs {
		if _, listed := p.w.libraries[libraryKey{grimmoryID, library.Library}]; library.Kind == shareEmpty && listed {
			return strconv.Atoi(library.Library)
		}
	}
	library, err := p.shareLibrary(folder, "", shareEmpty, 0)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(library.Library)
}

// applyGrimmory makes the Share libraries that are missing, pairs each
// Reader's record to the household's by its file, and sets each Reader's
// libraries.
func (p *sharePass) applyGrimmory() error {
	// A Service that does not answer rules on nothing: a copy that was
	// applied stays applied.
	fail := func(err error) error {
		p.each(grimmoryID, func(item *wantedItem) {
			if !item.decided {
				item.unanswered = true
			}
		})
		return err
	}
	users, err := p.s.grimmory.Users(p.ctx)
	if err != nil {
		return fail(err)
	}
	assigned, err := p.h.db.AssignedLibraries(p.ctx, grimmoryID)
	if err != nil {
		return fail(err)
	}
	type plan struct {
		reader    string
		user      adapters.GrimmoryUser
		whole     map[libraryKey]bool
		libraries map[int]bool
		// series holds the Series folders Shared with this Reader, by folder.
		series map[string]store.ShareLibrary
		failed bool
	}
	plans := make(map[string]*plan)
	var order []string
	for _, record := range p.readyReaders() {
		user, found := grimmoryUser(users, record, p.s.protect)
		if !found {
			continue
		}
		entry := &plan{reader: record.Reader, user: user, whole: p.whole(record.Reader), libraries: make(map[int]bool), series: make(map[string]store.ShareLibrary)}
		for key := range entry.whole {
			if id, err := strconv.Atoi(key[1]); key[0] == grimmoryID && err == nil && id > 0 {
				entry.libraries[id] = true
			}
		}
		plans[record.Reader] = entry
		order = append(order, record.Reader)
	}
	var problems []error
	// through opens one copy by way of a Share library: the Reader is
	// assigned the library, and the copy is applied once Grimmory lists a
	// record of the same file in it.
	through := func(item *wantedItem, entry *plan, library store.ShareLibrary) {
		id, err := strconv.Atoi(library.Library)
		if err != nil || id <= 0 {
			item.decide(store.ShareItemFailed, "", shareWhyService)
			return
		}
		entry.libraries[id] = true
		for _, record := range p.records[id] {
			if record.File != "" && record.File == item.copy.File {
				item.decide(store.ShareItemApplied, strconv.Itoa(record.ID), "")
				return
			}
		}
		// Grimmory has not scanned the file into the Share library yet. A
		// library just made scans by itself; one that has had its time, or
		// whose folder gained this file since, is asked to scan again.
		item.decide(store.ShareItemPending, "", shareWhyScanning)
		p.waiting = true
		library = p.w.shareLibs[library.Library] // another copy may have asked for the scan already
		if p.now.Sub(library.ScannedAt) >= shareRescanAfter {
			if err := p.s.grimmory.Refresh(p.ctx, id); err != nil {
				problems = append(problems, err)
				return
			}
			library.ScannedAt = p.now
			p.w.shareLibs[library.Library] = library
			if err := p.h.db.MarkShareLibraryScanned(p.ctx, library.Library, p.now); err != nil {
				problems = append(problems, err)
			}
		}
	}
	// A copy in a library the Reader holds whole is opened by that library.
	p.each(grimmoryID, func(item *wantedItem) {
		entry := plans[item.share.Reader]
		switch {
		case entry == nil:
			item.decide(store.ShareItemFailed, "", shareWhyAccount)
		case entry.whole[libraryKey{grimmoryID, item.copy.Library}]:
			item.state, item.readerItem = store.ShareItemApplied, item.copy.ItemID // decided once the Reader is assigned
		}
	})
	// A Series first: one Share library of its folder when the folder holds
	// only that Series, and one for each Book when it does not.
	seriesShares := make(map[int64][]*wantedItem)
	var seriesOrder []int64
	p.each(grimmoryID, func(item *wantedItem) {
		if item.share.Kind == store.ShareSeries && !item.decided && item.state == "" {
			if seriesShares[item.share.ID] == nil {
				seriesOrder = append(seriesOrder, item.share.ID)
			}
			seriesShares[item.share.ID] = append(seriesShares[item.share.ID], item)
		}
	})
	var single []*wantedItem
	for _, id := range seriesOrder {
		items := seriesShares[id]
		entry := plans[items[0].share.Reader]
		byLibrary := make(map[string][]*wantedItem)
		var libraries []string
		for _, item := range items {
			if byLibrary[item.copy.Library] == nil {
				libraries = append(libraries, item.copy.Library)
			}
			byLibrary[item.copy.Library] = append(byLibrary[item.copy.Library], item)
		}
		for _, parent := range libraries {
			group := byLibrary[parent]
			var copies []store.LibraryCopy
			for _, item := range group {
				copies = append(copies, item.copy)
			}
			folder, whole := p.seriesFolder(copies, itemIDs(copies))
			if !whole {
				single = append(single, group...)
				continue
			}
			library, err := p.shareLibrary(folder, parent, store.ShareSeries, items[0].share.SeriesID)
			if err != nil {
				problems = append(problems, err)
				for _, item := range group {
					item.unanswered = true
				}
				continue
			}
			entry.series[folder] = library
			for _, item := range group {
				through(item, entry, library)
			}
		}
	}
	// Then each Book by itself, unless a Series folder the Reader already
	// holds takes it in.
	p.each(grimmoryID, func(item *wantedItem) {
		if item.share.Kind != store.ShareSeries && !item.decided && item.state == "" {
			single = append(single, item)
		}
	})
	for _, item := range single {
		entry := plans[item.share.Reader]
		covered := false
		for folder, library := range entry.series {
			if library.Parent == item.copy.Library && under(folder, item.copy.Folder) {
				through(item, entry, library)
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		same := map[string]bool{item.copy.ItemID: true}
		if item.share.Kind == store.ShareBook {
			same = itemIDs(p.w.shareOf(item.share))
		}
		if !p.w.alone(item.copy, same) {
			// Another Book has landed in the folder since. A copy that was
			// applied through the folder's own Share library stays so: the
			// library is there and the Reader is part-way through the Book.
			// Nothing new is Shared from such a folder.
			was := p.before[itemKey{item.share.ID, grimmoryID, item.copy.ItemID}]
			if library, made := p.bookLibrary(item.copy); made && was.State == store.ShareItemApplied {
				through(item, entry, library)
				continue
			}
			item.decide(store.ShareItemFailed, "", shareWhyFolder)
			continue
		}
		library, err := p.shareLibrary(item.copy.Folder, item.copy.Library, store.ShareBook, 0)
		if err != nil {
			problems = append(problems, err)
			item.unanswered = true
			continue
		}
		through(item, entry, library)
	}

	for _, name := range order {
		entry := plans[name]
		// A Reader who holds a household library whole is never also
		// assigned a Share library made inside it.
		for id := range entry.libraries {
			if library, share := p.w.shareLibs[strconv.Itoa(id)]; share && entry.whole[libraryKey{grimmoryID, library.Parent}] {
				delete(entry.libraries, id)
			}
		}
		// The hub adds and takes away only its own: the Reader's Personal
		// library, the household libraries Shared whole and the Share
		// libraries. A library an Admin assigned by hand in Grimmory, which
		// the hub never assigned, is kept.
		own := make([]string, 0, len(entry.libraries))
		for id := range entry.libraries {
			own = append(own, strconv.Itoa(id))
		}
		slices.Sort(own)
		keep := maps.Clone(entry.libraries)
		for _, id := range entry.user.Libraries {
			name := strconv.Itoa(id)
			_, share := p.w.shareLibs[name]
			if !share && !assigned[entry.reader][name] {
				keep[id] = true
			}
		}
		have := slices.Clone(entry.user.Libraries)
		slices.Sort(have)
		if len(keep) == 0 && len(have) > 0 {
			// Grimmory never leaves a user with no library: the one that holds nothing takes their place.
			id, err := p.emptyLibrary()
			if err != nil || id <= 0 {
				entry.failed = true
				problems = append(problems, cmp.Or(err, error(adapters.Failure{Code: "invalid_response"})))
				continue
			}
			keep[id] = true
			own = []string{strconv.Itoa(id)}
		}
		want := slices.Sorted(maps.Keys(keep))
		if !slices.Equal(slices.Compact(have), want) {
			if err := p.s.grimmory.Assign(p.ctx, entry.user.ID, want); err != nil {
				entry.failed = true
				problems = append(problems, err)
				continue
			}
			log.Print("sharing: set the libraries of a Reader's Grimmory user")
		}
		if !slices.Equal(own, sortedKeys(assigned[entry.reader])) {
			if err := p.h.db.SetAssignedLibraries(p.ctx, entry.reader, grimmoryID, own); err != nil {
				problems = append(problems, err)
			}
		}
	}
	p.each(grimmoryID, func(item *wantedItem) {
		entry := plans[item.share.Reader]
		switch {
		case entry == nil:
		case entry.failed:
			// Grimmory did not take the Reader's libraries. A copy the hub
			// would have called applied is not ruled on.
			if !item.decided || item.state == store.ShareItemApplied {
				item.decided, item.unanswered = false, true
			}
		case item.unanswered:
		case !item.decided && item.state != "":
			item.decide(item.state, item.readerItem, "")
		case !item.decided:
			item.decide(store.ShareItemPending, "", shareWhyScanning)
		}
	})
	if len(problems) == 0 {
		p.done[grimmoryID] = true
	}
	return errors.Join(problems...)
}

// bookLibrary returns the Share library the hub made of exactly a copy's folder.
func (p *sharePass) bookLibrary(copy store.LibraryCopy) (store.ShareLibrary, bool) {
	for _, library := range p.w.shareLibs {
		if library.Folder == copy.Folder && library.Parent == copy.Library && library.Kind == store.ShareBook {
			return library, true
		}
	}
	return store.ShareLibrary{}, false
}

// finish keeps what the pass made of each copy, takes back the copies no
// share wants any more, and tells each Reader what is newly theirs.
func (p *sharePass) finish() error {
	before := p.before
	fresh := make(map[int64]bool)
	for _, key := range p.order {
		item := p.wanted[key]
		was, existed := before[key]
		state, readerItem, detail := item.state, item.readerItem, item.detail
		if !item.decided {
			switch {
			case existed && was.State == store.ShareItemApplied:
				// Its Service was not reached, or did not answer: only a
				// Service's own answer takes a copy that was applied away.
				state, readerItem, detail = was.State, was.ReaderItem, was.Detail
			case item.unanswered:
				state, readerItem, detail = store.ShareItemFailed, "", shareWhyService
			case existed && was.State != store.ShareItemRemoved:
				state, readerItem, detail = was.State, was.ReaderItem, was.Detail
			default:
				state, readerItem, detail = store.ShareItemPending, "", shareWhyService
			}
		}
		if state == store.ShareItemApplied && (!existed || was.State != store.ShareItemApplied) {
			fresh[key.share] = true
		}
		if existed && was.State == state && was.ReaderItem == readerItem && was.Detail == detail {
			continue
		}
		if err := p.h.db.SaveShareItem(p.ctx, store.ShareItem{ShareID: key.share, Source: key.source, ItemID: key.item,
			ReaderItem: readerItem, State: state, Detail: detail, UpdatedAt: p.now}); err != nil {
			return err
		}
	}
	// A copy no share wants: its tag or library is gone once its Service's
	// part of this pass ran to its end.
	for key, was := range before {
		if p.wanted[key] != nil || was.State == store.ShareItemRemoved || !p.done[key.source] {
			continue
		}
		was.State, was.ReaderItem, was.Detail, was.UpdatedAt = store.ShareItemRemoved, "", "", p.now
		if err := p.h.db.SaveShareItem(p.ctx, was); err != nil {
			return err
		}
	}
	shares := slices.Clone(p.w.shares)
	slices.SortFunc(shares, func(a, b store.Share) int { return cmp.Compare(a.ID, b.ID) })
	for _, share := range shares {
		// The Reader is told as soon as something of the share is theirs to
		// open, and not kept waiting for a copy that cannot be applied. The
		// same news is kept once, so what arrives later is not told again.
		if fresh[share.ID] && share.EndedAt.IsZero() {
			p.h.notify(p.ctx, p.h.shareNotice(p.ctx, p.w, share))
		}
	}
	return nil
}

// shareNotice words the Notice a Reader gets when something is theirs to open.
func (h *Server) shareNotice(ctx context.Context, world *shareWorld, share store.Share) store.Notice {
	what := "The ebook"
	if share.Format == formatAudiobook {
		what = "The audiobook"
	}
	notice := store.Notice{Reader: share.Reader, Kind: "shared", Subject: "share:" + strconv.FormatInt(share.ID, 10), URL: "/"}
	switch share.Kind {
	case store.ShareBook:
		title := h.shareTitle(ctx, world, share)
		notice.Title, notice.Body = title+" was Shared with you", what+" is on your bookcase."
		if share.Reason == store.ShareAsked {
			notice.Kind, notice.Subject = "book_here", "h"+strconv.Itoa(share.BookID)+":"+share.Format
			notice.Title, notice.Body = title+" is here", what+" you asked for is on your bookcase."
		}
	case store.ShareSeries:
		name, _, _ := h.seriesBooks(ctx, share.SeriesID)
		notice.Title = cmp.Or(name, "A Series") + " was Shared with you"
		notice.Body = strings.Replace(what, "The ", "Its ", 1) + "s are on your bookcase."
	case store.ShareWholeLibrary:
		notice.Title, notice.Body = "A library was Shared with you", "Its Books are on your bookcase."
	default:
		notice.Title, notice.Body = "Everything was Shared with you", "The household's Books are on your bookcase."
	}
	return notice
}
