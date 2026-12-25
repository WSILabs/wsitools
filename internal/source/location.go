package source

import (
	"context"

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
