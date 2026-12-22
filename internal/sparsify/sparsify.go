// Package sparsify decides which tiles of a slide's pyramid hold only
// background, so a writer can replace them with one shared blank tile (the
// TIFF family) or leave them empty (DICOM, IFE). It decides; it doesn't write.
//
// Level 0 is decided first. A mask names the tiles to keep: either one that's
// supplied (Options.Keep), or the tissue detector's, run on a thumbnail of the
// whole slide. The mask is grown by Options.Margin tiles. Every other tile is
// a candidate to drop. Unless Options.Check is CheckOff, each candidate is then
// decoded at full resolution and dropped only if its own pixels are
// background; the others are rescued. The check can only keep tiles, never
// drop more.
//
// A lower level's tile is dropped only if every level-0 tile under it was, so
// levels can't disagree.
//
// The design is docs/superpowers/specs/2026-12-22-sparsify-design.md.
package sparsify

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/tissue"
)

// Check is how candidates to drop are confirmed at full resolution.
type Check int

const (
	// CheckAll decodes every candidate.
	CheckAll Check = iota
	// CheckNear decodes the candidates within NearTiles tiles of a kept tile
	// and drops the rest unchecked.
	CheckNear
	// CheckOff drops every candidate unchecked.
	CheckOff
)

func (c Check) String() string {
	return [...]string{"all", "near", "off"}[c]
}

// ParseCheck parses "all", "near" or "off".
func ParseCheck(s string) (Check, error) {
	for c := CheckAll; c <= CheckOff; c++ {
		if c.String() == s {
			return c, nil
		}
	}
	return 0, fmt.Errorf("sparsify: unknown check mode %q (want all, near or off)", s)
}

const (
	// NearTiles is how close to a kept tile (in level-0 tiles) a candidate
	// must be for CheckNear to decode it.
	NearTiles = 4
	// Tolerance is how far (per channel) a pixel may be from the background
	// color and still count as background.
	Tolerance = 20
	// MaxContent is the largest share of non-background pixels a dropped tile
	// may have.
	MaxContent = 0.01
	// DetectorSize bounds the thumbnail the tissue detector runs on.
	DetectorSize = 2048
)

// Options set how tiles are decided.
type Options struct {
	// Keep, when set, is the supplied mask: the level-0 tiles it touches, in
	// level 0's grid. The detector doesn't run.
	Keep *Grid
	// Margin is how many level-0 tiles are kept around the mask.
	Margin int
	// Check is how candidates are confirmed.
	Check Check
	// Threshold is the detector's ΔE threshold; 0 picks it automatically.
	Threshold float64
	// Background is the background color; nil estimates it (BackgroundColor).
	Background *[3]uint8
	// Workers decode candidates in parallel; 0 means one per CPU.
	Workers int
}

// Grid is one bit per tile of a level, row-major.
type Grid struct {
	W, H int
	Bits []bool
}

// NewGrid returns an all-false w x h grid.
func NewGrid(w, h int) *Grid { return &Grid{W: w, H: h, Bits: make([]bool, w*h)} }

// At reports the bit at (x, y).
func (g *Grid) At(x, y int) bool { return g.Bits[y*g.W+x] }

// Set sets the bit at (x, y).
func (g *Grid) Set(x, y int, v bool) { g.Bits[y*g.W+x] = v }

// Count is how many bits are set.
func (g *Grid) Count() int {
	n := 0
	for _, b := range g.Bits {
		if b {
			n++
		}
	}
	return n
}

// Plan is what sparsify decided.
type Plan struct {
	Background [3]uint8
	// Detected is true when the detector made the mask, with Threshold its ΔE
	// threshold and DetectorW x DetectorH the thumbnail it ran on.
	Detected             bool
	Threshold            float64
	DetectorW, DetectorH int
	Margin               int
	Check                Check
	// Levels holds each level's dropped tiles.
	Levels []Level
	// Rescued lists the level-0 candidates the check kept.
	Rescued []Rescue
	// Checked is how many candidates the check decoded.
	Checked int
}

