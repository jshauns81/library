package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/store"
)

// Read opens a Book's ebook in the app's own reader. The page talks only to
// the hub, and the hub calls Grimmory as the Reader (ADR 0020) with the
// login it keeps sealed for them. Grimmory unpacks the EPUB; the hub passes
// on one file at a time, each chapter rewritten by the sanitiser, and writes
// the Reader's place back to Grimmory.

const (
	// readBookFor is how long the hub trusts its last look at the files of a
	// Book. Every file is still fetched from Grimmory as the Reader, so a
	// Book taken away stops opening at once.
	readBookFor = 30 * time.Second
	// readChapterLimit is the largest chapter the hub rewrites.
	readChapterLimit = 8 << 20
	// readBooksKept is how many Books' file lists the hub remembers at once.
	readBooksKept = 128
)

var (
	errNoLogin     = errors.New("the Reader has no Grimmory login")
	errReadChanged = errors.New("the Book's files have changed")
	// errReadGone is a Book the hub's own tables say is not on this Reader's bookcase.
	errReadGone = errors.New("the Book is not this Reader's to open")
)

// errUnsupported is a Book the app's reader cannot open; Format says what it is.
type errUnsupported struct{ Format string }

func (e errUnsupported) Error() string { return "the reader does not open " + e.Format }

// readHub holds what the hub needs to act as the Reader for Read.
type readHub struct {
	grimmory *adapters.Grimmory
	now      func() time.Time

	mutex sync.Mutex
	// sessions keeps one signed-in client for each Reader, so a chapter and
	// its images do not each sign in.
	sessions map[string]readSession
	books    map[string]*readBook
}

// readSession is a Reader's client and the login it was made from.
type readSession struct {
	username, password string
	client             *adapters.GrimmoryReader
}

// readKind is how the hub serves one file of a Book.
type readKind int

const (
	readNothing readKind = iota
	readChapter
	readStyle
	readImage
)

// readTypes are the kinds of file the hub passes on, by the type the EPUB
// gives them, and the type the hub sends each as. A font, a script, a sound
// and a drawing kept as its own file (SVG) are not passed on at all.
var readTypes = map[string]struct {
	kind readKind
	send string
}{
	"application/xhtml+xml": {readChapter, "text/html; charset=utf-8"},
	"text/css":              {readStyle, "text/css; charset=utf-8"},
	"image/jpeg":            {readImage, "image/jpeg"},
	"image/png":             {readImage, "image/png"},
	"image/gif":             {readImage, "image/gif"},
	"image/webp":            {readImage, "image/webp"},
}

// readBook is the hub's look at one Book as one Reader may open it.
type readBook struct {
	at            time.Time
	title, author string
	version       string
	spine         []string
	sizes         []int64 // of each chapter in spine, at least 1
	total         int64
	files         map[string]adapters.EPUBFile
	order         []adapters.EPUBFile
	contents      []adapters.EPUBEntry
}

// readClient returns the client that calls Grimmory as this Reader.
func (h *Server) readClient(ctx context.Context, name string) (*adapters.GrimmoryReader, error) {
	l := h.read
	_, plain, err := h.openCredential(ctx, name, grimmoryID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNoLogin
	}
	if err != nil {
		return nil, err
	}
	var login struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if json.Unmarshal(plain, &login) != nil || login.Username == "" || login.Password == "" {
		return nil, errNoLogin
	}
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if kept, ok := l.sessions[name]; ok && kept.username == login.Username && kept.password == login.Password {
		return kept.client, nil
	}
	if l.sessions == nil || len(l.sessions) >= 512 {
		l.sessions = make(map[string]readSession)
	}
	client := l.grimmory.AsReader(login.Username, login.Password)
	l.sessions[name] = readSession{username: login.Username, password: login.Password, client: client}
	return client, nil
}

// hasReadLogin reports whether the hub keeps a Grimmory login for a Reader.
// Without one their Read stays the link to Grimmory it always was.
func (h *Server) hasReadLogin(ctx context.Context, name string) bool {
	if h.read == nil || name == "" || h.db == nil {
		return false
	}
	_, plain, err := h.openCredential(ctx, name, grimmoryID)
	var login struct{ Username, Password string }
	return err == nil && json.Unmarshal(plain, &login) == nil && login.Username != "" && login.Password != ""
}

// readRecord returns the Grimmory record this Reader opens for the record
// the bookcase names. The bookcase knows the household's record of a Book.
// A Reader the Book is Shared with opens their own second record of it (ADR
// 0023); a Reader who holds the library, or whose own Book it is, opens the
// same record.
//
// The hub looks at its own tables before it asks Grimmory anything: a Reader
// it keeps a record of opens only a copy that is on their bookcase, in their
// Personal library or Shared with them. An Admin, and a Reader the hub has
// never set up, open what Grimmory lets them, as they always have. Grimmory
// has the last word either way.
func (h *Server) readRecord(ctx context.Context, who reader, id string) (string, error) {
	if h.db == nil {
		return id, nil
	}
	if access := h.accessFor(ctx, config{}, who); access.limited && !access.copies[[2]string{grimmoryID, id}] {
		return "", errReadGone
	}
	own, err := h.db.ReaderItem(ctx, readerName(who), grimmoryID, id)
	if errors.Is(err, store.ErrNotFound) {
		return id, nil
	}
	if err != nil {
		return "", err
	}
	if !adapters.GrimmoryRecord(own) {
		return "", errReadGone
	}
	return own, nil
}

