package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/sparsify"
)

// A sparse level 0 stays sparse (wsitools#252). When level 0 has dropped
// tiles (a sparsified slide's), a rebuilt tile is dropped too when every
// level-0 tile under it is, as sparsify drops a smaller level's tiles
// (sparsify.Inherit). It's stored as the target stores sparsify's dropped
// tiles (sparsifyTargets): the level's shared blank tile in the TIFF family,
// an empty slot in COG-WSI, left out of DICOM and IFE. A rebuilt tile over
// both kinds is built with the dropped level-0 tiles painted the
// background color.

// pyrSparse is a sparse level 0's dropped tiles and the background color.
type pyrSparse struct {
	l0           *sparsify.Grid
	size, tile   wsireader.Size // level 0's
	bg           [3]uint8
	bgFrom       string // where bg came from: "sparsify", "blank" or "white"
	absent, flat int    // level 0's dropped tiles: left out, and shared flat ones
}

// findSparseL0 is l's dropped tiles, or nil when it has none: a tile it
// leaves out (wsireader.ErrSparseTile), or one the file doesn't store and
// the reader fills in (a Philips TIFF's), and a tile whose bytes several
// tiles share and whose pixels are one color (sparsify's blank). A shared
// tile with content counts as tissue. The background is the one sparsify
// recorded in record, else the shared blank's color, else white. It reads
// the tile tables and decodes one tile per shared byte range.
func findSparseL0(ctx context.Context, l *wsireader.Level, record string) (*pyrSparse, error) {
	g := sparsify.NewGrid(l.Grid.W, l.Grid.H)
	uses := map[wsireader.TileLocation]int{}
	first := map[wsireader.TileLocation]wsireader.Point{}
	stored := false
	var notStored []wsireader.Point
	s := &pyrSparse{l0: g, size: l.Size, tile: l.TileSize}
	for p, res := range l.TileLocations(ctx) {
		switch {
		case res.Err == nil && res.Location.Length > 0:
			stored = true
			if uses[res.Location] == 0 {
				first[res.Location] = p
			}
			uses[res.Location]++
		case res.Err == nil, errors.Is(res.Err, wsireader.ErrSparseTile):
			g.Set(p.X, p.Y, true)
			s.absent++
		case errors.Is(res.Err, wsireader.ErrTileNotStored):
			notStored = append(notStored, p)
		case ctx.Err() != nil:
			return nil, ctx.Err()
		}
	}
	if !stored {
		// The reader builds every tile (or can't say where they're stored):
		// nothing to tell apart.
		return nil, nil
	}
	for _, p := range notStored {
		g.Set(p.X, p.Y, true)
		s.absent++
	}
	// The shared byte ranges that decode to one color are blank tiles; the
	// most used one's color is the blank's.
	flat := map[wsireader.TileLocation]bool{}
	var blank [3]uint8
	haveBlank, most := false, 0
	for loc, n := range uses {
		if n < 2 {
			continue
		}
		p := first[loc]
		c, ok, err := flatTileColor(l, p.X, p.Y)
		if err != nil {
			return nil, fmt.Errorf("level 0 tile (%d,%d): %w", p.X, p.Y, err)
		}
		if !ok {
			continue
		}
		flat[loc] = true
		if n > most {
			blank, haveBlank, most = c, true, n
		}
	}
	if len(flat) > 0 {
		for p, res := range l.TileLocations(ctx) {
			if res.Err == nil && flat[res.Location] {
				g.Set(p.X, p.Y, true)
				s.flat++
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if s.absent+s.flat == 0 {
		return nil, nil
	}
	switch bg, ok := sparsifyBackground(record); {
	case ok:
		s.bg, s.bgFrom = bg, "sparsify"
	case haveBlank:
		s.bg, s.bgFrom = blank, "blank"
	default:
		s.bg, s.bgFrom = [3]uint8{255, 255, 255}, "white"
	}
	return s, nil
}

// flatTileMaxDiff is how far a blank tile's decoded pixels may stray from
// its first pixel, per channel: a flat color survives lossy coding almost
// exactly.
const flatTileMaxDiff = 2

// flatTileColor is the color of l's tile (x, y) when its pixels are all
// that color, within flatTileMaxDiff; ok is false when they aren't.
func flatTileColor(l *wsireader.Level, x, y int) (c [3]uint8, ok bool, err error) {
	img, err := l.DecodedTile(x, y)
	if err != nil {
		return c, false, err
	}
	if img.Format != decoder.RGB8 {
		rgb := &decoder.Image{Width: img.Width, Height: img.Height, Stride: img.Width * 3, Format: decoder.RGB8, Pix: make([]byte, img.Width*img.Height*3)}
		if err := retile.ConvertToRGB8(img, rgb); err != nil {
			return c, false, err
		}
		img = rgb
	}
	if img.Width == 0 || img.Height == 0 {
		return c, false, nil
	}
	c = [3]uint8{img.Pix[0], img.Pix[1], img.Pix[2]}
	for row := range img.Height {
		px := img.Pix[row*img.Stride : row*img.Stride+img.Width*3]
		for i := 0; i < len(px); i += 3 {
			for k := range 3 {
				d := int(px[i+k]) - int(c[k])
				if d > flatTileMaxDiff || d < -flatTileMaxDiff {
					return c, false, nil
				}
			}
		}
	}
	return c, true, nil
}

// sparsifyBackgroundRE is the background sparsify records
// (sparsifyProvenance).
var sparsifyBackgroundRE = regexp.MustCompile(` background=(\d+),(\d+),(\d+)\b`)

// sparsifyBackground is the background color sparsify's provenance record
// names, if it names one.
func sparsifyBackground(record string) (bg [3]uint8, ok bool) {
	m := sparsifyBackgroundRE.FindStringSubmatch(record)
	if m == nil {
		return bg, false
	}
	for i := range 3 {
		v, err := strconv.Atoi(m[i+1])
		if err != nil || v > 255 {
			return bg, false
		}
		bg[i] = uint8(v)
	}
	return bg, true
}

// grid is a rebuilt level's dropped tiles, for a level of size in tiles of
// tile: those with every level-0 tile under them dropped.
func (s *pyrSparse) grid(size, tile wsireader.Size) *sparsify.Grid {
	return sparsify.Inherit(s.l0, s.size, s.tile, size, tile)
}

// dropped is the engine's Spec.Dropped for chain: the written levels'
// dropped tiles, by LevelSpec.Index. It checks each level's grid matches the
// level's tile grid.
func (s *pyrSparse) dropped(chain []retile.LevelSpec) (func(level, col, row int) bool, error) {
	grids := map[int]*sparsify.Grid{}
	for _, c := range chain {
		if c.Intermediate {
			continue
		}
		w, h := c.Width, c.Height
		if c.SinkWidth > 0 && c.SinkHeight > 0 {
			w, h = c.SinkWidth, c.SinkHeight
		}
		g := s.grid(wsireader.Size{W: w, H: h}, wsireader.Size{W: c.TileW, H: c.TileH})
		if g.W != c.Cols || g.H != c.Rows {
			return nil, fmt.Errorf("pyramidize: level %d's dropped tiles are %dx%d, its grid %dx%d", c.Index, g.W, g.H, c.Cols, c.Rows)
		}
		grids[c.Index] = g
	}
	return func(level, col, row int) bool {
		g := grids[level]
		return g != nil && g.At(col, row)
	}, nil
}

// paint is the engine's Spec.PrepareStrip: it paints the dropped level-0
// tiles in the strip at row y the background color, so a kept rebuilt tile
// over them shows the background sparsify dropped, not the reader's fill
// (white, for a missing DICOM frame).
func (s *pyrSparse) paint(strip *retile.RGBImage, y int) {
	th, tw := s.tile.H, s.tile.W
	for r := y / th; r <= (y+strip.H-1)/th && r < s.l0.H; r++ {
		y0, y1 := max(r*th, y)-y, min((r+1)*th, y+strip.H)-y
		for c := range s.l0.W {
			if !s.l0.At(c, r) {
				continue
			}
			x0, x1 := c*tw, min((c+1)*tw, strip.W)
			for yy := y0; yy < y1; yy++ {
				px := strip.Pix[yy*strip.Stride+x0*3 : yy*strip.Stride+x1*3]
				for i := 0; i < len(px); i += 3 {
					px[i], px[i+1], px[i+2] = s.bg[0], s.bg[1], s.bg[2]
				}
			}
		}
	}
}

// backgroundFromText says where a sparse level 0's background came from
// (pyrSparse.bgFrom), for the report.
func backgroundFromText(from string) string {
	switch from {
	case "sparsify":
		return "sparsify's record"
	case "blank":
		return "level 0's blank tile"
	}
	return "white: no sparsify record or blank tile"
}

// joinProvenance joins provenance records into one DICOM Derivation
// Description, "|"-separated, as provenanceIn reads them (it stops at "|").
func joinProvenance(records ...string) string {
	var out []string
	for _, r := range records {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
		}
	}
	return strings.Join(out, " | ")
}

// ifeProvenanceAttrs is attrs with sparsify's record, when there is one,
// in its IFE attribute (ifeSparsifyAttribute): an IFE copy doesn't carry
// the source's wsitools attributes itself.
func ifeProvenanceAttrs(attrs map[string]string, sparsifyRecord string) map[string]string {
	if sparsifyRecord != "" {
		attrs[ifeSparsifyAttribute] = sparsifyRecord
	}
	return attrs
}

// flatRGB is a w×h RGB tile of color c.
func flatRGB(w, h int, c [3]uint8) []byte {
	b := make([]byte, w*h*3)
	for i := 0; i < len(b); i += 3 {
		b[i], b[i+1], b[i+2] = c[0], c[1], c[2]
	}
	return b
}
