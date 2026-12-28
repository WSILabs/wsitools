//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// convertPlan is the general dry run's document (kind "convert" or
// "downsample").
type convertPlan struct {
	Kind      string `json:"kind"`
	Container string `json:"container"`
	Codec     string `json:"codec"`
	Factor    int    `json:"factor"`
	Levels    []struct {
		W, H     int
		TileSize struct{ W, H int } `json:"tile_size"`
		Tiles    string             `json:"tiles"`
	}
	Would     bool  `json:"would_overwrite"`
	Estimated int64 `json:"estimated_bytes"`
	Uncomp    int64 `json:"uncompressed_bytes"`
	Sampled   int   `json:"estimate_sampled_tiles"`
}

// TestConvertDryRunMatchesConvert (wsitools#133): convert --dry-run --json
// without --rect, and downsample --dry-run --json, write nothing and report
// the levels (size, tile size, copied or re-encoded) the real run then
// writes, for copies, re-encodes and reductions into the TIFF family and
// DICOM.
func TestConvertDryRunMatchesConvert(t *testing.T) {
	bin := buildOnce(t)
	svs := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	jp2k := filepath.Join(testdir(t), "dicom/3DHISTECH-JP2K")
	dir := t.TempDir()
	for _, c := range []struct {
		name, in, kind, tiles string
		args                  []string
	}{
		{"tiff copy", svs, "convert", "copy", []string{"convert", "--to", "tiff"}},
		{"tiff jpeg2000", svs, "convert", "encode", []string{"convert", "--to", "tiff", "--codec", "jpeg2000"}},
		{"tiff tile size", svs, "convert", "encode", []string{"convert", "--to", "tiff", "--codec", "jpeg", "--tile-size", "512"}},
		{"cog-wsi copy", svs, "convert", "copy", []string{"convert", "--to", "cog-wsi"}},
		{"svs factor 2", svs, "convert", "encode", []string{"convert", "--to", "svs", "--factor", "2"}},
		{"ome-tiff factor 4", svs, "convert", "encode", []string{"convert", "--to", "ome-tiff", "--factor", "4"}},
		{"downsample", svs, "downsample", "encode", []string{"downsample"}},
		{"dicom copy", jp2k, "convert", "copy", []string{"convert", "--to", "dicom"}},
		{"dicom jpegxl", svs, "convert", "encode", []string{"convert", "--to", "dicom", "--codec", "jpegxl"}},
		{"dicom factor 2", svs, "convert", "encode", []string{"convert", "--to", "dicom", "--factor", "2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := os.Stat(c.in); err != nil {
				t.Skipf("%s missing", c.in)
			}
			out := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-"))
			if !strings.Contains(c.name, "dicom") {
				out += ".tiff"
			}
			b, err := exec.Command(bin, append(append([]string{}, c.args...), "--dry-run", "--json", "-o", out, c.in)...).Output()
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			var plan convertPlan
			if err := json.Unmarshal(b, &plan); err != nil {
				t.Fatalf("%v: %s", err, b)
			}
			if _, err := os.Stat(out); err == nil {
				t.Fatal("the dry run wrote")
			}
			if plan.Kind != c.kind || len(plan.Levels) == 0 || plan.Estimated <= 0 || plan.Uncomp <= plan.Estimated {
				t.Errorf("plan %+v", plan)
			}
			for i, l := range plan.Levels {
				if l.Tiles != c.tiles {
					t.Errorf("level %d tiles %q, want %q", i, l.Tiles, c.tiles)
				}
			}
			if (c.tiles == "encode") != (plan.Sampled > 0) {
				t.Errorf("%d sampled tiles for %s levels", plan.Sampled, c.tiles)
			}
			if o, err := runCLI(bin, append(append([]string{}, c.args...), "-o", out, c.in)...); err != nil {
				t.Fatalf("real run: %v\n%s", err, o)
			}
			s, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			got := s.Default().Levels
			if len(got) != len(plan.Levels) {
				t.Fatalf("wrote %d levels, the dry run said %d", len(got), len(plan.Levels))
			}
			for i, l := range plan.Levels {
				g := got[i]
				if g.Size.W != l.W || g.Size.H != l.H || g.TileSize.W != l.TileSize.W || g.TileSize.H != l.TileSize.H {
					t.Errorf("level %d: wrote %dx%d in %dx%d tiles, the dry run said %dx%d in %dx%d",
						i, g.Size.W, g.Size.H, g.TileSize.W, g.TileSize.H, l.W, l.H, l.TileSize.W, l.TileSize.H)
				}
			}
		})
	}
}

// TestConvertDryRunRefusals: a convert the general dry run doesn't cover
// yet is a usage error that writes nothing, and the real run's checks hold
// in the dry run (an existing output without --force).
func TestConvertDryRunRefusals(t *testing.T) {
	bin := buildOnce(t)
	svs := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(svs); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	existing := filepath.Join(dir, "exists.tiff")
	if err := os.WriteFile(existing, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, want string
		args       []string
	}{
		{"szi", "no dry run yet", []string{"convert", "--to", "szi", "-o", filepath.Join(dir, "s.szi")}},
		{"ife", "no dry run yet", []string{"convert", "--to", "ife", "-o", filepath.Join(dir, "i.iris")}},
		{"existing output", "already exists", []string{"convert", "--to", "tiff", "--codec", "jpeg", "-o", existing}},
		{"json without dry run", "--json needs --dry-run", []string{"downsample", "--json", "-o", filepath.Join(dir, "d.svs")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			o, err := exec.Command(bin, append(append([]string{}, c.args...), "--dry-run", svs)...).CombinedOutput()
			if c.name == "json without dry run" {
				o, err = exec.Command(bin, append(append([]string{}, c.args...), svs)...).CombinedOutput()
			}
			if err == nil || !strings.Contains(string(o), c.want) {
				t.Errorf("%v\n%s", err, o)
			}
		})
	}
}
