package app

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"image"
	"log"
	"math"
	"slices"

	"github.com/jshauns81/library/hub/store"
)

// A Book outside a Series has no Series design to wear, so its spine wears
// its own jacket: the ground of its cover, dark or pale but never between,
// lettered in the cover's strongest other colour. The page draws it only
// once a cover is kept, and draws its own colours until then.

const (
	// jacketRule names this version of the rule. Colours kept under another
	// number are drawn again.
	jacketRule = 1
	// A spine holds white lettering (or black, on a pale spine) at this
	// contrast before its own lettering is chosen, so every state the page
	// draws over a spine stays legible.
	jacketGroundContrast = 6.5
	// The lettering holds this contrast on the spine.
	jacketLetteringContrast = 5.5

	jacketWide, jacketTall = 64, 96
	jacketColours          = 8
)

// jacket is the pair of colours a spine wears, as #rrggbb.
type jacket struct {
	Ground    string `json:"c"`
	Lettering string `json:"f"`
}

type rgb struct{ r, g, b float64 }

func (c rgb) hex() string {
	return fmt.Sprintf("#%02x%02x%02x", int(math.Round(c.r)), int(math.Round(c.g)), int(math.Round(c.b)))
}

func (c rgb) whole() rgb { return rgb{math.Round(c.r), math.Round(c.g), math.Round(c.b)} }

func parseHex(hex string) (rgb, bool) {
	var r, g, b int
	if len(hex) != 7 {
		return rgb{}, false
	}
	if n, err := fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b); err != nil || n != 3 {
		return rgb{}, false
	}
	return rgb{float64(r), float64(g), float64(b)}, true
}

// luminance is the WCAG relative luminance, which is what the eye reads as
// light. Lightness is not: a yellow and a blue of one lightness are far apart.
func (c rgb) luminance() float64 {
	linear := func(v float64) float64 {
		if v /= 255; v <= .03928 {
			return v / 12.92
		}
		return math.Pow((v+.055)/1.055, 2.4)
	}
	return .2126*linear(c.r) + .7152*linear(c.g) + .0722*linear(c.b)
}

func contrast(a, b rgb) float64 {
	hi, lo := a.luminance(), b.luminance()
	if hi < lo {
		hi, lo = lo, hi
	}
	return (hi + .05) / (lo + .05)
}

// hsl returns hue in degrees and lightness and saturation from 0 to 1.
func (c rgb) hsl() (h, l, s float64) {
	r, g, b := c.r/255, c.g/255, c.b/255
	hi, lo := max(r, g, b), min(r, g, b)
	l = (hi + lo) / 2
	if hi == lo {
		return 0, l, 0
	}
	spread := hi - lo
	s = spread / (1 - math.Abs(2*l-1))
	switch hi {
	case r:
		h = math.Mod((g-b)/spread, 6)
	case g:
		h = (b-r)/spread + 2
	default:
		h = (r-g)/spread + 4
	}
	if h *= 60; h < 0 {
		h += 360
	}
	return h, l, min(s, 1)
}

func fromHSL(h, l, s float64) rgb {
	chroma := (1 - math.Abs(2*l-1)) * s
	x := chroma * (1 - math.Abs(math.Mod(h/60, 2)-1))
	var r, g, b float64
	switch int(h/60) % 6 {
	case 0:
		r, g = chroma, x
	case 1:
		r, g = x, chroma
	case 2:
		g, b = chroma, x
	case 3:
		g, b = x, chroma
	case 4:
		r, b = x, chroma
	default:
		r, b = chroma, x
	}
	m := l - chroma/2
	return rgb{(r + m) * 255, (g + m) * 255, (b + m) * 255}
}

// colourfulness is how much colour the eye sees: saturation counts for
// little near black or white.
func (c rgb) colourfulness() float64 {
	_, l, s := c.hsl()
	return s * (1 - math.Abs(2*l-1))
}

func (c rgb) distance(o rgb) float64 {
	return math.Sqrt((c.r-o.r)*(c.r-o.r) + (c.g-o.g)*(c.g-o.g) + (c.b-o.b)*(c.b-o.b))
}

// swatch is one of a cover's colours and the share of the cover it fills.
type swatch struct {
	colour rgb
	share  float64
}

