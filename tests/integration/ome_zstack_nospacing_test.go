//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// noSpacingZStack copies the fixture OME-TIFF Z-stack and blanks its
// PhysicalSizeZ, the one change wsi-fixtures made to Bio-Formats' output:
// the file as Bio-Formats wrote it, whose focal planes have an order but
// no spacing (wsireader#125). Spaces of the same length keep the XML valid
// and every offset in the file where it was.
func noSpacingZStack(t *testing.T) string {
	t.Helper()
	src := filepath.Join(testdir(t), "ome-tiff", "3DHISTECH-ZSTACK-crop.ome.tiff")
	b, err := os.ReadFile(src)
	if err != nil {
		t.Skip("ome-tiff/3DHISTECH-ZSTACK-crop.ome.tiff: fixture missing")
	}
	attr := []byte(`PhysicalSizeZ="0.001" PhysicalSizeZUnit="mm"`)
	if bytes.Count(b, attr) != 1 {
		t.Fatalf("%s: want one %s", src, attr)
	}
	b = bytes.Replace(b, attr, bytes.Repeat([]byte(" "), len(attr)), 1)
	dst := filepath.Join(t.TempDir(), "nospacing.ome.tiff")
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dst
}

// TestZStackSpacingUnknown: an OME-TIFF Z-stack without PhysicalSizeZ opens
// with its spacing marked unknown (wsireader v0.94.0). info and hash say so;
// DICOM output, which must record the spacing, refuses it before writing;
// OME-TIFF output keeps every plane and leaves PhysicalSizeZ out again.
func TestZStackSpacingUnknown(t *testing.T) {
	bin := buildOnce(t)
	src := noSpacingZStack(t)
	dir := t.TempDir()

	if info := runWSI(t, bin, "info", src); !strings.Contains(info, "Focal planes: 5, spacing unknown; nominal Z2") {
		t.Errorf("info: want 5 focal planes, spacing unknown:\n%s", info)
	}
	var r struct {
		Pyramids []struct {
			SpacingUnknown bool `json:"focal_plane_spacing_unknown"`
			FocalPlanes    []struct {
				Offset float64 `json:"offset_microns"`
			} `json:"focal_planes"`
		} `json:"pyramids"`
	}
	if err := json.Unmarshal([]byte(runWSI(t, bin, "info", "--json", src)), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Pyramids) == 0 || !r.Pyramids[0].SpacingUnknown || len(r.Pyramids[0].FocalPlanes) != 5 {
		t.Errorf("info --json: want pyramid 0 with 5 focal planes, focal_plane_spacing_unknown: %+v", r.Pyramids)
	}
	if h := runWSI(t, bin, "hash", "--mode", "pixel", "--json", src); strings.Count(h, `"focal_plane_spacing_unknown": true`) != 5 {
		t.Errorf("hash --json: want the 5 planes marked spacing unknown:\n%s", h)
	}

	dcm := filepath.Join(dir, "dcm")
	out, err := exec.Command(bin, "convert", "--to", "dicom", "--z", "all", "-o", dcm, src).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "not their spacing") {
		t.Errorf("--to dicom --z all: err %v, output %q; want a refusal naming the missing spacing", err, out)
	}
	if _, err := os.Stat(dcm); err == nil {
		t.Errorf("--to dicom --z all wrote %s", dcm)
	}

	ome := filepath.Join(dir, "z.ome.tiff")
	runWSI(t, bin, "convert", "--to", "ome-tiff", "--z", "all", "-o", ome, src)
	if info := runWSI(t, bin, "info", ome); !strings.Contains(info, "Focal planes: 5, spacing unknown; nominal Z2") {
		t.Errorf("OME-TIFF output: want its spacing unknown again:\n%s", info)
	}
	if d := ifd0Description(t, bin, ome); strings.Contains(d, "PhysicalSizeZ") {
		t.Errorf("OME-TIFF output gives a PhysicalSizeZ: %s", d)
	}
	for _, z := range []string{"0", "4"} {
		if got, want := planeHash(t, bin, ome, "--z", z), planeHash(t, bin, src, "--z", z); got != want {
			t.Errorf("Z%s: pixel hash %s, want %s", z, got, want)
		}
	}
}
