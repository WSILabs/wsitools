//go:build integration

package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestFluorescenceRefused: wsireader v0.82.0+ opens fluorescence slides as
// gray channel planes. wsitools' writers and edits handle RGB brightfield
// only, so they refuse such a slide up front instead of converting channel 0
// and dropping the rest. info still reports on it.
func TestFluorescenceRefused(t *testing.T) {
	bin := buildOnce(t)
	dir := t.TempDir()
	ran := false
	for _, rel := range []string{
		"ome-tiff/LuCa-7color_crop.ome.tiff", // 5 channels, 8-bit
		"scn/Leica-Fluorescence-1.scn",       // 3 channels, 8-bit JPEG
		"dicom/IDC-HTAN-OHSU",                // 12 optical paths, 8-bit
	} {
		src := filepath.Join(testdir(t), filepath.FromSlash(rel))
		if _, err := os.Stat(src); err != nil {
			continue
		}
		ran = true
		for _, args := range [][]string{
			{"convert", "--to", "cog-wsi", "-f", "-o", filepath.Join(dir, "out.tiff"), src},
			{"convert", "--to", "svs", "-f", "-o", filepath.Join(dir, "out.svs"), src},
			{"crop", "--rect", "0,0,256,256", "-f", "-o", filepath.Join(dir, "crop.tiff"), src},
			{"label", "remove", "-o", filepath.Join(dir, "nolabel"), src},
		} {
			b, err := exec.Command(bin, args...).CombinedOutput()
			if err == nil {
				t.Errorf("%s: wsitools %v succeeded, want a refusal", rel, args[:2])
				continue
			}
			if !strings.Contains(string(b), "fluorescence slide") {
				t.Errorf("%s: wsitools %v: want a fluorescence refusal, got:\n%s", rel, args[:2], b)
			}
		}
		runWSI(t, bin, "info", src)
	}
	if !ran {
		t.Skip("no fluorescence fixture present")
	}
}
