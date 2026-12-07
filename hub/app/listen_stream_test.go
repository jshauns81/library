package app

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
