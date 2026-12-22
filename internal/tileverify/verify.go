// Package tileverify checks a tile-copied slide against its source, tile by
// tile: every slot of the output must hold the source tile (the same bytes,
// or the same pixels in another framing), one uniform blank tile, or no tile
// at all. It is the check sparsify (WSILabs/wsitools#144) needs after it
// writes, and works after any tile-copying convert.
//
// For each blank or empty slot it also measures the source tile it
// replaced: the share of pixels that aren't background (more than ±20 per
// channel from the background color). A replaced tile with content is
// reported, so a caller can see tissue it dropped.
package tileverify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"sync"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// Kind is what an output slot holds.
type Kind int

const (
	Copied   Kind = iota // the source tile's bytes
	Reframed             // other bytes, the source tile's pixels exactly
	Blank                // a tile of one color (within Options.Tolerance)
	Empty                // no tile (wsireader.ErrSparseTile)
	Differs              // other pixels
	Failed               // a read or decode error
	numKinds
)

func (k Kind) String() string {
	return [...]string{"copied", "reframed", "blank", "empty", "differs", "failed"}[k]
}

// Options tunes the check. The zero value uses the defaults.
type Options struct {
	// Tolerance is how far (per channel) a blank tile's pixels may be from
	// its first pixel. Default 3.
	Tolerance int
	// Background is the color a replaced source tile is measured against
	// for an empty slot. Zero estimates it: the most common color of the
	// source's coarsest level. A blank slot is measured against its own
	// color.
	Background *[3]uint8
	// MaxContent is the share of non-background pixels above which a
	// replaced source tile is reported. Default 0.01.
	MaxContent float64
	// Workers decode tiles in parallel. Default runtime.NumCPU().
	Workers int
	// MaxProblems caps the slots listed per level (counts stay exact).
	// Default 20.
	MaxProblems int
}

// Slot is one listed output slot.
type Slot struct {
	X, Y    int
	Kind    Kind
	Content float64 // share of the replaced source tile that isn't background
	Detail  string
}

// Level is one level's result.
type Level struct {
	Index  int
	Counts [numKinds]int
	// Colors are the distinct blank colors, most used first.
	Colors [][3]uint8
	// Problems lists Differs and Failed slots.
	Problems []Slot
	// Dropped lists blank or empty slots whose source tile had more than
	// MaxContent content, most content first.
	Dropped     []Slot
	DroppedN    int     // all such slots (Dropped may be capped)
	MaxContent  float64 // the most content any replaced source tile had
	colorCounts map[[3]uint8]int
}

// Report is the whole check.
type Report struct {
	Background [3]uint8
	Levels     []Level
}

// OK reports that every slot holds the source tile, a blank tile or no tile.
// It says nothing about content in replaced tiles: see Dropped.
func (r *Report) OK() bool {
	for _, l := range r.Levels {
		if l.Counts[Differs]+l.Counts[Failed] > 0 {
			return false
		}
	}
	return true
}

// ErrNotTileCopy reports an output whose pyramid doesn't match the source's
// level for level (sizes, tile sizes), so slots can't be paired.
var ErrNotTileCopy = errors.New("tileverify: output isn't a tile copy of the source")

// Verify checks out against src, level by level of their default planes.
func Verify(ctx context.Context, src, out *wsireader.Slide, o Options) (*Report, error) {
	if o.Tolerance <= 0 {
		o.Tolerance = 3
	}
	if o.MaxContent <= 0 {
		o.MaxContent = 0.01
	}
	if o.Workers <= 0 {
		o.Workers = runtime.NumCPU()
	}
	if o.MaxProblems <= 0 {
		o.MaxProblems = 20
	}
	sp, op := src.Default(), out.Default()
	if len(sp.Levels) != len(op.Levels) {
		return nil, fmt.Errorf("%w: %d levels, source %d", ErrNotTileCopy, len(op.Levels), len(sp.Levels))
	}
	for i := range sp.Levels {
		s, d := &sp.Levels[i], &op.Levels[i]
		if s.Size != d.Size || s.TileSize != d.TileSize || s.Grid != d.Grid {
			return nil, fmt.Errorf("%w: level %d is %v in %v tiles, source %v in %v", ErrNotTileCopy,
				i, d.Size, d.TileSize, s.Size, s.TileSize)
		}
	}
	r := &Report{}
	if o.Background != nil {
		r.Background = *o.Background
	} else {
		bg, err := commonColor(&sp.Levels[len(sp.Levels)-1])
		if err != nil {
			return nil, err
		}
		r.Background = bg
	}
	for i := range sp.Levels {
		l, err := verifyLevel(ctx, &sp.Levels[i], &op.Levels[i], r.Background, o)
		if err != nil {
			return nil, err
		}
		r.Levels = append(r.Levels, l)
	}
	return r, nil
}

