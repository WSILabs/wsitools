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

// TestOMETIFFZStackOutput: convert --to ome-tiff --z all writes every focal
// plane of the DICOM Z-stack crop as one OME Image that wsireader reads back
// with the same planes (pixel hash per plane), offsets and nominal plane.
// --pyramid all adds the EDF image as a second Image (it reads back as an
// ordinary pyramid: OME has no EDF flag). An OME-TIFF Z-stack (Bio-Formats'
// conversion of the same crop, with the PhysicalSizeZ it leaves out added,
// see wsireader#125) converts the same way.
func TestOMETIFFZStackOutput(t *testing.T) {
	bin := buildOnce(t)
	dcm := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(dcm); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	dir := t.TempDir()

	zOut := filepath.Join(dir, "z.ome.tiff")
	runWSI(t, bin, "convert", "--to", "ome-tiff", "--pyramid", "1", "--z", "all", "-o", zOut, dcm)
	info := runWSI(t, bin, "info", zOut)
	if !strings.Contains(info, "Focal planes: 5, -2 to 2 µm every 1 µm; nominal Z2") {
		t.Errorf("--z all output: want 5 focal planes 1 µm apart, nominal Z2:\n%s", info)
	}
	for z := 0; z < 5; z++ {
		zs := fmt.Sprint(z)
		if got, want := planeHash(t, bin, zOut, "--z", zs), planeHash(t, bin, dcm, "--pyramid", "1", "--z", zs); got != want {
			t.Errorf("--z all Z%d: pixel hash %s, want the source's %s", z, got, want)
		}
	}

	allOut := filepath.Join(dir, "all.ome.tiff")
	runWSI(t, bin, "convert", "--to", "ome-tiff", "--pyramid", "all", "-o", allOut, dcm)
	if got, want := planeHash(t, bin, allOut, "--pyramid", "0"), planeHash(t, bin, dcm, "--pyramid", "0"); got != want {
		t.Errorf("--pyramid all P0 (EDF): pixel hash %s, want %s", got, want)
	}
	for _, z := range []string{"0", "4"} {
		if got, want := planeHash(t, bin, allOut, "--pyramid", "1", "--z", z), planeHash(t, bin, dcm, "--pyramid", "1", "--z", z); got != want {
			t.Errorf("--pyramid all P1 Z%s: pixel hash %s, want %s", z, got, want)
		}
	}
	if info := runWSI(t, bin, "info", allOut); !strings.Contains(info, "Associated images:") {
		t.Errorf("--pyramid all: associated images missing:\n%s", info)
	}

	bf := filepath.Join(testdir(t), "ome-tiff", "3DHISTECH-ZSTACK-crop.ome.tiff")
	if _, err := os.Stat(bf); err != nil {
		t.Logf("ome-tiff/3DHISTECH-ZSTACK-crop.ome.tiff: fixture missing")
		return
	}
	bfOut := filepath.Join(dir, "bf.ome.tiff")
	runWSI(t, bin, "convert", "--to", "ome-tiff", "--z", "all", "--no-associated", "-o", bfOut, bf)
	for _, z := range []string{"0", "2", "4"} {
		got := planeHash(t, bin, bfOut, "--z", z)
		if want := planeHash(t, bin, bf, "--z", z); got != want {
			t.Errorf("OME-TIFF source Z%s: pixel hash %s, want %s", z, got, want)
		}
		// Bio-Formats copied the DICOM tiles, so the planes agree across all three.
		if want := planeHash(t, bin, dcm, "--pyramid", "1", "--z", z); got != want {
			t.Errorf("OME-TIFF source Z%s: pixel hash %s, want the DICOM plane's %s", z, got, want)
		}
	}
}

// TestOMETIFFZAllRefused: --z all into OME-TIFF copies tiles, so a
// re-encode, a reduction, a crop or a single level is refused, as is a
// downsample of an OME-TIFF Z-stack (which keeps its format), before any
// output is made.
func TestOMETIFFZAllRefused(t *testing.T) {
	bin := buildOnce(t)
	dcm := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(dcm); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	dst := filepath.Join(t.TempDir(), "out.ome.tiff")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"convert", "--to", "ome-tiff", "--codec", "jpeg"}, "can't be combined with --codec"},
		{[]string{"convert", "--to", "ome-tiff", "--factor", "2"}, "can't be combined with --factor"},
		{[]string{"convert", "--to", "ome-tiff", "--level", "1"}, "can't be combined with --level"},
		{[]string{"convert", "--to", "ome-tiff", "--rect", "0,0,1024,1024"}, "can't be combined with --rect"},
	} {
		args := append(append([]string{}, c.args...), "--pyramid", "1", "--z", "all", "-o", dst, dcm)
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err == nil || !strings.Contains(string(out), c.want) {
			t.Errorf("%v: err %v, output %q; want a refusal mentioning %q", c.args, err, out, c.want)
		}
		if _, err := os.Stat(dst); err == nil {
			t.Fatalf("%v wrote %s", c.args, dst)
		}
	}
	bf := filepath.Join(testdir(t), "ome-tiff", "3DHISTECH-ZSTACK-crop.ome.tiff")
	if _, err := os.Stat(bf); err != nil {
		t.Logf("ome-tiff/3DHISTECH-ZSTACK-crop.ome.tiff: fixture missing")
		return
	}
	out, err := exec.Command(bin, "downsample", "--factor", "2", "--z", "all", "-o", dst, bf).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "only from a plain convert") {
		t.Errorf("downsample --z all of an OME-TIFF: err %v, output %q; want a refusal", err, out)
	}
	if _, err := os.Stat(dst); err == nil {
		t.Fatalf("downsample --z all wrote %s", dst)
	}
}
