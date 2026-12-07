package app

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/adapters"
)

// testAudio is a file of bytes that differ, so a wrong range shows.
func testAudio(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i % 251)
	}
	return data
}

// testMP3 builds MP3 audio: frames of 417 bytes at 44.1 kHz, or of 261 bytes
// at 22.05 kHz when slow is set. Nothing in a frame's body looks like a header.
func testMP3(frames int, slow bool) []byte {
	header, size := []byte{0xff, 0xfb, 0x90, 0x00}, 417
	if slow {
		header, size = []byte{0xff, 0xf3, 0x90, 0x00}, 261
	}
	frame := append(header, bytes.Repeat([]byte{0x55}, size-4)...)
	return bytes.Repeat(frame, frames)
}

func streamHeaders(t *testing.T, response *httptest.ResponseRecorder, contentType, etag string) {
	t.Helper()
	header := response.Header()
	if header.Get("Accept-Ranges") != "bytes" || header.Get("Content-Type") != contentType || header.Get("ETag") != `"`+etag+`"` ||
		header.Get("Cache-Control") != "private, no-store" || header.Get("X-Content-Type-Options") != "nosniff" ||
		header.Get("Content-Length") != fmt.Sprint(response.Body.Len()) {
		t.Errorf("stream headers = %v for %d bytes", header, response.Body.Len())
	}
}

// streamRanges asks for the ranges the contract names and checks each answer.
func streamRanges(t *testing.T, h http.Handler, target, contentType, etag string, data []byte) {
	t.Helper()
	size := len(data)
	whole := listenGet(h, "reader-one", target)
	if whole.Code != http.StatusOK || !bytes.Equal(whole.Body.Bytes(), data) || whole.Header().Get("Content-Range") != "" {
		t.Fatalf("whole stream = %d, %d bytes", whole.Code, whole.Body.Len())
	}
	streamHeaders(t, whole, contentType, etag)
	for _, tc := range []struct {
		name, ranges, condition string
		code                    int
		span                    string
		from, to                int
	}{
		{"a closed range", "bytes=10-19", "", 206, fmt.Sprintf("bytes 10-19/%d", size), 10, 20},
		{"an open range", fmt.Sprintf("bytes=%d-", size-10), "", 206, fmt.Sprintf("bytes %d-%d/%d", size-10, size-1, size), size - 10, size},
		{"the last bytes", "bytes=-5", "", 206, fmt.Sprintf("bytes %d-%d/%d", size-5, size-1, size), size - 5, size},
		{"several ranges", "bytes=0-1,5-6", "", 200, "", 0, size},
		{"a range for these files", "bytes=10-19", `"` + etag + `"`, 206, fmt.Sprintf("bytes 10-19/%d", size), 10, 20},
		{"a range for other files", "bytes=10-19", `"0000000000000000"`, 200, "", 0, size},
	} {
		got := listenGet(h, "reader-one", target, "Range", tc.ranges, "If-Range", tc.condition)
		if got.Code != tc.code || got.Header().Get("Content-Range") != tc.span || !bytes.Equal(got.Body.Bytes(), data[tc.from:tc.to]) {
			t.Errorf("%s: %d %q, %d bytes", tc.name, got.Code, got.Header().Get("Content-Range"), got.Body.Len())
			continue
		}
		streamHeaders(t, got, contentType, etag)
	}
	past := listenGet(h, "reader-one", target, "Range", fmt.Sprintf("bytes=%d-", size+50))
	if past.Code != http.StatusRequestedRangeNotSatisfiable || past.Header().Get("Content-Range") != fmt.Sprintf("bytes */%d", size) ||
		past.Header().Get("Cache-Control") != "private, no-store" || bytes.Contains(past.Body.Bytes(), data[:16]) {
		t.Errorf("a range past the end = %d %v", past.Code, past.Header())
	}
	// A page holding an address for files that have since changed is told so.
	changed := listenGet(h, "reader-one", strings.Replace(target, etag, "0000000000000000", 1))
	if changed.Code != http.StatusConflict || listenCode(t, changed) != "changed" {
		t.Errorf("an old address = %d %s", changed.Code, changed.Body)
	}
	if bare := listenGet(h, "reader-one", strings.TrimSuffix(target, "?v="+etag)); bare.Code != http.StatusOK {
		t.Errorf("an address with no version = %d", bare.Code)
	}
}

