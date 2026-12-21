//go:build integration

package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// planeHash is the pixel hash of one pyramid and focal plane of path.
func planeHash(t *testing.T, bin, path string, args ...string) string {
	t.Helper()
	out := runWSI(t, bin, append(append([]string{"hash", "--mode", "pixel"}, args...), path)...)
	return strings.Fields(out)[0]
}

// ifd0Description is the ImageDescription line dump-ifds prints for path.
func ifd0Description(t *testing.T, bin, path string) string {
	t.Helper()
	for _, l := range strings.Split(runWSI(t, bin, "dump-ifds", "--raw", path), "\n") {
		if strings.Contains(l, "(ImageDescription)") {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// TestConvertOMETIFFToOMETIFF: an OME-TIFF source converts to an OME-TIFF
// that opens, with the selected plane's pixels intact. The source's OME-XML
// is kept only while it still describes the output (one single-plane image,
// then its associated images); a source with several focal planes or
// pyramids, or with associated images first (Leica), or one whose associated
// images are left out, gets a synthesized OME-XML. Before, such outputs named
// pages they didn't have, and no reader opened them.
func TestConvertOMETIFFToOMETIFF(t *testing.T) {
	bin := buildOnce(t)
	cases := []struct {
		file     string
		sel      []string // the plane convert writes by default
		keepDesc bool     // the source's OME-XML still describes the output
	}{
		{"3DHISTECH-ZSTACK-crop.ome.tiff", []string{"--z", "2"}, false},
		{"CMU-1-Small-Region.ome.tiff", nil, true},
		{"Leica-1.ome.tiff", []string{"--pyramid", "0"}, false},
		{"Leica-2.ome.tiff", []string{"--pyramid", "0"}, false},
	}
	dir := t.TempDir()
	for i, c := range cases {
		src := filepath.Join(testdir(t), "ome-tiff", c.file)
		if _, err := os.Stat(src); err != nil {
			t.Logf("%s: fixture missing", c.file)
			continue
		}
		want := planeHash(t, bin, src, c.sel...)
		for _, na := range []bool{false, true} {
			args := []string{"convert", "--to", "ome-tiff"}
			if na {
				args = append(args, "--no-associated")
			}
			out := filepath.Join(dir, fmt.Sprintf("%d-%v.ome.tiff", i, na))
			runWSI(t, bin, append(args, "-o", out, src)...)
			if b, err := exec.Command(bin, "info", out).CombinedOutput(); err != nil {
				t.Errorf("%s %v: output doesn't open: %v\n%s", c.file, args[3:], err, b)
				continue
			}
			if got := planeHash(t, bin, out); got != want {
				t.Errorf("%s %v: pixel hash %s, want the source plane's %s", c.file, args[3:], got, want)
			}
			if !na {
				kept := ifd0Description(t, bin, out) == ifd0Description(t, bin, src)
				if kept != c.keepDesc {
					t.Errorf("%s: source OME-XML kept = %v, want %v", c.file, kept, c.keepDesc)
				}
			}
		}
	}
}

// TestTiledAssociatedImagesKept: Bio-Formats tiles an OME-TIFF's label,
// overview and thumbnail, so they have no one stream to copy (wsireader
// v0.92.0 reads them by decoding). Every target keeps them, decoding them
// where it would otherwise copy the stream (DICOM, IFE).
func TestTiledAssociatedImagesKept(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "ome-tiff", "3DHISTECH-ZSTACK-crop.ome.tiff")
	if _, err := os.Stat(src); err != nil {
		t.Skip("fixture missing")
	}
	dir := t.TempDir()
	for _, to := range []string{"dicom", "ife", "svs", "cog-wsi", "ome-tiff"} {
		out := filepath.Join(dir, "out-"+to)
		runWSI(t, bin, "convert", "--to", to, "-o", out, src)
		info := runWSI(t, bin, "info", out)
		for _, typ := range []string{"label", "overview", "thumbnail"} {
			if !strings.Contains(info, "  "+typ+" ") {
				t.Errorf("convert --to %s: %s missing from the output:\n%s", to, typ, info)
			}
		}
	}
}

// TestOMETIFFZStackToDICOM: an OME-TIFF of RGB focal planes (wsireader
// v0.92.0; Bio-Formats' conversion of the DICOM Z-stack crop, with the
// PhysicalSizeZ it leaves out added, see wsireader#125) converts to a
// DICOM Z-stack with --z all, every plane's pixels intact and in order.
func TestOMETIFFZStackToDICOM(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "ome-tiff", "3DHISTECH-ZSTACK-crop.ome.tiff")
	if _, err := os.Stat(src); err != nil {
		t.Skip("fixture missing")
	}
	out := filepath.Join(t.TempDir(), "dcm")
	runWSI(t, bin, "convert", "--to", "dicom", "--z", "all", "-o", out, src)
	for z := 0; z < 5; z++ {
		zs := fmt.Sprint(z)
		if got, want := planeHash(t, bin, out, "--z", zs), planeHash(t, bin, src, "--z", zs); got != want {
			t.Errorf("Z%d: pixel hash %s, want the source's %s", z, got, want)
		}
	}
}
