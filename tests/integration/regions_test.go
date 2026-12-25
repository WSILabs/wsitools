//go:build integration

package integration

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// regionsSCN is wsireader's synthetic Leica SCN of three regions, from the
// module cache, so these tests run in CI. Its regions (level-0 pixels) are
// (0,0,150,100), (170,37,120,88) and (100,70,80,60) on a 290×130 canvas.
func regionsSCN(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/wsilabs/wsireader").Output()
	if err != nil {
		t.Skipf("go list wsireader: %v", err)
	}
	p := filepath.Join(strings.TrimSpace(string(out)), "formats", "leicascn", "testdata", "regions.scn")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("no regions.scn in the wsireader module: %v", err)
	}
	return p
}

type infoRegions struct {
	Pyramids []struct {
		Regions []struct{ X, Y, Width, Height int } `json:"regions"`
	} `json:"pyramids"`
}

// TestInfoRegions: info --json lists a multi-region slide's scanned regions,
// and one region covering level 0 for an ordinary slide.
func TestInfoRegions(t *testing.T) {
	bin := buildOnce(t)
	for _, c := range []struct {
		path string
		want [][4]int
	}{
		{regionsSCN(t), [][4]int{{0, 0, 150, 100}, {170, 37, 120, 88}, {100, 70, 80, 60}}},
		{filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs"), [][4]int{{0, 0, 2220, 2967}}},
	} {
		out, err := exec.Command(bin, "info", "--json", c.path).Output()
		if err != nil {
			t.Fatalf("info --json %s: %v", c.path, err)
		}
		var r infoRegions
		if err := json.Unmarshal(out, &r); err != nil || len(r.Pyramids) != 1 {
			t.Fatalf("%s: %v, %d pyramids", c.path, err, len(r.Pyramids))
		}
		var got [][4]int
		for _, g := range r.Pyramids[0].Regions {
			got = append(got, [4]int{g.X, g.Y, g.Width, g.Height})
		}
		if len(got) != len(c.want) {
			t.Fatalf("%s: regions %v, want %v", c.path, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: region %d = %v, want %v", c.path, i, got[i], c.want[i])
			}
		}
	}
	out, err := runCLI(bin, "info", regionsSCN(t))
	if err != nil || !strings.Contains(out, "Regions: 3") || !strings.Contains(out, "170,37  120 × 88") {
		t.Errorf("info text: %v\n%s", err, out)
	}
}

// TestRegionsRefusals: sparsify refuses a slide of several regions, naming
// how many; convert --to bif still can't take a stitched source.
func TestRegionsRefusals(t *testing.T) {
	bin := buildOnce(t)
	src := regionsSCN(t)
	out, err := runCLI(bin, "sparsify", "--dry-run", "--to", "svs", "-o", filepath.Join(t.TempDir(), "x.svs"), src)
	if err == nil || !strings.Contains(out, "holds 3 scanned regions") {
		t.Errorf("sparsify: %v\n%s", err, out)
	}
	out, err = runCLI(bin, "convert", "--to", "bif", "-o", filepath.Join(t.TempDir(), "x.bif"), src)
	if err == nil || !strings.Contains(out, "re-tiling to bif is not yet supported") {
		t.Errorf("convert --to bif: %v\n%s", err, out)
	}
}

// TestRegionsToDICOM: convert --to dicom re-encodes a stitched source through
// the engine. The output validates, and its level 0 matches the source's
// composited pixels, the gap between regions included.
func TestRegionsToDICOM(t *testing.T) {
	bin := buildOnce(t)
	src := regionsSCN(t)
	dir := filepath.Join(t.TempDir(), "out")
	if out, err := runCLI(bin, "convert", "--to", "dicom", "-o", dir, src); err != nil {
		t.Fatalf("convert --to dicom: %v\n%s", err, out)
	}
	if out, err := runCLI(bin, "validate", dir); err != nil {
		t.Fatalf("validate: %v\n%s", err, out)
	}
	a, b := decodeLevel0(t, bin, src), decodeLevel0(t, bin, dir)
	if a.Bounds() != b.Bounds() {
		t.Fatalf("level 0 %v, source %v", b.Bounds(), a.Bounds())
	}
	var sum, n float64
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y++ {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x++ {
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()
			for _, d := range [][2]uint32{{r1, r2}, {g1, g2}, {b1, b2}} {
				v := float64(d[0]>>8) - float64(d[1]>>8)
				if v < 0 {
					v = -v
				}
				sum += v
				n++
			}
		}
	}
	// A JPEG re-encode at the default quality: a few levels on average.
	if mean := sum / n; mean > 4 {
		t.Errorf("mean absolute difference %.2f, want ≤ 4", mean)
	}
}

// decodeLevel0 decodes level 0 of slide through `wsitools region`.
func decodeLevel0(t *testing.T, bin, slide string) image.Image {
	t.Helper()
	p := filepath.Join(t.TempDir(), "l0.png")
	if out, err := runCLI(bin, "region", "--level", "0", "--rect", "0,0,290,130", "-o", p, slide); err != nil {
		t.Fatalf("region %s: %v\n%s", slide, err, out)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img
}
