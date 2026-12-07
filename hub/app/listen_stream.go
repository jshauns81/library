package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jshauns81/library/hub/adapters"
	"github.com/jshauns81/library/hub/poll"
)

// A Book plays as one continuous stream (ADR 0021). A Book held as one audio
// file is relayed from Audiobookshelf as it is. A Book held as several MP3
// files is joined once into one file kept beside the database, as covers
// are, and served from there. Anything else is not played in the app yet.

const (
	DefaultListenJoinBytes = 4 << 30
	DefaultListenJoinKeep  = 7 * 24 * time.Hour

	joinedFolder = "joined"
	// A join that failed is not tried again for this long.
	joinRetryAfter = 2 * time.Minute
	joinSweepEvery = time.Hour
	// No more joins than this run or wait their turn at once. One more is
	// answered as failed, and the page asks again.
	joinQueueLimit = 4
	// A joined Book sent this recently is being played: a join that needs
	// its room waits instead. While a Book is sent it is marked as used
	// this often.
	joinInUse      = 5 * time.Minute
	joinTouchEvery = time.Minute

	// How many streams may be open at once, for one Reader and for the hub.
	// A player holds one or two and Save for offline one more on each
	// device, so a household does not reach either number.
	listenStreamsPerReader = 6
	listenStreamsOverall   = 32
	// A stream is ended when the page takes no byte for this long, and a
	// fetch from Audiobookshelf when it sends none for this long.
	listenStall = 60 * time.Second
	// A page refused a stream is told to ask again after this many seconds.
	listenBusyRetry = "5"
)

// errShelfInUse means a join found no room that was not being played.
var errShelfInUse = errors.New("every joined Book that could make room is being played")

var errStalled = errors.New("nothing came from Audiobookshelf for too long")

// enterStream takes a place for one more stream, or reports that the Reader
// or the hub has as many open as it may. leaveStream gives the place back.
func (l *listenHub) enterStream(name string) bool {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	if l.streaming >= l.streamsOverall || l.streams[name] >= l.streamsPerReader {
		return false
	}
	if l.streams == nil {
		l.streams = make(map[string]int)
	}
	l.streams[name]++
	l.streaming++
	return true
}

func (l *listenHub) leaveStream(name string) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.streaming--
	if l.streams[name]--; l.streams[name] <= 0 {
		delete(l.streams, name)
	}
}

func (l *listenHub) openStreams() int {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	return l.streaming
}

// rollingWriter gives every write its own time limit. A Book plays for
// hours, so the stream has no limit as a whole; a page that takes nothing
// for the stall time is cut off, and cannot hold a connection open.
type rollingWriter struct {
	http.ResponseWriter
	control *http.ResponseController
	stall   time.Duration
}

func (w *rollingWriter) extend() {
	_ = w.control.SetWriteDeadline(time.Now().Add(w.stall))
}

func (w *rollingWriter) Write(p []byte) (int, error) {
	w.extend()
	return w.ResponseWriter.Write(p)
}

// stallGuard ends one fetch from Audiobookshelf when it goes quiet: no
// answer, or no byte of the file, for the stall time. It counts only while
// the hub is waiting on Audiobookshelf, not while it writes what it was sent.
type stallGuard struct {
	after  time.Duration
	timer  *time.Timer
	cancel context.CancelFunc
	fired  atomic.Bool
}

func guardStall(ctx context.Context, after time.Duration) (context.Context, *stallGuard) {
	ctx, cancel := context.WithCancel(ctx)
	guard := &stallGuard{after: after, cancel: cancel}
	guard.timer = time.AfterFunc(after, func() {
		guard.fired.Store(true)
		cancel()
	})
	return ctx, guard
}

func (g *stallGuard) end() {
	g.timer.Stop()
	g.cancel()
}

// guardedBody is a file from Audiobookshelf read under a stallGuard.
type guardedBody struct {
	guard *stallGuard
	body  io.ReadCloser
}

