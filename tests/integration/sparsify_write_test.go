//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/tileverify"
)

// TestSparsifyWrites sparsifies a slide into each TIFF-family container and
// checks the output: every slot holds its source tile or the level's blank
// tile, as the plan says; the report matches the dry run's; the output
// validates and records its provenance, which info shows.
func TestSparsifyWrites(t *testing.T) {
	bin := buildOnce(t)
	td := testdir(t)
	for _, c := range []struct{ name, fixture, to, ext string }{
		{"svs", "svs/CMU-1-Small-Region.svs", "", ".svs"},
		{"svs to tiff", "svs/CMU-1-Small-Region.svs", "tiff", ".tiff"},
		{"svs to ome-tiff", "svs/CMU-1-Small-Region.svs", "ome-tiff", ".ome.tiff"},
		{"svs to cog-wsi", "svs/CMU-1-Small-Region.svs", "cog-wsi", ".tiff"},
		{"lzw svs", "svs/590_crop_lzw_imagescope.tif", "", ".svs"},
		{"lzw to tiff", "svs/590_crop_lzw_imagescope.tif", "tiff", ".tiff"},
		{"uncompressed to cog-wsi", "svs/590_crop_none_imagescope.tif", "cog-wsi", ".tiff"},
		{"cog-wsi", "cog-wsi/CMU-1-Small-Region_cog-wsi.tiff", "", ".tiff"},
		{"ome-tiff", "ome-tiff/CMU-1-Small-Region.ome.tiff", "", ".ome.tiff"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := filepath.Join(td, c.fixture)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("%s: fixture missing", c.fixture)
			}
			out := filepath.Join(t.TempDir(), "sparse"+c.ext)
			args := []string{"sparsify", "--json", "-o", out}
			if c.to != "" {
				args = append(args, "--to", c.to)
			}
			dry, err := exec.Command(bin, append(append(append([]string{}, args...), "--dry-run"), src)...).Output()
			if err != nil {
				t.Fatalf("dry run: %v", err)
			}
			cmd := exec.Command(bin, append(args, src)...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			real, err := cmd.Output()
			if err != nil {
				t.Fatalf("sparsify: %v\n%s", err, stderr.String())
			}

			var d, r map[string]any
			if err := json.Unmarshal(dry, &d); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(real, &r); err != nil {
				t.Fatal(err)
			}
			prov, _ := r["provenance"].(string)
			if r["dry_run"] != false || prov == "" || r["output_bytes"] == nil {
				t.Errorf("real run's report: dry_run %v, provenance %q, output_bytes %v", r["dry_run"], prov, r["output_bytes"])
			}
			for _, k := range []string{"dry_run", "provenance", "output_bytes"} {
				delete(d, k)
				delete(r, k)
			}
			dj, _ := json.Marshal(d)
			rj, _ := json.Marshal(r)
			if !bytes.Equal(dj, rj) {
				t.Errorf("the dry run's report differs from the real run's:\n%s\n%s", dj, rj)
			}
			var rep sparsifyReport
			if err := json.Unmarshal(real, &rep); err != nil {
				t.Fatal(err)
			}

			ss, err := wsireader.OpenFile(src)
			if err != nil {
				t.Fatal(err)
			}
			defer ss.Close()
			os_, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatalf("open output: %v", err)
			}
			defer os_.Close()
			v, err := tileverify.Verify(context.Background(), ss, os_, tileverify.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if !v.OK() {
				t.Fatalf("output slots differ from the source: %+v", v.Levels)
			}
			dropped := 0
			for i, l := range v.Levels {
				rl := rep.Levels[i]
				n := l.Counts[tileverify.Copied] + l.Counts[tileverify.Reframed] + l.Counts[tileverify.Blank]
				blank := l.Counts[tileverify.Blank]
				// A dropped tile whose source was already flat reads as a copy.
				if n != rl.Kept+rl.Dropped || blank > rl.Dropped || n-blank < rl.Kept {
					t.Errorf("level %d: %v; planned %d kept, %d dropped", i, l.Counts, rl.Kept, rl.Dropped)
				}
				for _, col := range l.Colors {
					for k := range 3 {
						if d := int(col[k]) - int(v.Background[k]); d < -2 || d > 2 {
							t.Errorf("level %d: blank color %v, background %v", i, col, v.Background)
						}
					}
				}
				dropped += rl.Dropped
			}
			if dropped == 0 {
				t.Error("nothing dropped: the test doesn't exercise blank tiles")
			}

			if err := exec.Command(bin, "validate", out).Run(); err != nil {
				t.Errorf("validate: %v", err)
			}
			ij, err := exec.Command(bin, "info", "--json", out).Output()
			if err != nil {
				t.Fatal(err)
			}
			var info struct {
				Metadata struct {
					Sparsified string `json:"sparsified"`
				} `json:"metadata"`
			}
			if err := json.Unmarshal(ij, &info); err != nil {
				t.Fatal(err)
			}
			if info.Metadata.Sparsified != prov {
				t.Errorf("info reports %q, sparsify recorded %q", info.Metadata.Sparsified, prov)
			}
		})
	}
}
