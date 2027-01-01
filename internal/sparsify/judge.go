package sparsify

import (
	"math"
	"sync"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/tissue"
)

const (
	// StainDE is how far (CIELAB ΔE) a pixel must be from the background to
	// count as stained, for MaxStained. As in the tissue detector, lightness
	// counts only when darker: brighter than the glass (a white scanner fill,
	// say) isn't stain.
	StainDE = 10.0
	// CoreDE is how far a pixel must be to count toward an object's size. A
	// nucleus is dark throughout; a dust speck is a small dark dot in a pale
	// blurred ring, and an out-of-focus smudge is pale throughout, so neither
	// grows large at this contrast.
	CoreDE = 20.0
	// MinObject is the default smallest stained object, in µm², that keeps a
	// tile: about one lymphocyte nucleus (7 µm across). Dust, specks and
	// stained grit below it don't; a lone small cell may not either, so
	// cytology wants a smaller Options.MinObject.
	MinObject = 40.0
	// MaxStained keeps a tile whose stained pixels, all objects together, are
	// more than this share of it, however small each object is.
	MaxStained = 0.01
	// fallbackMPP is the resolution assumed when the slide doesn't report one:
	// coarse, so the object size in pixels comes out small and more is kept.
	fallbackMPP = 0.5
	// stainBlock is the side, in pixels, of the blocks whose mean color the
	// stained share is measured on (see Judge).
	stainBlock = 4
)

// Pixel classes in a Classes table.
const (
	glass   = 0
	stained = 1
	core    = 2
)

// Classes says, for every RGB color, whether it is stained or core against
// one background: a 16 MB table, so judging a pixel is a lookup rather than a
// CIELAB conversion. Build it once per slide with NewClasses.
type Classes struct {
	bg [3]uint8
	t  []uint8 // indexed r<<16 | g<<8 | b
}

// NewClasses classifies every RGB color against background bg.
func NewClasses(bg [3]uint8) *Classes {
	c := &Classes{bg: bg, t: make([]uint8, 1<<24)}
	gL, ga, gb := tissue.Lab(bg[0], bg[1], bg[2])
	var wg sync.WaitGroup
	for r := range 256 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			plane := c.t[r<<16 : (r+1)<<16]
			for g := range 256 {
				for b := range 256 {
					L, a, bb := tissue.Lab(uint8(r), uint8(g), uint8(b))
					dl := math.Max(0, gL-L)
					da, db := a-ga, bb-gb
					switch d2 := dl*dl + da*da + db*db; {
					case d2 > CoreDE*CoreDE:
						plane[g<<8|b] = core
					case d2 > StainDE*StainDE:
						plane[g<<8|b] = stained
					default:
						plane[g<<8|b] = glass
					}
				}
			}
		}()
	}
	wg.Wait()
	return c
}

// Background is the color the table was built against.
func (c *Classes) Background() [3]uint8 { return c.bg }

// Judgment is the check's verdict on one tile.
type Judgment struct {
	// Stained is the share of the tile's pixels in stained blocks: blocks of
	// stainBlock x stainBlock pixels whose mean color is at least StainDE.
	Stained float64
	// Largest is the largest object's area in pixels, counting its pixels of
	// at least CoreDE; an object touching the tile's edge counts double, since
	// part of it may lie in the neighboring tile. It's 0 when the stained
	// share alone kept the tile (objects aren't searched then).
	Largest int
	// Keep is true when the tile isn't background.
	Keep bool
}

// Judge is the per-tile check: tile (x, y) of level l, decoded as img, is
// kept if more than MaxStained of it is stained (StainDE), or if it holds an
// object of at least minPx pixels of CoreDE. cls is the background's table.
//
// The stained share is measured on the means of stainBlock x stainBlock
// pixel blocks, not single pixels: compression noise (JPEG 2000's chroma
// especially) tints scattered single pixels of bare glass by more than
// StainDE, while stain spread thin over an area survives the averaging. It's
// measured first: a tile it keeps isn't searched for objects, and its Largest
// is 0.
func Judge(l *wsireader.Level, img *decoder.Image, x, y int, cls *Classes, minPx int) Judgment {
	w, h := cell(l, img, x, y)
	n := 0
	for by := 0; by < h; by += stainBlock {
		bh := min(stainBlock, h-by)
		for bx := 0; bx < w; bx += stainBlock {
			bw := min(stainBlock, w-bx)
			var sr, sg, sb int
			for yy := by; yy < by+bh; yy++ {
				row := img.Pix[yy*img.Stride+3*bx : yy*img.Stride+3*(bx+bw)]
				for i := 0; i < len(row); i += 3 {
					sr += int(row[i])
					sg += int(row[i+1])
					sb += int(row[i+2])
				}
			}
			k := bw * bh
			r, g, b := (sr+k/2)/k, (sg+k/2)/k, (sb+k/2)/k
			if cls.t[r<<16|g<<8|b] != glass {
				n += k
			}
		}
	}
	j := Judgment{Stained: float64(n) / float64(w*h)}
	if j.Stained > MaxStained {
		j.Keep = true
		return j
	}
	isCore := make([]bool, w*h)
	anyCore := false
	for yy := range h {
		row := img.Pix[yy*img.Stride : yy*img.Stride+3*w]
		for xx := range w {
			if cls.t[int(row[3*xx])<<16|int(row[3*xx+1])<<8|int(row[3*xx+2])] == core {
				isCore[yy*w+xx] = true
				anyCore = true
			}
		}
	}
	if anyCore {
		j.Largest = largestObject(isCore, w, h)
	}
	j.Keep = j.Largest >= minPx
	return j
}

// largestObject is the area of the largest 8-connected group of set pixels,
// doubled if it touches the edge.
func largestObject(m []bool, w, h int) int {
	seen := make([]bool, len(m))
	stack := make([]int, 0, 64)
	best := 0
	for i, v := range m {
		if !v || seen[i] {
			continue
		}
		area, edge := 0, false
		seen[i] = true
		stack = append(stack[:0], i)
		for len(stack) > 0 {
			p := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			area++
			px, py := p%w, p/w
			if px == 0 || py == 0 || px == w-1 || py == h-1 {
				edge = true
			}
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					nx, ny := px+dx, py+dy
					if nx < 0 || ny < 0 || nx >= w || ny >= h {
						continue
					}
					q := ny*w + nx
					if m[q] && !seen[q] {
						seen[q] = true
						stack = append(stack, q)
					}
				}
			}
		}
		if edge {
			area *= 2
		}
		best = max(best, area)
	}
	return best
}

// Where a resolution came from (MinPixels).
const (
	MPPFromLevel    = "level"
	MPPFromSlide    = "slide"
	MPPFromFallback = "fallback"
)

// MinPixels converts an object area in µm² to pixels at level 0, l, and says
// where the resolution came from: the level's own; else slide, the slide's
// base resolution (wsireader reports none per level for DICOM,
// wsitools#262); else fallbackMPP. It's at least 1.
func MinPixels(l *wsireader.Level, slide wsireader.MPP, um2 float64) (px int, from string) {
	mx, my, from := l.MPP.X, l.MPP.Y, MPPFromLevel
	if mx <= 0 || my <= 0 {
		mx, my, from = slide.X, slide.Y, MPPFromSlide
	}
	if mx <= 0 || my <= 0 {
		mx, my, from = fallbackMPP, fallbackMPP, MPPFromFallback
	}
	return max(1, int(math.Round(um2/(mx*my)))), from
}