// Level is one level's decision.
type Level struct {
	Index   int
	Dropped *Grid
}

// Kept and DroppedN count the level's tiles.
func (l Level) Kept() int     { return l.Dropped.W*l.Dropped.H - l.Dropped.Count() }
func (l Level) DroppedN() int { return l.Dropped.Count() }

// Rescue is a level-0 candidate whose pixels weren't background.
type Rescue struct {
	X, Y int
	// Rect is the tile's area in level-0 pixels.
	Rect wsireader.Region
	// Content is the share of its pixels that aren't background.
	Content float64
}

var (
	// ErrUnsupported is returned for a plane sparsify can't handle.
	ErrUnsupported = errors.New("sparsify: unsupported input")
	// ErrNoTissue is returned when every level-0 tile would be dropped.
	ErrNoTissue = errors.New("sparsify: no tissue found; every tile would be dropped")
)

// Make decides which tiles of plane p to drop.
func Make(ctx context.Context, p *wsireader.Plane, o Options) (*Plan, error) {
	if len(p.Levels) == 0 {
		return nil, fmt.Errorf("%w: the plane has no levels", ErrUnsupported)
	}
	if p.Format() != decoder.RGB8 {
		return nil, fmt.Errorf("%w: only 8-bit RGB (brightfield) planes", ErrUnsupported)
	}
	for i := range p.Levels {
		if p.Levels[i].Overlapping {
			return nil, fmt.Errorf("%w: level %d's tiles overlap", ErrUnsupported, i)
		}
	}
	if o.Margin < 0 {
		return nil, fmt.Errorf("sparsify: negative margin %d", o.Margin)
	}
	l0 := &p.Levels[0]
	plan := &Plan{Margin: o.Margin, Check: o.Check}

	if o.Background != nil {
		plan.Background = *o.Background
	} else {
		bg, err := BackgroundColor(&p.Levels[len(p.Levels)-1])
		if err != nil {
			return nil, err
		}
		plan.Background = bg
	}

	keep := o.Keep
	if keep == nil {
		m, err := detect(p, o.Threshold, plan)
		if err != nil {
			return nil, err
		}
		keep = m
	} else if keep.W != l0.Grid.W || keep.H != l0.Grid.H || len(keep.Bits) != keep.W*keep.H {
		return nil, fmt.Errorf("sparsify: the mask is %dx%d tiles; level 0 is %dx%d", keep.W, keep.H, l0.Grid.W, l0.Grid.H)
	}
	keep = Dilate(keep, o.Margin)

	var near *Grid
	if o.Check == CheckNear {
		near = Dilate(keep, NearTiles)
	}
	dropped := NewGrid(l0.Grid.W, l0.Grid.H)
	var check [][2]int
	for y := range dropped.H {
		for x := range dropped.W {
			switch {
			case keep.At(x, y):
			case o.Check == CheckOff, o.Check == CheckNear && !near.At(x, y):
				dropped.Set(x, y, true)
			default:
				check = append(check, [2]int{x, y})
			}
		}
	}
	rescued, err := confirm(ctx, l0, check, plan.Background, o.Workers, dropped)
	if err != nil {
		return nil, err
	}
	plan.Rescued, plan.Checked = rescued, len(check)
	if dropped.Count() == len(dropped.Bits) {
		return nil, ErrNoTissue
	}

	plan.Levels = append(plan.Levels, Level{Index: 0, Dropped: dropped})
	for i := 1; i < len(p.Levels); i++ {
		l := &p.Levels[i]
		plan.Levels = append(plan.Levels, Level{Index: i, Dropped: Inherit(dropped, l0.Size, l0.TileSize, l.Size, l.TileSize)})
	}
	return plan, nil
}

