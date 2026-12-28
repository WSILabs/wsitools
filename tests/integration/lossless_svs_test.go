//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLosslessSVSStaysLossless (wsitools#218): crop, downsample, a lossless
// crop and sparsify --rect keep a lossless SVS lossless (LZW, SVS's lossless
// codec, for an LZW or uncompressed source), where they once wrote JPEG; a
// lossless source into DICOM, which has no lossless codec wsitools writes,
// is refused rather than made JPEG.
func TestLosslessSVSStaysLossless(t *testing.T) {
	bin := buildOnce(t)
	lzw := filepath.Join(testdir(t), "svs/590_crop_lzw_imagescope.tif")
	raw := filepath.Join(testdir(t), "svs/590_crop_none_imagescope.tif")
	for _, p := range []string{lzw, raw} {
		if _, err := os.Stat(p); err != nil {
			t.Skip(filepath.Base(p) + " missing")
		}
	}
	dir := t.TempDir()
	codecs := func(t *testing.T, path string) []string {
		t.Helper()
		o, err := runCLI(bin, "info", "--json", path)
		if err != nil {
			t.Fatalf("info: %v\n%s", err, o)
		}
		var info struct {
			Format string `json:"format"`
			Levels []struct {
				Compression string `json:"compression"`
			} `json:"levels"`
		}
		if err := json.Unmarshal([]byte(o), &info); err != nil {
			t.Fatal(err)
		}
		if info.Format != "svs" {
			t.Errorf("format %s, want svs", info.Format)
		}
		var out []string
		for _, l := range info.Levels {
			out = append(out, l.Compression)
		}
		return out
	}
	for _, c := range []struct {
		name string
		in   string
		args []string
	}{
		{"crop lzw", lzw, []string{"crop", "--rect", "0,0,2000,2000"}},
		{"lossless crop lzw", lzw, []string{"crop", "--lossless", "--rect", "0,0,1500,1500"}},
		{"downsample lzw", lzw, []string{"downsample"}},
		{"downsample uncompressed", raw, []string{"downsample"}},
		{"sparsify --rect lzw", lzw, []string{"sparsify", "--rect", "0,0,1500,1500"}},
		{"convert --factor lzw", lzw, []string{"convert", "--factor", "2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-")+".svs")
			if o, err := runCLI(bin, append(append(append([]string{}, c.args...), "-o", out), c.in)...); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			got := codecs(t, out)
			if len(got) == 0 {
				t.Fatal("no levels")
			}
			for i, cc := range got {
				if cc != "lzw" {
					t.Errorf("level %d is %s, want lzw (all levels: %v)", i, cc, got)
				}
			}
			o, err := runCLI(bin, "dump-ifds", "--raw", "--raw-full", out)
			if err != nil {
				t.Fatal(err)
			}
			first := o[strings.Index(o, "(ImageDescription)"):]
			first = first[:strings.Index(first, "\n")]
			// Level 0's geometry (the line after the banner, up to its first
			// ';' or '|') ends with the codec token: "(256x256) LZW" for a
			// crop, "-> 1250x1215 LZW" for a downsample.
			geom := first[strings.Index(first, `\n`)+2:]
			if i := strings.IndexAny(geom, `;|"`); i >= 0 {
				geom = geom[:i]
			}
			if !strings.HasSuffix(geom, " LZW") {
				t.Errorf("level 0's geometry doesn't name LZW: %s", first)
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}
	t.Run("into dicom", func(t *testing.T) {
		out := filepath.Join(dir, "lzw-dicom")
		o, err := runCLI(bin, "convert", "--to", "dicom", "--factor", "2", "-o", out, lzw)
		if err == nil || !strings.Contains(o, "no lossless codec") {
			t.Errorf("%v\n%s", err, o)
		}
		if o, err := runCLI(bin, "convert", "--to", "dicom", "--factor", "2", "--codec", "jpeg", "-o", out, lzw); err != nil {
			t.Errorf("with --codec jpeg: %v\n%s", err, o)
		}
	})
}
