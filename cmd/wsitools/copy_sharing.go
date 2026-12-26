package main

import (
	"context"
	"fmt"
	"image"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// tileSharing keeps a source level's shared and missing tiles through a tile
// copy into a writer of the TIFF family (streamwriter, cogwsiwriter), whose
// slots can point at one stored copy of a tile:
//
//   - Tiles the source stores at one byte range (a sparsified slide's blank
//     tile) are stored once and shared, instead of once per slot.
//   - Tiles the reader fills in rather than reads (a Philips TIFF's
//     left-out background tiles) are stored once and shared, as the
//     reader's own tile.
//   - A missing source tile (wsireader.ErrSparseTile: a DICOM TILED_SPARSE
//     or IFE gap) becomes the level's shared blank tile, white, as wsireader
//     reads a missing tile. These formats store no empty tiles: several
//     readers crash or refuse on them (WSILabs/wsireader#138).
//
// T is the writer's shared-tile handle; newShared registers bytes as one.
type tileSharing[T any] struct {
	lvl        source.Level
	blankTile  func() ([]byte, error)
	newShared  func([]byte) (T, error)
	locs       map[wsireader.TileLocation]int
	made       map[wsireader.TileLocation]T
	blank      T
	haveBlank  bool
	// built are the cells the reader fills in rather than reads (Philips'
	// left-out background tiles: source.BuiltTiles), stored as one copy of
	// the reader's tile, builtTile.
	built     map[image.Point]bool
	builtTile T
	haveBuilt bool
}

func newTileSharing[T any](ctx context.Context, lvl source.Level, blankTile func() ([]byte, error), newShared func([]byte) (T, error)) *tileSharing[T] {
	return &tileSharing[T]{
		lvl: lvl, blankTile: blankTile, newShared: newShared,
		locs: source.SharedLocations(ctx, lvl), made: map[wsireader.TileLocation]T{},
		built: source.BuiltTiles(ctx, lvl),
	}
}

// sharedAt is the shared tile to write at (x, y), when the source stores
// that tile at a byte range other tiles share, or the reader fills it in;
// ok is false otherwise, and the tile is copied as usual. buf is scratch of
// at least lvl.TileMaxSize().
func (s *tileSharing[T]) sharedAt(x, y int, buf []byte) (st T, ok bool, err error) {
	if s.built[image.Pt(x, y)] {
		if !s.haveBuilt {
			n, err := s.lvl.TileInto(x, y, buf)
			if err != nil {
				return st, false, err
			}
			if s.builtTile, err = s.newShared(append([]byte(nil), buf[:n]...)); err != nil {
				return st, false, err
			}
			s.haveBuilt = true
		}
		return s.builtTile, true, nil
	}
	if len(s.locs) == 0 {
		return st, false, nil
	}
	loc, found := source.TileLocationOf(s.lvl, x, y)
	if !found || s.locs[loc] < 2 {
		return st, false, nil
	}
	if st, ok := s.made[loc]; ok {
		return st, true, nil
	}
	n, err := s.lvl.TileInto(x, y, buf)
	if err != nil {
		return st, false, err
	}
	if st, err = s.newShared(append([]byte(nil), buf[:n]...)); err != nil {
		return st, false, err
	}
	s.made[loc] = st
	return st, true, nil
}

// missing is the level's white blank tile, for a tile the source doesn't
// store, framed like the level's tiles as the copy stores them (blankTile).
func (s *tileSharing[T]) missing() (T, error) {
	if s.haveBlank {
		return s.blank, nil
	}
	b, err := s.blankTile()
	if err != nil {
		var zero T
		return zero, fmt.Errorf("level %d has tiles the source doesn't store, and %w", s.lvl.Index(), err)
	}
	if s.blank, err = s.newShared(b); err != nil {
		return s.blank, err
	}
	s.haveBlank = true
	return s.blank, nil
}
