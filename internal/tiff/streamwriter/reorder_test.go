package streamwriter

import (
	"bytes"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/wsilabs/wsitools/internal/tiff/tileorder"
)

// errSentinel is a test-only sentinel error used to test Abort propagation.
type errSentinel struct{ msg string }

func (e *errSentinel) Error() string { return e.msg }

func tileBytes(x, y uint32) []byte {
	return []byte{byte(x), byte(y), 0xAA}
}

func TestReorderBufferDrainsInStrategyOrder(t *testing.T) {
	const W, H = uint32(3), uint32(3)
	buf := newReorderBuffer(tileorder.RowMajor, W, H, 16, t.TempDir(), "test.*.spill")

	// Submit in reverse row-major order.
	for y := int32(H - 1); y >= 0; y-- {
		for x := int32(W - 1); x >= 0; x-- {
			if err := buf.Submit(uint32(x), uint32(y), tileBytes(uint32(x), uint32(y))); err != nil {
				t.Fatalf("Submit(%d,%d): %v", x, y, err)
			}
		}
	}
	buf.CloseInput()

	// Drain: expect row-major order.
	var got []struct{ idx uint32 }
	for {
		idx, b, ok, err := buf.NextReady()
		if err != nil {
			t.Fatalf("NextReady: %v", err)
		}
		if !ok {
			break
		}
		// Verify the bytes match what was submitted at the idx's (x,y).
		x, y := tileorder.RowMajor.IndexToXY(idx, W, H)
		want := tileBytes(x, y)
		if !bytes.Equal(b, want) {
			t.Errorf("idx=%d: got %v, want %v", idx, b, want)
		}
		got = append(got, struct{ idx uint32 }{idx})
	}
	if len(got) != int(W*H) {
		t.Fatalf("drained %d tiles, want %d", len(got), W*H)
	}
	for i, g := range got {
		if g.idx != uint32(i) {
			t.Errorf("drain[%d]: idx=%d, want %d", i, g.idx, i)
		}
	}
}

func TestReorderBufferConcurrentSubmit(t *testing.T) {
	const W, H = uint32(8), uint32(8)
	buf := newReorderBuffer(tileorder.RowMajor, W, H, W*H, t.TempDir(), "test.*.spill")

	var wg sync.WaitGroup
	for y := uint32(0); y < H; y++ {
		for x := uint32(0); x < W; x++ {
			wg.Add(1)
			go func(x, y uint32) {
				defer wg.Done()
				if err := buf.Submit(x, y, tileBytes(x, y)); err != nil {
					t.Errorf("Submit(%d,%d): %v", x, y, err)
				}
			}(x, y)
		}
	}
	wg.Wait()
	buf.CloseInput()

	for i := uint32(0); i < W*H; i++ {
		idx, b, ok, err := buf.NextReady()
		if err != nil {
			t.Fatalf("NextReady #%d: %v", i, err)
		}
		if !ok {
			t.Fatalf("NextReady #%d: ok=false too early", i)
		}
		if idx != i {
			t.Errorf("drain #%d: idx=%d", i, idx)
		}
		x, y := tileorder.RowMajor.IndexToXY(idx, W, H)
		if !bytes.Equal(b, tileBytes(x, y)) {
			t.Errorf("drain #%d: bytes mismatch at (%d,%d)", i, x, y)
		}
	}
	_, _, ok, err := buf.NextReady()
	if err != nil {
		t.Errorf("trailing NextReady: %v", err)
	}
	if ok {
		t.Errorf("trailing NextReady: ok=true, want false (drained)")
	}
}

// TestReorderBufferSpillsPastCapacity: past capacity, non-head tiles go to the
// spill file instead of blocking Submit (blocking deadlocked hilbert/morton
// levels, wsitools#84); they drain in strategy order and the spill is removed.
func TestReorderBufferSpillsPastCapacity(t *testing.T) {
	const W, H = uint32(8), uint32(8)
	dir := t.TempDir()
	buf := newReorderBuffer(tileorder.HilbertCurve, W, H, 4, dir, "test.*.spill")
	// Row-major submission into a Hilbert level: the producer order that
	// deadlocked. Done on this goroutine, before any drain: Submit must not block.
	for y := uint32(0); y < H; y++ {
		for x := uint32(0); x < W; x++ {
			if err := buf.Submit(x, y, tileBytes(x, y)); err != nil {
				t.Fatalf("Submit(%d,%d): %v", x, y, err)
			}
		}
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("spill files = %d, want 1", len(ents))
	}
	buf.CloseInput()
	for want := uint32(0); want < W*H; want++ {
		idx, b, ok, err := buf.NextReady()
		if err != nil || !ok {
			t.Fatalf("NextReady #%d: ok=%v err=%v", want, ok, err)
		}
		x, y := tileorder.HilbertCurve.IndexToXY(idx, W, H)
		if idx != want || !bytes.Equal(b, tileBytes(x, y)) {
			t.Fatalf("NextReady #%d: idx %d, bytes %v", want, idx, b)
		}
	}
	if _, _, ok, err := buf.NextReady(); ok || err != nil {
		t.Fatalf("trailing NextReady: ok=%v err=%v", ok, err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("spill not removed after drain: %d files", len(ents))
	}
}

// TestReorderBufferAbortReturnsError verifies that after Abort, Submit and
// NextReady return the abort error, and release removes the spill.
func TestReorderBufferAbortReturnsError(t *testing.T) {
	const W, H = uint32(3), uint32(1)
	dir := t.TempDir()
	buf := newReorderBuffer(tileorder.RowMajor, W, H, 1, dir, "test.*.spill")
	sentinel := &errSentinel{"injected abort"}
	for _, x := range []uint32{1, 2} { // 2 spills
		if err := buf.Submit(x, 0, tileBytes(x, 0)); err != nil {
			t.Fatalf("Submit(%d,0): %v", x, err)
		}
	}
	buf.Abort(sentinel)
	if err := buf.Submit(0, 0, tileBytes(0, 0)); !errors.Is(err, sentinel) {
		t.Errorf("Submit after Abort: got %v, want sentinel", err)
	}
	if _, _, _, err := buf.NextReady(); !errors.Is(err, sentinel) {
		t.Errorf("NextReady after Abort: got %v, want sentinel", err)
	}
	buf.release()
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("spill not removed: %d files", len(ents))
	}
}

func TestReorderBufferDuplicateSubmit(t *testing.T) {
	buf := newReorderBuffer(tileorder.RowMajor, 3, 1, 1, t.TempDir(), "test.*.spill")
	defer buf.release()
	for _, x := range []uint32{0, 1, 2} { // 0 in memory (head), 1 in memory, 2 spilled
		if err := buf.Submit(x, 0, tileBytes(x, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, ok, err := buf.NextReady(); !ok || err != nil {
		t.Fatalf("NextReady: ok=%v err=%v", ok, err)
	}
	for _, x := range []uint32{0, 1, 2} { // emitted, pending, spilled
		if err := buf.Submit(x, 0, tileBytes(x, 0)); err == nil {
			t.Errorf("resubmitting tile %d: no error", x)
		}
	}
}
