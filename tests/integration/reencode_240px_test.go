//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReencode240pxTiles: a re-encode of an SVS with 240 px tiles and levels
// 4× apart runs the retile engine through a 256-row intermediate octave
// whose strips its parent's don't fill evenly. Rows past a full strip were
// dropped, so the lower levels came out short and shifted: cog-wsi failed
// ("level 1 incomplete") and tiff wrote empty tiles (wsitools#140). Every
// level must now come out whole, and the cog-wsi sink checks each tile.
func TestReencode240pxTiles(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "239551.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skip("svs/239551.svs: fixture missing")
	}
	dir := t.TempDir()
	for _, to := range []string{"cog-wsi", "tiff"} {
		out := filepath.Join(dir, "out-"+to+".tiff")
		runWSI(t, bin, "convert", "--to", to, "--codec", "jpeg", "-o", out, src)
		info := runWSI(t, bin, "info", out)
		for _, want := range []string{"L1  6000 × 2004", "L2  3000 × 1002"} {
			if !strings.Contains(info, want) {
				t.Errorf("--to %s: want level %q:\n%s", to, want, info)
			}
		}
		// The bottom-right tile of level 1 was one of the missing ones.
		runWSI(t, bin, "region", "--level", "1", "--rect", "5760,1920,240,84", "-o", filepath.Join(dir, to+"-br.png"), out)
	}
}