func verifyLevel(ctx context.Context, sl, ol *wsireader.Level, bg [3]uint8, o Options) (Level, error) {
	lv := Level{Index: sl.Index, colorCounts: map[[3]uint8]int{}}
	type job struct{ x, y int }
	type result struct {
		slot  Slot
		color [3]uint8
	}
	jobs := make(chan job)
	results := make(chan result)
	var wg sync.WaitGroup
	for range o.Workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				s, c := checkSlot(sl, ol, j.x, j.y, bg, o)
				results <- result{s, c}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for y := range sl.Grid.H {
			for x := range sl.Grid.W {
				select {
				case jobs <- job{x, y}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	go func() { wg.Wait(); close(results) }()
	for res := range results {
		s := res.slot
		lv.Counts[s.Kind]++
		switch s.Kind {
		case Blank, Empty:
			if s.Kind == Blank {
				lv.colorCounts[res.color]++
			}
			lv.MaxContent = max(lv.MaxContent, s.Content)
			if s.Content > o.MaxContent {
				lv.DroppedN++
				lv.Dropped = append(lv.Dropped, s)
			}
		case Differs, Failed:
			if len(lv.Problems) < o.MaxProblems {
				lv.Problems = append(lv.Problems, s)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return lv, err
	}
	sort.Slice(lv.Dropped, func(i, j int) bool { return lv.Dropped[i].Content > lv.Dropped[j].Content })
	if len(lv.Dropped) > o.MaxProblems {
		lv.Dropped = lv.Dropped[:o.MaxProblems]
	}
	sort.Slice(lv.Problems, func(i, j int) bool {
		a, b := lv.Problems[i], lv.Problems[j]
		return a.Y < b.Y || (a.Y == b.Y && a.X < b.X)
	})
	for c := range lv.colorCounts {
		lv.Colors = append(lv.Colors, c)
	}
	sort.Slice(lv.Colors, func(i, j int) bool {
		a, b := lv.colorCounts[lv.Colors[i]], lv.colorCounts[lv.Colors[j]]
		return a > b || (a == b && bytes.Compare(lv.Colors[i][:], lv.Colors[j][:]) < 0)
	})
	return lv, nil
}

func checkSlot(sl, ol *wsireader.Level, x, y int, bg [3]uint8, o Options) (Slot, [3]uint8) {
	s := Slot{X: x, Y: y}
	fail := func(k Kind, err error) (Slot, [3]uint8) {
		s.Kind, s.Detail = k, err.Error()
		return s, [3]uint8{}
	}
	ob, err := ol.Tile(x, y)
	if errors.Is(err, wsireader.ErrSparseTile) {
		s.Kind = Empty
		img, err := sl.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
		if errors.Is(err, wsireader.ErrSparseTile) {
			return s, [3]uint8{} // empty in the source too
		}
		if err != nil {
			return fail(Failed, fmt.Errorf("source: %w", err))
		}
		s.Content = content(sl, img, x, y, bg)
		return s, [3]uint8{}
	}
	if err != nil {
		return fail(Failed, err)
	}
	sb, serr := sl.Tile(x, y)
	if serr == nil && bytes.Equal(ob, sb) {
		s.Kind = Copied
		return s, [3]uint8{}
	}
	oimg, err := ol.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
	if err != nil {
		return fail(Failed, err)
	}
	simg, err := sl.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
	if err != nil && !errors.Is(err, wsireader.ErrSparseTile) {
		return fail(Failed, fmt.Errorf("source: %w", err))
	}
	if simg != nil && samePixels(sl, oimg, simg, x, y) {
		s.Kind = Reframed
		return s, [3]uint8{}
	}
	if c, ok := uniform(sl, oimg, x, y, o.Tolerance); ok {
		s.Kind = Blank
		if simg != nil {
			s.Content = content(sl, simg, x, y, c)
		}
		return s, c
	}
	s.Kind = Differs
	if simg == nil {
		s.Detail = "the source has no tile here"
	} else if simg.Width != oimg.Width || simg.Height != oimg.Height {
		s.Detail = fmt.Sprintf("%dx%d, the source tile %dx%d", oimg.Width, oimg.Height, simg.Width, simg.Height)
	} else {
		s.Detail = fmt.Sprintf("pixels differ from the source tile's by up to %d", maxDiff(sl, oimg, simg, x, y))
	}
	return s, [3]uint8{}
}

// maxDiff is the largest per-channel difference between a and b.
func maxDiff(l *wsireader.Level, a, b *decoder.Image, x, y int) int {
	w, h := area(l, a, x, y)
	d := 0
	for yy := range h {
		ra, rb := a.Pix[yy*a.Stride:yy*a.Stride+3*w], b.Pix[yy*b.Stride:yy*b.Stride+3*w]
		for i := range ra {
			v := int(ra[i]) - int(rb[i])
			d = max(d, v, -v)
		}
	}
	return d
}

// area is the part of a decoded tile that holds image content: the tile's
// cell cut to the level size, or the whole tile where the grid doesn't
// partition the level.
func area(l *wsireader.Level, img *decoder.Image, x, y int) (int, int) {
	w := min(img.Width, l.Size.W-x*l.TileSize.W)
	h := min(img.Height, l.Size.H-y*l.TileSize.H)
	if l.Overlapping || w <= 0 || h <= 0 {
		return img.Width, img.Height
	}
	return w, h
}

func samePixels(l *wsireader.Level, a, b *decoder.Image, x, y int) bool {
	if a.Width != b.Width || a.Height != b.Height {
		return false
	}
	w, h := area(l, a, x, y)
	for yy := range h {
		if !bytes.Equal(a.Pix[yy*a.Stride:yy*a.Stride+3*w], b.Pix[yy*b.Stride:yy*b.Stride+3*w]) {
			return false
		}
	}
	return true
}

// uniform reports whether every pixel is within tol of the first, and the
// tile's mean color.
func uniform(l *wsireader.Level, img *decoder.Image, x, y, tol int) ([3]uint8, bool) {
	w, h := area(l, img, x, y)
	p0 := img.Pix[:3]
	var sum [3]int
	for yy := range h {
		row := img.Pix[yy*img.Stride : yy*img.Stride+3*w]
		for i := 0; i < len(row); i += 3 {
			for k := range 3 {
				d := int(row[i+k]) - int(p0[k])
				if d > tol || d < -tol {
					return [3]uint8{}, false
				}
				sum[k] += int(row[i+k])
			}
		}
	}
	n := w * h
	return [3]uint8{uint8((sum[0] + n/2) / n), uint8((sum[1] + n/2) / n), uint8((sum[2] + n/2) / n)}, true
}

// content is the share of pixels more than 20 from c in some channel.
func content(l *wsireader.Level, img *decoder.Image, x, y int, c [3]uint8) float64 {
	w, h := area(l, img, x, y)
	off := 0
	for yy := range h {
		row := img.Pix[yy*img.Stride : yy*img.Stride+3*w]
		for i := 0; i < len(row); i += 3 {
			for k := range 3 {
				d := int(row[i+k]) - int(c[k])
				if d > 20 || d < -20 {
					off++
					break
				}
			}
		}
	}
	return float64(off) / float64(w*h)
}

// commonColor is level l's most common color (in 8-value bins), as the mean
// of the pixels in that bin.
func commonColor(l *wsireader.Level) ([3]uint8, error) {
	counts := map[int]int{}
	sums := map[int][3]int{}
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				continue
			}
			w, h := area(l, img, x, y)
			for yy := range h {
				row := img.Pix[yy*img.Stride : yy*img.Stride+3*w]
				for i := 0; i < len(row); i += 3 {
					k := int(row[i])>>3<<10 | int(row[i+1])>>3<<5 | int(row[i+2])>>3
					counts[k]++
					s := sums[k]
					sums[k] = [3]int{s[0] + int(row[i]), s[1] + int(row[i+1]), s[2] + int(row[i+2])}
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
		return [3]uint8{}, fmt.Errorf("tileverify: no tile of the source's level %d decodes", l.Index)
	}
	s := sums[best]
	return [3]uint8{uint8(s[0] / n), uint8(s[1] / n), uint8(s[2] / n)}, nil
}
