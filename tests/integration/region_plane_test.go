//go:build integration

package integration

import (
	"bytes"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// TestRegionPlane: region --pyramid and --z read the chosen focal plane of
// the 3DHISTECH DICOM Z-stack (pyramid 1, five planes), pixel for pixel;
// --image still works as the old name of --pyramid; planes differ; and an
// out-of-range plane fails naming what the slide holds.
func TestRegionPlane(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	out := t.TempDir()
	region := func(name string, flags ...string) ([]byte, error) {
		t.Helper()
		dst := filepath.Join(out, name+".png")
		args := append([]string{"region", "--level", "0", "--rect", "3840,1792,512,384", "-o", dst}, flags...)
		var stderr bytes.Buffer
		cmd := exec.Command(bin, append(args, zstack)...)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return []byte(stderr.String()), err
		}
		f, err := os.Open(dst)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		img, err := png.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		b := img.Bounds()
		pix := make([]byte, 0, b.Dx()*b.Dy()*3)
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				r, g, bl, _ := img.At(x, y).RGBA()
				pix = append(pix, byte(r>>8), byte(g>>8), byte(bl>>8))
			}
		}
		return pix, nil
	}
	mustRegion := func(name string, flags ...string) []byte {
		t.Helper()
		pix, err := region(name, flags...)
		if err != nil {
			t.Fatalf("region %v: %v\n%s", flags, err, pix)
		}
		return pix
	}

	src, err := wsireader.OpenFile(zstack)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	pyr, err := src.Pyramid(1)
	if err != nil {
		t.Fatal(err)
	}
	want := func(z int) []byte {
		t.Helper()
		pl, err := pyr.Plane(0, z)
		if err != nil {
			t.Fatal(err)
		}
		lv, err := pl.Level(0)
		if err != nil {
			t.Fatal(err)
		}
		img, err := lv.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: 3840, Y: 1792}, Size: wsireader.Size{W: 512, H: 384}}, wsireader.WithFormat(decoder.RGB8))
		if err != nil {
			t.Fatal(err)
		}
		return img.Pix
	}

	z3 := mustRegion("z3", "--pyramid", "1", "--z", "3")
	if !bytes.Equal(z3, want(3)) {
		t.Error("--pyramid 1 --z 3: pixels differ from pyramid 1's focal plane 3")
	}
	z0 := mustRegion("z0", "--pyramid", "1", "--z", "0")
	if !bytes.Equal(z0, want(0)) {
		t.Error("--pyramid 1 --z 0: pixels differ from pyramid 1's focal plane 0")
	}
	if bytes.Equal(z0, z3) {
		t.Error("focal planes 0 and 3 read the same pixels")
	}
	nominal := mustRegion("nominal", "--pyramid", "1")
	if !bytes.Equal(nominal, want(pyr.NominalFocalPlane)) {
		t.Errorf("--pyramid 1: pixels differ from the nominal focal plane Z%d", pyr.NominalFocalPlane)
	}
	if alias := mustRegion("alias", "--image", "1", "--z", "3"); !bytes.Equal(alias, z3) {
		t.Error("--image 1 --z 3 differs from --pyramid 1 --z 3")
	}

	for _, c := range []struct {
		name  string
		flags []string
		want  string
	}{
		{"z out of range", []string{"--pyramid", "1", "--z", "5"}, "5 focal planes (0–4)"},
		{"pyramid out of range", []string{"--pyramid", "2"}, "2 pyramids (0–1)"},
		{"image and pyramid", []string{"--image", "1", "--pyramid", "1"}, "pass only --pyramid"},
	} {
		t.Run(c.name, func(t *testing.T) {
			msg, err := region(c.name, c.flags...)
			if err == nil {
				t.Fatalf("region %v succeeded", c.flags)
			}
			if !strings.Contains(string(msg), c.want) {
				t.Errorf("region %v: stderr %q lacks %q", c.flags, msg, c.want)
			}
		})
	}
}
