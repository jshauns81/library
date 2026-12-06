package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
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
	"github.com/jshauns81/library/hub/store"
)

// A cover is kept only when it is the shape of a printed Book. The widest
// common trim is 8 by 10 inches, so the limit is four wide to five tall.
func TestOnlyPortraitCoversAreKept(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		want          bool
	}{
		{"mass-market paperback, 4.25 by 6.87 in", 425, 687, true},
		{"B-format paperback, 129 by 198 mm", 129, 198, true},
		{"trade paperback and hardback, 6 by 9 in", 600, 900, true},
		{"royal octavo, 156 by 234 mm", 156, 234, true},
		{"a tall thin scan", 300, 900, true},
		{"crown quarto, 189 by 246 mm", 189, 246, true},
		{"letter, 8.5 by 11 in", 850, 1100, true},
		{"the widest trim kept, 8 by 10 in", 800, 1000, true},
		{"one pixel wider than 8 by 10", 801, 1000, false},
		{"a little wider than a Book", 850, 1000, false},
		{"an audiobook cover, square", 500, 500, false},
		{"a large audiobook cover, square", 2400, 2400, false},
		{"nearly square", 620, 640, false},
		{"a banner", 1200, 630, false},
		{"no width", 0, 900, false},
		{"no height", 600, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := portraitCover(tc.width, tc.height); got != tc.want {
				t.Errorf("portraitCover(%d, %d) = %t, want %t", tc.width, tc.height, got, tc.want)
			}
		})
	}
}

func testJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := jpeg.Encode(&out, image.NewRGBA(image.Rect(0, 0, width, height)), nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func testGIF(t *testing.T, width, height int) []byte {
	t.Helper()
	var out bytes.Buffer
	frame := image.NewPaletted(image.Rect(0, 0, width, height), color.Palette{color.Black, color.White})
	if err := gif.Encode(&out, frame, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// testWebP writes only the header of a WebP file in one of its three layouts,
// which is all the hub reads: Go's standard library cannot decode WebP.
func testWebP(layout string, width, height int) []byte {
	var chunk []byte
	switch layout {
	case "VP8 ":
		chunk = []byte{0, 0, 0, 0x9d, 0x01, 0x2a}
		chunk = binary.LittleEndian.AppendUint16(chunk, uint16(width))
		chunk = binary.LittleEndian.AppendUint16(chunk, uint16(height))
	case "VP8L":
		chunk = []byte{0x2f}
		chunk = binary.LittleEndian.AppendUint32(chunk, uint32(width-1)|uint32(height-1)<<14)
	case "VP8X":
		chunk = []byte{0, 0, 0, 0}
		w, h := uint32(width-1), uint32(height-1)
		chunk = append(chunk, byte(w), byte(w>>8), byte(w>>16), byte(h), byte(h>>8), byte(h>>16))
	}
	body := append([]byte("WEBP"+layout), binary.LittleEndian.AppendUint32(nil, uint32(len(chunk)))...)
	body = append(body, chunk...)
	return append(binary.LittleEndian.AppendUint32([]byte("RIFF"), uint32(len(body))), body...)
}

// The check reads the real size of the image, whatever its format, and an
// image the hub cannot measure is never kept.
func TestCoverShapeIsReadFromTheImage(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
		keep bool
	}{
		{"portrait PNG", testPNG(t, 300, 450), true},
		{"square PNG", testPNG(t, 450, 450), false},
		{"landscape PNG", testPNG(t, 450, 300), false},
		{"portrait JPEG", testJPEG(t, 300, 450), true},
		{"square JPEG", testJPEG(t, 450, 450), false},
		{"portrait GIF", testGIF(t, 300, 450), true},
		{"square GIF", testGIF(t, 450, 450), false},
		{"portrait lossy WebP", testWebP("VP8 ", 300, 450), true},
		{"square lossy WebP", testWebP("VP8 ", 450, 450), false},
		{"portrait lossless WebP", testWebP("VP8L", 300, 450), true},
		{"square lossless WebP", testWebP("VP8L", 450, 450), false},
		{"portrait extended WebP", testWebP("VP8X", 300, 450), true},
		{"square extended WebP", testWebP("VP8X", 450, 450), false},
		{"a WebP cut short", testWebP("VP8X", 300, 450)[:22], false},
		{"a WebP of an unknown layout", testWebP("ALPH", 300, 450), false},
		{"a tall portrait PNG, scaled down", testPNG(t, 800, 1200), true},
		{"a large square PNG", testPNG(t, 1200, 1200), false},
		{"a page that is not an image", []byte("<html>not an image</html>"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := shrinkCover(tc.data)
			if (got != nil) != tc.keep {
				t.Fatalf("kept = %t, want %t", got != nil, tc.keep)
			}
			if got == nil {
				return
			}
			width, height, ok := coverSize(got)
			if !ok || !portraitCover(width, height) || height > coverMaxHeight {
				t.Errorf("kept a %d by %d image (measured %t)", width, height, ok)
			}
		})
	}
}

// coverServices stands in for every Service a cover can come from. Each
// answers with the image set for it, or 404 when none is set.
type coverServices struct {
	grimmory, catalogue, hardcover, audiobookshelf []byte
	asked                                          []string
	audiobookshelfAsked                            atomic.Int32
}

type coverDirectory struct {
	fixtureDirectory
	address string
}

func (d *coverDirectory) CoverURL(context.Context, int) (string, error) { return d.address, nil }

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (s *coverServices) attach(t *testing.T, h *Server) {
	t.Helper()
	image := func(w http.ResponseWriter, r *http.Request, name string, data []byte) {
		s.asked = append(s.asked, name)
		if data == nil {
			http.NotFound(w, r)
			return
		}
		w.Write(data)
	}
	grimmory := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/login":
			fmt.Fprint(w, `{"accessToken":"fixture-session"}`)
		case "/api/v1/media/book/7/cover":
			image(w, r, "Grimmory", s.grimmory)
		default:
			t.Errorf("unexpected Grimmory request for %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(grimmory.Close)
	catalogue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/isbn/"):
			fmt.Fprint(w, `{"work":{"id":"w_oz","title":{"value":"The Wonderful Wizard of Oz"},"type":{"value":"novel"},"authors":[],"series":[],"identifiers":[],"cover":{}}}`)
		case r.URL.Path == "/v1/search":
			fmt.Fprint(w, `{"results":[{"id":"w_oz","title":"The Wonderful Wizard of Oz","type":"novel","authors":[],"score":1.0}]}`)
		case r.URL.Path == "/v1/work/w_oz/cover":
			image(w, r, "BL Catalog", s.catalogue)
		default:
			t.Errorf("unexpected BL Catalog request for %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(catalogue.Close)
	// Audiobookshelf holds a cover for every item. The hub must never ask.
	audiobookshelf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.audiobookshelfAsked.Add(1)
		w.Write(s.audiobookshelf)
	}))
	t.Cleanup(audiobookshelf.Close)

	clients := upstreamClients{}
	var err error
	if clients.grimmory, err = adapters.NewGrimmory(grimmory.URL, "fixture-user", "fixture-password", time.Second); err != nil {
		t.Fatal(err)
	}
	if clients.bl, err = adapters.NewBLCatalog(catalogue.URL, time.Second); err != nil {
		t.Fatal(err)
	}
	if clients.abs, err = adapters.NewAudiobookshelf(audiobookshelf.URL, "fixture-token", time.Second); err != nil {
		t.Fatal(err)
	}
	h.covers = newCoverShelf(filepath.Join(t.TempDir(), "hub.db"), clients)
	h.covers.web = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		s.asked = append(s.asked, "Hardcover")
		res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(s.hardcover)), Request: r}
		if s.hardcover == nil {
			res.StatusCode = http.StatusNotFound
		}
		return res, nil
	})}
	h.series.source = &coverDirectory{address: "https://assets.hardcover.app/editions/101/cover.jpg"}
}

