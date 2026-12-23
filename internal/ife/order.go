package ife

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

// Deterministic tile layout.
//
// Tile data is laid out level by level in AddLevel order (native first), and
// within a level in the writer's tile order (Options.Order: row-major, hilbert or
// morton), whatever order WriteTile is called in. The retile engine's encoder
// pool finishes tiles out of order and interleaves levels, so writing each tile
// as it arrived gave identical runs the same pixels but different bytes.
// TILE_OFFSETS stays indexed by grid position whatever the order.
//
// The "frontier" is the first level whose tiles are not all in the file yet. Its
// tiles are written as soon as every tile before them (in tile order) is in; one
// that arrives early waits in memory, up to Options.HeldCap tiles, and past that
// in the level's spool. A tile for a later level goes to that level's spool. A
// spooled tile is copied into place when its turn comes. Finalize writes
// whatever is still waiting (a sparse level, or a level that never filled) in
// tile order. A producer that writes one level after another in tile order never
// spools or buffers; the retile engine works in row-major strips, so for hilbert
// and morton it spools most tiles (one extra write, as COG-WSI and the TIFF
// writers do; wsitools#84/#85).

// heldTile is a tile that arrived before its turn: in memory, or in the level's
// spool at off.
type heldTile struct {
	mem   []byte
	inMem bool
	off   uint64
	size  uint32
	empty bool // SkipTile: no tile, nothing to write
}

// levelOrder is a level's layout state.
type levelOrder struct {
	next      int // tile-order index of the next tile to write to the file
	held      map[int]heldTile
	spool     *os.File
	spoolPath string
	spoolOff  uint64
}

func (g *levelGrid) total() int { return int(g.xTiles) * int(g.yTiles) }

// placeTile records tile (col, row) of apiLevel: in the file if it's next in
// tile order, else held until its turn.
func (w *Writer) placeTile(apiLevel, col, row int, blob []byte) error {
	g := &w.levels[apiLevel]
	idx := int(w.order.Index(uint32(col), uint32(row), g.xTiles, g.yTiles))
	if _, dup := g.held[idx]; dup || apiLevel < w.frontier || (apiLevel == w.frontier && idx < g.next) {
		return fmt.Errorf("ife: tile %d,%d,%d written twice", apiLevel, col, row)
	}
	if apiLevel == w.frontier && (idx == g.next || w.memHeld < w.heldCap) {
		g.held[idx] = heldTile{mem: blob, inMem: true, size: uint32(len(blob))}
		w.memHeld++
		return w.advance()
	}
	if g.spool == nil {
		f, err := os.CreateTemp(filepath.Dir(w.tmpPath), filepath.Base(w.path)+".*.spool")
		if err != nil {
			return fmt.Errorf("ife: create level spool: %w", err)
		}
		g.spool, g.spoolPath = f, f.Name()
	}
	if _, err := g.spool.WriteAt(blob, int64(g.spoolOff)); err != nil {
		return fmt.Errorf("ife: write level spool: %w", err)
	}
	g.held[idx] = heldTile{off: g.spoolOff, size: uint32(len(blob))}
	g.spoolOff += uint64(len(blob))
	return nil
}

// skipTile records that tile (col, row) of apiLevel has no data: its turn in
// tile order passes without writing, and it stays absent (sparse).
func (w *Writer) skipTile(apiLevel, col, row int) error {
	g := &w.levels[apiLevel]
	idx := int(w.order.Index(uint32(col), uint32(row), g.xTiles, g.yTiles))
	if _, dup := g.held[idx]; dup || apiLevel < w.frontier || (apiLevel == w.frontier && idx < g.next) {
		return fmt.Errorf("ife: tile %d,%d,%d written twice", apiLevel, col, row)
	}
	g.held[idx] = heldTile{empty: true}
	if apiLevel == w.frontier {
		return w.advance()
	}
	return nil
}

// advance writes the frontier's waiting tiles that are next in row-major order,
// moving the frontier on past each level that fills.
func (w *Writer) advance() error {
	for w.frontier < len(w.levels) {
		g := &w.levels[w.frontier]
		for {
			h, ok := g.held[g.next]
			if !ok {
				break
			}
			if err := w.emitHeld(g, g.next, h); err != nil {
				return err
			}
			g.next++
		}
		if g.next < g.total() {
			return nil
		}
		if err := w.removeSpool(g); err != nil {
			return err
		}
		w.frontier++
	}
	return nil
}

// flushAll writes every level's remaining waiting tiles in row-major order (the
// levels that never filled), at Finalize.
func (w *Writer) flushAll() error {
	for ; w.frontier < len(w.levels); w.frontier++ {
		g := &w.levels[w.frontier]
		idxs := make([]int, 0, len(g.held))
		for idx := range g.held {
			idxs = append(idxs, idx)
		}
		sort.Ints(idxs)
		for _, idx := range idxs {
			if err := w.emitHeld(g, idx, g.held[idx]); err != nil {
				return err
			}
		}
		if err := w.removeSpool(g); err != nil {
			return err
		}
	}
	return nil
}

// emitHeld appends a waiting tile to the file and records its offset.
func (w *Writer) emitHeld(g *levelGrid, idx int, h heldTile) error {
	if h.empty {
		delete(g.held, idx)
		return nil
	}
	blob := h.mem
	if h.inMem {
		w.memHeld--
	} else if h.size > 0 {
		blob = make([]byte, h.size)
		if _, err := g.spool.ReadAt(blob, int64(h.off)); err != nil && err != io.EOF {
			return fmt.Errorf("ife: read level spool: %w", err)
		}
	}
	if w.pos+int64(h.size) > int64(nullTile) {
		return fmt.Errorf("ife: file exceeds 40-bit offset cap")
	}
	if _, err := w.f.WriteAt(blob, w.pos); err != nil {
		return fmt.Errorf("ife: write tile: %w", err)
	}
	col, row := w.order.IndexToXY(uint32(idx), g.xTiles, g.yTiles)
	g.tiles[[2]int{int(col), int(row)}] = tileRec{offset: uint64(w.pos), size: h.size}
	w.pos += int64(h.size)
	delete(g.held, idx)
	return nil
}

func (w *Writer) removeSpool(g *levelGrid) error {
	if g.spool == nil {
		return nil
	}
	err := g.spool.Close()
	if rerr := os.Remove(g.spoolPath); err == nil {
		err = rerr
	}
	g.spool, g.spoolPath = nil, ""
	return err
}

// removeSpools deletes every level spool (Abort, failed Finalize).
func (w *Writer) removeSpools() {
	for i := range w.levels {
		_ = w.removeSpool(&w.levels[i])
	}
}