func (b guardedBody) Read(p []byte) (int, error) {
	b.guard.timer.Reset(b.guard.after)
	n, err := b.body.Read(p)
	b.guard.timer.Stop()
	if err != nil && err != io.EOF && b.guard.fired.Load() {
		err = errStalled
	}
	return n, err
}

func (b guardedBody) Close() error {
	b.guard.end()
	return b.body.Close()
}

// fetchFile opens one audio file as the Reader and gives up when
// Audiobookshelf goes quiet for the stall time, before or after it answers.
func fetchFile(ctx context.Context, abs *adapters.ABSReader, stall time.Duration, item, ino, ranges string) (*http.Response, error) {
	ctx, guard := guardStall(ctx, stall)
	resp, err := abs.File(ctx, item, ino, ranges)
	if err != nil {
		guard.end()
		if guard.fired.Load() {
			return nil, errStalled
		}
		return nil, err
	}
	guard.timer.Stop()
	resp.Body = guardedBody{guard, resp.Body}
	return resp, nil
}

// Stream states as the page reads them.
const (
	streamReady       = "ready"
	streamJoining     = "joining"
	streamUnsupported = "unsupported"
	streamFailed      = "failed"
)

type listenStream struct {
	State  string `json:"state"`
	URL    string `json:"url,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Type   string `json:"type,omitempty"`
	ETag   string `json:"etag,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// streamETag names one exact set of audio files: 16 hex characters of the
// SHA-256 of each file's id, size and modification time.
func streamETag(files []adapters.ABSFile) string {
	sum := sha256.New()
	for _, file := range files {
		fmt.Fprintf(sum, "%s\x00%d\x00%d\x00", file.Ino, file.Size, file.ModifiedMs)
	}
	return hex.EncodeToString(sum.Sum(nil))[:16]
}

func streamURL(item, etag string) string {
	return "/api/listen/" + item + "/stream?v=" + etag
}

func mp3File(file adapters.ABSFile) bool {
	return strings.EqualFold(file.Codec, "mp3") || strings.EqualFold(file.Mime, "audio/mpeg")
}

// stream decides how a Book reaches the player and starts joining it when
// that is needed. abs is the Reader the files are fetched as.
func (l *listenHub) stream(book adapters.ABSBook, abs *adapters.ABSReader) listenStream {
	unsupported := func(reason string) listenStream {
		return listenStream{State: streamUnsupported, Reason: reason}
	}
	if len(book.Files) == 0 {
		return unsupported("no_audio")
	}
	etag := streamETag(book.Files)
	if len(book.Files) == 1 {
		file := book.Files[0]
		if !strings.HasPrefix(file.Mime, "audio/") {
			return unsupported("format")
		}
		return listenStream{State: streamReady, URL: streamURL(book.ID, etag), Size: file.Size, Type: file.Mime, ETag: etag}
	}
	var total int64
	for _, file := range book.Files {
		if !mp3File(file) {
			return unsupported("several_files")
		}
		total += file.Size
	}
	if l.joins == nil {
		return unsupported("several_files")
	}
	if total > l.joins.limit {
		return unsupported("too_large")
	}
	name := joinedName(book.ID, etag)
	if size, ok := l.joins.kept(name); ok {
		return listenStream{State: streamReady, URL: streamURL(book.ID, etag), Size: size, Type: "audio/mpeg", ETag: etag}
	}
	state, reason := l.joins.begin(name)
	if state == "" {
		state = streamJoining
		files := slices.Clone(book.Files)
		l.background(func(ctx context.Context) {
			l.joins.finish(name, l.joins.build(ctx, name, total, book.ID, files, abs))
		})
	}
	if state != streamJoining {
		return listenStream{State: state, Reason: reason}
	}
	return listenStream{State: streamJoining, URL: streamURL(book.ID, etag), Type: "audio/mpeg", ETag: etag}
}

// joinShelf keeps joined audiobooks beside the database.
type joinShelf struct {
	dir   string
	limit int64
	keep  time.Duration
	now   func() time.Time
	// stall is how long a file being fetched may send nothing.
	stall time.Duration
	// queue is how many joins may run or wait at once.
	queue int
	// turn lets one join or sweep work on the folder at a time.
	turn  sync.Mutex
	mutex sync.Mutex
	state map[string]joinState
}

// joinState is a join under way, or why the last one failed and when.
type joinState struct {
	running bool
	state   string
	reason  string
	at      time.Time
}

func newJoinShelf(dbPath string, limit int64, keep time.Duration, now func() time.Time) *joinShelf {
	if dbPath == "" || dbPath == ":memory:" {
		return nil
	}
	if limit <= 0 {
		limit = DefaultListenJoinBytes
	}
	if keep <= 0 {
		keep = DefaultListenJoinKeep
	}
	return &joinShelf{dir: filepath.Join(filepath.Dir(dbPath), joinedFolder), limit: limit, keep: keep, now: now,
		stall: listenStall, queue: joinQueueLimit,
		state: make(map[string]joinState)}
}

// joinedName is the file a joined Book is kept as. Both parts are checked
// before they reach here: an item id and a hex name hold no path characters.
func joinedName(item, etag string) string { return item + "-" + etag + ".mp3" }

func (s *joinShelf) path(name string) string { return filepath.Join(s.dir, name) }

func (s *joinShelf) kept(name string) (int64, bool) {
	info, err := os.Stat(s.path(name))
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	return info.Size(), true
}

// playedFile is a joined Book being sent. Reading it marks the file as used
// every so often, so a Book someone listens to for hours on one request is
// not taken for one nobody plays.
type playedFile struct {
	*os.File
	shelf   *joinShelf
	name    string
	touched time.Time
}

func (f *playedFile) touch() {
	if now := f.shelf.now(); f.touched.IsZero() || now.Sub(f.touched) >= joinTouchEvery {
		f.touched = now
		_ = os.Chtimes(f.shelf.path(f.name), now, now)
	}
}

func (f *playedFile) Read(p []byte) (int, error) {
	f.touch()
	return f.File.Read(p)
}

// open returns a joined Book for serving and marks it as used, so it is the
// last to be cleared away.
func (s *joinShelf) open(name string) (*playedFile, int64, error) {
	file, err := os.Open(s.path(name))
	if err != nil {
		return nil, 0, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, 0, os.ErrNotExist
	}
	played := &playedFile{File: file, shelf: s, name: name}
	played.touch()
	return played, info.Size(), nil
}

// begin reports a join under way or a recent failure. An empty state means
// the caller now owns the join and must call finish. With as many joins
// running or waiting as there may be, one more is failed without a record,
// so it starts as soon as it is asked for with a place free.
func (s *joinShelf) begin(name string) (state, reason string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	known := s.state[name]
	switch {
	case known.running:
		return streamJoining, ""
	case known.state == streamUnsupported, known.state == streamFailed && s.now().Sub(known.at) < joinRetryAfter:
		return known.state, known.reason
	}
	pending := 0
	for _, other := range s.state {
		if other.running {
			pending++
		}
	}
	if pending >= s.queue {
		return streamFailed, "busy"
	}
	s.state[name] = joinState{running: true}
	return "", ""
}

func (s *joinShelf) finish(name string, err error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	result := joinState{state: streamUnsupported}
	switch {
	case err == nil:
		delete(s.state, name)
		return
	// The files themselves cannot be joined; asking again changes nothing.
	case errors.Is(err, adapters.ErrMP3Mixed):
		result.reason = "sample_rate"
	case errors.Is(err, adapters.ErrMP3Invalid):
		result.reason = "format"
	case errors.Is(err, adapters.ErrMP3TooLarge):
		result.reason = "too_large"
	case errors.Is(err, context.Canceled):
		// The hub is stopping; the next one starts the join again.
		delete(s.state, name)
		return
	case errors.Is(err, errShelfInUse):
		// Tried again later, when a Book being played now may not be.
		result = joinState{state: streamFailed, reason: "busy", at: s.now()}
	default:
		result = joinState{state: streamFailed, reason: "join", at: s.now()}
		poll.LogFailure("listen: fetch a Book's files to join", err)
	}
	log.Printf("listen: a Book was not joined state=%s reason=%s", result.state, result.reason)
	s.state[name] = result
}

// lazyFile opens one audio file when the joiner first reads it, so a Book in
// many files holds one connection to Audiobookshelf at a time.
type lazyFile struct {
	open func() (io.ReadCloser, error)
	body io.ReadCloser
	done bool
}

func (f *lazyFile) Read(p []byte) (int, error) {
	if f.done {
		return 0, io.EOF
	}
	if f.body == nil {
		body, err := f.open()
		if err != nil {
			return 0, err
		}
		f.body = body
	}
	n, err := f.body.Read(p)
	if err == io.EOF {
		f.Close()
	}
	return n, err
}

func (f *lazyFile) Close() {
	if f.body != nil {
		f.body.Close()
		f.body = nil
	}
	f.done = true
}

// build joins a Book's files into one kept file. It writes beside the final
// name and renames, so a half-written file is never served.
func (s *joinShelf) build(ctx context.Context, name string, need int64, item string, files []adapters.ABSFile, abs *adapters.ABSReader) error {
	s.turn.Lock()
	defer s.turn.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	if !s.clear(need) {
		return errShelfInUse
	}
	started := s.now()
	parts := make([]io.Reader, len(files))
	for i, file := range files {
		part := &lazyFile{open: func() (io.ReadCloser, error) {
			// One quiet connection must not hold the turn for every other join.
			resp, err := fetchFile(ctx, abs, s.stall, item, file.Ino, "")
			if err != nil {
				return nil, err
			}
			if resp.StatusCode != http.StatusOK {
				resp.Body.Close()
				return nil, adapters.Failure{Code: "http_error", Status: resp.StatusCode}
			}
			return resp.Body, nil
		}}
		defer part.Close()
		parts[i] = part
	}
	partial := s.path(name) + ".part"
	out, err := os.OpenFile(partial, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	size, err := adapters.JoinMP3(out, parts)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(partial, s.path(name))
	}
	if err != nil {
		_ = os.Remove(partial)
		return err
	}
	log.Printf("listen: joined a Book files=%d bytes=%d seconds=%.1f", len(files), size, s.now().Sub(started).Seconds())
	return nil
}

// clear removes joined Books nobody has played for the keep time, then the
// least recently played until need more bytes fit under the limit, and
// reports whether they do. A Book played in the last few minutes is never
// removed to make room: someone is listening to it. A file left
// half-written by a join that never finished always goes.
func (s *joinShelf) clear(need int64) bool {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return need <= s.limit
	}
	type keptFile struct {
		path string
		size int64
		used time.Time
	}
	var kept []keptFile
	var total int64
	now := s.now()
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		path := filepath.Join(s.dir, entry.Name())
		if !strings.HasSuffix(entry.Name(), ".mp3") || now.Sub(info.ModTime()) > s.keep {
			_ = os.Remove(path)
			continue
		}
		kept = append(kept, keptFile{path, info.Size(), info.ModTime()})
		total += info.Size()
	}
	slices.SortFunc(kept, func(a, b keptFile) int { return a.used.Compare(b.used) })
	for _, file := range kept {
		if total+need <= s.limit || now.Sub(file.used) < joinInUse {
			break
		}
		if os.Remove(file.path) == nil {
			total -= file.size
		}
	}
	return total+need <= s.limit
}