// The Oz fixture holds Book 101 as an audiobook. Here it is an ebook too.
func coverFixture(t *testing.T) (*Server, *coverServices) {
	t.Helper()
	h, db := caseFixture(t)
	held := []store.BookMatch{{BookID: 101, ItemID: "7", Ebook: "owned", Provenance: "isbn_asin"}}
	if err := db.ReplaceMatchResults(t.Context(), grimmoryID, held, nil, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	services := &coverServices{audiobookshelf: testPNG(t, 300, 450)}
	services.attach(t, h)
	return h, services
}

// A cover comes from Grimmory, then BL Catalog, then Hardcover. A source
// whose image is not portrait counts as having none. Audiobookshelf is never
// asked, even when it is the only Service that holds the Book.
func TestCoverSourcesAreTriedInOrderAndNeverAudiobookshelf(t *testing.T) {
	square := testPNG(t, 500, 500)
	fromGrimmory, fromCatalogue, fromHardcover := testPNG(t, 400, 600), testPNG(t, 300, 450), testPNG(t, 200, 300)
	for _, tc := range []struct {
		name                           string
		grimmory, catalogue, hardcover []byte
		want                           []byte
		asked                          string
	}{
		{"Grimmory has a portrait cover", fromGrimmory, fromCatalogue, fromHardcover, fromGrimmory, "Grimmory"},
		{"Grimmory has no cover", nil, fromCatalogue, fromHardcover, fromCatalogue, "Grimmory, BL Catalog"},
		{"Grimmory's cover is square", square, fromCatalogue, fromHardcover, fromCatalogue, "Grimmory, BL Catalog"},
		{"only Hardcover's cover is portrait", square, square, fromHardcover, fromHardcover, "Grimmory, BL Catalog, Hardcover"},
		{"only Hardcover has a cover", nil, nil, fromHardcover, fromHardcover, "Grimmory, BL Catalog, Hardcover"},
		{"every cover is square", square, square, square, nil, "Grimmory, BL Catalog, Hardcover"},
		{"no source has a cover", nil, nil, nil, nil, "Grimmory, BL Catalog, Hardcover"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, services := coverFixture(t)
			services.grimmory, services.catalogue, services.hardcover = tc.grimmory, tc.catalogue, tc.hardcover
			res := caseRequest(t, h, http.MethodGet, "/covers/h101", "test-reader", false, nil)
			if tc.want == nil {
				if res.Code != http.StatusNotFound {
					t.Errorf("cover = %d, want none", res.Code)
				}
			} else if res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), tc.want) {
				t.Errorf("cover = %d with %d bytes, want the %d bytes of the expected source", res.Code, res.Body.Len(), len(tc.want))
			}
			if asked := strings.Join(services.asked, ", "); asked != tc.asked {
				t.Errorf("asked %q, want %q", asked, tc.asked)
			}
			if n := services.audiobookshelfAsked.Load(); n != 0 {
				t.Errorf("Audiobookshelf was asked for a cover %d times", n)
			}
			if entries, _ := os.ReadDir(h.covers.dir); (len(entries) == 1) != (tc.want != nil) {
				t.Errorf("%d covers kept beside the database", len(entries))
			}
		})
	}

	t.Run("a Book held only as an audiobook", func(t *testing.T) {
		h, _ := caseFixture(t)
		services := &coverServices{audiobookshelf: testPNG(t, 300, 450), hardcover: fromHardcover}
		services.attach(t, h)
		if res := caseRequest(t, h, http.MethodGet, "/covers/h101", "test-reader", false, nil); res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), fromHardcover) {
			t.Errorf("cover = %d, want Hardcover's", res.Code)
		}
		// With no Book cover anywhere the page draws its own.
		h, _ = caseFixture(t)
		services = &coverServices{audiobookshelf: testPNG(t, 300, 450)}
		services.attach(t, h)
		if res := caseRequest(t, h, http.MethodGet, "/covers/h101", "test-reader", false, nil); res.Code != http.StatusNotFound {
			t.Errorf("cover = %d, want none", res.Code)
		}
		if n := services.audiobookshelfAsked.Load(); n != 0 {
			t.Errorf("Audiobookshelf was asked for a cover %d times", n)
		}
	})
}

