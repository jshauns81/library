package app

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/store"
)

// Sharing lets an Admin open a Book, a Series, a whole library or everything
// to a Reader the hub has set up. Nothing is copied. In Audiobookshelf a
// Shared Book carries a tag the Reader's user is allowed (the sharing trial);
// in Grimmory it is a second record in a Share library assigned to the
// Reader (ADR 0023). This file holds what the routes and the sharing pass
// both reason from: where each copy is filed and who holds what.

const (
	formatEbook     = "ebook"
	formatAudiobook = "audiobook"

	// Tags are opaque, so a Book's tags do not tell a Reader who else it is
	// Shared with: every Book carries one for its library, and a Shared Book
	// one for each Reader it is Shared with.
	shareTagPrefix  = "hoard:"
	shareTagLibrary = "lib"
	shareTagReader  = "to"
	shareTagInfo    = "\x00book-hoard share tags v1"
)

// Why one copy of a share is not applied. The page turns each into words;
// none carries what a Service answered.
const (
	shareWhyService  = "service"
	shareWhyAccount  = "no_account"
	shareWhyFolder   = "folder_shared"
	shareWhyScanning = "scanning"
	shareWhyTags     = "tag_collision"
	// shareWhyExplicit: an audiobook Audiobookshelf marks explicit, wanted
	// for a young Reader. It stays hidden until one of the two marks goes.
	shareWhyExplicit = "explicit"
	// shareWhyWide: the Reader's Audiobookshelf user is not an ordinary
	// user, so the hub does not narrow it and it opens whatever it opened.
	shareWhyWide = "wide_account"
)

// shareTagKey derives the key the tags are made with from the vault's own,
// under a name no Reader's token can be made under.
func shareTagKey(secret *vault) [32]byte {
	mac := hmac.New(sha256.New, secret.csrf[:])
	mac.Write([]byte(shareTagInfo))
	var key [32]byte
	copy(key[:], mac.Sum(nil))
	return key
}

func (s *shareHub) tag(kind, value string, length int) string {
	mac := hmac.New(sha256.New, s.tagKey[:])
	mac.Write([]byte(kind + "\x00" + value))
	return shareTagPrefix + kind + ":" + hex.EncodeToString(mac.Sum(nil))[:length]
}

// libraryTag is the tag every Book of one Audiobookshelf library carries.
func (s *shareHub) libraryTag(library string) string { return s.tag(shareTagLibrary, library, 8) }

// readerTag is the tag a Book Shared with one Reader carries.
func (s *shareHub) readerTag(reader string) string { return s.tag(shareTagReader, reader, 10) }

// ownTag reports whether a tag is one the hub writes and may take away.
func ownTag(tag string) bool {
	return strings.HasPrefix(tag, shareTagPrefix+shareTagLibrary+":") || strings.HasPrefix(tag, shareTagPrefix+shareTagReader+":")
}

// knownLibrary is a library as its Service named it at the last pass.
type knownLibrary struct {
	name  string
	paths []string
}

type libraryKey = [2]string // Service, library id
type copyRef = [2]string    // Service, item id

// shareWorld is what the hub knows when it decides about Sharing: every
// Reader it set up, where each copy is filed, the Share libraries it made,
// the Matches, and every share with its copies.
type shareWorld struct {
	records   map[string]store.ReaderRecord
	copies    map[copyRef]store.LibraryCopy
	inLibrary map[libraryKey][]store.LibraryCopy
	// personal names the Reader whose Personal library a library is.
	personal  map[libraryKey]string
	shareLibs map[string]store.ShareLibrary // by Grimmory library id
	libraries map[libraryKey]knownLibrary
	matches   map[int][]store.BookMatch
	shares    []store.Share
	items     map[int64][]store.ShareItem
	// marked holds the libraries an Admin marked as the household's, and
	// roots the folder of each Service that holds the Personal libraries.
	marked map[libraryKey]bool
	roots  map[string]string
}

