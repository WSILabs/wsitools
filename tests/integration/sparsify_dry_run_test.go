//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/sparsify"
)

type sparsifyReport struct {
	Schema  int    `json:"schema"`
	DryRun  bool   `json:"dry_run"`
	Target  string `json:"target"`
	Storage string `json:"storage"`
	Crop    *struct {
		Requested    planRect `json:"requested"`
		Rect         planRect `json:"rect"`
		Whole        bool     `json:"whole"`
		RebuiltCodec string   `json:"rebuilt_codec"`
	} `json:"crop"`
	Mask struct {
		Source    string  `json:"source"`
		Threshold float64 `json:"threshold"`
	} `json:"mask"`
	Check  string `json:"check"`
	Levels []struct {
		Index   int `json:"index"`
		Grid    struct{ W, H int }
		Kept    int `json:"kept"`
		Dropped int `json:"dropped"`
	} `json:"levels"`
	Checked int `json:"checked"`
	Rescued []struct {
		X, Y   int
		Reason string `json:"reason"`
	} `json:"rescued"`
	Filled int `json:"filled"`
	Bytes  *struct {
		Stored, Saved int64
	} `json:"bytes"`
	Map []string `json:"map"`
}

// planRect is a rectangle in the report, in level-0 pixels.
type planRect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// TestSparsifyDryRun: sparsify --dry-run --json writes nothing and reports
// exactly the plan internal/sparsify makes, for each TIFF-family container.
func TestSparsifyDryRun(t *testing.T) {
	bin := buildOnce(t)
	td := testdir(t)
	for _, c := range []struct{ fixture, target string }{
		{"svs/CMU-1-Small-Region.svs", "svs"},
		{"svs/590_crop_lzw_imagescope.tif", "svs"}, // an ImageScope TIFF, read as SVS,
		{"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", "cog-wsi"},
		{"ome-tiff/CMU-1-Small-Region.ome.tiff", "ome-tiff"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			src := filepath.Join(td, c.fixture)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("%s: fixture missing", c.fixture)
			}
			out := filepath.Join(t.TempDir(), "out"+filepath.Ext(src))
			b, err := exec.Command(bin, "sparsify", "--dry-run", "--json", "-o", out, src).Output()
			if err != nil {
				t.Fatalf("sparsify --dry-run: %v", err)
			}
			if _, err := os.Stat(out); err == nil {
				t.Fatal("the dry run wrote the output")
			}
			var r sparsifyReport
			if err := json.Unmarshal(b, &r); err != nil {
				t.Fatalf("report: %v\n%s", err, b)
			}
			if r.Schema != 1 || !r.DryRun || r.Target != c.target || r.Storage != "shared" || r.Check != "all" || r.Mask.Source != "detector" {
				t.Errorf("report header: %+v", r)
			}

			s, err := wsireader.OpenFile(src)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			p := s.Default()
			plan, err := sparsify.Make(context.Background(), p, sparsify.Options{Check: sparsify.CheckAll})
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Levels) != len(plan.Levels) {
				t.Fatalf("%d levels reported, %d planned", len(r.Levels), len(plan.Levels))
			}
			for i, lp := range plan.Levels {
				rl := r.Levels[i]
				if rl.Dropped != lp.DroppedN() || rl.Kept != lp.Kept() || rl.Grid.W != lp.Dropped.W || rl.Grid.H != lp.Dropped.H {
					t.Errorf("level %d: reported %+v, planned %d dropped of %dx%d", i, rl, lp.DroppedN(), lp.Dropped.W, lp.Dropped.H)
				}
			}
			if r.Checked != plan.Checked || len(r.Rescued) != len(plan.Rescued) || r.Mask.Threshold != plan.Threshold {
				t.Errorf("checked %d rescued %d threshold %v; planned %d, %d, %v",
					r.Checked, len(r.Rescued), r.Mask.Threshold, plan.Checked, len(plan.Rescued), plan.Threshold)
			}
			d0 := plan.Levels[0].Dropped
			if len(r.Map) != d0.H {
				t.Fatalf("map has %d rows, level 0 %d", len(r.Map), d0.H)
			}
			for y, row := range r.Map {
				if len(row) != d0.W {
					t.Fatalf("map row %d has %d tiles, level 0 %d", y, len(row), d0.W)
				}
				for x, ch := range row {
					if (ch == '.') != d0.At(x, y) {
						t.Fatalf("map %d,%d is %q; dropped %v", x, y, ch, d0.At(x, y))
					}
				}
			}
			if r.Bytes != nil && (r.Bytes.Saved < 0 || r.Bytes.Saved > r.Bytes.Stored) {
				t.Errorf("bytes %+v", *r.Bytes)
			}

			txt, err := exec.Command(bin, "sparsify", "--dry-run", "-o", out, src).Output()
			if err != nil || !strings.HasPrefix(string(txt), "dry run: nothing written") {
				t.Errorf("text report: %v\n%s", err, txt)
			}
		})
	}
}

