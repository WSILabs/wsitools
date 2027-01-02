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

// TestStitchedInfo (wsitools#279): info says a slide is stitched (its
// tiles overlap) before a caller tries a lossless crop, and the refusals
// a stitched source gets carry the stable code unsupported_operation.
func TestStitchedInfo(t *testing.T) {
	bin := buildOnce(t)
	bif := filepath.Join(testdir(t), "bif", "Ventana-1.bif")
	svs := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	for _, p := range []string{bif, svs} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("fixture missing: %s", p)
		}
	}
	stitched := func(path string) bool {
		t.Helper()
		o, err := exec.Command(bin, "info", "--json", path).Output()
		if err != nil {
			t.Fatalf("info %s: %v", path, err)
		}
		var r struct {
			Stitched bool `json:"stitched"`
		}
		if err := json.Unmarshal(o, &r); err != nil {
			t.Fatal(err)
		}
		return r.Stitched
	}
	if !stitched(bif) {
		t.Error("Ventana-1.bif: info --json stitched is false")
	}
	if stitched(svs) {
		t.Error("CMU-1-Small-Region.svs: info --json stitched is true")
	}
	if o, _ := exec.Command(bin, "info", bif).Output(); !strings.Contains(string(o), "Stitched: yes") {
		t.Errorf("Ventana-1.bif: info text doesn't say it's stitched:\n%s", o)
	}

	dir := t.TempDir()
	for _, args := range [][]string{
		{"convert", "--to", "tiff", "--rect", "0,0,2048,2048", "--lossless", "-o", filepath.Join(dir, "l.tiff")},
		{"crop", "--rect", "0,0,2048,2048", "--lossless", "-o", filepath.Join(dir, "l.bif")},
		{"convert", "--to", "tiff", "--dry-run", "-o", filepath.Join(dir, "d.tiff")},
	} {
		o, err := exec.Command(bin, append(append([]string{"--error-format", "json"}, args...), bif)...).CombinedOutput()
		if err == nil || !strings.Contains(string(o), `"code":"unsupported_operation"`) {
			t.Errorf("%v: err %v, output %s; want code unsupported_operation", args, err, o)
		}
	}
}
