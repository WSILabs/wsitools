//go:build integration

package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestQPTIFFBrightfield: an Akoya QPTIFF brightfield scan (wsireader v0.90.0+)
// converts with its pixels intact: SVS, COG-WSI and DICOM copy the tiled
// levels verbatim, so the level-0 pixel hash is the source's. QPTIFF has no
// writer, so downsample and crop point to convert, as for NDPI.
func TestQPTIFFBrightfield(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "qptiff", "HandEcompressed_crop.qptiff")
	if _, err := os.Stat(src); err != nil {
		t.Skip("fixture missing")
	}
	dir := t.TempDir()
	want := pixelHash(t, bin, src)
	for _, to := range []string{"svs", "cog-wsi", "dicom"} {
		out := filepath.Join(dir, "out-"+to)
		runWSI(t, bin, "convert", "--to", to, "-o", out, src)
		if got := pixelHash(t, bin, out); got != want {
			t.Errorf("convert --to %s: pixel hash %s, want the source's %s", to, got, want)
		}
	}
	for _, args := range [][]string{
		{"downsample", "--factor", "2", "-o", filepath.Join(dir, "ds.qptiff"), src},
		{"crop", "--rect", "0,0,512,512", "-o", filepath.Join(dir, "crop.qptiff"), src},
	} {
		b, err := exec.Command(bin, args...).CombinedOutput()
		if err == nil || !strings.Contains(string(b), "convert --to") {
			t.Errorf("%s: want a refusal pointing to convert, got err=%v:\n%s", args[0], err, b)
		}
	}
}
