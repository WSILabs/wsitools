package cogwsiwriter_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

// TestEmptyTileNoData: EmptyTileNoData is written as GDAL_NODATA on every
// pyramid IFD of a file that holds an empty tile, and on none of a file that
// holds none.
func TestEmptyTileNoData(t *testing.T) {
	// A classic-TIFF IFD entry for tag 42113 (0xA481), type ASCII, count 4
	// ("255\0", inline).
	entry := []byte{0x81, 0xA4, 0x02, 0x00, 0x04, 0x00, 0x00, 0x00, '2', '5', '5', 0}
	for _, c := range []struct {
		name  string
		empty bool
		want  int
	}{
		{"with an empty tile", true, 2},
		{"without", false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.tiff")
			w, err := cogwsiwriter.Create(out, cogwsiwriter.Options{ToolsVersion: "test", EmptyTileNoData: "255"})
			if err != nil {
				t.Fatal(err)
			}
			defer w.Abort()
			for l := 0; l < 2; l++ {
				h, err := w.AddLevel(cogwsiwriter.LevelSpec{
					ImageWidth: 32, ImageHeight: 16, TileWidth: 16, TileHeight: 16,
					Compression: 1, Photometric: 2, SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8},
					IsL0: l == 0,
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := h.WriteTile(0, 0, bytes.Repeat([]byte{7}, 40)); err != nil {
					t.Fatal(err)
				}
				// Only level 0 holds an empty tile; GDAL_NODATA goes on both.
				if c.empty && l == 0 {
					err = h.WriteEmptyTile(1, 0)
				} else {
					err = h.WriteTile(1, 0, bytes.Repeat([]byte{9}, 40))
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			file, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if n := bytes.Count(file, entry); n != c.want {
				t.Errorf("GDAL_NODATA on %d IFDs, want %d", n, c.want)
			}
		})
	}
}