// jacketOf reads the jacket from a kept cover. It reports false for an image
// the hub cannot decode, which then keeps the colours the page draws.
func jacketOf(data []byte) (jacket, bool) {
	width, height, ok := coverSize(data)
	if !ok || width*height > coverMaxPixels {
		return jacket{}, false
	}
	source, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return jacket{}, false
	}
	swatches := coverSwatches(source)
	if len(swatches) == 0 {
		return jacket{}, false
	}
	ground, lettering := jacketColoursOf(swatches)
	return jacket{ground.hex(), lettering.hex()}, true
}

// coverSwatches reduces a cover to its few main colours, largest first, by
// median cut: the box of pixels with the widest spread is halved at its
// median until there are enough boxes, and each box answers with its mean.
func coverSwatches(source image.Image) []swatch {
	bounds := source.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return nil
	}
	pixels := make([]rgb, 0, jacketWide*jacketTall)
	for y := range jacketTall {
		for x := range jacketWide {
			r, g, b, _ := source.At(bounds.Min.X+(2*x+1)*bounds.Dx()/(2*jacketWide), bounds.Min.Y+(2*y+1)*bounds.Dy()/(2*jacketTall)).RGBA()
			pixels = append(pixels, rgb{float64(r >> 8), float64(g >> 8), float64(b >> 8)})
		}
	}
	channels := []func(rgb) float64{func(c rgb) float64 { return c.r }, func(c rgb) float64 { return c.g }, func(c rgb) float64 { return c.b }}
	// widest returns the channel a box spreads furthest along, and how far.
	widest := func(box []rgb) (int, float64) {
		channel, spread := 0, -1.0
		for i, of := range channels {
			lo, hi := 255.0, 0.0
			for _, p := range box {
				lo, hi = min(lo, of(p)), max(hi, of(p))
			}
			if hi-lo > spread {
				channel, spread = i, hi-lo
			}
		}
		return channel, spread
	}
	boxes := [][]rgb{pixels}
	for len(boxes) < jacketColours {
		pick, channel, most := -1, 0, 0.0
		for i, box := range boxes {
			// A large box of nearly one colour is the cover's ground and stays whole.
			if c, spread := widest(box); spread > 8 && spread*math.Sqrt(float64(len(box))) > most {
				pick, channel, most = i, c, spread*math.Sqrt(float64(len(box)))
			}
		}
		if pick < 0 {
			break
		}
		box, of := boxes[pick], channels[channel]
		slices.SortFunc(box, func(a, b rgb) int { return cmp.Compare(of(a), of(b)) })
		// Cut at the midpoint of the spread, not the middle pixel: a small
		// block of another colour is then split off whole.
		middle := (of(box[0]) + of(box[len(box)-1])) / 2
		cut := max(1, min(len(box)-1, slices.IndexFunc(box, func(p rgb) bool { return of(p) > middle })))
		boxes[pick] = box[:cut]
		boxes = append(boxes, box[cut:])
	}
	swatches := make([]swatch, 0, len(boxes))
	for _, box := range boxes {
		var sum rgb
		for _, p := range box {
			sum.r, sum.g, sum.b = sum.r+p.r, sum.g+p.g, sum.b+p.b
		}
		n := float64(len(box))
		swatches = append(swatches, swatch{rgb{sum.r / n, sum.g / n, sum.b / n}, n / float64(len(pixels))})
	}
	slices.SortStableFunc(swatches, func(a, b swatch) int { return cmp.Compare(b.share, a.share) })
	return swatches
}

