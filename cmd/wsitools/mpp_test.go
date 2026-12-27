package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

func TestOneMPP(t *testing.T) {
	for _, c := range []struct {
		x, y, want float64
		square     bool
	}{
		{0.25, 0.25, 0.25, true},
		{0.45641259698767683, 0.4550625711035267, (0.45641259698767683 + 0.4550625711035267) / 2, true}, // CMU-1.ndpi
		{0.25, 0, 0.25, true},
		{0, 0.25, 0.25, true},
		{0, 0, 0, true},
		{0.25, 0.2525, (0.25 + 0.2525) / 2, true}, // just under 1% apart
		{0.25, 0.2526, 0, false},                  // just over
		{0.25, 0.5, 0, false},
		{54, 84, 0, false},
	} {
		got, err := source.OneMPP(c.x, c.y)
		if got != c.want || (err == nil) != c.square {
			t.Errorf("OneMPP(%g, %g) = %g, %v; want %g, square %v", c.x, c.y, got, err, c.want, c.square)
		}
	}
}

// writeNonSquareTIFF writes a one-tile TIFF whose pixels are 0.25 × 0.5 µm.
func writeNonSquareTIFF(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "nonsquare.tif")
	w, err := streamwriter.Create(out, streamwriter.Options{MPPX: 0.25, MPPY: 0.5, ImageDescription: "wsi-tools/test"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := w.AddLevel(streamwriter.LevelSpec{ImageWidth: 256, ImageHeight: 256, TileWidth: 256, TileHeight: 256,
		Compression: 1, Photometric: 2, SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8}, WSIImageType: "pyramid"})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.WriteTile(0, 0, make([]byte, 256*256*3)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestCheckSquarePixels (wsitools#203): a slide with non-square pixels can't
// go into a target with one pixel size, but can into one with two.
func TestCheckSquarePixels(t *testing.T) {
	in := writeNonSquareTIFF(t)
	for _, target := range []string{"svs", "bif", "ife"} {
		if err := checkSquarePixels(in, target); err == nil || !strings.Contains(err.Error(), "aren't square") {
			t.Errorf("%s: %v, want a refusal", target, err)
		}
	}
	for _, target := range []string{"tiff", "ome-tiff", "cog-wsi", "dicom", "dzi", "szi"} {
		if err := checkSquarePixels(in, target); err != nil {
			t.Errorf("%s: %v", target, err)
		}
	}
}
