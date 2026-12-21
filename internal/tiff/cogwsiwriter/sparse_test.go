package cogwsiwriter_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/tileorder"
	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

func sparseKind(x, y int) int {
	switch {
	case (x+y)%5 == 0:
		return 1 // shared A
	case (x*y)%7 == 3:
		return 2 // shared B
	case x == y || x == 6:
		return -1 // empty
	}
	return 0
}

// TestSharedAndEmptyTiles: in every tile order, a shared tile's bytes are
// stored once per level and its slots all point there, an empty slot's
// offset and byte count are 0, and own tiles hold their bytes. Tiles are
// written bottom row first, so they never arrive in the file's order.
func TestSharedAndEmptyTiles(t *testing.T) {
	const tw, th, gx, gy = 16, 16, 7, 5
	own := func(l, x, y int) []byte { return bytes.Repeat([]byte{byte(l*64 + y*gx + x + 1)}, 40+x+y) }
	sharedA := bytes.Repeat([]byte{0xAA}, 33)
	sharedB := bytes.Repeat([]byte{0xBB}, 21)

	for _, order := range []tileorder.OrderStrategy{tileorder.RowMajor, tileorder.ColumnMajor, tileorder.HilbertCurve, tileorder.Morton} {
		t.Run(order.Name(), func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.tiff")
			w, err := cogwsiwriter.Create(out, cogwsiwriter.Options{ToolsVersion: "test", DefaultOrder: order})
			if err != nil {
				t.Fatal(err)
			}
			defer w.Abort()
			for l := 0; l < 2; l++ {
				h, err := w.AddLevel(cogwsiwriter.LevelSpec{
					ImageWidth: tw * gx, ImageHeight: th * gy, TileWidth: tw, TileHeight: th,
					Compression: 1, Photometric: 2, SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8},
					IsL0: l == 0,
				})
				if err != nil {
					t.Fatal(err)
				}
				a, err := h.NewSharedTile(sharedA)
				if err != nil {
					t.Fatal(err)
				}
				b, err := h.NewSharedTile(sharedB)
				if err != nil {
					t.Fatal(err)
				}
				for y := gy - 1; y >= 0; y-- {
					for x := 0; x < gx; x++ {
						switch k := sparseKind(x, y); k {
						case 0:
							err = h.WriteTile(uint32(x), uint32(y), own(l, x, y))
						case -1:
							err = h.WriteEmptyTile(uint32(x), uint32(y))
						default:
							err = h.WriteSharedTile(uint32(x), uint32(y), []*cogwsiwriter.SharedTile{a, b}[k-1])
						}
						if err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			if err := w.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			tables, err := tiff.ReadTileTables(out)
			if err != nil {
				t.Fatal(err)
			}
			if len(tables) != 2 {
				t.Fatalf("%d tiled IFDs, want 2", len(tables))
			}
			file, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			for l, tb := range tables {
				sharedOff := map[int]uint64{}
				for y := 0; y < gy; y++ {
					for x := 0; x < gx; x++ {
						r := y*gx + x
						off, n := tb.Offsets[r], tb.Counts[r]
						k := sparseKind(x, y)
						if k == -1 {
							if off != 0 || n != 0 {
								t.Errorf("L%d empty (%d,%d): offset %d count %d, want 0 0", l, x, y, off, n)
							}
							continue
						}
						want := own(l, x, y)
						if k > 0 {
							want = [][]byte{sharedA, sharedB}[k-1]
							if o, ok := sharedOff[k]; ok && o != off {
								t.Errorf("L%d shared %d at (%d,%d): offset %d, another slot %d", l, k, x, y, off, o)
							}
							sharedOff[k] = off
						}
						if got := file[off : off+n]; !bytes.Equal(got, want) {
							t.Errorf("L%d (%d,%d) kind %d: wrong bytes at %d", l, x, y, k, off)
						}
					}
				}
			}
			for _, s := range [][]byte{sharedA, sharedB} {
				if n := bytes.Count(file, s); n != 2 {
					t.Errorf("shared tile %x stored %d times, want 2 (once per level)", s[0], n)
				}
			}
		})
	}
}

// TestSharedTileMisuse: a shared tile can't be empty or used by another
// level, and a slot can't be written twice whatever its kind.
func TestSharedTileMisuse(t *testing.T) {
	w, err := cogwsiwriter.Create(filepath.Join(t.TempDir(), "out.tiff"), cogwsiwriter.Options{ToolsVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	spec := cogwsiwriter.LevelSpec{ImageWidth: 32, ImageHeight: 16, TileWidth: 16, TileHeight: 16,
		Compression: 1, Photometric: 2, SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8}}
	h0, _ := w.AddLevel(spec)
	h1, _ := w.AddLevel(spec)
	if _, err := h0.NewSharedTile(nil); err == nil {
		t.Error("empty shared tile accepted")
	}
	st, _ := h0.NewSharedTile([]byte{1, 2, 3})
	if err := h1.WriteSharedTile(0, 0, st); err == nil {
		t.Error("shared tile of another level accepted")
	}
	if err := h0.WriteEmptyTile(0, 0); err != nil {
		t.Fatal(err)
	}
	if err := h0.WriteSharedTile(0, 0, st); err == nil {
		t.Error("slot written twice")
	}
	if err := h0.WriteTile(0, 0, []byte{9}); err == nil {
		t.Error("slot written twice")
	}
	if err := h0.WriteEmptyTile(2, 0); err == nil {
		t.Error("slot outside the grid accepted")
	}
}
