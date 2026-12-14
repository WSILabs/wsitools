package cogwsiwriter_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

// TestWriterBigTIFFAssociatedTypeSizing: in BigTIFF an ASCII value is inline
// only up to 8 bytes, so a "thumbnail\0" (10) or "overview\0" (9)
// WSIImageType is external. The layout planner reserved no room for it, so a
// BigTIFF COG-WSI with a thumbnail or overview failed at Close with "IFD+external
// exceeds reserved (layout sizing bug)": e.g. convert --to cog-wsi --codec lzw of
// CMU-2, whose output is large enough to promote to BigTIFF.
func TestWriterBigTIFFAssociatedTypeSizing(t *testing.T) {
	for name, mode := range map[string]cogwsiwriter.BigTIFFMode{
		"classic": cogwsiwriter.BigTIFFOff, "bigtiff": cogwsiwriter.BigTIFFOn,
	} {
		t.Run(name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.tiff")
			w, err := cogwsiwriter.Create(out, cogwsiwriter.Options{ToolsVersion: "test", BigTIFF: mode})
			if err != nil {
				t.Fatal(err)
			}
			defer w.Abort()
			h, err := w.AddLevel(cogwsiwriter.LevelSpec{
				ImageWidth: 8, ImageHeight: 8, TileWidth: 8, TileHeight: 8,
				Compression: 1, Photometric: 2, SamplesPerPixel: 3,
				BitsPerSample: []uint16{8, 8, 8}, IsL0: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := h.WriteTile(0, 0, make([]byte, 8*8*3)); err != nil {
				t.Fatal(err)
			}
			// Odd-length JPEGTables and several strips, as in CMU-2's thumbnail.
			for _, ty := range []string{"label", "macro", "thumbnail", "overview"} {
				if err := w.AddAssociated(cogwsiwriter.AssociatedSpec{
					Type: ty, Width: 4, Height: 4, Compression: 7, Photometric: 2,
					Strips:       [][]byte{{1, 2, 3}, {4, 5}, {6}},
					RowsPerStrip: 2, JPEGTables: make([]byte, 289),
				}); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if _, err := os.Stat(out); err != nil {
				t.Fatal(err)
			}
		})
	}
}
