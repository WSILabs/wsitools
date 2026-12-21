//go:build integration

package integration

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// infoScale returns the MPP and magnification `info --json` reports.
func infoScale(t *testing.T, bin, path string) (mpp, mag float64) {
	t.Helper()
	out, err := exec.Command(bin, "info", "--json", path).Output()
	if err != nil {
		t.Fatalf("info --json %s: %v", path, err)
	}
	var res struct {
		Metadata struct {
			MPP float64 `json:"mpp"`
			Mag float64 `json:"magnification"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("unmarshal info json: %v\n%s", err, out)
	}
	return res.Metadata.MPP, res.Metadata.Mag
}

// TestDZIScanProperties (wsitools#29): convert --to dzi writes the source's
// scale metadata, scaled for --factor, to a scan-properties.xml sidecar that
// wsireader reads back; the .dzi stays standard Deep Zoom. SZI output scales
// its scan-properties.xml the same way. A second DZI in the same directory is
// refused without --force rather than overwriting the first one's sidecar.
func TestDZIScanProperties(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	srcMPP, srcMag := infoScale(t, bin, src)
	if srcMPP == 0 || srcMag == 0 {
		t.Fatalf("source reports mpp=%g mag=%g; want both set", srcMPP, srcMag)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

	dir := t.TempDir()
	for _, factor := range []int{1, 2} {
		f := float64(factor)
		sub := filepath.Join(dir, "f"+strconv.Itoa(factor))
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, ext := range []string{"dzi", "szi"} {
			out := filepath.Join(sub, "out."+ext)
			runWSI(t, bin, "convert", "--to", ext, "--factor", strconv.Itoa(factor), "-q", "-o", out, src)
			mpp, mag := infoScale(t, bin, out)
			if !near(mpp, srcMPP*f) || !near(mag, srcMag/f) {
				t.Errorf("%s factor %d: mpp=%g mag=%g; want %g, %g", ext, factor, mpp, mag, srcMPP*f, srcMag/f)
			}
		}
		manifest, err := os.ReadFile(filepath.Join(sub, "out.dzi"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(manifest), "wsi:") {
			t.Errorf("factor %d: .dzi has non-standard attributes:\n%s", factor, manifest)
		}
	}

	// The f1 directory already holds a sidecar.
	other := filepath.Join(dir, "f1", "other.dzi")
	b, err := exec.Command(bin, "convert", "--to", "dzi", "-q", "-o", other, src).CombinedOutput()
	if err == nil || !strings.Contains(string(b), "scan-properties.xml already exists") {
		t.Errorf("second DZI in one directory: err=%v output=%s; want a scan-properties.xml refusal", err, b)
	}
	runWSI(t, bin, "convert", "--to", "dzi", "-q", "-f", "-o", other, src)
}
