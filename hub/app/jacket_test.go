package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/jshauns81/library/hub/store"
)

// paintedCover draws a portrait cover of one ground colour with blocks of
// other colours on it. Each block is a share of the cover's height.
func paintedCover(t *testing.T, ground color.RGBA, blocks map[color.RGBA]float64) []byte {
	t.Helper()
	const width, height = 200, 300
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, ground)
		}
	}
	top := 20
	for c, share := range blocks {
		for y := top; y < top+int(share*height); y++ {
			for x := 20; x < width-20; x++ {
				img.SetRGBA(x, y, c)
			}
		}
		top += int(share*height) + 10
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func mustHex(t *testing.T, hex string) rgb {
	t.Helper()
	c, ok := parseHex(hex)
	if !ok {
		t.Fatalf("not a colour: %q", hex)
	}
	return c
}

func TestJacketOfADarkCoverKeepsItsGroundAndTakesItsAccent(t *testing.T) {
	black, orange := color.RGBA{12, 10, 16, 255}, color.RGBA{245, 160, 30, 255}
	got, ok := jacketOf(paintedCover(t, black, map[color.RGBA]float64{orange: .2}))
	if !ok {
		t.Fatal("no jacket for a readable cover")
	}
	ground, lettering := mustHex(t, got.Ground), mustHex(t, got.Lettering)
	if _, l, _ := ground.hsl(); l < .12 || l > .2 {
		t.Errorf("a black cover's spine = %s, want charcoal: near black, but not lost on the dark case", got.Ground)
	}
	if h, _, s := lettering.hsl(); h < 20 || h > 50 || s < .5 {
		t.Errorf("lettering = %s, want the cover's orange", got.Lettering)
	}
	if ratio := contrast(ground, lettering); ratio < jacketLetteringContrast {
		t.Errorf("lettering contrast = %.2f", ratio)
	}
}

func TestJacketOfAPaleCoverStaysPaleWithDarkLettering(t *testing.T) {
	cream, red := color.RGBA{238, 240, 218, 255}, color.RGBA{170, 20, 30, 255}
	got, ok := jacketOf(paintedCover(t, cream, map[color.RGBA]float64{red: .15}))
	if !ok {
		t.Fatal("no jacket for a readable cover")
	}
	ground, lettering := mustHex(t, got.Ground), mustHex(t, got.Lettering)
	if _, l, _ := ground.hsl(); l < .78 {
		t.Errorf("a pale cover's spine = %s, want it pale", got.Ground)
	}
	if h, _, _ := lettering.hsl(); h > 15 && h < 345 {
		t.Errorf("lettering = %s, want the cover's red", got.Lettering)
	}
	if ratio := contrast(ground, lettering); ratio < jacketLetteringContrast {
		t.Errorf("lettering contrast = %.2f", ratio)
	}
}

func TestJacketOfAMidToneCoverIsNeverMidTone(t *testing.T) {
	// Yellow and green are light at a lightness where blue is dark: the spine
	// is held to a contrast, not to a lightness.
	for _, mid := range []color.RGBA{{200, 180, 40, 255}, {90, 170, 60, 255}, {120, 120, 200, 255}, {128, 128, 128, 255}} {
		got, ok := jacketOf(paintedCover(t, mid, nil))
		if !ok {
			t.Fatalf("no jacket for %v", mid)
		}
		ground := mustHex(t, got.Ground)
		if ratio := contrast(ground, rgb{255, 255, 255}); ratio < jacketGroundContrast {
			t.Errorf("spine %s from %v holds white at %.2f", got.Ground, mid, ratio)
		}
		if ratio := contrast(ground, mustHex(t, got.Lettering)); ratio < jacketLetteringContrast {
			t.Errorf("lettering %s on %s = %.2f", got.Lettering, got.Ground, ratio)
		}
	}
}

func TestJacketLetteringAlwaysHoldsOnAnyCover(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 11))
	shade := func() color.RGBA {
		return color.RGBA{uint8(random.IntN(256)), uint8(random.IntN(256)), uint8(random.IntN(256)), 255}
	}
	for range 200 {
		ground := shade()
		blocks := map[color.RGBA]float64{shade(): .1 + random.Float64()*.2, shade(): .1 + random.Float64()*.2}
		got, ok := jacketOf(paintedCover(t, ground, blocks))
		if !ok {
			t.Fatalf("no jacket for %v with %v", ground, blocks)
		}
		if ratio := contrast(mustHex(t, got.Ground), mustHex(t, got.Lettering)); ratio < jacketLetteringContrast {
			t.Fatalf("%v with %v: %s on %s = %.2f", ground, blocks, got.Lettering, got.Ground, ratio)
		}
	}
}