// TestSparsifyRefusals: what sparsify can't do is refused before any work,
// with the error code front ends and scripts read.
func TestSparsifyRefusals(t *testing.T) {
	bin := buildOnce(t)
	td := testdir(t)
	small := filepath.Join(td, "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(small); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	exists := filepath.Join(dir, "exists.svs")
	if err := os.WriteFile(exists, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.tiff")
	for _, c := range []struct {
		name    string
		args    []string
		fixture string
		code    string
	}{
		{"jpeg 2000 blank tile", []string{"--dry-run", "-o", out}, "svs/590_crop_jp2k_imagescope.svs", "unsupported_operation"},
		{"jpeg 2000 blank tile, real run", []string{"-o", out}, "svs/590_crop_jp2k_imagescope.svs", "unsupported_operation"},
		{"output exists", []string{"--dry-run", "-o", exists}, "svs/CMU-1-Small-Region.svs", "output_exists"},
		{"output is input", []string{"--dry-run", "--force", "-o", small}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"bad check", []string{"--dry-run", "--check", "some", "-o", out}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"bad background", []string{"--dry-run", "--background", "1,2", "-o", out}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"ndpi keeps its format", []string{"--dry-run", "-o", out}, "ndpi/CMU-1.ndpi", "unsupported_operation"},
		{"ndpi would re-encode", []string{"--dry-run", "--to", "svs", "-o", out}, "ndpi/CMU-1.ndpi", "unsupported_operation"},
		{"ife needs 256-pixel tiles", []string{"--dry-run", "--to", "ife", "-o", out}, "svs/CMU-1-Small-Region.svs", "unsupported_operation"},
		{"dicom would re-encode lzw", []string{"--dry-run", "--to", "dicom", "-o", out}, "svs/590_crop_lzw_imagescope.tif", "unsupported_operation"},
		{"no format", []string{"--dry-run", "--to", "dzi", "-o", out}, "svs/CMU-1-Small-Region.svs", "unsupported_operation"},
		{"fluorescence", []string{"--dry-run", "--to", "tiff", "-o", out}, "ome-tiff/LuCa-7color_crop.ome.tiff", "input_unsupported"},
		{"z-stack", []string{"--dry-run", "--to", "tiff", "-o", out}, "dicom/3DHISTECH-ZSTACK-crop", "unsupported_operation"},
		{"rect outside the slide", []string{"--dry-run", "--rect", "5000,5000,10,10", "-o", out}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"rect over glass", []string{"--dry-run", "--rect", "240,0,1,1", "-o", out}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"bad rect", []string{"--dry-run", "--rect", "1,2,3", "-o", out}, "svs/CMU-1-Small-Region.svs", "usage"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := filepath.Join(td, c.fixture)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("%s: fixture missing", c.fixture)
			}
			args := append([]string{"sparsify", "--error-format", "json"}, c.args...)
			cmd := exec.Command(bin, append(args, src)...)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			if err := cmd.Run(); err == nil {
				t.Fatal("accepted")
			}
			var e struct {
				Error struct{ Code, Message string } `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr.String()), &e); err != nil {
				t.Fatalf("error report: %v\n%s", err, stderr.String())
			}
			if e.Error.Code != c.code {
				t.Errorf("code %q, want %q: %s", e.Error.Code, c.code, e.Error.Message)
			}
		})
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a refused run wrote the output")
	}
}
