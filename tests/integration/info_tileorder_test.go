//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// infoTileOrders runs `info --json` and returns each level's tile_order.
func infoTileOrders(t *testing.T, bin, path string) []string {
	t.Helper()
	var r struct {
		Levels []struct {
			TileOrder string `json:"tile_order"`
		} `json:"levels"`
	}
	if err := json.Unmarshal([]byte(runWSI(t, bin, "info", "--json", path)), &r); err != nil {
		t.Fatalf("info --json %s: %v", path, err)
	}
	out := make([]string, len(r.Levels))
	for i, l := range r.Levels {
		out[i] = l.TileOrder
	}
	return out
}

// TestInfoTileOrder (wsitools#86): info reports each level's tile order as
// measured from the tile offsets, for every order we write, and for a scanner
// file whose level 0 is not row-major (Aperio stores level 0 column-major).
func TestInfoTileOrder(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	dir := t.TempDir()
	for _, order := range []string{"row-major", "column-major", "hilbert", "morton"} {
		for _, to := range []string{"cog-wsi", "tiff", "ife"} {
			out := filepath.Join(dir, order+"."+to)
			runWSI(t, bin, "convert", "--to", to, "--codec", "jpeg", "--tile-order", order, "-q", "-f", "-o", out, src)
			// Level 0 is 9×12 or 10×13 tiles (retiled to 256px, or
			// tile-copied at the source's 240px): large enough that the
			// orders differ.
			if got := infoTileOrders(t, bin, out); len(got) == 0 || got[0] != order {
				t.Errorf("%s %s: info tile_order %v, want level 0 %q", to, order, got, order)
			}
		}
	}

	cmu1 := filepath.Join(testdir(t), "svs", "CMU-1.svs")
	if _, err := os.Stat(cmu1); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	if got := infoTileOrders(t, bin, cmu1); len(got) < 2 || got[0] != "column-major" || got[1] != "row-major" {
		t.Errorf("CMU-1.svs: info tile orders %v, want column-major then row-major", got)
	}
}
