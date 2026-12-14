//go:build integration

package integration

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// regionPNG decodes an L0 region of path to PNG bytes via `wsitools region`.
func regionPNG(t *testing.T, bin, path string, x, y, w, h int) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "r.png")
	args := []string{"region", "--level", "0", "--x", strconv.Itoa(x), "--y", strconv.Itoa(y), "--w", strconv.Itoa(w), "--h", strconv.Itoa(h), "-o", out, path}
	if b, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
		t.Fatalf("region %s: %v\n%s", path, err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func runWSI(t *testing.T, bin string, args ...string) string {
	t.Helper()
	b, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("wsitools %v: %v\n%s", args, err, b)
	}
	return string(b)
}

// TestConvertToBIFReduceAndRect (wsitools#11, #12): convert --to bif with
// --factor, --target-mag or --rect writes a BIF whose pixels are exactly those
// of the same transform to TIFF (the BIF copies that TIFF's JPEG tiles), with
// the scaled magnification.
func TestConvertToBIFReduceAndRect(t *testing.T) {
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %s", src)
	}
	bin := buildOnce(t)
	for _, c := range []struct {
		name, mag string
		args      []string
	}{
		{"factor2", "10x", []string{"--factor", "2"}},
		{"targetmag5", "5x", []string{"--target-mag", "5"}},
		{"rect", "20x", []string{"--rect", "300,200,1500,1100"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			bif := filepath.Join(dir, "o.bif")
			tif := filepath.Join(dir, "o.tiff")
			runWSI(t, bin, append(append([]string{"convert", "--to", "bif", "-q", "-f", "-o", bif}, c.args...), src)...)
			runWSI(t, bin, append(append([]string{"convert", "--to", "tiff", "--codec", "jpeg", "-q", "-f", "-o", tif}, c.args...), src)...)
			info := runWSI(t, bin, "info", bif)
			for _, want := range []string{"Format:  bif", "Magnification: " + c.mag} {
				if !strings.Contains(info, want) {
					t.Errorf("info missing %q:\n%s", want, info)
				}
			}
			if !bytes.Equal(regionPNG(t, bin, bif, 0, 0, 500, 400), regionPNG(t, bin, tif, 0, 0, 500, 400)) {
				t.Error("BIF pixels differ from the same transform to TIFF")
			}
			if m, _ := filepath.Glob(filepath.Join(dir, "*.tiff")); len(m) != 1 {
				t.Errorf("temporary TIFF left behind: %v", m)
			}
		})
	}
}

// TestBIFFormatPreserving (wsitools#12): downsample and crop of a Ventana BIF
// (overlapping tiles) write a BIF, composited through the TIFF emitters;
// convert --to bif --factor does too. A lossless crop is refused: overlapping
// tiles can't be copied verbatim.
func TestBIFFormatPreserving(t *testing.T) {
	src := filepath.Join(testdir(t), "bif", "Ventana-1.bif")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %s", src)
	}
	bin := buildOnce(t)
	dir := t.TempDir()
	for name, c := range map[string]struct {
		args []string
		mag  string
	}{
		"downsample": {[]string{"downsample", "--factor", "2"}, "20x"},
		"crop":       {[]string{"crop", "--rect", "2000,2000,6000,5000"}, "40x"},
		"convert":    {[]string{"convert", "--to", "bif", "--factor", "4"}, "10x"},
	} {
		out := filepath.Join(dir, name+".bif")
		runWSI(t, bin, append(append(c.args, "-q", "-f", "-o", out), src)...)
		info := runWSI(t, bin, "info", out)
		// The overview and Roche's tissue map come from the original slide.
		for _, want := range []string{"Format:  bif", "Magnification: " + c.mag, "ICC:     present", "probability"} {
			if !strings.Contains(info, want) {
				t.Errorf("%s: info missing %q:\n%s", name, want, info)
			}
		}
	}
	b, err := exec.Command(bin, "crop", "--lossless", "--rect", "2048,2048,4096,4096", "-f", "-o", filepath.Join(dir, "ll.bif"), src).CombinedOutput()
	if err == nil || !strings.Contains(string(b), "overlap") {
		t.Errorf("lossless crop of an overlapping-tile BIF: err %v, want an overlap refusal:\n%s", err, b)
	}
}