// book returns the files of a Book as this Reader may open it, from the
// last look when that is recent.
func (l *readHub) book(ctx context.Context, client *adapters.GrimmoryReader, name, record string) (*readBook, error) {
	key := name + "\x00" + record
	l.mutex.Lock()
	kept := l.books[key]
	l.mutex.Unlock()
	if kept != nil {
		if age := l.now().Sub(kept.at); age >= 0 && age < readBookFor {
			return kept, nil
		}
	}
	detail, err := client.Book(ctx, record)
	if err != nil {
		return nil, err
	}
	// Grimmory cannot unpack anything but an EPUB, and says so with an error
	// that names no reason. The kind of file is asked first.
	if detail.Type != "EPUB" {
		format := detail.Type
		if !readFormat.MatchString(format) {
			format = "OTHER"
		}
		return nil, errUnsupported{format}
	}
	epub, err := client.EPUB(ctx, record)
	if err != nil {
		return nil, err
	}
	// An EPUB that names no chapter to read has no place in it and nothing to
	// show: the reader cannot open it, as it cannot open a PDF.
	if len(epub.Spine) == 0 {
		return nil, errUnsupported{"EPUB"}
	}
	book := &readBook{at: l.now(), title: detail.Title, author: detail.Author, spine: epub.Spine,
		files: make(map[string]adapters.EPUBFile, len(epub.Files)), order: epub.Files, contents: epub.Contents}
	lines := make([]string, 0, len(epub.Files))
	for _, file := range epub.Files {
		book.files[file.Href] = file
		lines = append(lines, file.Href+"\x00"+strconv.FormatInt(file.Size, 10))
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	book.version = hex.EncodeToString(sum[:8])
	for _, href := range epub.Spine {
		if readTypes[book.files[href].Type].kind != readChapter {
			return nil, adapters.Failure{Code: "invalid_response"}
		}
		size := max(book.files[href].Size, 1)
		book.sizes = append(book.sizes, size)
		book.total += size
	}
	l.mutex.Lock()
	if l.books == nil || len(l.books) >= readBooksKept {
		l.books = make(map[string]*readBook)
	}
	l.books[key] = book
	l.mutex.Unlock()
	return book, nil
}

var readFormat = regexp.MustCompile(`^[A-Z0-9]{1,12}$`)

// forget drops the hub's last look at a Book, so the next request looks again.
func (l *readHub) forget(name, record string) {
	l.mutex.Lock()
	delete(l.books, name+"\x00"+record)
	l.mutex.Unlock()
}

// fileURL is the hub's own address for one file of a Book. id is the record
// the bookcase names, which is the one the page asks by.
func (b *readBook) fileURL(id, href string) string {
	parts := strings.Split(href, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "/api/read/" + id + "/file/" + strings.Join(parts, "/") + "?v=" + b.version
}

var (
	readScheme   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	readFragment = regexp.MustCompile(`^[A-Za-z0-9._~:-]{1,128}$`)
)

// addresses turns the addresses written in one file of the Book into the
// hub's own. An address is kept only when it names a file the Book lists,
// of the kind asked for: nothing with a scheme, nothing that starts at the
// root of a site, nothing outside the Book.
func (b *readBook) addresses(id, from string) readAddress {
	return func(kind readRef, ref string) string {
		ref = strings.TrimSpace(ref)
		if ref == "" || len(ref) > 2048 || strings.ContainsAny(ref, "\\\x00\t\r\n") {
			return ""
		}
		ref, fragment, _ := strings.Cut(ref, "#")
		ref, _, _ = strings.Cut(ref, "?")
		if fragment != "" && (kind != refChapter || !readFragment.MatchString(fragment)) {
			fragment = ""
		}
		if ref == "" {
			// a link to a place in the same chapter
			if fragment == "" || kind != refChapter {
				return ""
			}
			return "#" + fragment
		}
		if strings.HasPrefix(ref, "/") || readScheme.MatchString(ref) {
			return ""
		}
		name, err := url.PathUnescape(ref)
		if err != nil || strings.ContainsAny(name, "\\\x00") {
			return ""
		}
		name = path.Join(path.Dir(from), name)
		file, listed := b.files[name]
		want := map[readRef]readKind{refChapter: readChapter, refImage: readImage, refStyle: readStyle}[kind]
		if !listed || want == readNothing || readTypes[file.Type].kind != want {
			return ""
		}
		address := b.fileURL(id, name)
		if fragment != "" {
			address += "#" + fragment
		}
		return address
	}
}

// readPlace is where a Reader is in a Book, as the page is told it and as
// the page sends it: the chapter, how far through that chapter (0 to 1), the
// spot Grimmory's own reader goes by, and how far through the whole Book
// (0 to 100), which is what an e-reader goes by.
type readPlace struct {
	Href     string  `json:"href"`
	Fraction float64 `json:"fraction"`
	CFI      string  `json:"cfi"`
	Percent  float64 `json:"percent"`
	Finished bool    `json:"finished"`
	Updated  int64   `json:"updated"`
}

// before is how much of the Book stands ahead of a chapter, by file size.
func (b *readBook) before(chapter int) int64 {
	var sum int64
	for _, size := range b.sizes[:chapter] {
		sum += size
	}
	return sum
}

// percent is how far through the whole Book a place in one chapter is. A
// chapter counts for as much of the Book as its file is of the Book's text.
func (b *readBook) percent(chapter int, fraction float64) float64 {
	done := float64(b.before(chapter)) + fraction*float64(b.sizes[chapter])
	return math.Round(done/float64(b.total)*1000) / 10
}

var cfiChapter = regexp.MustCompile(`^epubcfi\(/6/([0-9]{1,6})[\[!/]`)

// place turns the place Grimmory holds into a chapter and a fraction of it.
// The chapter is the one the place names; a place that names none, as one
// from an e-reader does, is found from the percentage alone.
func (b *readBook) place(held adapters.GrimmoryPlace) readPlace {
	place := readPlace{Percent: held.Percent, Finished: held.Finished, Updated: held.Updated}
	if len(held.CFI) <= 512 {
		place.CFI = held.CFI
	}
	chapter := -1
	if file, _, _ := strings.Cut(held.Href, "#"); file != "" {
		chapter = slices.Index(b.spine, file)
	}
	if found := cfiChapter.FindStringSubmatch(held.CFI); chapter < 0 && found != nil {
		// the step after /6 counts the chapters in twos: /6/2 is the first
		if step, _ := strconv.Atoi(found[1]); step >= 2 && step%2 == 0 && step/2 <= len(b.spine) {
			chapter = step/2 - 1
		}
	}
	through := held.Percent / 100 * float64(b.total)
	if chapter < 0 {
		place.CFI = ""
		for chapter = 0; chapter < len(b.spine)-1 && through >= float64(b.before(chapter+1)); chapter++ {
		}
	}
	place.Href = b.spine[chapter]
	// The percentage may come from a reader that counts a Book another way.
	// It places the Reader within the chapter only when it points into it.
	fraction := (through - float64(b.before(chapter))) / float64(b.sizes[chapter])
	if fraction >= -0.02 && fraction <= 1.02 {
		place.Fraction = math.Round(max(0, min(fraction, 1))*10000) / 10000
	}
	return place
}

// readerManifest is everything the reader needs to open one Book.
type readerManifest struct {
	Book    string        `json:"book"`
	Title   string        `json:"title"`
	Author  string        `json:"author"`
	Cover   string        `json:"cover"`
	Format  string        `json:"format"`
	Version string        `json:"version"`
	Spine   []readFile    `json:"spine"`
	Toc     []readContent `json:"toc"`
	Files   []readFile    `json:"files"`
	Place   readPlace     `json:"place"`
	// Now is the hub's clock in milliseconds since the epoch, so the page
	// can put its own times beside Place.Updated.
	Now  int64  `json:"now"`
	CSRF string `json:"csrf"`
}

type readFile struct {
	Href string `json:"href,omitempty"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}

type readContent struct {
	Label string `json:"label"`
	Href  string `json:"href"`
	Depth int    `json:"depth"`
}

func (b *readBook) manifest(id string) readerManifest {
	m := readerManifest{Book: id, Title: b.title, Author: b.author, Format: "epub", Version: b.version,
		Cover: "/covers/" + caseCopyID(copyKey{grimmoryID, id}),
		Spine: []readFile{}, Toc: []readContent{}, Files: []readFile{}}
	for _, href := range b.spine {
		m.Spine = append(m.Spine, readFile{Href: href, Size: b.files[href].Size, URL: b.fileURL(id, href)})
	}
	for _, file := range b.order {
		if readTypes[file.Type].kind != readNothing && !slices.Contains(b.spine, file.Href) {
			m.Files = append(m.Files, readFile{Size: file.Size, URL: b.fileURL(id, file.Href)})
		}
	}
	for _, entry := range b.contents {
		m.Toc = append(m.Toc, readContent{Label: entry.Label, Href: entry.Href, Depth: entry.Depth})
	}
	return m
}

// A place is kept from Grimmory only when Grimmory took it more than
// progressTolerance after the device recorded its own, and the two are more
// than readSame percent of the Book apart: the same rule Listen keeps, with
// the same reasons.
const readSame = 0.5

var readCFI = regexp.MustCompile(`^epubcfi\([!-~]{1,500}\)$`)

func (e errUnsupported) answer() []byte {
	return []byte(fmt.Sprintf(`{"error":"unsupported","format":%q}`, e.Format))
}
