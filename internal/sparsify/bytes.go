package sparsify

import (
	"errors"

	"github.com/wsilabs/wsireader"
)

// Bytes is what a plan would save, from where the source stores its tiles.
type Bytes struct {
	// Known is false when the reader can't say where some tile is stored
	// (NDPI, OME-TIFF, Leica SCN at some levels); the other fields are then 0.
	Known bool
	// Stored is the stored size of every tile of every level.
	Stored int64
	// Saved is the stored size of the dropped tiles, less what replaces them:
	// with shared, one tile per level that drops any (the shared blank tile
	// is about that size); without, nothing (empty tiles).
	Saved int64
	// Levels holds each level's share, level 0 first.
	Levels []LevelBytes
}

// LevelBytes is one level's part of Bytes.
type LevelBytes struct {
	Stored, Saved int64
}

// Bytes estimates what plan saves on plane p, which it was made for. A tile
// the source already leaves out (ErrSparseTile) counts as stored in 0 bytes.
// With a window, Bytes counts only level 0's tiles inside it: the levels
// below are rebuilt as they are written, so their size isn't known yet.
func (plan *Plan) Bytes(p *wsireader.Plane, shared bool) Bytes {
	b := Bytes{Known: true}
	levels := plan.Levels
	if plan.Window != nil {
		levels = levels[:1]
	}
	for i, lp := range levels {
		l := &p.Levels[i]
		var lb LevelBytes
		var one int64
		var ox, oy int
		if plan.Window != nil {
			ox, oy = plan.Window.Levels[0].Tiles.Min.X, plan.Window.Levels[0].Tiles.Min.Y
		}
		for y := range lp.Dropped.H {
			for x := range lp.Dropped.W {
				loc, err := l.TileLocation(ox+x, oy+y)
				if err != nil {
					if errors.Is(err, wsireader.ErrSparseTile) {
						continue
					}
					return Bytes{}
				}
				lb.Stored += loc.Length
				if lp.Dropped.At(x, y) {
					lb.Saved += loc.Length
					one = max(one, loc.Length)
				}
			}
		}
		if shared {
			lb.Saved = max(0, lb.Saved-one)
		}
		b.Stored += lb.Stored
		b.Saved += lb.Saved
		b.Levels = append(b.Levels, lb)
	}
	return b
}
