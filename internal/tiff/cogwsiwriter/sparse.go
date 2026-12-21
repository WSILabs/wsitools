package cogwsiwriter

import "fmt"

// Background tiles (wsitools#144 scaffolding), as in streamwriter: a slot
// holds its own bytes (WriteTile), the bytes of a tile shared by many slots
// (WriteSharedTile: stored once, every slot pointing at the same offset), or
// nothing (WriteEmptyTile: TileOffsets and TileByteCounts 0).
//
// A shared tile's bytes go into the level spool once, at NewSharedTile; its
// slots all name that spool entry, and the layout places the entry once, at
// the first slot in the file's tile order.

// emptySlot marks a slot written with WriteEmptyTile.
const emptySlot = noSlot - 1

// SharedTile is tile bytes stored once in a level and referenced by every
// slot written with WriteSharedTile.
type SharedTile struct {
	h     *LevelHandle
	entry uint32 // spool entry
}

// NewSharedTile stores compressed in the level's spool as a tile shared by
// its slots.
func (h *LevelHandle) NewSharedTile(compressed []byte) (*SharedTile, error) {
	if len(compressed) == 0 {
		return nil, fmt.Errorf("level %d: a shared tile needs bytes (use WriteEmptyTile for none)", h.idx)
	}
	st := &SharedTile{h: h, entry: uint32(len(h.spool.Entries()))}
	if err := h.spool.Append(compressed); err != nil {
		return nil, err
	}
	h.hasShared = true
	return st, nil
}

// WriteSharedTile fills tile (tx, ty) with st's bytes, stored once per level.
func (h *LevelHandle) WriteSharedTile(tx, ty uint32, st *SharedTile) error {
	if st == nil || st.h != h {
		return fmt.Errorf("level %d: shared tile belongs to another level", h.idx)
	}
	return h.setSlot(tx, ty, st.entry)
}

// WriteEmptyTile leaves tile (tx, ty) without data: its TileOffsets and
// TileByteCounts entries are 0.
func (h *LevelHandle) WriteEmptyTile(tx, ty uint32) error {
	return h.setSlot(tx, ty, emptySlot)
}

func (h *LevelHandle) setSlot(tx, ty, v uint32) error {
	if tx >= h.gridX || ty >= h.gridY {
		return fmt.Errorf("level %d: tile (%d,%d) outside the %dx%d grid", h.idx, tx, ty, h.gridX, h.gridY)
	}
	r := ty*h.gridX + tx
	if h.slot[r] != noSlot {
		return fmt.Errorf("level %d: tile (%d,%d) written twice", h.idx, tx, ty)
	}
	h.slot[r] = v
	return nil
}

// slotEntries is the level's spool entry per raster slot (emptySlot for an
// empty tile) when it has shared or empty tiles, so the layout places each
// entry once; nil otherwise (every slot its own entry).
func (h *LevelHandle) slotEntries() []uint32 {
	if !h.hasShared && !h.hasEmpty() {
		return nil
	}
	return h.slot
}

func (h *LevelHandle) hasEmpty() bool {
	for _, s := range h.slot {
		if s == emptySlot {
			return true
		}
	}
	return false
}
