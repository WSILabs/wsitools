//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSparsifyDICOMMinObject (wsitools#262): sparsify works out
// --min-object's size in pixels at a DICOM slide's own resolution, as it
// does for the SVS the DICOM was converted from, not at the 0.5 µm/px
// fallback.
func TestSparsifyDICOMMinObject(t *testing.T) {
	bin := buildOnce(t)
	svs := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(svs); err != nil {
		t.Skip("CMU-1-Small-Region missing")
	}
	dir := t.TempDir()
	dcm := filepath.Join(dir, "cmu.dcm")
	if o, err := runCLI(bin, "convert", "--to", "dicom", "-o", dcm, svs); err != nil {
		t.Fatalf("convert: %v\n%s", err, o)
	}
	plan := func(in string) (px int, from string) {
		t.Helper()
		out, err := exec.Command(bin, "sparsify", "--dry-run", "--json", "-o", filepath.Join(dir, "out"), in).Output()
		if err != nil {
			t.Fatalf("sparsify --dry-run %s: %v\n%s", in, err, out)
		}
		var r struct {
			Px   int    `json:"min_object_px"`
			From string `json:"mpp_source"`
		}
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatalf("sparsify --json: %v", err)
		}
		return r.Px, r.From
	}
	svsPx, svsFrom := plan(svs)
	dcmPx, dcmFrom := plan(dcm)
	if svsFrom != "level" || dcmFrom != "slide" || dcmPx != svsPx || svsPx == 160 {
		t.Errorf("min_object_px: SVS %d (%s), DICOM %d (%s); want equal, not the fallback's 160", svsPx, svsFrom, dcmPx, dcmFrom)
	}
}
