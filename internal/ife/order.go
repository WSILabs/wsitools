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
// row-major within a level, whatever order WriteTile is called in. The retile
// engine's encoder pool finishes tiles out of order and interleaves levels, so
// writing each tile as it arrived gave identical runs the same pixels but
// different bytes.
//
// The "frontier" is the first level whose tiles are not all in the file yet. Its
// tiles are written as soon as every tile before them (row-major) is in; one
// that arrives early waits in memory. A tile for a later level goes to that
// level's spool file and is copied into place, in order, when the level becomes
// the frontier. Finalize writes whatever is still waiting (a sparse level, or a
// level that never filled) in row-major order. A producer that writes one level
// after another in row-major order never spools or buffers.

// heldTile is a tile that arrived before its turn: in memory, or in the level's
// spool at off.
type heldTile struct {
	mem  []byte
	off  uint64
	size uint32
}

// levelOrder is a level's layout state.
type levelOrder struct {
	next      int // row-major index of the next tile to write to the file
	held      map[int]heldTile
	spool     *os.File
	spoolPath string
	spoolOff  uint64
}

func (g *levelGrid) total() int { return int(g.xTiles) * int(g.yTiles) }

// placeTile records the tile at row-major index idx of apiLevel: in the file if
// it's next, else held until its turn.
func (w *Writer) placeTile(apiLevel, idx int, blob []byte) error {
	g := &w.levels[apiLevel]
	if _, dup := g.held[idx]; dup || apiLevel < w.frontier || (apiLevel == w.frontier && idx < g.next) {
		return fmt.Errorf("ife: tile %d,%d,%d written twice", apiLevel, idx%int(g.xTiles), idx/int(g.xTiles))
	}
	if apiLevel == w.frontier {
		g.held[idx] = heldTile{mem: blob, size: uint32(len(blob))}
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
	blob := h.mem
	if blob == nil && h.size > 0 {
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
	g.tiles[[2]int{idx % int(g.xTiles), idx / int(g.xTiles)}] = tileRec{offset: uint64(w.pos), size: h.size}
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
