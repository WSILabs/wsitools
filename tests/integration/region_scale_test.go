//go:build integration

package integration

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	xtiff "golang.org/x/image/tiff"
)

// decodeAny decodes a PNG, JPEG or TIFF file.
func decodeAny(t *testing.T, path string) image.Image {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var img image.Image
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg":
		img, err = jpeg.Decode(bytes.NewReader(b))
	case ".tif":
		img, err = xtiff.Decode(bytes.NewReader(b))
	default:
		img, _, err = image.Decode(bytes.NewReader(b))
	}
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(path), err)
	}
	return img
}

// TestRegionScaled (wsitools#137): region writes a level-0 rectangle at
// any size, never larger, as PNG, JPEG or TIFF, with the ICC profile
// where the format keeps one.
func TestRegionScaled(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	run := func(args ...string) (string, error) {
		return runCLI(bin, append(append([]string{"region"}, args...), in)...)
	}

	// --scale 0.3 of 1000x800 is 300x240, in every format; TIFF and PNG hold
	// the same pixels, JPEG close ones.
	for _, ext := range []string{".png", ".jpg", ".tif"} {
		out := filepath.Join(dir, "s"+ext)
		if o, err := run("--rect", "200,200,1000,800", "--scale", "0.3", "-f", "-o", out); err != nil {
			t.Fatalf("%s: %v\n%s", ext, err, o)
		}
		if b := decodeAny(t, out).Bounds(); b.Dx() != 300 || b.Dy() != 240 {
			t.Errorf("%s: %dx%d, want 300x240", ext, b.Dx(), b.Dy())
		}
	}
	png, tif := decodeAny(t, filepath.Join(dir, "s.png")), decodeAny(t, filepath.Join(dir, "s.tif"))
	for y := 0; y < 240; y += 7 {
		for x := 0; x < 300; x += 5 {
			if png.At(x, y) != tif.At(x, y) {
				r1, g1, b1, _ := png.At(x, y).RGBA()
				r2, g2, b2, _ := tif.At(x, y).RGBA()
				if r1 != r2 || g1 != g2 || b1 != b2 {
					t.Fatalf("TIFF pixel (%d,%d) isn't the PNG's", x, y)
				}
			}
		}
	}

	// --size W keeps the aspect ratio.
	out := filepath.Join(dir, "w.png")
	if o, err := run("--rect", "200,200,1000,800", "--size", "250", "-f", "-o", out); err != nil {
		t.Fatalf("--size: %v\n%s", err, o)
	}
	if b := decodeAny(t, out).Bounds(); b.Dx() != 250 || b.Dy() != 200 {
		t.Errorf("--size 250: %dx%d, want 250x200", b.Dx(), b.Dy())
	}

	// --resample lanczos differs from the default area average at 0.3.
	lz := filepath.Join(dir, "lz.png")
	if o, err := run("--rect", "200,200,1000,800", "--scale", "0.3", "--resample", "lanczos", "-f", "-o", lz); err != nil {
		t.Fatalf("--resample: %v\n%s", err, o)
	}
	if d := meanDiff(t, lz, filepath.Join(dir, "s.png")); d == 0 {
		t.Error("--resample lanczos gave the area average's pixels")
	}

	// Refused: enlarging, rgba JPEG, --quality outside JPEG, --resample
	// with --level.
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--rect", "0,0,100,100", "--scale", "2"}, "doesn't enlarge"},
		{[]string{"--rect", "0,0,100,100", "--size", "101"}, "doesn't enlarge"},
		{[]string{"--rect", "0,0,100,100", "--scale", "0.5", "--format", "rgba", "-o", filepath.Join(dir, "x.jpg")}, "JPEG has no alpha"},
		{[]string{"--rect", "0,0,100,100", "--scale", "0.5", "--quality", "80"}, "--quality applies to JPEG"},
		{[]string{"--level", "0", "--rect", "0,0,100,100", "--resample", "nearest"}, "--resample applies to"},
	} {
		args := append([]string{"-f"}, c.args...)
		if !strings.Contains(strings.Join(c.args, " "), "-o") {
			args = append(args, "-o", filepath.Join(dir, "x.png"))
		}
		o, err := run(args...)
		if err == nil || !strings.Contains(o, c.want) {
			t.Errorf("%v: want an error with %q, got %v\n%s", c.args, c.want, err, o)
		}
	}
}

// TestRegionScaledICC: under the default --icc embed, JPEG and TIFF output
// carry the slide's profile.
func TestRegionScaledICC(t *testing.T) {
	bin := buildOnce(t)
	in := iccSource(t)
	s, err := wsireader.OpenFile(in)
	if err != nil {
		t.Fatal(err)
	}
	profile := s.ICCProfile()
	s.Close()
	dir := t.TempDir()
	for _, ext := range []string{".jpg", ".tif"} {
		out := filepath.Join(dir, "icc"+ext)
		if o, err := runCLI(bin, "region", "--rect", "4000,4000,2048,2048", "--size", "500", "-f", "-o", out, in); err != nil {
			t.Fatalf("%s: %v\n%s", ext, err, o)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		// The profile's start and end, wherever the format splits it.
		if !bytes.Contains(b, profile[:4096]) || !bytes.Contains(b, profile[len(profile)-4096:]) {
			t.Errorf("%s: the slide's profile isn't in the file", ext)
		}
	}
}