func (h *Server) shareWorld(ctx context.Context) (*shareWorld, error) {
	w := &shareWorld{records: make(map[string]store.ReaderRecord), copies: make(map[copyRef]store.LibraryCopy),
		inLibrary: make(map[libraryKey][]store.LibraryCopy), personal: make(map[libraryKey]string),
		shareLibs: make(map[string]store.ShareLibrary), items: make(map[int64][]store.ShareItem)}
	records, err := h.db.ReaderRecords(ctx)
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		w.records[record.Reader] = record
		if record.ABSLibrary != "" {
			w.personal[libraryKey{absID, record.ABSLibrary}] = record.Reader
		}
		if record.GrimmoryLibrary != "" {
			w.personal[libraryKey{grimmoryID, record.GrimmoryLibrary}] = record.Reader
		}
	}
	copies, err := h.db.LibraryCopies(ctx)
	if err != nil {
		return nil, err
	}
	for _, copy := range copies {
		w.copies[copyRef{copy.Source, copy.ItemID}] = copy
		key := libraryKey{copy.Source, copy.Library}
		w.inLibrary[key] = append(w.inLibrary[key], copy)
	}
	shareLibs, err := h.db.ShareLibraries(ctx)
	if err != nil {
		return nil, err
	}
	for _, library := range shareLibs {
		w.shareLibs[library.Library] = library
	}
	if h.series != nil {
		if w.matches, err = h.series.db.Matches(ctx); err != nil {
			return nil, err
		}
	}
	if w.shares, err = h.db.Shares(ctx); err != nil {
		return nil, err
	}
	items, err := h.db.ShareItems(ctx)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		w.items[item.ShareID] = append(w.items[item.ShareID], item)
	}
	if w.marked, err = h.db.HouseholdLibraries(ctx); err != nil {
		return nil, err
	}
	w.libraries = h.sharing.knownLibraries()
	if h.sharing != nil {
		w.roots = h.sharing.roots
	}
	return w, nil
}

// ready returns the record of a Reader the hub has finished setting up.
func (w *shareWorld) ready(reader string) (store.ReaderRecord, bool) {
	record, found := w.records[reader]
	return record, found && record.State == store.ReaderReady
}

// household reports whether a library is the household's: one an Admin
// marked as such. A mark never makes a Reader's Personal library, a Share
// library or a library under the Personal libraries' folder the household's.
func (w *shareWorld) household(source, library string) bool {
	return w.marked[libraryKey{source, library}] && w.markable(source, library) == ""
}

// Why a library cannot be marked as the household's.
const (
	shareNotPersonal = "personal"
	shareNotShare    = "share_library"
	shareNotRoot     = "personal_folder"
	shareNotKnown    = "not_known"
)

// markable says why a library can never be the household's, or "" when an
// Admin may mark it.
func (w *shareWorld) markable(source, library string) string {
	key := libraryKey{source, library}
	if library == "" {
		return shareNotKnown
	}
	if w.personal[key] != "" {
		return shareNotPersonal
	}
	if _, share := w.shareLibs[library]; source == grimmoryID && share {
		return shareNotShare
	}
	root := w.roots[source]
	if root == "" {
		return ""
	}
	// Its folders say whether it lies with the Personal libraries. A library
	// its Service has not named since the hub started is not known to lie
	// anywhere else.
	known, named := w.libraries[key]
	if !named || len(known.paths) == 0 {
		return shareNotKnown
	}
	for _, folder := range known.paths {
		if under(path.Clean(root), path.Clean(folder)) {
			return shareNotRoot
		}
	}
	return ""
}

// householdLibraries lists the household's libraries: every one a Service
// named at the last pass, and every one a copy is filed in.
func (w *shareWorld) householdLibraries() []libraryKey {
	seen := make(map[libraryKey]bool)
	for key := range w.libraries {
		seen[key] = w.household(key[0], key[1])
	}
	for key := range w.inLibrary {
		seen[key] = w.household(key[0], key[1])
	}
	var libraries []libraryKey
	for key, household := range seen {
		if household {
			libraries = append(libraries, key)
		}
	}
	slices.SortFunc(libraries, func(a, b libraryKey) int { return cmp.Or(strings.Compare(a[0], b[0]), strings.Compare(a[1], b[1])) })
	return libraries
}

// formatSource names the Service that holds a Format.
func formatSource(format string) string {
	if format == formatAudiobook {
		return absID
	}
	return grimmoryID
}

