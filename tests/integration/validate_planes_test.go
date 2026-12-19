//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestValidatePlanes: validate decodes a tile of every plane, not only the
// default one: every channel and focal plane of a fluorescence OME-TIFF
// (retina_large_crop, a Z-stack; LuCa-7color_crop), and a single plane for
// a brightfield SVS (whose text output is unchanged).
func TestValidatePlanes(t *testing.T) {
	bin := buildOnce(t)
	root := testdir(t)
	for _, c := range []struct {
		rel    string
		planes int
	}{
		{"ome-tiff/retina_large_crop.ome.tiff", 192},
		{"ome-tiff/LuCa-7color_crop.ome.tiff", 5},
		{"svs/CMU-1-Small-Region.svs", 1},
	} {
		t.Run(c.rel, func(t *testing.T) {
			p := filepath.Join(root, filepath.FromSlash(c.rel))
			if _, err := os.Stat(p); err != nil {
				t.Skipf("fixture absent: %v", err)
			}
			out, err := exec.Command(bin, "validate", "--json", p).Output()
			if err != nil {
				t.Fatalf("validate --json: %v\n%s", err, out)
			}
			var r struct {
				OK     bool `json:"ok"`
				Planes int  `json:"planes"`
			}
			if err := json.Unmarshal(out, &r); err != nil {
				t.Fatalf("unmarshal: %v\n%s", err, out)
			}
			if !r.OK || r.Planes != c.planes {
				t.Errorf("ok %v, %d planes decoded; want ok, %d", r.OK, r.Planes, c.planes)
			}
			text, err := exec.Command(bin, "validate", p).Output()
			if err != nil {
				t.Fatalf("validate: %v\n%s", err, text)
			}
			hasCount := strings.Contains(string(text), "planes decoded")
			if hasCount != (c.planes > 1) {
				t.Errorf("text output %q: plane count shown %v, want %v", text, hasCount, c.planes > 1)
			}
		})
	}
}

// TestValidateZStackThumbnail: the 3DHISTECH Z-stack crop is invalid, and
// only for its thumbnail, whose Total Pixel Matrix 3DHISTECH wrote swapped
// (2024 × 896 for an 896 × 2024 frame; wsireader v0.86.0 reports it).
func TestValidateZStackThumbnail(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	out, err := exec.Command(bin, "validate", "--json", zstack).Output()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 {
		t.Fatalf("validate: %v, want exit 2 (invalid)\n%s", err, out)
	}
	var r struct {
		Findings []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if len(r.Findings) != 1 || r.Findings[0].Code != "non-conformant-format" ||
		!strings.Contains(r.Findings[0].Message, "thumbnail") || !strings.Contains(r.Findings[0].Message, "2024 × 896") {
		t.Errorf("findings %+v, want only the swapped-thumbnail non-conformant-format", r.Findings)
	}
}