// detect runs the tissue detector on a thumbnail of p and returns the level-0
// tiles its mask touches.
func detect(p *wsireader.Plane, threshold float64, plan *Plan) (*Grid, error) {
	img, err := p.RenderThumbnail(wsireader.Size{W: DetectorSize, H: DetectorSize}, wsireader.WithFormat(decoder.RGB8))
	if err != nil {
		return nil, fmt.Errorf("sparsify: rendering the detector's thumbnail: %w", err)
	}
	w, h := img.Width, img.Height
	rgb := make([]byte, 0, w*h*3)
	for y := range h {
		rgb = append(rgb, img.Pix[y*img.Stride:y*img.Stride+3*w]...)
	}
	m, t := tissue.MaskAt(rgb, w, h, threshold)
	plan.Detected, plan.Threshold, plan.DetectorW, plan.DetectorH = true, t, w, h

	l0 := &p.Levels[0]
	keep := NewGrid(l0.Grid.W, l0.Grid.H)
	for ty := range keep.H {
		y0, y1 := span(ty*l0.TileSize.H, min((ty+1)*l0.TileSize.H, l0.Size.H), l0.Size.H, h)
		for tx := range keep.W {
			x0, x1 := span(tx*l0.TileSize.W, min((tx+1)*l0.TileSize.W, l0.Size.W), l0.Size.W, w)
		scan:
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					if m[y*w+x] != 0 {
						keep.Set(tx, ty, true)
						break scan
					}
				}
			}
		}
	}
	return keep, nil
}

// span maps [a, b) of an axis n long onto an axis m long, rounding outward, so
// every pixel the range touches is included.
func span(a, b, n, m int) (int, int) {
	lo := a * m / n
	hi := (b*m + n - 1) / n
	return min(lo, m-1), max(min(hi, m), lo+1)
}

// confirm decodes the candidates at level l and clears dropped for those
// that aren't background; it marks the rest dropped.
func confirm(ctx context.Context, l *wsireader.Level, cand [][2]int, bg [3]uint8, workers int, dropped *Grid) ([]Rescue, error) {
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	content := make([]float64, len(cand))
	errs := make([]error, len(cand))
	var wg sync.WaitGroup
	next := make(chan int)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				x, y := cand[i][0], cand[i][1]
				img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
				if err != nil {
					if errors.Is(err, wsireader.ErrSparseTile) {
						content[i] = 0 // already empty: background
						continue
					}
					errs[i] = err
					continue
				}
				content[i] = Content(l, img, x, y, bg)
			}
		}()
	}