func TestListenStreamRelaysOneFile(t *testing.T) {
	fake := newFakeABS(t)
	data := testAudio(1000)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", data)
	h := newListenServer(t, fake, config{})
	stream := readManifest(t, h, "reader-one", "item-1").Stream
	if stream.State != streamReady || stream.Size != 1000 {
		t.Fatalf("stream = %+v", stream)
	}
	streamRanges(t, h, stream.URL, "audio/mp4", stream.ETag, data)
	if _, err := os.Stat(h.listen.joins.dir); err == nil {
		t.Error("a Book in one file was kept beside the database")
	}
}

func TestListenStreamOutlastsTheWriteLimit(t *testing.T) {
	fake := newFakeABS(t)
	data := testAudio(4000)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", data)
	h := newListenServer(t, fake, config{})
	stream := readManifest(t, h, "reader-one", "item-1").Stream

	// The hub's server stops writing a page after ten seconds; here, sooner.
	const limit = 150 * time.Millisecond
	server := httptest.NewUnstartedServer(h)
	server.Config.WriteTimeout = limit
	server.Start()
	defer server.Close()
	get := func(path string) ([]byte, error) {
		request, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("X-authentik-username", "reader-one")
		response, err := server.Client().Do(request)
		if err != nil {
			return nil, err
		}
		defer response.Body.Close()
		return io.ReadAll(response.Body)
	}

	fake.mutex.Lock()
	fake.slow = 4 * limit
	fake.mutex.Unlock()
	started := time.Now()
	body, err := get(stream.URL)
	if err != nil || !bytes.Equal(body, data) || time.Since(started) < 4*limit {
		t.Fatalf("a slow stream: %d of %d bytes after %v, error %v", len(body), len(data), time.Since(started), err)
	}
	// The limit is real: an answer that is not a stream is cut off by it.
	fake.mutex.Lock()
	fake.slow, fake.slowBook = 0, 4*limit
	fake.mutex.Unlock()
	if body, err := get("/api/listen/item-1"); err == nil && bytes.Contains(body, []byte(`"item"`)) {
		t.Error("the write limit did not apply to a slow manifest, so this test proves nothing")
	}
}

// eventually waits up to ten seconds for something to become true.
func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Fatalf("after ten seconds, still not true: %s", what)
}