// bookCopies returns the household's copies of one Format of a Book.
func (w *shareWorld) bookCopies(book int, format string) []store.LibraryCopy {
	source := formatSource(format)
	var copies []store.LibraryCopy
	for _, item := range w.matches[book] {
		state := item.Ebook
		if format == formatAudiobook {
			state = item.Audiobook
		}
		if item.Source != source || state != "owned" {
			continue
		}
		copy, found := w.copies[copyRef{source, item.ItemID}]
		// An ebook with no file is a record Grimmory has lost the Book of.
		if !found || !w.household(source, copy.Library) || source == grimmoryID && copy.File == "" {
			continue
		}
		if !slices.ContainsFunc(copies, func(seen store.LibraryCopy) bool { return seen.ItemID == copy.ItemID }) {
			copies = append(copies, copy)
		}
	}
	slices.SortFunc(copies, func(a, b store.LibraryCopy) int { return strings.Compare(a.ItemID, b.ItemID) })
	return copies
}

// heldBefore reports whether the household held a copy of one Format of a
// Book at a time: one of its copies was first listed at or before it.
func (w *shareWorld) heldBefore(book int, format string, at time.Time) bool {
	return slices.ContainsFunc(w.bookCopies(book, format), func(copy store.LibraryCopy) bool { return !copy.FirstSeen.After(at) })
}

// caseCopyRef reads the copy a case id names: a Book the hub has not tied
// to a Hardcover Book stands on the case under its copy.
func caseCopyRef(id string) (source, item string, ok bool) {
	if !validCaseID(id) || id[0] != 'c' {
		return "", "", false
	}
	source, item, ok = strings.Cut(id[1:], ":")
	return source, item, ok && libraryCopy(source) && item != ""
}

// copyCopies returns the household's copies of one Format of the Book a
// copy is of: the copy itself, or, in the other Service, the copies that
// carry its title and author.
func (w *shareWorld) copyCopies(source, item, format string) []store.LibraryCopy {
	named, found := w.copies[copyRef{source, item}]
	if !found || !w.household(source, named.Library) {
		return nil
	}
	shareable := func(copy store.LibraryCopy) bool {
		// An ebook with no file is a record Grimmory has lost the Book of.
		return w.household(copy.Source, copy.Library) && (copy.Source != grimmoryID || copy.File != "")
	}
	if formatSource(format) == source {
		if !shareable(named) {
			return nil
		}
		return []store.LibraryCopy{named}
	}
	title, author := findKey(named.Title), strings.ToLower(strings.TrimSpace(named.Author))
	if title == "" {
		return nil
	}
	var copies []store.LibraryCopy
	for ref, copy := range w.copies {
		if ref[0] == formatSource(format) && shareable(copy) && findKey(copy.Title) == title && strings.ToLower(strings.TrimSpace(copy.Author)) == author {
			copies = append(copies, copy)
		}
	}
	slices.SortFunc(copies, func(a, b store.LibraryCopy) int { return strings.Compare(a.ItemID, b.ItemID) })
	return copies
}

// shareOf returns the household copies a share of one Book opens.
func (w *shareWorld) shareOf(share store.Share) []store.LibraryCopy {
	if share.ItemID != "" {
		return w.copyCopies(share.Source, share.ItemID, share.Format)
	}
	return w.bookCopies(share.BookID, share.Format)
}

// whole lists the libraries a Reader holds whole: their Personal library in
// each Service, each library Shared whole, and every household library when
// everything is Shared.
func (w *shareWorld) whole(reader string) map[libraryKey]bool {
	held := make(map[libraryKey]bool)
	if record, found := w.records[reader]; found {
		if record.ABSLibrary != "" {
			held[libraryKey{absID, record.ABSLibrary}] = true
		}
		if record.GrimmoryLibrary != "" {
			held[libraryKey{grimmoryID, record.GrimmoryLibrary}] = true
		}
	}
	for _, share := range w.shares {
		if share.Reader != reader || !share.EndedAt.IsZero() {
			continue
		}
		switch share.Kind {
		case store.ShareWholeLibrary:
			if w.household(share.Source, share.Library) {
				held[libraryKey{share.Source, share.Library}] = true
			}
		case store.ShareAll:
			for _, key := range w.householdLibraries() {
				held[key] = true
			}
		}
	}
	return held
}

// under reports whether a folder is another folder or lies inside it.
func under(folder, inside string) bool {
	return inside == folder || strings.HasPrefix(inside, strings.TrimSuffix(folder, "/")+"/")
}

