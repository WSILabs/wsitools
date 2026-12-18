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
// default one: the 3DHISTECH DICOM Z-stack's extended-depth-of-field image
// and its five focal planes (6), every channel of a fluorescence OME-TIFF,
// and a single plane for a brightfield SVS (whose text output is unchanged).
func TestValidatePlanes(t *testing.T) {
	bin := buildOnce(t)
	root := testdir(t)
	for _, c := range []struct {
		rel    string
		planes int
	}{
		{"dicom/3DHISTECH-ZSTACK-crop", 6},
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