func TestListenStreamsAreLimited(t *testing.T) {
	fake := newFakeABS(t)
	data := testAudio(1000)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", data)
	fake.addBook("item-3", "account-3", "audio/mp4", "aac", data)
	h := newListenServer(t, fake, config{})
	if h.listen.streamsPerReader != listenStreamsPerReader || h.listen.streamsOverall != listenStreamsOverall ||
		listenStreamsPerReader < 4 || listenStreamsOverall < 4*listenStreamsPerReader {
		t.Fatalf("limits = %d for a Reader, %d overall", h.listen.streamsPerReader, h.listen.streamsOverall)
	}
	h.listen.streamsPerReader, h.listen.streamsOverall = 2, 3

	// Streams that stay open: Audiobookshelf has not answered yet.
	fake.mutex.Lock()
	fake.gate = make(chan struct{})
	fake.mutex.Unlock()
	var group sync.WaitGroup
	codes := make([]int, 3)
	open := func(i int, username, item string) {
		group.Go(func() { codes[i] = listenGet(h, username, "/api/listen/"+item+"/stream").Code })
	}
	busy := func(username, item string) {
		t.Helper()
		got := listenGet(h, username, "/api/listen/"+item+"/stream")
		if got.Code != http.StatusTooManyRequests || listenCode(t, got) != "busy" || got.Header().Get("Retry-After") != "5" {
			t.Errorf("one stream too many for %s = %d %v %s", username, got.Code, got.Header(), got.Body)
		}
	}
	open(0, "reader-one", "item-1")
	open(1, "Reader-One", "item-1")
	eventually(t, "two streams are open", func() bool { return fake.count("account-1 item-1/file/") == 2 })
	busy("reader-one", "item-1")
	// Another Reader still gets one, and that one fills the hub.
	open(2, "reader-three", "item-3")
	eventually(t, "a third stream is open", func() bool { return fake.count("account-3 item-3/file/") == 1 })
	busy("reader-three", "item-3")
	// A refused stream asked Audiobookshelf for nothing.
	if fake.count("account-1 item-1/file/") != 2 || fake.count("account-3 item-3/file/") != 1 {
		t.Errorf("a refused stream reached Audiobookshelf: %v", fake.requests())
	}
	// The manifest is not a stream and is still answered.
	if got := listenGet(h, "reader-one", "/api/listen/item-1"); got.Code != http.StatusOK {
		t.Errorf("manifest while the hub is full = %d", got.Code)
	}

	close(fake.gate)
	group.Wait()
	if fmt.Sprint(codes) != "[200 200 200]" || h.listen.openStreams() != 0 {
		t.Errorf("streams answered %v, %d still counted", codes, h.listen.openStreams())
	}
	// A stream that has ended gives its place back.
	for _, username := range []string{"reader-one", "reader-one", "reader-one", "reader-three"} {
		if got := listenGet(h, username, "/api/listen/item-1/stream"); got.Code == http.StatusTooManyRequests {
			t.Errorf("%s was refused after the streams ended", username)
		}
	}
}

func TestListenStreamEndsForAClientThatReadsNothing(t *testing.T) {
	fake := newFakeABS(t)
	// More than a connection's buffers hold, so the hub must wait on the client.
	block := testAudio(1 << 20)
	data := bytes.Repeat(block, 12)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", data)
	fake.addBook("item-2", "account-1", "audio/mpeg", "mp3", testMP3(10000, false), testMP3(10000, false))
	h := newListenServer(t, fake, config{})
	const stall = 300 * time.Millisecond
	h.listen.stall = stall
	// The hub's side of each connection, as its server sees it.
	var closed atomic.Int64
	server := httptest.NewUnstartedServer(h)
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			closed.Add(1)
		}
	}
	server.Start()
	defer server.Close()

	relayed := readManifest(t, h, "reader-one", "item-1").Stream
	readManifest(t, h, "reader-one", "item-2")
	joined := awaitStream(t, h, "item-2")
	if relayed.State != streamReady || joined.State != streamReady || joined.Size < 7<<20 {
		t.Fatalf("streams = %+v and %+v", relayed, joined)
	}
	for name, stream := range map[string]listenStream{"a relayed file": relayed, "a joined file": joined} {
		before := closed.Load()
		conn, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.(*net.TCPConn).SetReadBuffer(16 << 10)
		fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: example.com\r\nX-authentik-username: reader-one\r\n\r\n", stream.URL)
		eventually(t, name+": the stream is open", func() bool { return h.listen.openStreams() == 1 })
		// The client reads nothing. The hub gives up on it, frees its place
		// and closes the connection.
		eventually(t, name+": the stream has ended", func() bool { return h.listen.openStreams() == 0 })
		eventually(t, name+": the connection is closed", func() bool { return closed.Load() == before+1 })
		conn.Close()
	}

	// A client that reads slowly, but reads, is sent all of it.
	fake.addBook("item-3", "account-1", "audio/mp4", "aac", data[:6<<20])
	slow := readManifest(t, h, "reader-one", "item-3").Stream
	request, err := http.NewRequest(http.MethodGet, server.URL+slow.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-authentik-username", "reader-one")
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var total int64
	for started := time.Now(); ; {
		n, err := io.CopyN(io.Discard, response.Body, 1<<20)
		total += n
		if err != nil {
			break
		}
		if time.Since(started) < 3*stall {
			time.Sleep(stall / 3)
		}
	}
	if total != slow.Size {
		t.Errorf("a slow client was sent %d of %d bytes", total, slow.Size)
	}
}

