//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsitools/internal/dicomedit"
)

// TestDICOMReversibleRoundTrip (wsitools#260): archiving a DICOM series as
// reversible JPEG XL joins its record after the one it inherits, and the
// restore gives back the pre-archive series: every instance's SOP Instance
// and Series UIDs, Instance Number, Image Type (RESAMPLED included),
// Derivation Description and Contributing Equipment. So pyramidize rebuilds
// a depyramidized level 0 from its restore, and a plain copy keeps its
// levels' RESAMPLED.
func TestDICOMReversibleRoundTrip(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "dicom", "Leica-4")
	if _, err := os.Stat(in); err != nil {
		t.Skip("Leica-4 missing")
	}
	dir := t.TempDir()
	p := func(n string) string { return filepath.Join(dir, n) }
	for _, args := range [][]string{
		{"sparsify", "-o", p("sparse"), in},
		{"depyramidize", "-o", p("l0"), p("sparse")},
		{"transcode", "--codec", "jpegxl", "--reversible", "-o", p("l0_jxl"), p("l0")},
		{"transcode", "--codec", "jpeg", "--reversible", "-o", p("l0_restored"), p("l0_jxl")},
		{"pyramidize", "-o", p("rebuilt"), p("l0_restored")},
		{"transcode", "--codec", "jpegxl", "--reversible", "-o", p("all_jxl"), p("sparse")},
		{"transcode", "--codec", "jpeg", "--reversible", "-o", p("all_restored"), p("all_jxl")},
		{"convert", "--to", "dicom", "-o", p("copy"), in},
	} {
		if o, err := runCLI(bin, args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, o)
		}
	}
	if d := dicomedit.DerivationDescription(p("l0_jxl")); !strings.Contains(d, " depyramidize ") || !strings.Contains(d, " | wsitools/") || !strings.Contains(d, " transcode reversible-jpegxl") {
		t.Errorf("the archive's Derivation Description %q, want depyramidize's record then the archive's", d)
	}
	for _, c := range [][2]string{{"l0", "l0_restored"}, {"sparse", "all_restored"}} {
		before, after := dicomedit.InstanceRecords(p(c[0]), false), dicomedit.InstanceRecords(p(c[1]), false)
		if len(before) == 0 || len(after) != len(before) {
			t.Fatalf("%s: %d records, %s: %d", c[0], len(before), c[1], len(after))
		}
		for k, b := range before {
			a := after[k]
			if a == nil || a.SOPInstanceUID != b.SOPInstanceUID || a.SeriesInstanceUID != b.SeriesInstanceUID ||
				a.InstanceNumber != b.InstanceNumber || !reflect.DeepEqual(a.ImageType, b.ImageType) ||
				(a.Derivation == nil) != (b.Derivation == nil) || (a.Contributing == nil) != (b.Contributing == nil) {
				t.Errorf("%s %v: restored %+v, pre-archive %+v", c[1], k, a, b)
				continue
			}
			if b.Derivation != nil && a.Derivation.Value.String() != b.Derivation.Value.String() {
				t.Errorf("%s %v: Derivation Description %v, pre-archive %v", c[1], k, a.Derivation.Value, b.Derivation.Value)
			}
		}
	}
	src, cp := dicomedit.VolumeImageTypes(dicomedit.InstanceRecords(in, false)), dicomedit.VolumeImageTypes(dicomedit.InstanceRecords(p("copy"), false))
	if len(cp) != 3 || !reflect.DeepEqual(cp, src) {
		t.Errorf("a plain copy's Image Types %v, the source's %v", cp, src)
	}
}
