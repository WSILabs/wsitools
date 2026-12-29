//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pyrInfo is info --json's levels and its depyramidize and pyramidize
// provenance.
type pyrInfo struct {
	Metadata struct {
		Depyramidized string `json:"depyramidized"`
		Pyramidized   string `json:"pyramidized"`
	} `json:"metadata"`
	Levels []struct {
		Width       int    `json:"width"`
		Height      int    `json:"height"`
		TileWidth   int    `json:"tile_width"`
		Compression string `json:"compression"`
		StoredBytes *int64 `json:"stored_bytes"`
		Quality     *struct {
			Colorspace      string `json:"colorspace"`
			QualityEstimate int    `json:"quality_estimate"`
		} `json:"quality"`
	} `json:"levels"`
}

func pyrInfoOf(t *testing.T, bin, path string) pyrInfo {
	t.Helper()
	o, err := runCLI(bin, "info", "--json", path)
	if err != nil {
		t.Fatalf("info: %v\n%s", err, o)
	}
	var i pyrInfo
	if err := json.Unmarshal([]byte(o), &i); err != nil {
		t.Fatalf("info --json: %v", err)
	}
	return i
}

// TestPyramidizeRestoresDepyramidized (wsitools#213): depyramidize, then
// pyramidize, gives back the source's levels: their sizes (even where the
// scanner rounded down), tile sizes, codec, colorspace and quality, encoded
// with the source's own tables; level 0 stays as stored. An IFE's layers
// come back too, 2x apart down to one tile (wsitools#225).
func TestPyramidizeRestoresDepyramidized(t *testing.T) {
	bin := buildOnce(t)
	dir := t.TempDir()
	for _, c := range []struct{ name, in, ext string }{
		{"svs", "svs/239551.svs", ".svs"},
		{"dicom", "dicom/Leica-4", ""},
		{"ife", "svs/CMU-1-Small-Region.svs", ".iris"}, // converted to IFE first
	} {
		t.Run(c.name, func(t *testing.T) {
			in := filepath.Join(testdir(t), c.in)
			if _, err := os.Stat(in); err != nil {
				t.Skip(c.in + " missing")
			}
			if c.name == "ife" {
				ife := filepath.Join(dir, "src.iris")
				if o, err := runCLI(bin, "convert", "--to", "ife", "-o", ife, in); err != nil {
					t.Fatalf("convert --to ife: %v\n%s", err, o)
				}
				in = ife
			}
			flat := filepath.Join(dir, "flat-"+c.name+c.ext)
			out := filepath.Join(dir, "pyr-"+c.name+c.ext)
			for _, args := range [][]string{{"depyramidize", "-o", flat, in}, {"pyramidize", "-o", out, flat}} {
				if o, err := runCLI(bin, args...); err != nil {
					t.Fatalf("%v: %v\n%s", args, err, o)
				}
			}
			src, got := pyrInfoOf(t, bin, in), pyrInfoOf(t, bin, out)
			if len(got.Levels) != len(src.Levels) {
				t.Fatalf("%d levels, the source %d", len(got.Levels), len(src.Levels))
			}
			for i := range src.Levels {
				s, g := src.Levels[i], got.Levels[i]
				if g.Width != s.Width || g.Height != s.Height || g.TileWidth != s.TileWidth || g.Compression != s.Compression {
					t.Errorf("L%d: %dx%d/%d %s, the source %dx%d/%d %s", i, g.Width, g.Height, g.TileWidth, g.Compression, s.Width, s.Height, s.TileWidth, s.Compression)
				}
				if s.Quality != nil && g.Quality != nil && (g.Quality.Colorspace != s.Quality.Colorspace || g.Quality.QualityEstimate != s.Quality.QualityEstimate) {
					t.Errorf("L%d: %s Q%d, the source %s Q%d", i, g.Quality.Colorspace, g.Quality.QualityEstimate, s.Quality.Colorspace, s.Quality.QualityEstimate)
				}
			}
			if s, g := src.Levels[0].StoredBytes, got.Levels[0].StoredBytes; s == nil || g == nil || *s != *g {
				t.Error("level 0's stored bytes differ from the source's")
			}
			if got.Metadata.Depyramidized != "" || !strings.Contains(got.Metadata.Pyramidized, " pyramidize from=record levels=") {
				t.Errorf("provenance: depyramidized %q, pyramidized %q", got.Metadata.Depyramidized, got.Metadata.Pyramidized)
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}
}

// TestPyramidizeFactors: without a record, --level-ratio or
// --level-factors names the levels; the dry run writes nothing and warns of
// a large smallest level; what can't be rebuilt is refused.
func TestPyramidizeFactors(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.tiff")
	if o, err := runCLI(bin, "convert", "--to", "tiff", "-o", src, in); err != nil {
		t.Fatalf("%v\n%s", err, o)
	}

	for _, c := range []struct {
		name string
		args []string
		want [][2]int
	}{
		{"ratio 2", []string{"--level-ratio", "2"}, [][2]int{{2220, 2967}, {1110, 1484}, {555, 742}, {278, 371}, {139, 186}}},
		{"factors 4,8", []string{"--level-factors", "4,8"}, [][2]int{{2220, 2967}, {555, 742}, {278, 371}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "")+".tiff")
			if o, err := runCLI(bin, append(append([]string{"pyramidize"}, c.args...), "-o", out, src)...); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			got := pyrInfoOf(t, bin, out)
			if len(got.Levels) != len(c.want) {
				t.Fatalf("%d levels, want %d", len(got.Levels), len(c.want))
			}
			for i, w := range c.want {
				if got.Levels[i].Width != w[0] || got.Levels[i].Height != w[1] {
					t.Errorf("L%d %dx%d, want %dx%d", i, got.Levels[i].Width, got.Levels[i].Height, w[0], w[1])
				}
			}
			if !strings.Contains(got.Metadata.Pyramidized, "from=flags") {
				t.Errorf("pyramidized %q", got.Metadata.Pyramidized)
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}

	t.Run("dry run", func(t *testing.T) {
		out := filepath.Join(dir, "dry.tiff")
		o, err := runCLI(bin, "pyramidize", "--level-factors", "2", "--dry-run", "--json", "-o", out, src)
		if err != nil {
			t.Fatalf("%v\n%s", err, o)
		}
		var rep struct {
			Kind     string   `json:"kind"`
			DryRun   bool     `json:"dry_run"`
			From     string   `json:"from"`
			Warnings []string `json:"warnings"`
			Levels   []struct {
				Factor int  `json:"factor"`
				Kept   bool `json:"kept"`
			} `json:"levels"`
		}
		if err := json.Unmarshal([]byte(o[strings.Index(o, "{"):]), &rep); err != nil {
			t.Fatalf("%v\n%s", err, o)
		}
		if rep.Kind != "pyramidize" || !rep.DryRun || rep.From != "flags" || len(rep.Levels) != 2 || !rep.Levels[0].Kept || rep.Levels[1].Factor != 2 {
			t.Errorf("report %+v", rep)
		}
		if _, err := os.Stat(out); err == nil {
			t.Error("the dry run wrote")
		}
		big := filepath.Join(dir, "big.tiff")
		if o, err := runCLI(bin, "convert", "--to", "tiff", "-o", big, filepath.Join(testdir(t), "svs/239551.svs")); err == nil {
			o, _ = runCLI(bin, "pyramidize", "--level-factors", "2", "--dry-run", "-o", filepath.Join(dir, "x.tiff"), big)
			if !strings.Contains(o, "the smallest level is 12000x4008") {
				t.Errorf("no warning of a large smallest level:\n%s", o)
			}
		}
	})

	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"no record", nil, "give --level-ratio or --level-factors"},
		{"both", []string{"--level-ratio", "2", "--level-factors", "4"}, "not both"},
		{"ratio 3", []string{"--level-ratio", "3"}, "isn't a power of 2"},
		{"factor 6", []string{"--level-factors", "6"}, "isn't a power of 2"},
		{"not increasing", []string{"--level-factors", "8,4"}, "increasing"},
	} {
		t.Run("refuse "+c.name, func(t *testing.T) {
			out := filepath.Join(dir, "refused.tiff")
			o, err := runCLI(bin, append(append([]string{"pyramidize"}, c.args...), "-o", out, src)...)
			if err == nil || !strings.Contains(o, c.want) {
				t.Errorf("%v\n%s", err, o)
			}
			if _, err := os.Stat(out); err == nil {
				t.Error("wrote the output")
			}
		})
	}
}
