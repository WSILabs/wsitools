package streamwriter

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Deterministic tile layout (wsitools#3).
//
// Pyramid tile data is laid out level by level, in AddLevel order: all of one
// level's tiles (in its tile-emission order) before any of the next level's.
// Producers that encode several levels at once (the retile engine behind
// convert --factor, downsample and crop) used to interleave levels in whatever
// order the drain goroutines won appendMu, so identical runs gave files with the
// same pixels but different bytes.
//
// The "frontier" is the first tiled level that is not yet finalized. Its tiles
// go straight to the output file. A tile for a later level is appended to that
// level's spool file instead, and the spool is copied into the output when the
// level becomes the frontier. A level is finalized when all its tiles are
// written, or when its IFD is built at Close (a level that never fills). A
// producer that writes one level after another never spools, so its layout is
// unchanged.

// spoolState is the per-tiled-level layout state; guarded by Writer.appendMu.
type spoolState struct {
	written   uint32   // tiles recorded so far (direct or spooled)
	finalized bool     // all tile data is in the output file
	spool     *os.File // nil until the level first spools a tile
	spoolPath string
	spoolOff  uint64
	spooled   []uint32 // tile indices whose offsets are relative to the spool
	// aliases are shared-tile slots: {slot, slot storing the bytes}, whose
	// offsets resolveShared copies once the level is in the file.
	aliases [][2]uint32
}

func (e *imageEntry) totalTiles() uint32 { return e.tilesX * e.tilesY }

// registerTiledLocked appends a new level to the layout order.
func (w *Writer) registerTiledLocked(e *imageEntry) error {
	w.tiled = append(w.tiled, e)
	return w.advanceLocked()
}

// appendTile records one tile of h's level at raster index idx, of the given
// slot kind (sparse.go): its own bytes directly in the output file when the
// level is the frontier (or already finalized), else in the level's spool.
func (w *Writer) appendTile(h *LevelHandle, idx uint32, kind int32, p []byte) error {
	w.appendMu.Lock()
	defer w.appendMu.Unlock()
	if kind != slotOwn {
		return w.appendKindLocked(h, idx, kind)
	}
	return w.appendOwnLocked(h.entry, idx, p)
}

// appendOwnLocked records tile bytes p at raster index idx of e.
func (w *Writer) appendOwnLocked(e *imageEntry, idx uint32, p []byte) error {
	e.tileCounts[idx] = uint64(len(p))
	e.written++
	if e.finalized || w.isFrontierLocked(e) {
		off, err := w.writeLocked(p)
		if err != nil {
			return err
		}
		e.tileOffsets[idx] = off
		return w.advanceLocked()
	}
	if e.spool == nil {
		f, err := os.CreateTemp(filepath.Dir(w.tmpPath), filepath.Base(w.path)+".*.spool")
		if err != nil {
			return fmt.Errorf("streamwriter: create level spool: %w", err)
		}
		e.spool, e.spoolPath = f, f.Name()
	}
	if _, err := e.spool.Write(p); err != nil {
		return fmt.Errorf("streamwriter: write level spool: %w", err)
	}
	e.tileOffsets[idx] = e.spoolOff
	e.spoolOff += uint64(len(p))
	e.spooled = append(e.spooled, idx)
	return nil
}

// finalizeLevel forces e's tile data into the output file (called once its
// tiles are drained, just before its IFD is built at Close).
func (w *Writer) finalizeLevel(e *imageEntry) error {
	w.appendMu.Lock()
	defer w.appendMu.Unlock()
	if e.finalized {
		return nil
	}
	if err := w.flushSpoolLocked(e); err != nil {
		return err
	}
	e.finalized = true
	return w.advanceLocked()
}

func (w *Writer) isFrontierLocked(e *imageEntry) bool {
	return w.frontier < len(w.tiled) && w.tiled[w.frontier] == e
}

// advanceLocked moves the frontier past every finalized or complete level,
// flushing each new frontier's spool so its later tiles follow on directly.
func (w *Writer) advanceLocked() error {
	for w.frontier < len(w.tiled) {
		e := w.tiled[w.frontier]
		if !e.finalized {
			if err := w.flushSpoolLocked(e); err != nil {
				return err
			}
			if e.written < e.totalTiles() {
				return nil
			}
			e.finalized = true
		}
		w.frontier++
	}
	return nil
}

// flushSpoolLocked copies e's spooled tiles to the end of the output file and
// rebases their offsets.
func (w *Writer) flushSpoolLocked(e *imageEntry) error {
	if e.spool == nil {
		return nil
	}
	base := uint64(w.off)
	if _, err := e.spool.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("streamwriter: rewind level spool: %w", err)
	}
	n, err := io.Copy(w.f, e.spool)
	if err != nil {
		return fmt.Errorf("streamwriter: copy level spool: %w", err)
	}
	w.off += n
	for _, idx := range e.spooled {
		e.tileOffsets[idx] += base
	}
	e.spooled = nil
	return w.removeSpool(e)
}

func (w *Writer) removeSpool(e *imageEntry) error {
	if e.spool == nil {
		return nil
	}
	err := e.spool.Close()
	if rerr := os.Remove(e.spoolPath); err == nil {
		err = rerr
	}
	e.spool, e.spoolPath = nil, ""
	return err
}

// removeSpools deletes every level spool and reorder spill (Abort, failed
// Close).
func (w *Writer) removeSpools() {
	w.appendMu.Lock()
	defer w.appendMu.Unlock()
	for _, e := range w.tiled {
		_ = w.removeSpool(e)
	}
	for _, h := range w.handles {
		h.buf.release()
	}
}
