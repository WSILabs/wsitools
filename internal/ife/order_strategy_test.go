package ife

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsitools/internal/tiff/tileorder"
)

// strategyGrids is a pyramid with non-power-of-two grids (the case hilbert and
// morton have to compact).
var strategyGrids = [][2]int{{7, 5}, {4, 3}, {2, 2}, {1, 1}}

func strategyBlob(level, col, row int) []byte {
	return bytes.Repeat([]byte{byte(level*64 + row*8 + col)}, 5+level*3+col*2+row)
}

// writeStrategy writes strategyGrids with the given tile order and held-tile
// cap, tiles arriving in arrival order; returns the file bytes and the writer
// (for its recorded TILE_OFFSETS).
func writeStrategy(t *testing.T, order tileorder.OrderStrategy, heldCap int, arrival []tileKey) ([]byte, *Writer) {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "out.iris")
	w, err := Create(out, Options{Encoding: encJPEG, XExtent: 7 * 256, YExtent: 5 * 256, Order: order, HeldCap: heldCap})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range strategyGrids {
		w.AddLevel(uint32(g[0]), uint32(g[1]))
	}
	for _, k := range arrival {
		if err := w.WriteTile(k.level, k.col, k.row, strategyBlob(k.level, k.col, k.row)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*.spool")); len(m) != 0 {
		t.Errorf("spools left behind: %v", m)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b, w
}

// rowMajorArrival is what the retile engine approximates: every level
// row-major, interleaved level by level per row band.
func rowMajorArrival() []tileKey {
	var ks []tileKey
	for l, g := range strategyGrids {
		for r := 0; r < g[1]; r++ {
			for c := 0; c < g[0]; c++ {
				ks = append(ks, tileKey{l, c, r})
			}
		}
	}
	return ks
}

// TestWriterTileOrderStrategies (wsitools#85): with hilbert/morton the file is
// the same bytes whatever the arrival order and held-tile cap; each level's tile
// data sits in strategy order; TILE_OFFSETS maps every grid position to its own
// tile's bytes.
func TestWriterTileOrderStrategies(t *testing.T) {
	for _, order := range []tileorder.OrderStrategy{tileorder.RowMajor, tileorder.HilbertCurve, tileorder.Morton} {
		t.Run(order.Name(), func(t *testing.T) {
			want, w := writeStrategy(t, order, 0, rowMajorArrival())
			for li, g := range w.levels {
				prev := uint64(0)
				for i := 0; i < g.total(); i++ {
					c, r := order.IndexToXY(uint32(i), g.xTiles, g.yTiles)
					rec := g.tiles[[2]int{int(c), int(r)}]
					if !bytes.Equal(want[rec.offset:rec.offset+uint64(rec.size)], strategyBlob(li, int(c), int(r))) {
						t.Fatalf("level %d tile (%d,%d): TILE_OFFSETS points at another tile's bytes", li, c, r)
					}
					if i > 0 && rec.offset <= prev {
						t.Fatalf("level %d: tile data not in %s order at index %d", li, order.Name(), i)
					}
					prev = rec.offset
				}
			}
			rng := rand.New(rand.NewSource(2))
			for i := 0; i < 10; i++ {
				arrival := rowMajorArrival()
				heldCap := 0
				if i%2 == 1 {
					heldCap = 2 // force the frontier's early tiles to spill
				} else {
					rng.Shuffle(len(arrival), func(a, b int) { arrival[a], arrival[b] = arrival[b], arrival[a] })
				}
				if got, _ := writeStrategy(t, order, heldCap, arrival); !bytes.Equal(got, want) {
					t.Fatalf("run %d (cap %d): file differs", i, heldCap)
				}
			}
		})
	}
}

// TestWriterHeldCap: a hilbert level fed row-major never holds more than
// HeldCap early tiles in memory.
func TestWriterHeldCap(t *testing.T) {
	w, err := Create(filepath.Join(t.TempDir(), "out.iris"), Options{Encoding: encJPEG, Order: tileorder.HilbertCurve, HeldCap: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	w.AddLevel(16, 16)
	for r := 0; r < 16; r++ {
		for c := 0; c < 16; c++ {
			if err := w.WriteTile(0, c, r, strategyBlob(0, c, r)); err != nil {
				t.Fatal(err)
			}
			if w.memHeld > 3 {
				t.Fatalf("after (%d,%d): %d tiles held in memory, cap 3", c, r, w.memHeld)
			}
		}
	}
	if w.frontier != 1 {
		t.Errorf("level not complete after all tiles: frontier %d", w.frontier)
	}
}
