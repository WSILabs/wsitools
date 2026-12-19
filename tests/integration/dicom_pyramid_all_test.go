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

// TestDICOMPyramidAll: convert --to dicom --pyramid all copies the whole
// 3DHISTECH Z-stack crop, its extended-depth-of-field image and its 5-plane
// Z-stack, into one series: the output hashes the same as the source over
// every plane (sha256-pixel-v3), opens as the same two pyramids, and is
// valid.
func TestDICOMPyramidAll(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	dst := filepath.Join(t.TempDir(), "all")
	if o, err := exec.Command(bin, "convert", "--to", "dicom", "--pyramid", "all", "-o", dst, zstack).CombinedOutput(); err != nil {
		t.Fatalf("convert --pyramid all: %v\n%s", err, o)
	}

	digest := func(p string) string {
		out, err := exec.Command(bin, "hash", "--mode", "pixel", p).Output()
		if err != nil {
			t.Fatalf("hash %s: %v", p, err)
		}
		return strings.Fields(string(out))[0]
	}
	if got, want := digest(dst), digest(zstack); got != want || !strings.HasPrefix(got, "sha256-pixel-v3:") {
		t.Errorf("output digest %s, source %s; want the same v3 digest", got, want)
	}

	out, err := exec.Command(bin, "info", "--json", dst).Output()
	if err != nil {
		t.Fatalf("info: %v", err)
	}
	var info struct {
		Pyramids []struct {
			EDF         bool  `json:"extended_depth_of_field"`
			EDFPlanes   int   `json:"edf_focal_planes"`
			FocalPlanes []any `json:"focal_planes"`
		} `json:"pyramids"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		t.Fatal(err)
	}
	if n := len(info.Pyramids); n != 2 {
		t.Fatalf("%d pyramids, want 2", n)
	}
	if p := info.Pyramids[0]; !p.EDF || p.EDFPlanes != 5 || len(p.FocalPlanes) != 1 {
		t.Errorf("P0 EDF %v from %d planes, %d focal planes; want EDF from 5, 1", p.EDF, p.EDFPlanes, len(p.FocalPlanes))
	}
	if p := info.Pyramids[1]; p.EDF || len(p.FocalPlanes) != 5 {
		t.Errorf("P1 EDF %v, %d focal planes; want a 5-plane Z-stack", p.EDF, len(p.FocalPlanes))
	}

	if o, err := exec.Command(bin, "validate", dst).CombinedOutput(); err != nil {
		t.Errorf("validate: %v\n%s", err, o)
	}
}

// TestPyramidAllRefused: --pyramid all is refused where it can't be
// written, before any output is made.
func TestPyramidAllRefused(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	dst := filepath.Join(t.TempDir(), "out")
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"convert", "--to", "tiff", "--pyramid", "all"}, "only --to dicom"},
		{[]string{"convert", "--to", "dicom", "--pyramid", "all", "--z", "2"}, "drop --z 2"},
		{[]string{"convert", "--to", "dicom", "--pyramid", "all", "--level", "0"}, "drop --level"},
		{[]string{"convert", "--to", "dicom", "--pyramid", "all", "--codec", "jpeg"}, "--codec"},
		{[]string{"downsample", "--factor", "2", "--pyramid", "all"}, "downsample reads one pyramid"},
	}
	leica := filepath.Join(testdir(t), "ome-tiff", "Leica-2.ome.tiff")
	if _, err := os.Stat(leica); err == nil {
		cases = append(cases, struct {
			args []string
			want string
		}{[]string{"convert", "--to", "dicom", "--pyramid", "all"}, "at most two"})
	}
	for _, c := range cases {
		in := zstack
		if c.want == "at most two" {
			in = leica
		}
		args := append(append([]string{}, c.args...), "-o", dst, in)
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), c.want) {
			t.Errorf("%v: err %v, output %q; want a refusal mentioning %q", c.args, err, out, c.want)
		}
		if _, err := os.Stat(dst); err == nil {
			t.Fatalf("%v wrote %s", c.args, dst)
		}
	}
}