// sweep clears the folder now and then, so a Book nobody returns to does not
// stay until the next join.
func (s *joinShelf) sweep(ctx context.Context, clock poll.Clock) {
	for {
		s.turn.Lock()
		s.clear(0)
		s.turn.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-clock.After(joinSweepEvery):
		}
	}
}

// serveListenStream sends a Book's audio, whole or one range of it.
func (h *Server) serveListenStream(w http.ResponseWriter, r *http.Request, who reader, item string) {
	l, ctx := h.listen, r.Context()
	name := readerName(who)
	if !l.enterStream(name) {
		w.Header().Set("Retry-After", listenBusyRetry)
		listenError(w, http.StatusTooManyRequests, "busy")
		return
	}
	defer l.leaveStream(name)
	// A Book plays for hours; the server's write limit is for pages. The
	// stream's own limit starts again with every write.
	out := &rollingWriter{ResponseWriter: w, control: http.NewResponseController(w), stall: l.stall}
	out.extend()
	w = out
	// Only one range is answered, and only for the files the page asked about.
	ranges := r.Header.Get("Range")
	if strings.Contains(ranges, ",") {
		ranges = ""
	}
	var stream listenStream
	var single *http.Response
	err := l.asReader(ctx, who, func(abs *adapters.ABSReader) error {
		book, err := abs.Book(ctx, item)
		if err != nil {
			return err
		}
		stream = l.stream(book, abs)
		if asked := r.URL.Query().Get("v"); asked != "" && stream.ETag != "" && asked != stream.ETag {
			return errStreamChanged
		}
		if condition := r.Header.Get("If-Range"); condition != "" && condition != `"`+stream.ETag+`"` {
			ranges = ""
		}
		if stream.State == streamReady && len(book.Files) == 1 {
			single, err = fetchFile(ctx, abs, l.stall, item, book.Files[0].Ino, ranges)
		}
		return err
	})
	if err != nil {
		listenFailure(w, r, err)
		return
	}
	switch stream.State {
	case streamReady:
	case streamJoining:
		w.Header().Set("Retry-After", "2")
		listenError(w, http.StatusServiceUnavailable, "joining")
		return
	case streamFailed:
		listenError(w, http.StatusBadGateway, "service")
		return
	default:
		listenError(w, http.StatusNotFound, "unsupported")
		return
	}
	header := w.Header()
	header.Set("Accept-Ranges", "bytes")
	header.Set("Cache-Control", "private, no-store")
	header.Set("ETag", `"`+stream.ETag+`"`)
	if single != nil {
		defer single.Body.Close()
		relayFile(w, single, stream)
		return
	}
	file, _, err := l.joins.open(joinedName(item, stream.ETag))
	if err != nil {
		// Cleared away between the check and now: the next request joins it again.
		header.Del("ETag")
		header.Set("Retry-After", "2")
		listenError(w, http.StatusServiceUnavailable, "joining")
		return
	}
	defer file.Close()
	header.Set("Content-Type", stream.Type)
	// ServeContent answers one range, an unsatisfiable range and If-Range.
	// It is given no validators to answer "not modified" from.
	request := r.Clone(ctx)
	for _, name := range []string{"If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"} {
		request.Header.Del(name)
	}
	if ranges == "" {
		request.Header.Del("Range")
	}
	http.ServeContent(keepStreamHeaders{w}, request, "", time.Time{}, file)
}