// A library copy standing on a case without a Hardcover Book follows the same
// rule: the ebook of the same title lends its cover, and an audiobook's own
// cover is never used.
func TestALibraryCopyGetsABookCoverOrNone(t *testing.T) {
	h, services := coverFixture(t)
	services.grimmory = testPNG(t, 400, 600)
	h.series.owned.note(grimmoryID, []adapters.CatalogBook{{ID: "7", Title: "Kidnapped", Authors: []string{"Robert Louis Stevenson"}, Ebook: "owned"}})
	h.shelf.show("cabs:kidnapped-audio", "Kidnapped", "Robert Louis Stevenson")
	h.shelf.show("cabs:island-audio", "Treasure Island", "Robert Louis Stevenson")
	h.shelf.show("cgrimmory:7", "Kidnapped", "Robert Louis Stevenson")

	get := func(path string) *httptest.ResponseRecorder {
		return caseRequest(t, h, http.MethodGet, path, "test-reader", false, nil)
	}
	for _, path := range []string{"/covers/cabs:kidnapped-audio", "/covers/cgrimmory:7"} {
		if res := get(path); res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), services.grimmory) {
			t.Errorf("%s = %d, want the ebook's cover", path, res.Code)
		}
	}
	// No ebook of this title: the audiobook's own cover is not a Book cover.
	if res := get("/covers/cabs:island-audio"); res.Code != http.StatusNotFound {
		t.Errorf("an audiobook with no ebook got a cover: %d", res.Code)
	}
	// A copy no case has shown is never looked up.
	if res := get("/covers/cabs:never-shown"); res.Code != http.StatusNotFound {
		t.Errorf("a copy no case has shown got a cover: %d", res.Code)
	}
	if n := services.audiobookshelfAsked.Load(); n != 0 {
		t.Errorf("Audiobookshelf was asked for a cover %d times", n)
	}
}

// Covers kept by an earlier release may be square, and may have come from
// Audiobookshelf. They are left where they are and never served again.
func TestCoversKeptByAnEarlierReleaseAreNotServed(t *testing.T) {
	h, services := coverFixture(t)
	fresh := testPNG(t, 400, 600)
	services.grimmory = fresh

	// Where and how the release before this one kept the cover of h101.
	old := filepath.Join(filepath.Dir(h.covers.dir), "covers")
	if h.covers.dir == old {
		t.Fatalf("covers are still kept in %s", filepath.Base(old))
	}
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, earlier := range [][]byte{testPNG(t, 500, 500), testPNG(t, 320, 480)} {
		oldPath := filepath.Join(old, filepath.Base(h.covers.path("h101")))
		if err := os.WriteFile(oldPath, earlier, 0o600); err != nil {
			t.Fatal(err)
		}
		services.asked = nil
		h.covers.dir = filepath.Join(t.TempDir(), filepath.Base(h.covers.dir))
		res := caseRequest(t, h, http.MethodGet, "/covers/h101", "test-reader", false, nil)
		if res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), fresh) || len(services.asked) != 1 {
			t.Errorf("cover = %d after asking %v, want a fresh one", res.Code, services.asked)
		}
		if kept, err := os.ReadFile(oldPath); err != nil || !bytes.Equal(kept, earlier) {
			t.Errorf("the earlier release's cover was changed: %v", err)
		}
	}

	// A square image that reaches the current folder is replaced, not served.
	if err := os.WriteFile(h.covers.path("h101"), testPNG(t, 500, 500), 0o600); err != nil {
		t.Fatal(err)
	}
	services.asked = nil
	res := caseRequest(t, h, http.MethodGet, "/covers/h101", "test-reader", false, nil)
	if res.Code != http.StatusOK || !bytes.Equal(res.Body.Bytes(), fresh) || len(services.asked) != 1 {
		t.Errorf("a square cover in the folder: %d after asking %v", res.Code, services.asked)
	}
	if kept, err := os.ReadFile(h.covers.path("h101")); err != nil || !bytes.Equal(kept, fresh) {
		t.Errorf("the square cover was not replaced: %v", err)
	}
}

