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

// depyrJSON runs depyramidize with args and decodes its --json report.
func depyrJSON(t *testing.T, bin string, args ...string) map[string]any {
	t.Helper()
	out, err := exec.Command(bin, append([]string{"depyramidize", "--json"}, args...)...).Output()
	if err != nil {
		t.Fatalf("depyramidize %v: %v\n%s", args, err, out)
	}
	var r map[string]any
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return r
}

// TestDepyramidize: depyramidize keeps level 0 of a five-level pyramid in
// every format it writes, the stored tiles decoding as the source's; the
// dry run's report is the real run's less output_bytes and provenance; the
// estimate is close; info shows the provenance, which records every dropped
// level.
func TestDepyramidize(t *testing.T) {
	bin := buildOnce(t)
	svs := keepSource(t, bin)
	dir := t.TempDir()
	inputs := map[string]string{"svs": svs}
	for _, c := range []struct{ to, name string }{
		{"tiff", "p.tiff"}, {"ome-tiff", "p.ome.tiff"}, {"cog-wsi", "p.cog.tiff"}, {"dicom", "p-dicom"}, {"ife", "p.iris"},
	} {
		p := filepath.Join(dir, c.name)
		if o, err := runCLI(bin, "convert", "--to", c.to, "-o", p, svs); err != nil {
			t.Fatalf("convert --to %s: %v\n%s", c.to, err, o)
		}
		inputs[c.to] = p
	}

	for target, in := range inputs {
		t.Run(target, func(t *testing.T) {
			out := filepath.Join(dir, "out-"+target+"-"+filepath.Base(in))
			dry := depyrJSON(t, bin, "--dry-run", "-o", out, in)
			if _, err := os.Stat(out); err == nil {
				t.Fatal("the dry run wrote the output")
			}
			real := depyrJSON(t, bin, "-o", out, in)
			if real["target"] != target || dry["dry_run"] != true || real["dry_run"] != false {
				t.Errorf("target %v, dry_run %v/%v", real["target"], dry["dry_run"], real["dry_run"])
			}
			ob, _ := real["output_bytes"].(float64)
			prov, _ := real["provenance"].(string)
			for _, k := range []string{"dry_run", "output_bytes", "provenance"} {
				delete(dry, k)
				delete(real, k)
			}
			a, _ := json.Marshal(dry)
			b, _ := json.Marshal(real)
			if string(a) != string(b) {
				t.Errorf("dry run and real run reports differ:\n%s\n%s", a, b)
			}
			est, _ := real["estimated_output_bytes"].(float64)
			if ob == 0 || est == 0 || est < 0.99*ob || est > 1.01*ob {
				t.Errorf("estimated %v bytes, wrote %v", est, ob)
			}
			if n := len(real["levels"].([]any)); n != 5 {
				t.Errorf("report lists %d levels, want 5", n)
			}
			if !strings.Contains(prov, " depyramidize kept=0 dropped=1:1110x1484/256/jpeg/") || strings.Count(prov, ",") != 3 {
				t.Errorf("provenance %q", prov)
			}

			var info struct {
				Levels   []json.RawMessage `json:"levels"`
				Metadata struct {
					Depyramidized string `json:"depyramidized"`
				} `json:"metadata"`
			}
			o, err := exec.Command(bin, "info", "--json", out).Output()
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(o, &info); err != nil {
				t.Fatal(err)
			}
			if len(info.Levels) != 1 || info.Metadata.Depyramidized != prov {
				t.Errorf("info: %d levels, depyramidized %q; want 1, %q", len(info.Levels), info.Metadata.Depyramidized, prov)
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
			s, err := wsireader.OpenFile(in)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			d, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if len(d.AssociatedImages()) != len(s.AssociatedImages()) {
				t.Errorf("%d associated images, the source %d", len(d.AssociatedImages()), len(s.AssociatedImages()))
			}
			sameLevelTiles(t, s, d, 0, 0)
		})
	}

	t.Run("nothing to drop", func(t *testing.T) {
		one := filepath.Join(dir, "one.svs")
		if o, err := runCLI(bin, "depyramidize", "-o", one, svs); err != nil {
			t.Fatalf("%v\n%s", err, o)
		}
		r := depyrJSON(t, bin, "-o", filepath.Join(dir, "again.svs"), one)
		if r["nothing_to_drop"] != true || len(r["warnings"].([]any)) != 0 || r["dropped_bytes"].(float64) != 0 {
			t.Errorf("report %v", r)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		td := testdir(t)
		for _, c := range []struct{ in, want string }{
			{filepath.Join(td, "ndpi/CMU-1.ndpi"), "can't write ndpi"},
			{filepath.Join(td, "bif/OS-1.bif"), "BIF"},
			{svs, "already exists"},
		} {
			if _, err := os.Stat(c.in); err != nil {
				continue
			}
			out := filepath.Join(dir, "refused.svs")
			if c.in == svs {
				out = filepath.Join(dir, "one.svs")
			}
			o, err := runCLI(bin, "depyramidize", "--dry-run", "-o", out, c.in)
			if err == nil || !strings.Contains(o, c.want) {
				t.Errorf("%s: err %v, output %q; want a refusal saying %q", filepath.Base(c.in), err, o, c.want)
			}
		}
	})
}
