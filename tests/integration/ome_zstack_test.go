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

// TestOMETIFFZStackTransforms: a re-encode, a reduction, a re-tile and a
// crop into OME-TIFF write every focal plane, each plane the same pixels as
// the same command writes for that plane alone.
func TestOMETIFFZStackTransforms(t *testing.T) {
	bin := buildOnce(t)
	dcm := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(dcm); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	bf := filepath.Join(testdir(t), "ome-tiff", "3DHISTECH-ZSTACK-crop.ome.tiff")
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		args []string // the command without its plane selection, -o and input
		src  string
		pyr  []string // the pyramid of the Z-stack, for a DICOM source
	}{
		{"codec", []string{"convert", "--to", "ome-tiff", "--codec", "jpeg", "--quality", "80"}, dcm, []string{"--pyramid", "1"}},
		{"factor", []string{"convert", "--to", "ome-tiff", "--factor", "2"}, dcm, []string{"--pyramid", "1"}},
		{"tile-size", []string{"convert", "--to", "ome-tiff", "--tile-size", "512"}, dcm, []string{"--pyramid", "1"}},
		{"rect", []string{"convert", "--to", "ome-tiff", "--rect", "1000,1000,2000,1500"}, dcm, []string{"--pyramid", "1"}},
		{"downsample", []string{"downsample", "--factor", "2"}, bf, nil},
		{"crop", []string{"crop", "--rect", "1000,1000,2000,1500"}, bf, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := os.Stat(c.src); err != nil {
				t.Skipf("%s: fixture missing", c.src)
			}
			all := filepath.Join(dir, c.name+"-all.ome.tiff")
			one := filepath.Join(dir, c.name+"-z3.ome.tiff")
			run := func(out string, sel ...string) {
				args := append(append(append(append([]string{}, c.args...), c.pyr...), sel...), "-o", out, c.src)
				runWSI(t, bin, args...)
			}
			run(all, "--z", "all")
			run(one, "--z", "3")
			if info := runWSI(t, bin, "info", all); !strings.Contains(info, "Focal planes: 5, -2 to 2 µm every 1 µm; nominal Z2") {
				t.Errorf("want 5 focal planes 1 µm apart, nominal Z2:\n%s", info)
			}
			if got, want := planeHash(t, bin, all, "--z", "3"), planeHash(t, bin, one); got != want {
				t.Errorf("Z3: pixel hash %s, want the single-plane output's %s", got, want)
			}
		})
	}

	// --pyramid all with a crop: the EDF image and the Z-stack, both cropped.
	out := filepath.Join(dir, "rect-all-pyramids.ome.tiff")
	runWSI(t, bin, "convert", "--to", "ome-tiff", "--pyramid", "all", "--rect", "1000,1000,2000,1500", "-o", out, dcm)
	info := runWSI(t, bin, "info", out)
	if !strings.Contains(info, `"Extended depth of field"  2000 × 1500`) || !strings.Contains(info, "Focal planes: 5,") {
		t.Errorf("--pyramid all --rect: want the cropped EDF image and Z-stack:\n%s", info)
	}
}

// TestOMETIFFZAllRefused: --z all into OME-TIFF writes every plane's full
// pyramid, so --level is refused, as is a lossless crop (as for DICOM),
// before any output is made.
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
		{[]string{"convert", "--to", "ome-tiff", "--level", "1"}, "can't be combined with --level"},
		{[]string{"convert", "--to", "ome-tiff", "--rect", "0,0,1024,1024", "--lossless"}, "can't be combined with --lossless"},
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
}
