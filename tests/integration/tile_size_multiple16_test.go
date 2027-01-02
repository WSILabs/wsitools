//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTileSizeMultipleOf16 (wsitools#278): a --tile-size that isn't a
// multiple of 16 is refused into a container whose tiles are TIFF tiles,
// and taken by DZI, whose tiles aren't.
func TestTileSizeMultipleOf16(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	for _, to := range []string{"svs", "tiff", "ome-tiff", "cog-wsi"} {
		out := filepath.Join(dir, "t300."+to)
		o, err := runCLI(bin, "convert", "--to", to, "--tile-size", "300", "-o", out, in)
		if err == nil || !strings.Contains(o, "multiple of 16") {
			t.Errorf("--to %s --tile-size 300: err %v, output %q; want a refusal", to, err, o)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("--to %s --tile-size 300: wrote %s", to, out)
		}
	}
	out := filepath.Join(dir, "t300.dzi")
	if o, err := runCLI(bin, "convert", "--to", "dzi", "--tile-size", "300", "-o", out, in); err != nil {
		t.Errorf("--to dzi --tile-size 300: %v\n%s", err, o)
	}
}
