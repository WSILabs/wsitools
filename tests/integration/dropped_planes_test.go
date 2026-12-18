//go:build integration

package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestWarnDroppedPlanes: convert, downsample and crop write the default plane
// only, so a DICOM Z-stack (an extended-depth-of-field pyramid beside a
// 5-plane Z-stack) warns that the Z-stack is left out, once per command. A
// plain brightfield slide doesn't warn, nor does a fluorescence one, which
// the command refuses.
func TestWarnDroppedPlanes(t *testing.T) {
	bin := buildOnce(t)
	dir := testdir(t)
	zstack := filepath.Join(dir, "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	svs := filepath.Join(dir, "svs", "CMU-1-Small-Region.svs")
	fluor := filepath.Join(dir, "ome-tiff", "retina_large_crop.ome.tiff")
	const want = "warning: the output holds only pyramid 0 (extended depth of field) of the input; " +
		"pyramid 1 (a Z-stack of 5 focal planes) is left out (choose another with --pyramid and --z)"
	out := t.TempDir()
	for _, tc := range []struct {
		name         string
		args         []string
		warns, fails bool
	}{
		{"convert svs", []string{"convert", "--to", "svs", "-o", filepath.Join(out, "z.svs"), zstack}, true, false},
		{"convert dicom", []string{"convert", "--to", "dicom", "-o", filepath.Join(out, "zd"), zstack}, true, false},
		{"downsample", []string{"downsample", "--factor", "2", "-o", filepath.Join(out, "zds"), zstack}, true, false},
		{"crop", []string{"crop", "--rect", "0,0,1024,1024", "-o", filepath.Join(out, "zc"), zstack}, true, false},
		{"crop lossless via convert", []string{"convert", "--to", "dicom", "--rect", "0,0,2048,2048", "--lossless", "-o", filepath.Join(out, "zl"), zstack}, true, false},
		{"convert brightfield", []string{"convert", "--to", "tiff", "-o", filepath.Join(out, "b.tiff"), svs}, false, false},
		{"convert fluorescence", []string{"convert", "--to", "tiff", "-o", filepath.Join(out, "f.tiff"), fluor}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := os.Stat(tc.args[len(tc.args)-1]); err != nil {
				t.Skip("fixture missing")
			}
			cmd := exec.Command(bin, tc.args...)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			if err := cmd.Run(); (err != nil) != tc.fails {
				t.Fatalf("%v: err %v, want failure %v\n%s", tc.args, err, tc.fails, stderr.String())
			}
			n := strings.Count(stderr.String(), "warning: the output holds only")
			switch {
			case tc.warns && (n != 1 || !strings.Contains(stderr.String(), want)):
				t.Errorf("want the warning once, got %d in:\n%s", n, stderr.String())
			case !tc.warns && n != 0:
				t.Errorf("warned:\n%s", stderr.String())
			}
		})
	}
}