func TestListenGivesUpOnAQuietAudiobookshelf(t *testing.T) {
	fake := newFakeABS(t)
	data := testAudio(4000)
	fake.addBook("item-1", "account-1", "audio/mp4", "aac", data)
	fake.addBook("item-2", "account-1", "audio/mpeg", "mp3", testMP3(10, false), testMP3(10, false))
	fake.addBook("item-3", "account-1", "audio/mpeg", "mp3", testMP3(10, false), testMP3(10, false))
	h := newListenServer(t, fake, config{})
	const stall = 150 * time.Millisecond
	h.listen.stall, h.listen.joins.stall = stall, stall
	var later atomic.Int64
	h.listen.joins.now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	stream := readManifest(t, h, "reader-one", "item-1").Stream

	// Audiobookshelf stops half way through a file: the stream ends short.
	fake.setQuiet("body")
	got := listenGet(h, "reader-one", stream.URL)
	if got.Code != http.StatusOK || got.Body.Len() == 0 || got.Body.Len() >= len(data) {
		t.Errorf("a file that stopped half way = %d, %d of %d bytes", got.Code, got.Body.Len(), len(data))
	}
	// Audiobookshelf never answers: the page is told, not left waiting.
	fake.setQuiet("headers")
	if got := listenGet(h, "reader-one", stream.URL); got.Code != http.StatusBadGateway || listenCode(t, got) != "service" {
		t.Errorf("a file that never came = %d %s", got.Code, got.Body)
	}
	eventually(t, "both connections to Audiobookshelf were closed", func() bool { return fake.givenUpOn() == 2 })

	// A join waiting on a quiet file fails, and can be tried again later.
	for _, quiet := range []string{"headers", "body"} {
		fake.setQuiet(quiet)
		later.Add(int64(joinRetryAfter + time.Second))
		if got := readManifest(t, h, "reader-one", "item-2").Stream; got.State != streamJoining {
			t.Fatalf("%s: stream = %+v", quiet, got)
		}
		if got := awaitStream(t, h, "item-2"); got != (listenStream{State: streamFailed, Reason: "join"}) {
			t.Fatalf("%s: stream after a quiet join = %+v", quiet, got)
		}
	}
	eventually(t, "the join's connections were closed too", func() bool { return fake.givenUpOn() == 4 })
	// It did not keep the turn: another Book joins, and so does this one later.
	fake.setQuiet("")
	readManifest(t, h, "reader-one", "item-3")
	if got := awaitStream(t, h, "item-3"); got.State != streamReady {
		t.Errorf("the next Book = %+v", got)
	}
	later.Add(int64(joinRetryAfter + time.Second))
	readManifest(t, h, "reader-one", "item-2")
	if got := awaitStream(t, h, "item-2"); got.State != streamReady {
		t.Errorf("the same Book later = %+v", got)
	}
	if entries, _ := os.ReadDir(h.listen.joins.dir); len(entries) != 2 {
		t.Errorf("the folder holds %d files, want the two Books that joined", len(entries))
	}
}

// awaitStream asks for a Book's manifest until it is no longer being joined.
func awaitStream(t *testing.T, h http.Handler, item string) listenStream {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if stream := readManifest(t, h, "reader-one", item).Stream; stream.State != streamJoining {
			return stream
		}
	}
	t.Fatal("the Book was still being joined after ten seconds")
	return listenStream{}
}