// jacketColoursOf picks a spine and its lettering from a cover's colours,
// largest first.
func jacketColoursOf(swatches []swatch) (ground, lettering rgb) {
	const paleFrom = .72
	base, paleShare := swatches[0], 0.0
	var palest *swatch
	for i, s := range swatches {
		if _, l, _ := s.colour.hsl(); l > paleFrom {
			paleShare += s.share
			if palest == nil {
				palest = &swatches[i]
			}
		}
	}
	// A cover that is mostly pale has a pale spine, in its largest pale colour.
	pale := paleShare > .5
	if pale {
		base = *palest
	}
	h, l, s := base.colour.hsl()
	step, against := -.015, rgb{255, 255, 255}
	if pale {
		l, step, against = min(.90, max(.78, l)), .015, rgb{}
	} else {
		// A spine darker than this is lost against the dark case.
		l = min(.34, max(.13, l))
	}
	s = min(s, .75)
	ground = fromHSL(h, l, s)
	// Lightness alone leaves a yellow or green spine too light to letter.
	for contrast(against, ground) < jacketGroundContrast && l > .03 && l < .97 {
		l += step
		ground = fromHSL(h, l, s)
	}

	// The lettering is the cover's most colourful other colour, weighed by
	// how much of the cover it fills. A cover with none is lettered in its
	// lightest colour, or its darkest on a pale spine.
	found, best := false, 0.0
	for _, s := range swatches[1:] {
		if s.colour.colourfulness() <= .18 || s.colour.distance(ground) <= 70 {
			continue
		}
		if score := math.Sqrt(s.share) * (s.colour.colourfulness() + .04); !found || score > best {
			lettering, found, best = s.colour, true, score
		}
	}
	if !found {
		lettering = swatches[0].colour
		for _, s := range swatches {
			if lighter := s.colour.luminance() > lettering.luminance(); lighter != pale {
				lettering = s.colour
			}
		}
	}
	// Both are kept as whole numbers, so the contrast is measured on those.
	ground = ground.whole()
	// Move the lettering away from the spine until it holds.
	toward := rgb{}
	if lettering.luminance() > ground.luminance() {
		toward = rgb{255, 255, 255}
	}
	if contrast(toward, ground) < jacketLetteringContrast {
		toward = against
	}
	for range 40 {
		if contrast(lettering.whole(), ground) >= jacketLetteringContrast {
			break
		}
		lettering = rgb{lettering.r + (toward.r-lettering.r)*.15, lettering.g + (toward.g-lettering.g)*.15, lettering.b + (toward.b-lettering.b)*.15}
	}
	if lettering = lettering.whole(); contrast(lettering, ground) < jacketLetteringContrast {
		lettering = against
	}
	return ground, lettering
}

// keepJacket reads a kept cover and keeps what it gave with the Book. A cover
// that gives nothing is kept as such, so it is read once.
func (h *Server) keepJacket(ctx context.Context, id string, data []byte) {
	if h.series == nil {
		return
	}
	read, _ := jacketOf(data)
	// The cover is already kept: a Reader who has gone does not undo its jacket.
	err := h.series.db.SaveJacket(context.WithoutCancel(ctx), id, store.Jacket{Ground: read.Ground, Lettering: read.Lettering}, jacketRule)
	if err != nil {
		log.Printf("cover id=%q jacket not kept: %v", id, err)
	}
}

// wear gives each Book outside a Series the jacket read from its cover. A
// Book in a Series wears the Series design, whatever its cover.
func (b *caseBuilder) wear() {
	if b.h.series == nil {
		return
	}
	jackets, err := b.h.series.db.Jackets(b.ctx, jacketRule)
	if err != nil {
		// The page draws its own colours.
		return
	}
	var unread []string
	for id, book := range b.view.Books {
		if book.Series != "" || book.Cover == "" {
			continue
		}
		switch kept, read := jackets[id]; {
		case !read:
			unread = append(unread, id)
		case kept.Ground != "" && kept.Lettering != "":
			book.Jacket = &jacket{kept.Ground, kept.Lettering}
		}
	}
	b.h.catchUpJackets(unread)
}

// catchUpJackets reads the covers that were kept before jackets were read, or
// under an earlier rule. One pass runs at a time; a Book it misses is asked
// for again the next time a case is drawn.
func (h *Server) catchUpJackets(ids []string) {
	if len(ids) == 0 || h.covers == nil || h.covers.dir == "" || !h.covers.catchingUp.CompareAndSwap(false, true) {
		return
	}
	slices.Sort(ids)
	h.background(func() {
		defer h.covers.catchingUp.Store(false)
		ctx := h.runContext()
		for _, id := range ids {
			if ctx.Err() != nil {
				return
			}
			if data := h.covers.load(id); data != nil {
				h.keepJacket(ctx, id, data)
			}
		}
	})
}
