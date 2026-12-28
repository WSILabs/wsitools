//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// dcmValues is every value of tag tg in each .dcm file in dir, joined with
// a backslash as DICOM writes a multi-valued element, by file name.
func dcmValues(t *testing.T, dir string, tg tag.Tag) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".dcm" {
			continue
		}
		ds, err := dicom.ParseFile(filepath.Join(dir, e.Name()), nil, dicom.SkipPixelData())
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		if el, err := ds.FindElementByTag(tg); err == nil {
			if vs, ok := el.Value.GetValue().([]string); ok {
				out[e.Name()] = strings.Join(vs, `\`)
			}
		}
	}
	return out
}

// TestDICOMLossyHistory (wsitools#227): DICOM output keeps its source's
// lossy history. Lossy Image Compression stays "01" once any step was
// lossy, and Method and Ratio list every lossy step, earliest first.
//
// The cases:
//   - a copy of a DICOM slide carries its recorded history as it is (Leica-4
//     records ISO_10918_1 at a ratio of 10);
//   - a lossless re-encode of it lists that one step;
//   - a lossy re-encode of an SVS lists the SVS's JPEG step, at its stored
//     ratio, then its own.
func TestDICOMLossyHistory(t *testing.T) {
	bin := buildOnce(t)
	leica := filepath.Join(testdir(t), "dicom", "Leica-4")
	svs := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	dir := t.TempDir()
	for _, c := range []struct {
		name, in        string
		args            []string
		methods, ratio0 string // ratio0: the first ratio, "" for any number above 1
	}{
		{"leica copy", leica, nil, "ISO_10918_1", "10"},
		{"leica lossless jpegxl", leica, []string{"--codec", "jpegxl", "--quality", "100"}, "ISO_10918_1", "10"},
		{"svs jpeg re-encode", svs, []string{"--codec", "jpeg", "--quality", "80"}, `ISO_10918_1\ISO_10918_1`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := os.Stat(c.in); err != nil {
				t.Skipf("%s missing", c.in)
			}
			out := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-"))
			args := append([]string{"convert", "--to", "dicom", "-o", out}, c.args...)
			if o, err := runCLI(bin, append(args, c.in)...); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			lossy := dcmValues(t, out, tag.LossyImageCompression)
			methods := dcmValues(t, out, tag.LossyImageCompressionMethod)
			ratios := dcmValues(t, out, tag.LossyImageCompressionRatio)
			levels := 0
			for f, typ := range dcmValues(t, out, tag.ImageType) {
				if !strings.Contains(typ, "VOLUME") {
					continue // an associated image, labeled by its own coding
				}
				levels++
				r := strings.Split(ratios[f], `\`)
				if lossy[f] != "01" || methods[f] != c.methods || len(r) != strings.Count(c.methods, `\`)+1 {
					t.Errorf("%s: lossy %q, methods %q, ratios %q; want 01, %q", f, lossy[f], methods[f], ratios[f], c.methods)
					continue
				}
				if c.ratio0 != "" {
					if r[0] != c.ratio0 {
						t.Errorf("%s: first ratio %q, want %q", f, r[0], c.ratio0)
					}
				} else if v, err := strconv.ParseFloat(r[0], 64); err != nil || v <= 1 {
					t.Errorf("%s: first ratio %q, want a number above 1", f, r[0])
				}
			}
			if levels == 0 {
				t.Fatal("no VOLUME instance")
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}
}
