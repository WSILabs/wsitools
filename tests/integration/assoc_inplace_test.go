//go:build integration

package integration

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// In-place associated-image edits replace the input with the edited file.
// Windows can't replace a file that is still open, so every handle on the
// input must be closed first; these run the IFE and DICOM in-place paths
// (the TIFF-family ones are covered in cmd/wsitools).

func TestAssocIFE_LabelRemoveInPlace(t *testing.T) {
	bin := buildOnce(t)
	svs := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(svs); err != nil {
		t.Skipf("no svs fixture")
	}
	ifeFile := filepath.Join(t.TempDir(), "slide.ife")
	if o, err := exec.Command(bin, "convert", "--to", "ife", "-f", "-o", ifeFile, svs).CombinedOutput(); err != nil {
		t.Fatalf("make ife: %v\n%s", err, o)
	}
	if !containsLabelAssoc(t, bin, ifeFile) {
		t.Skipf("IFE has no label image; nothing to remove")
	}
	hashBefore := ifePixelHash(t, bin, ifeFile)
	if o, err := exec.Command(bin, "label", "remove", "--in-place", ifeFile).CombinedOutput(); err != nil {
		t.Fatalf("label remove --in-place <ife>: %v\n%s", err, o)
	}
	if containsLabelAssoc(t, bin, ifeFile) {
		t.Errorf("label still present after in-place remove")
	}
	if hashAfter := ifePixelHash(t, bin, ifeFile); hashBefore != "" && hashAfter != "" && hashBefore != hashAfter {
		t.Errorf("pyramid pixel hash changed: before=%s after=%s", hashBefore, hashAfter)
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(ifeFile), ".ife-edit-*"))
	if len(leftovers) != 0 {
		t.Errorf("temp files left behind: %v", leftovers)
	}
}

// The Grundium series minus its 327 MB level 0 is a complete small series
// with a label to replace.
func TestAssocDICOM_LabelReplaceInPlace(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "dicom", "scan_621_grundium_dicom")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Skipf("no Grundium DICOM fixture")
	}
	series := filepath.Join(t.TempDir(), "series")
	if err := os.Mkdir(series, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "pyr00") {
			continue
		}
		copyFile(t, filepath.Join(src, e.Name()), filepath.Join(series, e.Name()))
	}
	if !containsLabelAssoc(t, bin, series) {
		t.Skip("fixture has no label")
	}
	pngPath := filepath.Join(t.TempDir(), "new.png")
	writeTestPNG(t, pngPath, 300, 200)
	if o, err := exec.Command(bin, "label", "replace", "--image", pngPath, "--in-place", series).CombinedOutput(); err != nil {
		t.Fatalf("label replace --in-place <dicom>: %v\n%s", err, o)
	}
	if o, err := exec.Command(bin, "info", series).CombinedOutput(); err != nil {
		t.Fatalf("info on edited series: %v\n%s", err, o)
	}
	if !containsLabelAssoc(t, bin, series) {
		t.Errorf("label missing after in-place replace")
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(series), ".wsitools-dcmedit-*"))
	if len(leftovers) != 0 {
		t.Errorf("temp dirs left behind: %v", leftovers)
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}
