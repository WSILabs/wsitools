package streamwriter

import "fmt"

// Background tiles (wsitools#144 scaffolding).
//
// A level's tile slot holds either its own bytes (WriteTile), the bytes of a
// tile shared by many slots (WriteSharedTile: a blank background tile stored
// once, every slot that uses it pointing at the same offset), or nothing
// (WriteEmptyTile: TileOffsets and TileByteCounts 0, a "sparse" tile that
// TIFF readers such as libtiff and GDAL fill with a background color).
//
// Both kinds travel through the same reorder buffer and Sink drain as
// ordinary tiles, so callers that drain with NextReady/WriteTileAtIndex need
// no change: the buffer carries a nil payload for them, and writeTileAtIndex
// looks the slot's kind up by its raster index.

// SharedTile is tile bytes stored once in a level and referenced by every
// slot written with WriteSharedTile. Create it with LevelHandle.NewSharedTile.
type SharedTile struct {
	h     *LevelHandle
	id    int32
	bytes []byte
	// first is the raster index of the slot that stores the bytes, -1 until
	// the first slot using the tile is appended (guarded by Writer.appendMu).
	first int64
}

// slot kinds, kept per raster index in LevelHandle.kind.
const (
	slotOwn   int32 = 0  // the tile's own bytes
	slotEmpty int32 = -1 // no data: offset and byte count 0
	// > 0: SharedTile id
)

// NewSharedTile registers bytes as a tile shared by this level's slots. The
// bytes are written once, at the first slot that uses them in the file's
// tile order; later slots point at the same offset and byte count. The
// bytes must not be modified afterward.
func (h *LevelHandle) NewSharedTile(compressed []byte) (*SharedTile, error) {
	if len(compressed) == 0 {
		return nil, fmt.Errorf("streamwriter: a shared tile needs bytes (use WriteEmptyTile for none)")
	}
	h.sharedMu.Lock()
	defer h.sharedMu.Unlock()
	st := &SharedTile{h: h, id: int32(len(h.shared) + 1), bytes: compressed, first: -1}
	h.shared = append(h.shared, st)
	return st, nil
}

// WriteSharedTile fills tile (x, y) with st's bytes, stored once per level.
// Safe for concurrent use, like WriteTile.
func (h *LevelHandle) WriteSharedTile(x, y uint32, st *SharedTile) error {
	if st == nil || st.h != h {
		return fmt.Errorf("streamwriter: shared tile belongs to another level")
	}
	return h.submitKind(x, y, st.id)
}

// WriteEmptyTile leaves tile (x, y) without data: its TileOffsets and
// TileByteCounts entries are 0. Safe for concurrent use, like WriteTile.
func (h *LevelHandle) WriteEmptyTile(x, y uint32) error {
	return h.submitKind(x, y, slotEmpty)
}

func (h *LevelHandle) submitKind(x, y uint32, kind int32) error {
	if x >= h.entry.tilesX || y >= h.entry.tilesY {
		return fmt.Errorf("streamwriter: tile (%d,%d) out of grid (%d,%d)",
			x, y, h.entry.tilesX, h.entry.tilesY)
	}
	return h.buf.submitKind(x, y, nil, kind)
}

// appendKindLocked records slot r of a shared or empty tile; called under
// w.appendMu from appendTile.
func (w *Writer) appendKindLocked(h *LevelHandle, r uint32, kind int32) error {
	e := h.entry
	if kind == slotEmpty {
		e.tileOffsets[r], e.tileCounts[r] = 0, 0
		e.written++
		return w.advanceLocked()
	}
	h.sharedMu.Lock()
	st := h.shared[kind-1]
	h.sharedMu.Unlock()
	if st.first >= 0 {
		// Point at the stored copy once its offset is final (resolveShared).
		e.tileCounts[r] = uint64(len(st.bytes))
		e.aliases = append(e.aliases, [2]uint32{r, uint32(st.first)})
		e.written++
		return w.advanceLocked()
	}
	st.first = int64(r)
	return w.appendOwnLocked(e, r, st.bytes)
}

// resolveShared copies each shared slot's offset from the slot that stores
// the bytes; run once the level's tile data is in the output file, so
// spooled offsets are rebased.
func (e *imageEntry) resolveShared() {
	for _, a := range e.aliases {
		e.tileOffsets[a[0]] = e.tileOffsets[a[1]]
	}
	e.aliases = nil
}
