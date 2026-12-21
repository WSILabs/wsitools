package streamwriter

import (
	"fmt"
	"os"
	"sync"

	"github.com/wsilabs/wsireader/tileorder"
)

// reorderBuffer reorders out-of-order tile submissions from N concurrent
// workers into a single strict strategy-defined emission sequence consumed by
// the Sink goroutine.
//
// Up to capacity tiles wait in memory. Past that, a tile that isn't the head
// (nextIdx) goes to the level's spill file and is read back when its turn
// comes, so Submit never blocks. Blocking instead deadlocks whenever producer
// order and strategy order diverge by more than capacity: every producer emits
// row-major, so a hilbert/morton level wider than ~capacity tiles fills the
// buffer with tiles whose turn needs a later row that the blocked producer
// never reaches (wsitools#84). Row-major producers stay within capacity and
// never spill.
//
// Not exported; constructed and owned by LevelHandle.
type reorderBuffer struct {
	strategy tileorder.OrderStrategy
	tilesX   uint32
	tilesY   uint32
	total    uint32

	mu      sync.Mutex
	cond    *sync.Cond
	pending map[uint32][]byte
	// kinds is each tile's slot kind by emission index (sparse.go): 0 for
	// its own bytes, else empty or a shared tile. Written by Submit after
	// the duplicate check, read through kindAt once the tile is emitted.
	kinds    []int32
	nextIdx  uint32
	emitted  uint32
	capacity uint32
	closed   bool  // CloseInput called → no more Submits expected
	err      error // sticky abort error

	// Spill file for tiles past capacity; created on first use.
	spillDir, spillPattern string
	spill                  *os.File
	spillOff               int64
	spilled                map[uint32]spillRec
	released               bool // spill deleted; no more spilling
}

type spillRec struct {
	off int64
	n   int
}

// newReorderBuffer builds a buffer; spill files go in spillDir, named by
// os.CreateTemp's spillPattern.
func newReorderBuffer(s tileorder.OrderStrategy, tilesX, tilesY, capacity uint32, spillDir, spillPattern string) *reorderBuffer {
	if capacity == 0 {
		capacity = 1
	}
	b := &reorderBuffer{
		strategy:     s,
		tilesX:       tilesX,
		tilesY:       tilesY,
		total:        tilesX * tilesY,
		pending:      make(map[uint32][]byte, capacity),
		kinds:        make([]int32, tilesX*tilesY),
		capacity:     capacity,
		spillDir:     spillDir,
		spillPattern: spillPattern,
		spilled:      map[uint32]spillRec{},
	}
	b.cond = sync.NewCond(&b.mu)
	return b
}

// Submit adds a tile to the buffer: in memory while there's room (the head
// tile always), else in the spill file. It never blocks.
func (b *reorderBuffer) Submit(x, y uint32, compressed []byte) error {
	return b.submitKind(x, y, compressed, slotOwn)
}

// submitKind is Submit for a tile of the given slot kind (sparse.go); a
// shared or empty tile carries no bytes.
func (b *reorderBuffer) submitKind(x, y uint32, compressed []byte, kind int32) error {
	idx := b.strategy.Index(x, y, b.tilesX, b.tilesY)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err != nil {
		return b.err
	}
	_, inMem := b.pending[idx]
	_, onDisk := b.spilled[idx]
	if idx < b.nextIdx || inMem || onDisk {
		return fmt.Errorf("streamwriter: tile (%d,%d) submitted twice", x, y)
	}
	b.kinds[idx] = kind
	if uint32(len(b.pending)) < b.capacity || idx == b.nextIdx {
		b.pending[idx] = compressed
		b.cond.Broadcast()
		return nil
	}
	if err := b.spillLocked(idx, compressed); err != nil {
		b.err = err
		b.cond.Broadcast()
		return err
	}
	return nil
}

func (b *reorderBuffer) spillLocked(idx uint32, p []byte) error {
	if b.released {
		return fmt.Errorf("streamwriter: tile submitted after the level was drained or aborted")
	}
	if b.spill == nil {
		f, err := os.CreateTemp(b.spillDir, b.spillPattern)
		if err != nil {
			return fmt.Errorf("streamwriter: create reorder spill: %w", err)
		}
		b.spill = f
	}
	if _, err := b.spill.WriteAt(p, b.spillOff); err != nil {
		return fmt.Errorf("streamwriter: write reorder spill: %w", err)
	}
	b.spilled[idx] = spillRec{off: b.spillOff, n: len(p)}
	b.spillOff += int64(len(p))
	return nil
}

// CloseInput signals that no further Submits will arrive. Workers
// SHOULD call this exactly once via the Sink-side adapter after the
// worker output channel drains. NextReady will continue returning
// pending tiles in order until all `total` are emitted.
func (b *reorderBuffer) CloseInput() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	b.cond.Broadcast()
}

// NextReady returns the next-in-strategy-order tile, blocking until it
// arrives. Returns (_, _, false, nil) when all tiles have been emitted.
// Returns (_, _, false, err) on Abort.
//
// After CloseInput, NextReady emits the contiguous-in-order tiles that are
// already buffered, then terminates with ok=false even if not all `total`
// tiles arrived (a partial/aborted producer). Without this, a gap at the head
// index after close would block the drain forever — leaking the Sink-side
// drain goroutine on an upstream error.
func (b *reorderBuffer) NextReady() (idx uint32, compressed []byte, ok bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		if b.err != nil {
			b.releaseLocked()
			return 0, nil, false, b.err
		}
		if b.emitted == b.total {
			b.releaseLocked()
			return 0, nil, false, nil
		}
		if bytes, present := b.pending[b.nextIdx]; present {
			delete(b.pending, b.nextIdx)
			return b.emitLocked(bytes)
		}
		if rec, present := b.spilled[b.nextIdx]; present {
			bytes := make([]byte, rec.n)
			if _, err := b.spill.ReadAt(bytes, rec.off); err != nil {
				b.err = fmt.Errorf("streamwriter: read reorder spill: %w", err)
				b.cond.Broadcast()
				continue
			}
			delete(b.spilled, b.nextIdx)
			return b.emitLocked(bytes)
		}
		if b.closed {
			// No more Submits will arrive and the head index is missing:
			// the producer ended early (error). Drain stops here.
			b.releaseLocked()
			return 0, nil, false, nil
		}
		b.cond.Wait()
	}
}

// kindAt is the slot kind of the tile at emission index idx.
func (b *reorderBuffer) kindAt(idx uint32) int32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.kinds[idx]
}

func (b *reorderBuffer) emitLocked(bytes []byte) (uint32, []byte, bool, error) {
	idx := b.nextIdx
	b.nextIdx++
	b.emitted++
	b.cond.Broadcast()
	return idx, bytes, true, nil
}

// Abort flips a sticky error bit; pending Submits and NextReady return
// it immediately. Safe to call multiple times (first wins).
func (b *reorderBuffer) Abort(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err == nil {
		b.err = err
	}
	b.cond.Broadcast()
}

// release deletes the spill file (writer Abort / failed Close).
func (b *reorderBuffer) release() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.releaseLocked()
}

func (b *reorderBuffer) releaseLocked() {
	b.released = true
	if b.spill == nil {
		return
	}
	name := b.spill.Name()
	_ = b.spill.Close()
	_ = os.Remove(name)
	b.spill = nil
	b.spilled = map[uint32]spillRec{}
}