func TestListenJoinsABookInSeveralFiles(t *testing.T) {
	fake := newFakeABS(t)
	id3 := append([]byte{'I', 'D', '3', 4, 0, 0, 0, 0, 0, 20}, bytes.Repeat([]byte{0x20}, 20)...)
	lengthHeader := testMP3(1, false)
	copy(lengthHeader[36:], "Xing")
	first := bytes.Join([][]byte{id3, lengthHeader, testMP3(40, false)}, nil)
	last := append(testMP3(20, false), append([]byte("TAG"), bytes.Repeat([]byte{0x20}, 125)...)...)
	fake.addBook("item-1", "account-1", "audio/mpeg", "mp3", first, testMP3(30, false), last)
	fake.accounts = append(fake.accounts, fakeAccount{"account-4", "reader-four", ""})
	fake.gate = make(chan struct{})
	h := newListenServer(t, fake, config{})

	// While the files are being fetched the page is told to ask again.
	joining := readManifest(t, h, "reader-one", "item-1").Stream
	if joining.State != streamJoining || joining.Type != "audio/mpeg" || len(joining.ETag) != 16 || joining.Size != 0 ||
		joining.URL != "/api/listen/item-1/stream?v="+joining.ETag {
		t.Fatalf("stream while joining = %+v", joining)
	}
	waiting := listenGet(h, "reader-one", joining.URL)
	if waiting.Code != http.StatusServiceUnavailable || listenCode(t, waiting) != "joining" || waiting.Header().Get("Retry-After") != "2" {
		t.Errorf("stream while joining = %d %v %s", waiting.Code, waiting.Header(), waiting.Body)
	}
	if again := readManifest(t, h, "reader-one", "item-1").Stream; again.State != streamJoining {
		t.Errorf("second look while joining = %+v", again)
	}
	close(fake.gate)
	ready := awaitStream(t, h, "item-1")
	const size = 156 + 90*417
	if ready.State != streamReady || ready.Size != size || ready.Type != "audio/mpeg" || ready.ETag != joining.ETag || ready.URL != joining.URL {
		t.Fatalf("joined stream = %+v", ready)
	}

	// One file, kept beside the database, private, with nothing half-written left.
	kept := filepath.Join(h.listen.joins.dir, "item-1-"+ready.ETag+".mp3")
	joined, err := os.ReadFile(kept)
	if err != nil || len(joined) != size {
		t.Fatalf("kept file: %d bytes, error %v", len(joined), err)
	}
	if info, err := os.Stat(kept); err != nil || info.Mode().Perm() != 0600 {
		t.Errorf("kept file mode = %v, %v", info.Mode(), err)
	}
	if entries, _ := os.ReadDir(h.listen.joins.dir); len(entries) != 1 {
		t.Errorf("the folder holds %d files", len(entries))
	}
	if string(joined[36:40]) != "Xing" || binary.BigEndian.Uint32(joined[44:]) != 90 || binary.BigEndian.Uint32(joined[48:]) != size ||
		bytes.Contains(joined, []byte("ID3")) || bytes.Contains(joined, []byte("TAG")) || bytes.Count(joined, []byte("Xing")) != 1 {
		t.Errorf("joined file header = % x", joined[36:52])
	}
	streamRanges(t, h, ready.URL, "audio/mpeg", ready.ETag, joined)

	// Each file was fetched once, by the one join, however many times the Book was asked for.
	if fetched := fake.count("account-1 item-1/file/"); fetched != 3 {
		t.Errorf("files fetched %d times, want 3", fetched)
	}
	// The kept file is still only for a Reader Audiobookshelf lets open the Book.
	for _, path := range []string{"/api/listen/item-1", ready.URL} {
		if got := listenGet(h, "reader-four", path); got.Code != http.StatusNotFound || bytes.Contains(got.Body.Bytes(), joined[:64]) {
			t.Errorf("another Reader asking for %s = %d", path, got.Code)
		}
	}
}