// keepStreamHeaders puts back the headers ServeContent drops from an answer
// that is not the content, such as an unsatisfiable range.
type keepStreamHeaders struct{ http.ResponseWriter }

func (k keepStreamHeaders) WriteHeader(status int) {
	k.Header().Set("Cache-Control", "private, no-store")
	k.ResponseWriter.WriteHeader(status)
}

// relayFile passes Audiobookshelf's answer for one file on to the page.
func relayFile(w http.ResponseWriter, upstream *http.Response, stream listenStream) {
	header := w.Header()
	switch upstream.StatusCode {
	case http.StatusRequestedRangeNotSatisfiable:
		header.Set("Content-Range", "bytes */"+strconv.FormatInt(stream.Size, 10))
		send(w, http.StatusRequestedRangeNotSatisfiable, "text/plain", []byte("range not satisfiable"))
		return
	case http.StatusPartialContent:
		span := upstream.Header.Get("Content-Range")
		if !strings.HasPrefix(span, "bytes ") {
			header.Del("ETag")
			listenError(w, http.StatusBadGateway, "service")
			return
		}
		header.Set("Content-Range", span)
	}
	header.Set("Content-Type", stream.Type)
	if upstream.ContentLength >= 0 {
		header.Set("Content-Length", strconv.FormatInt(upstream.ContentLength, 10))
	}
	w.WriteHeader(upstream.StatusCode)
	// A Reader who stops listening closes the connection; that is not a fault.
	_, _ = io.Copy(w, upstream.Body)
}