// A cover that could not be looked up is not a cover that does not exist.
// The hub answers "not yet" without keeping the answer, so the same request
// succeeds as soon as the lookup can be made.
func TestACoverThatCouldNotBeLookedUpIsAskedForAgain(t *testing.T) {
	notYet := func(t *testing.T, res *httptest.ResponseRecorder) {
		t.Helper()
		if res.Code != http.StatusServiceUnavailable || res.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("cover = %d with Cache-Control %q, want 503 that nothing keeps", res.Code, res.Header().Get("Cache-Control"))
		}
	}

	t.Run("every fetch is busy", func(t *testing.T) {
		h, services := coverFixture(t)
		services.grimmory = testPNG(t, 400, 600)
		for range coverSlots {
			h.covers.slots <- struct{}{}
		}
		gone, cancel := context.WithCancel(t.Context())
		cancel()
		req := testRequest(http.MethodGet, "https://hub.example.org/covers/h101", nil).WithContext(gone)
		req.Header.Set("X-authentik-username", "test-reader")
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		notYet(t, res)
		for range coverSlots {
			<-h.covers.slots
		}
		if res := caseRequest(t, h, http.MethodGet, "/covers/h101", "test-reader", false, nil); res.Code != http.StatusOK {
			t.Errorf("cover = %d once a fetch is free, want it shown", res.Code)
		}
	})

	t.Run("a source does not answer", func(t *testing.T) {
		h, services := coverFixture(t)
		working := h.covers.grimmory
		stopped := httptest.NewServer(http.NotFoundHandler())
		stopped.Close()
		var err error
		if h.covers.grimmory, err = adapters.NewGrimmory(stopped.URL, "fixture-user", "fixture-password", time.Second); err != nil {
			t.Fatal(err)
		}
		notYet(t, caseRequest(t, h, http.MethodGet, "/covers/h101", "test-reader", false, nil))
		h.covers.grimmory, services.grimmory = working, testPNG(t, 400, 600)
		if res := caseRequest(t, h, http.MethodGet, "/covers/h101", "test-reader", false, nil); res.Code != http.StatusOK {
			t.Errorf("cover = %d once Grimmory answers, want it shown", res.Code)
		}
	})
}

// The hub fetches the household's covers itself and reports where they
// stand, so a cover that cannot be fetched shows without a page being opened.
func TestTheHubReportsOnItsCovers(t *testing.T) {
	h, services := coverFixture(t)
	working := h.covers.grimmory
	stopped := httptest.NewServer(http.NotFoundHandler())
	stopped.Close()
	var err error
	if h.covers.grimmory, err = adapters.NewGrimmory(stopped.URL, "fixture-user", "fixture-password", time.Second); err != nil {
		t.Fatal(err)
	}
	health, err := h.warmCovers(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	// Only Book 101 is held in Grimmory; the other Books have no cover anywhere.
	if health.Wanted < 1 || health.Later != 1 || health.Kept != 0 || health.Reasons["connection_error"] != 1 {
		t.Fatalf("with Grimmory down: %+v, want one cover waiting on a connection", health)
	}
	line := healthLine("1.2.3", health, []string{"grimmory"})
	for _, want := range []string{`version="1.2.3"`, fmt.Sprintf("covers_wanted=%d", health.Wanted), "covers_kept=0", fmt.Sprintf("covers_later=%d", health.Later), `stale="grimmory"`} {
		if !strings.Contains(line, want) {
			t.Errorf("health line %q lacks %s", line, want)
		}
	}

	h.covers.grimmory, services.grimmory = working, testPNG(t, 400, 600)
	if health, err = h.warmCovers(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	if health.Kept != 1 || health.Later != 0 || health.Kept+health.None != health.Wanted {
		t.Errorf("with Grimmory back: %+v, want no cover waiting", health)
	}
	if entries, _ := os.ReadDir(h.covers.dir); len(entries) != health.Kept {
		t.Errorf("%d covers kept beside the database, want %d", len(entries), health.Kept)
	}

	h.covers.health = health
	if res := caseRequest(t, h, http.MethodGet, "/api/health", "test-reader", false, nil); res.Code != http.StatusNotFound {
		t.Errorf("a Reader got %d from /api/health, want 404", res.Code)
	}
	res := caseRequest(t, h, http.MethodGet, "/api/health", "test-admin", true, nil)
	var answer hubHealth
	if err := json.Unmarshal(res.Body.Bytes(), &answer); res.Code != http.StatusOK || err != nil {
		t.Fatalf("an Admin got %d from /api/health: %v", res.Code, err)
	}
	if !answer.OK || answer.Covers.Kept != health.Kept || answer.Lookups[coverKept] != health.Kept {
		t.Errorf("health = %+v, want it to report the %d covers kept", answer, health.Kept)
	}
}
