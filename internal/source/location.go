package source

import (
	"context"
	"errors"
	"image"

	"github.com/wsilabs/wsireader"
)

// tileLocationLevel is a Level read from a file, which can say where each of
// its tiles is stored.
type tileLocationLevel interface {
	tileLocation(x, y int) (wsireader.TileLocation, error)
}

func (l *opentileLevel) tileLocation(x, y int) (wsireader.TileLocation, error) {
	return l.lvl.TileLocation(x, y)
}

// TileLocationOf is where lvl's tile (x, y) is stored: its byte range in the
// source file. ok is false for a level built in memory, a tile wsireader
// builds rather than reads, or a format that doesn't report locations.
func TileLocationOf(lvl Level, x, y int) (loc wsireader.TileLocation, ok bool) {
	l, isLoc := lvl.(tileLocationLevel)
	if !isLoc {
		return wsireader.TileLocation{}, false
	}
	loc, err := l.tileLocation(x, y)
	return loc, err == nil && loc.Length > 0
}

// SharedLocations is the byte ranges that more than one of lvl's tiles is
// stored at, each with how many tiles use it: a sparsified slide's blank tile,
// or any writer's deduplicated tiles. It is nil when no range is shared or lvl
// can't say where its tiles are stored. It reads the file's tile tables only,
// no tile data.
func SharedLocations(ctx context.Context, lvl Level) map[wsireader.TileLocation]int {
	if _, isLoc := lvl.(tileLocationLevel); !isLoc {
		return nil
	}
	g := lvl.Grid()
	uses := make(map[wsireader.TileLocation]int)
	for y := range g.Y {
		for x := range g.X {
			if ctx.Err() != nil {
				return nil
			}
			if loc, ok := TileLocationOf(lvl, x, y); ok {
				uses[loc]++
			}
		}
	}
	var shared map[wsireader.TileLocation]int
	for loc, n := range uses {
		if n > 1 {
			if shared == nil {
				shared = make(map[wsireader.TileLocation]int)
			}
			shared[loc] = n
		}
	}
	return shared
}

// BuiltTiles is the cells of lvl that wsireader builds rather than reads,
// in a level that reads its other tiles from the file: a Philips TIFF's
// background tiles, which the file leaves out and wsireader fills with a
// white tile, or the gaps between a Leica SCN's regions. It is nil when
// there are none, when lvl can't say where its tiles are stored, and when
// it stores no tile at all (NDPI, whose reader builds every tile). It reads
// the file's tile tables only, no tile data.
func BuiltTiles(ctx context.Context, lvl Level) map[image.Point]bool {
	l, isLoc := lvl.(tileLocationLevel)
	if !isLoc {
		return nil
	}
	g := lvl.Grid()
	var built map[image.Point]bool
	stored := false
	for y := range g.Y {
		for x := range g.X {
			if ctx.Err() != nil {
				return nil
			}
			_, err := l.tileLocation(x, y)
			switch {
			case err == nil:
				stored = true
			case errors.Is(err, wsireader.ErrTileNotStored):
				if built == nil {
					built = make(map[image.Point]bool)
				}
				built[image.Pt(x, y)] = true
			}
		}
	}
	if !stored {
		return nil
	}
	return built
}

// BuiltAsMissing returns src with each level's built tiles (BuiltTiles)
// reading as missing (wsireader.ErrSparseTile), so a writer that leaves out
// missing tiles (DICOM TILED_SPARSE) leaves them out too.
func BuiltAsMissing(ctx context.Context, src Source) Source {
	ls := src.Levels()
	out := make([]Level, len(ls))
	changed := false
	for i, lvl := range ls {
		out[i] = lvl
		built := BuiltTiles(ctx, lvl)
		if len(built) == 0 {
			continue
		}
		changed = true
		l, idx := lvl, i
		out[i] = WithTileReader(lvl, func(x, y int, dst []byte) (int, error) {
			if built[image.Pt(x, y)] {
				return 0, &wsireader.TileError{Level: idx, X: x, Y: y, Err: wsireader.ErrSparseTile}
			}
			return l.TileInto(x, y, dst)
		}, lvl.TileMaxSize())
	}
	if !changed {
		return src
	}
	return &keptSource{Source: src, levels: out}
}
