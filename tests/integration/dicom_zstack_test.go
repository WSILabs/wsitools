//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestDICOMZStackOutput: convert --to dicom --pyramid 1 --z all writes the
// 3DHISTECH Z-stack's 5 focal planes as one DICOM Z-stack, which wsireader
// reads back as a 5-plane pyramid 1 µm apart, every plane pixel-identical to
// the source's and valid.
func TestDICOMZStackOutput(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	dst := filepath.Join(t.TempDir(), "z")
	if o, err := exec.Command(bin, "convert", "--to", "dicom", "--pyramid", "1", "--z", "all", "-o", dst, zstack).CombinedOutput(); err != nil {
		t.Fatalf("convert --z all: %v\n%s", err, o)
	}

	type plane struct {
		Pyramid       int     `json:"pyramid"`
		Z             int     `json:"z"`
		OffsetMicrons float64 `json:"offset_microns"`
		Hex           string  `json:"hex"`
	}
	planes := func(p string) []plane {
		out, err := exec.Command(bin, "hash", "--mode", "pixel", "--json", p).Output()
		if err != nil {
			t.Fatalf("hash %s: %v", p, err)
		}
		var r struct {
			Planes []plane `json:"planes"`
		}
		if err := json.Unmarshal(out, &r); err != nil {
			t.Fatal(err)
		}
		return r.Planes
	}
	var want []plane
	for _, p := range planes(zstack) {
		if p.Pyramid == 1 {
			p.Pyramid = 0 // the output holds the Z-stack alone
			want = append(want, p)
		}
	}
	got := planes(dst)
	if len(want) != 5 || len(got) != len(want) {
		t.Fatalf("output %d planes, source pyramid 1 %d; want 5 each", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("plane %d: output %+v, source %+v", i, got[i], want[i])
		}
	}

	out, err := exec.Command(bin, "validate", "--json", dst).Output()
	if err != nil {
		t.Fatalf("validate: %v\n%s", err, out)
	}
	var v struct {
		OK       bool  `json:"ok"`
		Planes   int   `json:"planes"`
		Findings []any `json:"findings"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	if !v.OK || v.Planes != 5 || len(v.Findings) != 0 {
		t.Errorf("validate: ok %v, %d planes, findings %v; want ok, 5, none", v.OK, v.Planes, v.Findings)
	}
}

// TestZAllRefused: --z all is refused wherever a Z-stack can't be written
// (a non-DICOM target, a lossless crop, a TILED_SPARSE tile order, a
// command that reads one plane), before any output is made.
func TestZAllRefused(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, "out")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"convert", "--to", "tiff"}, "only DICOM and OME-TIFF output"},
		{[]string{"convert", "--to", "svs", "--factor", "2"}, "only DICOM and OME-TIFF output"},
		{[]string{"convert", "--to", "dicom", "--tile-order", "hilbert"}, "TILED_FULL"},
		{[]string{"downsample", "--factor", "2", "--tile-order", "hilbert"}, "TILED_FULL"},
		{[]string{"crop", "--rect", "0,0,1024,1024", "--lossless"}, "--lossless"},
		{[]string{"convert", "--to", "tiff", "--rect", "0,0,1024,1024"}, "only DICOM and OME-TIFF output"},
	} {
		args := append(append([]string{}, c.args...), "--pyramid", "1", "--z", "all", "-o", dst, zstack)
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), c.want) {
			t.Errorf("%v: err %v, output %q; want a refusal mentioning %q", c.args, err, out, c.want)
		}
		if _, err := os.Stat(dst); err == nil {
			t.Fatalf("%v wrote %s", c.args, dst)
		}
	}
	out, err := exec.Command(bin, "region", "--level", "0", "--z", "all", "--x", "0", "--y", "0", "--w", "8", "--h", "8",
		"-o", filepath.Join(dir, "r.png"), zstack).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "region reads one focal plane") {
		t.Errorf("region --z all: err %v, output %q; want a refusal", err, out)
	}
}