func TestListenDoesNotJoinWhatItCannot(t *testing.T) {
	fake := newFakeABS(t)
	fake.addBook("item-rates", "account-1", "audio/mpeg", "mp3", testMP3(10, false), testMP3(10, true))
	fake.addBook("item-text", "account-1", "audio/mpeg", "mp3", testMP3(10, false), bytes.Repeat([]byte("not audio "), 200))
	fake.addBook("item-broken", "account-1", "audio/mpeg", "mp3", testMP3(10, false), testMP3(10, false))
	fake.addBook("item-large", "account-1", "audio/mpeg", "mp3", testMP3(40, false), testMP3(40, false))
	broken := fake.books["item-broken"]
	broken.broken = true
	fake.books["item-broken"] = broken
	h := newListenServer(t, fake, config{})
	var later atomic.Int64
	h.listen.joins.now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	h.listen.joins.limit = 30000

	for item, want := range map[string]listenStream{
		"item-rates": {State: streamUnsupported, Reason: "sample_rate"},
		"item-text":  {State: streamUnsupported, Reason: "format"},
		"item-large": {State: streamUnsupported, Reason: "too_large"},
	} {
		if got := awaitStream(t, h, item); got != want {
			t.Errorf("%s stream = %+v, want %+v", item, got, want)
		}
		if got := listenGet(h, "reader-one", "/api/listen/"+item+"/stream"); got.Code != http.StatusNotFound || listenCode(t, got) != "unsupported" {
			t.Errorf("%s stream route = %d %s", item, got.Code, got.Body)
		}
	}
	if fake.count("account-1 item-large/file/") != 0 {
		t.Error("a Book too large to keep was fetched")
	}
	// Files that cannot be joined are not fetched over and over.
	fetched := fake.count("account-1 item-rates/file/")
	if got := awaitStream(t, h, "item-rates"); got.State != streamUnsupported || fake.count("account-1 item-rates/file/") != fetched {
		t.Errorf("asked again: %+v, files fetched %d then %d times", got, fetched, fake.count("account-1 item-rates/file/"))
	}

	// A join that failed because Audiobookshelf did is tried again, but not at once.
	if got := awaitStream(t, h, "item-broken"); got != (listenStream{State: streamFailed, Reason: "join"}) {
		t.Fatalf("broken stream = %+v", got)
	}
	if got := listenGet(h, "reader-one", "/api/listen/item-broken/stream"); got.Code != http.StatusBadGateway || listenCode(t, got) != "service" {
		t.Errorf("broken stream route = %d %s", got.Code, got.Body)
	}
	fake.mutex.Lock()
	broken.broken = false
	fake.books["item-broken"] = broken
	fake.mutex.Unlock()
	if got := readManifest(t, h, "reader-one", "item-broken").Stream; got.State != streamFailed {
		t.Errorf("asked again at once: %+v", got)
	}
	later.Store(int64(joinRetryAfter + time.Second))
	if got := awaitStream(t, h, "item-broken"); got.State != streamReady || got.Size != 156+20*417 {
		t.Errorf("asked again later: %+v", got)
	}
	if entries, _ := os.ReadDir(h.listen.joins.dir); len(entries) != 1 {
		t.Errorf("the folder holds %d files, want the one Book that joined", len(entries))
	}
}

func TestListenJoinsOnlySoManyAtOnce(t *testing.T) {
	fake := newFakeABS(t)
	for _, item := range []string{"item-1", "item-2", "item-3"} {
		fake.addBook(item, "account-1", "audio/mpeg", "mp3", testMP3(10, false), testMP3(10, false))
	}
	fake.gate = make(chan struct{})
	h := newListenServer(t, fake, config{})
	if h.listen.joins.queue != joinQueueLimit || joinQueueLimit < 2 {
		t.Fatalf("queue = %d", h.listen.joins.queue)
	}
	h.listen.joins.queue = 2

	// One join is fetching and one waits its turn.
	for _, item := range []string{"item-1", "item-2"} {
		if got := readManifest(t, h, "reader-one", item).Stream; got.State != streamJoining {
			t.Fatalf("%s stream = %+v", item, got)
		}
	}
	// A third is not queued behind them. The page is told to come back.
	for range 3 {
		if got := readManifest(t, h, "reader-one", "item-3").Stream; got != (listenStream{State: streamFailed, Reason: "busy"}) {
			t.Fatalf("a join too many = %+v", got)
		}
	}
	if got := listenGet(h, "reader-one", "/api/listen/item-3/stream"); got.Code != http.StatusBadGateway || listenCode(t, got) != "service" {
		t.Errorf("its stream = %d %s", got.Code, got.Body)
	}
	// Asking again for a join already counted takes no second place.
	if got := readManifest(t, h, "reader-one", "item-2").Stream; got.State != streamJoining {
		t.Errorf("a join already waiting = %+v", got)
	}
	close(fake.gate)
	for _, item := range []string{"item-1", "item-2"} {
		if got := awaitStream(t, h, item); got.State != streamReady {
			t.Errorf("%s = %+v", item, got)
		}
	}
	if fake.count("account-1 item-3/file/") != 0 {
		t.Error("the refused join fetched files")
	}
	// Nothing was held against the refused Book: it joins as soon as there is a place.
	if got := readManifest(t, h, "reader-one", "item-3").Stream; got.State != streamJoining && got.State != streamReady {
		t.Errorf("asked again with a place free = %+v", got)
	}
	if got := awaitStream(t, h, "item-3"); got.State != streamReady {
		t.Errorf("item-3 = %+v", got)
	}
}

