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
// and dropping the rest: every convert target, crop and the edits. info
// still reports on it, and region --max-size previews the selected channel
// as gray, as region --level does.
func TestFluorescenceRefused(t *testing.T) {
	bin := buildOnce(t)
	dir := t.TempDir()
	ran := false
	for _, rel := range []string{
		"ome-tiff/LuCa-7color_crop.ome.tiff", // 5 channels, 8-bit
		"scn/Leica-Fluorescence-1.scn",       // 3 channels, 8-bit JPEG
		"dicom/IDC-HTAN-OHSU",                // 12 optical paths, 8-bit
		"qptiff/LuCa-7color_crop.qptiff",     // 5 bands, 8-bit LZW
	} {
		src := filepath.Join(testdir(t), filepath.FromSlash(rel))
		if _, err := os.Stat(src); err != nil {
			continue
		}
		ran = true
		cmds := [][]string{
			{"crop", "--rect", "0,0,256,256", "-f", "-o", filepath.Join(dir, "crop.tiff"), src},
			{"label", "remove", "-o", filepath.Join(dir, "nolabel"), src},
		}
		// Every target: convert --to ife once branched off before the check
		// and crashed on the gray planes.
		for _, to := range []string{"cog-wsi", "svs", "tiff", "ome-tiff", "dicom", "dzi", "szi", "bif", "ife"} {
			cmds = append(cmds, []string{"convert", "--to", to, "-f", "-o", filepath.Join(dir, "out-"+to), src})
		}
		for _, args := range cmds {
			b, err := exec.Command(bin, args...).CombinedOutput()
			if err == nil {
				t.Errorf("%s: wsitools %v succeeded, want a refusal", rel, args[:3])
				continue
			}
			if !strings.Contains(string(b), "fluorescence slide") {
				t.Errorf("%s: wsitools %v: want a fluorescence refusal, got:\n%s", rel, args[:3], b)
			}
		}
		runWSI(t, bin, "info", src)
		preview := filepath.Join(dir, "preview.png")
		runWSI(t, bin, "region", "--max-size", "256", "-f", "-o", preview, src)
		if w, h := pngSize(t, preview); max(w, h) != 256 {
			t.Errorf("%s: region --max-size 256 wrote %dx%d", rel, w, h)
		}
	}
	if !ran {
		t.Skip("no fluorescence fixture present")
	}
}
