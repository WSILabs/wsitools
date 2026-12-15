package cogwsiwriter_test

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/tileorder"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

type tilePos struct{ x, y uint32 }

// writeArrival writes a 7x5-tile level (56x40 px, 8 px tiles) laid out in
// order, with tiles arriving in the given sequence, and returns the file.
func writeArrival(t *testing.T, order tileorder.OrderStrategy, arrival []tilePos) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out.tiff")
	w, err := cogwsiwriter.Create(out, cogwsiwriter.Options{ToolsVersion: "test", DefaultOrder: order})
	if err != nil {
		t.Fatal(err)
	}
	h, err := w.AddLevel(cogwsiwriter.LevelSpec{
		ImageWidth: 56, ImageHeight: 40, TileWidth: 8, TileHeight: 8,
		Compression: 1, Photometric: 2, SamplesPerPixel: 3,
		BitsPerSample: []uint16{8, 8, 8}, IsL0: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range arrival {
		// Distinct size and content per tile, so a misplaced tile shows.
		blob := bytes.Repeat([]byte{byte(p.y*7 + p.x)}, 100+int(p.y*7+p.x))
		if err := h.WriteTile(p.x, p.y, blob); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sequence(order tileorder.OrderStrategy) []tilePos {
	var ps []tilePos
	for i := uint32(0); i < 35; i++ {
		x, y := order.IndexToXY(i, 7, 5)
		ps = append(ps, tilePos{x, y})
	}
	return ps
}

// TestWriterAcceptsAnyArrivalOrder (wsitools#86): the file is the same bytes
// whatever order the tiles arrive in, and its ghost area names the layout
// order in BLOCK_ORDER (spec v0.2 §4.1).
func TestWriterAcceptsAnyArrivalOrder(t *testing.T) {
	want := map[string]string{"row-major": "ROW_MAJOR", "column-major": "COLUMN_MAJOR", "hilbert": "HILBERT", "morton": "MORTON"}
	for _, name := range tileorder.Known() {
		order, _ := tileorder.ByName(name)
		t.Run(name, func(t *testing.T) {
			ref := writeArrival(t, order, sequence(tileorder.RowMajor))
			shuffled := sequence(tileorder.RowMajor)
			rand.New(rand.NewSource(1)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
			for label, arrival := range map[string][]tilePos{
				"own order": sequence(order), "hilbert": sequence(tileorder.HilbertCurve), "shuffled": shuffled,
			} {
				if got := writeArrival(t, order, arrival); !bytes.Equal(got, ref) {
					t.Errorf("arrival %s: file differs from row-major arrival", label)
				}
			}
			g, err := cogwsiwriter.ParseGhost(ref[8:])
			if err != nil {
				t.Fatal(err)
			}
			if g.BlockOrder != want[name] || g.Version != cogwsiwriter.COGWSIVersion {
				t.Errorf("ghost BLOCK_ORDER=%q COG_WSI_VERSION=%q, want %q and %q", g.BlockOrder, g.Version, want[name], cogwsiwriter.COGWSIVersion)
			}
		})
	}
}

// TestWriterMissingTile: Close refuses a level with a tile never written.
func TestWriterMissingTile(t *testing.T) {
	w, err := cogwsiwriter.Create(filepath.Join(t.TempDir(), "out.tiff"), cogwsiwriter.Options{})
	if err != nil {
		t.Fatal(err)
	}
	h, _ := w.AddLevel(cogwsiwriter.LevelSpec{
		ImageWidth: 16, ImageHeight: 8, TileWidth: 8, TileHeight: 8,
		Compression: 1, Photometric: 2, SamplesPerPixel: 3,
		BitsPerSample: []uint16{8, 8, 8}, IsL0: true,
	})
	if err := h.WriteTile(1, 0, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err == nil {
		t.Fatal("Close with tile (0,0) missing: want error")
	}
}