func TestListenJoinDoesNotClearABookBeingPlayed(t *testing.T) {
	fake := newFakeABS(t)
	fake.addBook("item-1", "account-1", "audio/mpeg", "mp3", testMP3(10, false), testMP3(10, false))
	fake.addBook("item-2", "account-1", "audio/mpeg", "mp3", testMP3(10, false), testMP3(10, false))
	h := newListenServer(t, fake, config{})
	var later atomic.Int64
	h.listen.joins.now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	// Room for one of the two Books.
	h.listen.joins.limit = 12000

	readManifest(t, h, "reader-one", "item-1")
	first := awaitStream(t, h, "item-1")
	if got := listenGet(h, "reader-one", first.URL); got.Code != http.StatusOK {
		t.Fatalf("playing the first Book = %d", got.Code)
	}
	// The second Book needs the room the first is using, and the first was played a moment ago.
	readManifest(t, h, "reader-one", "item-2")
	if got := awaitStream(t, h, "item-2"); got != (listenStream{State: streamFailed, Reason: "busy"}) {
		t.Fatalf("a join with no room to take = %+v", got)
	}
	if got := listenGet(h, "reader-one", first.URL); got.Code != http.StatusOK {
		t.Errorf("the first Book after the join = %d %s", got.Code, got.Body)
	}
	if entries, _ := os.ReadDir(h.listen.joins.dir); len(entries) != 1 || entries[0].Name() != joinedName("item-1", first.ETag) {
		t.Errorf("the folder holds %v", entries)
	}
	// Once nobody has played the first for a few minutes it makes way.
	later.Store(int64(joinInUse + joinRetryAfter))
	readManifest(t, h, "reader-one", "item-2")
	second := awaitStream(t, h, "item-2")
	if entries, _ := os.ReadDir(h.listen.joins.dir); second.State != streamReady || len(entries) != 1 ||
		entries[0].Name() != joinedName("item-2", second.ETag) {
		t.Errorf("later: stream %+v, folder %v", second, entries)
	}
}

