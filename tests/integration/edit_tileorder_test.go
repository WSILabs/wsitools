//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestEditKeepsTileOrder (wsitools#86): an associated-image edit that rebuilds
// the file (COG-WSI, generic TIFF, OME-TIFF, IFE) keeps each level's tile
// order and the pixels. Before, every rebuild wrote row-major.
func TestEditKeepsTileOrder(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	dir := t.TempDir()
	for _, to := range []string{"cog-wsi", "tiff", "ome-tiff", "ife"} {
		ext := ".tiff"
		if to == "ife" {
			ext = ".iris"
		}
		for _, order := range []string{"hilbert", "morton", "column-major"} {
			t.Run(to+"/"+order, func(t *testing.T) {
				in := filepath.Join(dir, to+"-"+order+ext)
				out := filepath.Join(dir, to+"-"+order+"-edited"+ext)
				runWSI(t, bin, "convert", "--to", to, "--codec", "jpeg", "--tile-order", order, "-q", "-f", "-o", in, src)
				runWSI(t, bin, "label", "remove", "-q", "-f", "-o", out, in)
				want, got := infoTileOrders(t, bin, in), infoTileOrders(t, bin, out)
				if len(want) == 0 || want[0] != order {
					t.Fatalf("source tile orders %v, want level 0 %q", want, order)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("tile orders after label remove %v, want %v", got, want)
				}
				if a, b := pixelHash(t, bin, in), pixelHash(t, bin, out); a != b {
					t.Errorf("pixel hash changed: %s -> %s", a, b)
				}
			})
		}
	}
}