func TestJacketOfSomethingThatIsNotAnImage(t *testing.T) {
	for _, data := range [][]byte{nil, []byte("not an image"), []byte("RIFF\x00\x00\x00\x00WEBPVP8 ")} {
		if got, ok := jacketOf(data); ok {
			t.Errorf("jacket %+v from %q", got, data)
		}
	}
}

func TestABookOutsideASeriesWearsItsCoversJacket(t *testing.T) {
	h, db := caseFixture(t)
	h.covers = newCoverShelf(filepath.Join(t.TempDir(), "hub.db"), upstreamClients{})
	cover := paintedCover(t, color.RGBA{12, 10, 16, 255}, map[color.RGBA]float64{{245, 160, 30, 255}: .2})
	// Both covers were kept before jackets were read.
	h.covers.save("l7", cover)
	h.covers.save("h101", cover)
	draw := func() map[string]*caseBook {
		b := caseBuilder{h: h, ctx: t.Context(), view: caseView{Books: map[string]*caseBook{
			"l7":   {ID: "l7", Cover: "/covers/l7"},
			"l8":   {ID: "l8", Cover: "/covers/l8"},
			"h101": {ID: "h101", Cover: "/covers/h101", Series: "17"},
		}}}
		b.wear()
		return b.view.Books
	}
	for id, book := range draw() {
		if book.Jacket != nil {
			t.Errorf("%s wears %+v before its cover was read", id, book.Jacket)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		kept, err := db.Jackets(t.Context(), jacketRule)
		if err != nil {
			t.Fatal(err)
		}
		if _, read := kept["l7"]; read {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the kept cover was never read")
		}
		time.Sleep(10 * time.Millisecond)
	}
	books := draw()
	worn := books["l7"].Jacket
	if worn == nil {
		t.Fatal("a Book outside a Series does not wear its cover")
	}
	if ratio := contrast(mustHex(t, worn.Ground), mustHex(t, worn.Lettering)); ratio < jacketLetteringContrast {
		t.Errorf("worn jacket %+v holds %.2f", worn, ratio)
	}
	if books["h101"].Jacket != nil {
		t.Errorf("a Book in a Series wears %+v instead of the Series design", books["h101"].Jacket)
	}
	if books["l8"].Jacket != nil {
		t.Errorf("a Book with no kept cover wears %+v", books["l8"].Jacket)
	}
	kept, err := db.Jackets(t.Context(), jacketRule)
	if err != nil {
		t.Fatal(err)
	}
	if _, read := kept["h101"]; read {
		t.Error("a Series Book's cover was read for a jacket nobody draws")
	}
	if _, read := kept["l8"]; read {
		t.Error("a Book with no kept cover has a jacket row, so its cover would never be read")
	}
}

func TestACoverThatGivesNoJacketIsReadOnce(t *testing.T) {
	h, db := caseFixture(t)
	h.keepJacket(t.Context(), "l9", []byte("RIFF\x00\x00\x00\x00WEBPVP8 "))
	kept, err := db.Jackets(t.Context(), jacketRule)
	if err != nil {
		t.Fatal(err)
	}
	if got, read := kept["l9"]; !read || got != (store.Jacket{}) {
		t.Fatalf("jacket = %+v, read %v", got, read)
	}
	b := caseBuilder{h: h, ctx: t.Context(), view: caseView{Books: map[string]*caseBook{"l9": {ID: "l9", Cover: "/covers/l9"}}}}
	b.wear()
	if b.view.Books["l9"].Jacket != nil {
		t.Errorf("an unreadable cover gave %+v", b.view.Books["l9"].Jacket)
	}
}
