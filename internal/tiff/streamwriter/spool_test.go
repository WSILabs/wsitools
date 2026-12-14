package streamwriter

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

type tileWrite struct {
	level int
	idx   uint32
}

// writeInterleaved builds a 3-level pyramid (2x2, 2x1, 1x1 tiles) whose tile
// writes arrive in the given order, and returns the output bytes.
func writeInterleaved(t *testing.T, order []tileWrite, sparse bool) []byte {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "out.tiff")
	w, err := Create(out, Options{ToolsVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	var hs []*LevelHandle
	for _, dim := range [][2]uint32{{16, 16}, {16, 8}, {8, 8}} {
		h, err := w.AddLevel(LevelSpec{
			ImageWidth: dim[0], ImageHeight: dim[1], TileWidth: 8, TileHeight: 8,
			Compression: 1, Photometric: 2, SamplesPerPixel: 3,
			WSIImageType: "pyramid",
		})
		if err != nil {
			t.Fatal(err)
		}
		hs = append(hs, h)
	}
	for _, tw := range order {
		if sparse && tw.level == 0 && tw.idx == 3 {
			continue // L0 never completes: L1/L2 stay spooled until Close
		}
		body := bytes.Repeat([]byte{byte(tw.level*16 + int(tw.idx) + 1)}, 10+tw.level*3+int(tw.idx))
		if err := hs[tw.level].WriteTileAtIndex(tw.idx, body); err != nil {
			t.Fatal(err)
		}
	}
	for _, h := range hs {
		h.CloseInput()
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*.spool")); len(m) != 0 {
		t.Errorf("spool files left behind: %v", m)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestDeterministicLevelLayout (wsitools#3): the output bytes don't depend on
// the order in which different levels' tiles arrive. Each level's tiles land
// contiguously in level order, as a level-by-level producer writes them.
func TestDeterministicLevelLayout(t *testing.T) {
	sequential := []tileWrite{{0, 0}, {0, 1}, {0, 2}, {0, 3}, {1, 0}, {1, 1}, {2, 0}}
	orders := [][]tileWrite{
		{{2, 0}, {1, 0}, {0, 0}, {1, 1}, {0, 1}, {0, 2}, {0, 3}},
		{{0, 0}, {1, 0}, {0, 1}, {2, 0}, {0, 2}, {1, 1}, {0, 3}},
		{{1, 0}, {1, 1}, {2, 0}, {0, 0}, {0, 1}, {0, 2}, {0, 3}},
		{{0, 0}, {0, 1}, {2, 0}, {0, 2}, {0, 3}, {1, 0}, {1, 1}},
	}
	for _, sparse := range []bool{false, true} {
		want := writeInterleaved(t, sequential, sparse)
		for i, o := range orders {
			if got := writeInterleaved(t, o, sparse); !bytes.Equal(got, want) {
				t.Errorf("sparse=%v order %d: output differs from the level-by-level layout", sparse, i)
			}
		}
	}
}

// TestAbortRemovesLevelSpools: a spooled level's temp file goes away on Abort.
func TestAbortRemovesLevelSpools(t *testing.T) {
	dir := t.TempDir()
	w, err := Create(filepath.Join(dir, "out.tiff"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var hs []*LevelHandle
	for _, wd := range []uint32{16, 8} {
		h, err := w.AddLevel(LevelSpec{ImageWidth: wd, ImageHeight: 8, TileWidth: 8, TileHeight: 8,
			Compression: 1, Photometric: 2, SamplesPerPixel: 3})
		if err != nil {
			t.Fatal(err)
		}
		hs = append(hs, h)
	}
	if err := hs[1].WriteTileAtIndex(0, []byte("spooled")); err != nil {
		t.Fatal(err)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*.spool")); len(m) != 1 {
		t.Fatalf("want 1 spool file while L0 is incomplete, got %v", m)
	}
	_ = w.Abort()
	if m, _ := filepath.Glob(filepath.Join(dir, "*.spool")); len(m) != 0 {
		t.Errorf("spool files left after Abort: %v", m)
	}
}
