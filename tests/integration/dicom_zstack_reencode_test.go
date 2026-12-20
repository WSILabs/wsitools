//go:build integration

package integration

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// meanAbsDiff is the mean absolute difference per sample of two
// same-size RGB8 regions.
func meanAbsDiff(t *testing.T, a, b *wsireaderImage) float64 {
	t.Helper()
	if a.w != b.w || a.h != b.h {
		t.Fatalf("regions %dx%d and %dx%d differ in size", a.w, a.h, b.w, b.h)
	}
	var sum float64
	for y := 0; y < a.h; y++ {
		ra, rb := a.pix[y*a.stride:y*a.stride+a.w*3], b.pix[y*b.stride:y*b.stride+b.w*3]
		for i := range ra {
			sum += math.Abs(float64(ra[i]) - float64(rb[i]))
		}
	}
	return sum / float64(a.w*a.h*3)
}

type wsireaderImage struct {
	w, h, stride int
	pix          []byte
}

// readPlaneRegion reads region r of level lv of focal plane z of pyramid p.
func readPlaneRegion(t *testing.T, s *wsireader.Slide, p, z, lv int, r wsireader.Region) *wsireaderImage {
	t.Helper()
	pyr, err := s.Pyramid(p)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := pyr.Plane(0, z)
	if err != nil {
		t.Fatal(err)
	}
	l, err := pl.Level(lv)
	if err != nil {
		t.Fatal(err)
	}
	img, err := l.ReadRegion(r)
	if err != nil {
		t.Fatal(err)
	}
	return &wsireaderImage{img.Width, img.Height, img.Stride, img.Pix}
}

// TestDICOMZStackReencode: every re-encoding route writes a Z-stack whose
// plane z is the source's plane z, re-encoded: --codec jpeg, the engine
// (--codec jpeg2000, --tile-size), downsample, and a lossy crop. Each
// output plane is nearer its own source plane than any other, so planes
// are neither mixed up nor duplicated, and the output is valid.
func TestDICOMZStackReencode(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	src, err := wsireader.OpenFile(zstack)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()

	full := wsireader.Region{Origin: wsireader.Point{X: 3840, Y: 1792}, Size: wsireader.Size{W: 512, H: 384}}
	half := wsireader.Region{Origin: wsireader.Point{X: 1920, Y: 896}, Size: wsireader.Size{W: 256, H: 192}}
	dir := t.TempDir()
	for _, c := range []struct {
		name  string
		args  []string
		srcLv int              // source level to compare with
		srcR  wsireader.Region // its region
		outR  wsireader.Region // the output L0 region showing the same pixels
	}{
		{"convert codec jpeg", []string{"convert", "--to", "dicom", "--codec", "jpeg"}, 0, full, full},
		{"convert codec jpeg2000", []string{"convert", "--to", "dicom", "--codec", "jpeg2000"}, 0, full, full},
		{"convert tile-size 512", []string{"convert", "--to", "dicom", "--tile-size", "512"}, 0, full, full},
		{"convert factor 2", []string{"convert", "--to", "dicom", "--factor", "2"}, 1, half, half},
		{"downsample", []string{"downsample", "--factor", "2"}, 1, half, half},
		{"crop", []string{"crop", "--rect", "3584,1536,1024,1024"}, 0, full,
			wsireader.Region{Origin: wsireader.Point{X: 256, Y: 256}, Size: full.Size}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dst := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-"))
			args := append(append([]string{}, c.args...), "--pyramid", "1", "--z", "all", "-o", dst, zstack)
			if o, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, o)
			}
			out, err := wsireader.OpenFile(dst)
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			p, err := out.Pyramid(0)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(p.FocalPlanes); n != 5 {
				t.Fatalf("%d focal planes, want 5", n)
			}
			srcPlanes := make([]*wsireaderImage, 5)
			for z := range srcPlanes {
				srcPlanes[z] = readPlaneRegion(t, src, 1, z, c.srcLv, c.srcR)
			}
			for z := 0; z < 5; z++ {
				got := readPlaneRegion(t, out, 0, z, 0, c.outR)
				best, bestD := -1, math.Inf(1)
				for sz, sp := range srcPlanes {
					if d := meanAbsDiff(t, got, sp); d < bestD {
						best, bestD = sz, d
					}
				}
				if best != z {
					t.Errorf("output plane %d is nearest source plane %d (mean diff %.2f)", z, best, bestD)
				}
			}
			vo, err := exec.Command(bin, "validate", "--json", dst).Output()
			if err != nil {
				t.Fatalf("validate: %v\n%s", err, vo)
			}
			var v struct {
				OK     bool `json:"ok"`
				Planes int  `json:"planes"`
			}
			if err := json.Unmarshal(vo, &v); err != nil || !v.OK || v.Planes != 5 {
				t.Errorf("validate: %s; want ok, 5 planes", vo)
			}
		})
	}
}

// TestDICOMPyramidAllReencode: --pyramid all through the engine (downsample)
// writes both pyramids, the EDF image (still saying how it was made) and
// the 5-plane Z-stack.
func TestDICOMPyramidAllReencode(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	dst := filepath.Join(t.TempDir(), "ds")
	if o, err := exec.Command(bin, "downsample", "--factor", "2", "--pyramid", "all", "-o", dst, zstack).CombinedOutput(); err != nil {
		t.Fatalf("downsample --pyramid all: %v\n%s", err, o)
	}
	out, err := wsireader.OpenFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	ps := out.Pyramids()
	if len(ps) != 2 {
		t.Fatalf("%d pyramids, want 2", len(ps))
	}
	if p := ps[0]; !p.ExtendedDepthOfField || p.EDFFocalPlanes != 5 || len(p.FocalPlanes) != 1 || p.Size().W != 4096 {
		t.Errorf("P0: EDF %v from %d planes, %d focal planes, width %d; want EDF from 5, 1, 4096",
			p.ExtendedDepthOfField, p.EDFFocalPlanes, len(p.FocalPlanes), p.Size().W)
	}
	if p := ps[1]; p.ExtendedDepthOfField || len(p.FocalPlanes) != 5 || p.Size().W != 4096 {
		t.Errorf("P1: EDF %v, %d focal planes, width %d; want a 5-plane Z-stack 4096 wide", p.ExtendedDepthOfField, len(p.FocalPlanes), p.Size().W)
	}
	if o, err := exec.Command(bin, "validate", dst).CombinedOutput(); err != nil {
		t.Errorf("validate: %v\n%s", err, o)
	}
}