func TestJoinShelfMarksABookWhileItIsSent(t *testing.T) {
	now := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	shelf := newJoinShelf(filepath.Join(t.TempDir(), "hub.db"), 250, 0, func() time.Time { return now })
	if err := os.Mkdir(shelf.dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, age := range map[string]time.Duration{"first-1111.mp3": 3 * time.Hour, "second-2222.mp3": 2 * time.Hour} {
		if err := os.WriteFile(shelf.path(name), make([]byte, 100), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(shelf.path(name), now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	used := func(name string) time.Time {
		t.Helper()
		info, err := os.Stat(shelf.path(name))
		if err != nil {
			t.Fatal(err)
		}
		return info.ModTime()
	}
	file, _, err := shelf.open("first-1111.mp3")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	// A Reader has been listening for an hour on the one request.
	now = now.Add(time.Hour)
	buffer := make([]byte, 10)
	if _, err := file.Read(buffer); err != nil || !used("first-1111.mp3").Equal(now) {
		t.Fatalf("read: %v, marked as used at %v, want %v", err, used("first-1111.mp3"), now)
	}
	// Reading on does not write the time for every block.
	now = now.Add(joinTouchEvery / 2)
	if _, err := file.Read(buffer); err != nil || !used("first-1111.mp3").Before(now) {
		t.Errorf("read again: %v, marked as used at %v", err, used("first-1111.mp3"))
	}
	// A join takes the Book nobody is playing, and no more than that.
	if !shelf.clear(100) {
		t.Error("there was room to make")
	}
	if _, ok := shelf.kept("second-2222.mp3"); ok {
		t.Error("the Book nobody is playing was kept")
	}
	if shelf.clear(200) {
		t.Error("room was promised that only the Book being played could give")
	}
	if _, ok := shelf.kept("first-1111.mp3"); !ok {
		t.Fatal("a Book being played was cleared")
	}
	now = now.Add(joinInUse + time.Second)
	if !shelf.clear(200) {
		t.Error("a Book nobody plays any more did not make way")
	}
	if _, ok := shelf.kept("first-1111.mp3"); ok {
		t.Error("a Book nobody plays any more was kept")
	}
}

func TestJoinShelfClearsByAgeAndSize(t *testing.T) {
	now := time.Date(2026, 1, 4, 12, 0, 0, 0, time.UTC)
	if newJoinShelf("", 0, 0, time.Now) != nil || newJoinShelf(":memory:", 0, 0, time.Now) != nil {
		t.Error("a hub with no database folder was given one for joined Books")
	}
	root := t.TempDir()
	shelf := newJoinShelf(filepath.Join(root, "hub.db"), 250, 0, func() time.Time { return now })
	if shelf.dir != filepath.Join(root, joinedFolder) || shelf.keep != DefaultListenJoinKeep {
		t.Fatalf("shelf = %+v", shelf)
	}
	if roomy := newJoinShelf(filepath.Join(root, "hub.db"), 0, time.Hour, time.Now); roomy.limit != DefaultListenJoinBytes || roomy.keep != time.Hour {
		t.Errorf("default limit = %d, keep = %v", roomy.limit, roomy.keep)
	}
	shelf.clear(0) // no folder yet
	if err := os.Mkdir(shelf.dir, 0700); err != nil {
		t.Fatal(err)
	}
	put := func(name string, size int, age time.Duration) {
		t.Helper()
		path := filepath.Join(shelf.dir, name)
		if err := os.WriteFile(path, make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	names := func() string {
		entries, err := os.ReadDir(shelf.dir)
		if err != nil {
			t.Fatal(err)
		}
		var list []string
		for _, entry := range entries {
			list = append(list, entry.Name())
		}
		return strings.Join(list, " ")
	}
	put("old-0000.mp3", 10, 8*24*time.Hour)
	put("first-1111.mp3", 100, 3*time.Hour)
	put("second-2222.mp3", 100, 2*time.Hour)
	put("half-3333.mp3.part", 50, time.Minute)

	shelf.clear(0)
	if got := names(); got != "first-1111.mp3 second-2222.mp3" {
		t.Fatalf("after clearing by age: %s", got)
	}
	// Playing a Book makes it the last to go.
	file, size, err := shelf.open("first-1111.mp3")
	if err != nil || size != 100 {
		t.Fatalf("open: %d, %v", size, err)
	}
	file.Close()
	shelf.clear(100)
	if got := names(); got != "first-1111.mp3" {
		t.Errorf("after making room: %s", got)
	}
	if _, _, err := shelf.open("second-2222.mp3"); err == nil {
		t.Error("a cleared Book opened")
	}
	if _, ok := shelf.kept("first-1111.mp3"); !ok {
		t.Error("the Book just played was cleared")
	}
	var book adapters.ABSBook
	if got := (&listenHub{}).stream(book, nil); got.State != streamUnsupported {
		t.Errorf("a Book with no files = %+v", got)
	}
}