feed:
	for i := range cand {
		select {
		case next <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(next)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var rescued []Rescue
	for i, c := range cand {
		if errs[i] != nil {
			return nil, fmt.Errorf("sparsify: decoding level %d tile %d,%d: %w", l.Index, c[0], c[1], errs[i])
		}
		if content[i] <= MaxContent {
			dropped.Set(c[0], c[1], true)
			continue
		}
		r, _ := l.TileContentRect(c[0], c[1])
		r.Origin = wsireader.Point{X: c[0] * l.TileSize.W, Y: c[1] * l.TileSize.H}
		rescued = append(rescued, Rescue{X: c[0], Y: c[1], Rect: r, Content: content[i]})
	}
	return rescued, nil
}

// Content is the share of the decoded tile (x, y)'s pixels, within the level,
// more than Tolerance from bg in some channel.
func Content(l *wsireader.Level, img *decoder.Image, x, y int, bg [3]uint8) float64 {
	w, h := cell(l, img, x, y)
	off := 0
	for yy := range h {
		row := img.Pix[yy*img.Stride : yy*img.Stride+3*w]
		for i := 0; i < len(row); i += 3 {
			for k := range 3 {
				if d := int(row[i+k]) - int(bg[k]); d > Tolerance || d < -Tolerance {
					off++
					break
				}
			}
		}
	}
	return float64(off) / float64(w*h)
}

// cell is the part of a decoded tile that lies within the level.
func cell(l *wsireader.Level, img *decoder.Image, x, y int) (int, int) {
	w := min(img.Width, l.Size.W-x*l.TileSize.W)
	h := min(img.Height, l.Size.H-y*l.TileSize.H)
	if w <= 0 || h <= 0 {
		return img.Width, img.Height
	}
	return w, h
}

// BackgroundColor is level l's most common color, in 8-value bins, as the
// mean of the pixels in that bin. Pure black pixels are skipped: they lie
// outside the scanned area (Leica's black canvas, say). Pure white ones are
// kept, since many scanners clip the glass itself to white. Sparse tiles are
// skipped.
func BackgroundColor(l *wsireader.Level) ([3]uint8, error) {
	counts := map[int]int{}
	sums := map[int][3]int{}
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				continue
			}
			w, h := cell(l, img, x, y)
			for yy := range h {
				row := img.Pix[yy*img.Stride : yy*img.Stride+3*w]
				for i := 0; i < len(row); i += 3 {
					r, g, b := row[i], row[i+1], row[i+2]
					if r == 0 && g == 0 && b == 0 {
						continue
					}
					k := int(r)>>3<<10 | int(g)>>3<<5 | int(b)>>3
					counts[k]++
					s := sums[k]
					sums[k] = [3]int{s[0] + int(r), s[1] + int(g), s[2] + int(b)}
				}
			}
		}
	}
	best, n := -1, 0
	for k, c := range counts {
		if c > n || (c == n && k > best) {
			best, n = k, c
		}
	}
	if n == 0 {
		return [3]uint8{}, fmt.Errorf("sparsify: no pixels to estimate the background color from at level %d", l.Index)
	}
	s := sums[best]
	return [3]uint8{uint8(s[0] / n), uint8(s[1] / n), uint8(s[2] / n)}, nil
}

// Dilate returns g grown by r tiles in every direction (a square).
func Dilate(g *Grid, r int) *Grid {
	if r <= 0 {
		return &Grid{W: g.W, H: g.H, Bits: append([]bool(nil), g.Bits...)}
	}
	rows := NewGrid(g.W, g.H)
	for y := range g.H {
		for x := range g.W {
			for xx := max(0, x-r); xx <= min(g.W-1, x+r); xx++ {
				if g.At(xx, y) {
					rows.Set(x, y, true)
					break
				}
			}
		}
	}
	out := NewGrid(g.W, g.H)
	for y := range g.H {
		for x := range g.W {
			for yy := max(0, y-r); yy <= min(g.H-1, y+r); yy++ {
				if rows.At(x, yy) {
					out.Set(x, y, true)
					break
				}
			}
		}
	}
	return out
}

// Inherit maps level 0's dropped tiles onto a lower level: a tile there is
// dropped only if every level-0 tile under it is. Sizes are in pixels; the
// lower level's tiles are mapped onto level 0 by the levels' size ratio,
// rounding outward.
func Inherit(d0 *Grid, size0, tile0, size, tile wsireader.Size) *Grid {
	gw := (size.W + tile.W - 1) / tile.W
	gh := (size.H + tile.H - 1) / tile.H
	out := NewGrid(gw, gh)
	for ty := range gh {
		y0, y1 := span(ty*tile.H, min((ty+1)*tile.H, size.H), size.H, size0.H)
		r0, r1 := y0/tile0.H, min((y1-1)/tile0.H, d0.H-1)
		for tx := range gw {
			x0, x1 := span(tx*tile.W, min((tx+1)*tile.W, size.W), size.W, size0.W)
			c0, c1 := x0/tile0.W, min((x1-1)/tile0.W, d0.W-1)
			all := true
		cover:
			for r := r0; r <= r1; r++ {
				for c := c0; c <= c1; c++ {
					if !d0.At(c, r) {
						all = false
						break cover
					}
				}
			}
			out.Set(tx, ty, all)
		}
	}
	return out
}