// libraryRoot reports whether a folder is one a library reads as a whole,
// or holds one: a Share library made of it would be the whole library.
func (w *shareWorld) libraryRoot(library, folder string) bool {
	if folder == "" || folder == "." || folder == "/" {
		return true
	}
	return slices.ContainsFunc(w.libraries[libraryKey{grimmoryID, library}].paths, func(root string) bool {
		return under(folder, path.Clean(root))
	})
}

// alone reports whether an ebook's folder holds nothing but the copies named
// in same. Grimmory shares a folder, so a Book whose folder holds another
// Book cannot be Shared by itself (ADR 0023).
func (w *shareWorld) alone(copy store.LibraryCopy, same map[string]bool) bool {
	if w.libraryRoot(copy.Library, copy.Folder) {
		return false
	}
	for _, other := range w.inLibrary[libraryKey{grimmoryID, copy.Library}] {
		if !same[other.ItemID] && under(copy.Folder, other.Folder) {
			return false
		}
	}
	return true
}

// itemIDs names a set of copies by id.
func itemIDs(copies []store.LibraryCopy) map[string]bool {
	ids := make(map[string]bool, len(copies))
	for _, copy := range copies {
		ids[copy.ItemID] = true
	}
	return ids
}

// seriesBooks returns the Books of a Series the hub has read from Hardcover.
func (h *Server) seriesBooks(ctx context.Context, seriesID int) (name string, books []int, err error) {
	if h.series == nil {
		return "", nil, store.ErrNotFound
	}
	series, err := h.series.db.GetSeries(ctx, seriesID)
	if err != nil {
		return "", nil, err
	}
	for _, member := range series.Books {
		if !slices.Contains(books, member.Book.ID) {
			books = append(books, member.Book.ID)
		}
	}
	return caseSeriesName(series.Name), books, nil
}

// bookTitle is a Book's title as the case prints it, or "" when the hub
// knows nothing of the Book.
func (h *Server) bookTitle(ctx context.Context, book int) string {
	if h.series == nil {
		return ""
	}
	entry, found := h.caseCatalogBook(ctx, book)
	if !found {
		return ""
	}
	return caseTitle(entry.Title)
}

// What absUser made of a Reader.
const (
	absUserNone  = iota // no user, or more than one, answers to the Reader
	absUserFound        // an ordinary user the hub narrows
	absUserWide         // a user that is not an ordinary one: the hub leaves it as it is
)

// absUser finds the Audiobookshelf user the hub set up for a Reader. Only
// an ordinary user is narrowed: one that administers Audiobookshelf, or is
// of any other type, is returned as absUserWide and never changed, and the
// Sharing page says so.
func absUser(users []adapters.ABSUser, record store.ReaderRecord) (adapters.ABSUser, int) {
	pick := func(match func(adapters.ABSUser) bool) (adapters.ABSUser, int) {
		var found []adapters.ABSUser
		for _, user := range users {
			if match(user) {
				found = append(found, user)
			}
		}
		if len(found) != 1 {
			return adapters.ABSUser{}, absUserNone
		}
		if found[0].Type != "user" {
			return found[0], absUserWide
		}
		return found[0], absUserFound
	}
	if record.ABSAccount != "" {
		if user, state := pick(func(user adapters.ABSUser) bool { return user.ID == record.ABSAccount }); state != absUserNone {
			return user, state
		}
		return pick(func(user adapters.ABSUser) bool { return strings.EqualFold(user.Username, record.ABSAccount) })
	}
	return pick(func(user adapters.ABSUser) bool { return strings.EqualFold(user.Username, record.Reader) })
}

// grimmoryUser finds the Grimmory user the hub set up for a Reader. protect
// names the accounts the hub itself signs in with, which it never changes.
func grimmoryUser(users []adapters.GrimmoryUser, record store.ReaderRecord, protect map[string]bool) (adapters.GrimmoryUser, bool) {
	account := record.GrimmoryAccount
	id, err := strconv.Atoi(account)
	numbered := err == nil && id > 0
	if account == "" {
		account = record.Reader
	}
	var found []adapters.GrimmoryUser
	for _, user := range users {
		if numbered && user.ID == id || !numbered && strings.EqualFold(user.Username, account) {
			found = append(found, user)
		}
	}
	if len(found) != 1 || protect[strings.ToLower(found[0].Username)] {
		return adapters.GrimmoryUser{}, false
	}
	return found[0], true
}
