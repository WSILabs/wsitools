//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
)

type cropPlan struct {
	Schema    int `json:"schema"`
	Requested struct{ X, Y, W, H int }
	Resolved  struct{ X, Y, W, H int }
	Lossless  bool               `json:"lossless"`
	Level0    string             `json:"level0"`
	Container string             `json:"container"`
	TileSize  struct{ W, H int } `json:"tile_size"`
	Levels    []struct{ W, H int }
	Would     bool `json:"would_overwrite"`
}

// TestCropDryRunMatchesCrop: crop --dry-run --json writes nothing, and
// reports the rectangle, tile size and level sizes that the real crop then
// writes, lossless and re-encoded, for every container crop writes.
func TestCropDryRunMatchesCrop(t *testing.T) {
	bin := buildOnce(t)
	td := testdir(t)
	for _, c := range []struct {
		name, fixture, ext string
		lossless           bool
		rect               string
	}{
		{"svs", "svs/CMU-1-Small-Region.svs", ".svs", false, "100,150,1000,900"},
		{"svs lossless", "svs/CMU-1-Small-Region.svs", ".svs", true, "100,150,1000,900"},
		{"svs lossless aligned", "svs/CMU-1-Small-Region.svs", ".svs", true, "240,480,960,720"},
		{"tiff lzw lossless", "svs/590_crop_lzw_imagescope.tif", ".tif", true, "300,200,1500,1100"},
		{"ome-tiff", "ome-tiff/CMU-1-Small-Region.ome.tiff", ".ome.tiff", false, "100,150,1500,1300"},
		{"cog-wsi", "cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", ".tiff", false, "100,150,1500,1300"},
		{"cog-wsi lossless", "cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", ".tiff", true, "100,150,1500,1300"},
		{"dicom", "dicom/3DHISTECH-JP2K", "", false, "100,150,1500,1300"},
		// A lossless crop into DICOM copies JPEG level-0 tiles only: it
		// rebuilds the smaller levels as JPEG (wsitools#218).
		{"dicom lossless", "dicom/Leica-4", "", true, "100,150,1500,1300"},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			src := filepath.Join(td, c.fixture)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("%s: fixture missing", c.fixture)
			}
			dir := t.TempDir()
			out := filepath.Join(dir, "crop"+c.ext)
			args := []string{"crop", "--rect", c.rect, "-o", out}
			if c.lossless {
				args = append(args, "--lossless")
			}
			b, err := exec.Command(bin, append(append([]string{}, args...), "--dry-run", "--json", src)...).Output()
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			var plan cropPlan
			if err := json.Unmarshal(b, &plan); err != nil {
				t.Fatalf("%v: %s", err, b)
			}
			if ents, _ := os.ReadDir(dir); len(ents) != 0 {
				t.Fatalf("the dry run wrote %d entries", len(ents))
			}
			if plan.Schema != 1 || plan.Lossless != c.lossless || plan.Would {
				t.Errorf("plan %+v", plan)
			}
			if !c.lossless && (plan.Resolved != plan.Requested || plan.Level0 != "encode") {
				t.Errorf("re-encoded crop: resolved %+v, requested %+v, level0 %s", plan.Resolved, plan.Requested, plan.Level0)
			}
			if c.lossless && plan.Level0 != "copy" {
				t.Errorf("lossless level0 %q", plan.Level0)
			}
			if o, err := exec.Command(bin, append(args, src)...).CombinedOutput(); err != nil {
				t.Fatalf("crop: %v\n%s", err, o)
			}
			s, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			pyr, err := s.Pyramid(0)
			if err != nil {
				t.Fatal(err)
			}
			pl, err := pyr.Plane(0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(pl.Levels) != len(plan.Levels) {
				t.Errorf("%d levels written, dry run said %d (%+v)", len(pl.Levels), len(plan.Levels), plan.Levels)
			}
			for i := range pl.Levels {
				if i >= len(plan.Levels) {
					break
				}
				got := pl.Levels[i].Size
				if got.W != plan.Levels[i].W || got.H != plan.Levels[i].H {
					t.Errorf("level %d: written %dx%d, dry run said %dx%d", i, got.W, got.H, plan.Levels[i].W, plan.Levels[i].H)
				}
			}
			l0 := pl.Levels[0]
			if l0.Size.W != plan.Resolved.W || l0.Size.H != plan.Resolved.H {
				t.Errorf("level 0 %dx%d, resolved rect %dx%d", l0.Size.W, l0.Size.H, plan.Resolved.W, plan.Resolved.H)
			}
			if l0.TileSize.W != plan.TileSize.W || l0.TileSize.H != plan.TileSize.H {
				t.Errorf("tiles %dx%d, dry run said %dx%d", l0.TileSize.W, l0.TileSize.H, plan.TileSize.W, plan.TileSize.H)
			}
			// Now the output exists: the dry run says so with --force, and
			// fails as the real run does without it.
			b, err = exec.Command(bin, append(append([]string{}, args...), "--dry-run", "--json", "--force", src)...).Output()
			if err != nil || json.Unmarshal(b, &plan) != nil || !plan.Would {
				t.Errorf("dry run --force over the output: %v %s", err, b)
			}
			if err := exec.Command(bin, append(append([]string{}, args...), "--dry-run", src)...).Run(); err == nil {
				t.Error("dry run over an existing output without --force succeeded")
			}
		})
	}
}

// TestCropDryRunErrors: errors a real crop hits before writing are the
// dry run's too.
func TestCropDryRunErrors(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	out := filepath.Join(t.TempDir(), "c.svs")
	for _, rect := range []string{"2000,2000,1000,1000", "-5,0,100,100"} {
		if err := exec.Command(bin, "crop", "--dry-run", "--rect", rect, "-o", out, src).Run(); err == nil {
			t.Errorf("--rect %s outside the slide accepted", rect)
		}
	}
	if err := exec.Command(bin, "crop", "--json", "--rect", "0,0,10,10", "-o", out, src).Run(); err == nil {
		t.Error("--json without --dry-run accepted")
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("an output was written")
	}
}
