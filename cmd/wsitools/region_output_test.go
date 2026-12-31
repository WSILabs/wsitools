package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	xtiff "golang.org/x/image/tiff"
)

func TestRegionOutputKind(t *testing.T) {
	for path, want := range map[string]regionKind{
		"a.png": regionPNG, "a.PNG": regionPNG, "a.jpg": regionJPEG, "a.jpeg": regionJPEG,
		"a.tif": regionTIFF, "a.TIFF": regionTIFF,
	} {
		if got, err := regionOutputKind(path); err != nil || got != want {
			t.Errorf("regionOutputKind(%q) = %q, %v; want %q", path, got, err, want)
		}
	}
	for _, path := range []string{"a.bmp", "a", "a.webp"} {
		if _, err := regionOutputKind(path); err == nil {
			t.Errorf("regionOutputKind(%q) passed", path)
		}
	}
}

func TestRegionScaledSize(t *testing.T) {
	for _, c := range []struct {
		s            float64
		rw, rh, w, h int
	}{
		{0.5, 1000, 600, 500, 300},
		{0.3, 4096, 4015, 1229, 1205},
		{1, 7, 5, 7, 5},
		{0.0001, 100, 100, 1, 1},
	} {
		w, h, err := regionScaledSize(c.s, c.rw, c.rh)
		if err != nil || w != c.w || h != c.h {
			t.Errorf("--scale %g of %dx%d = %dx%d, %v; want %dx%d", c.s, c.rw, c.rh, w, h, err, c.w, c.h)
		}
	}
	for _, s := range []float64{0, -1, 1.01} {
		if _, _, err := regionScaledSize(s, 100, 100); err == nil {
			t.Errorf("--scale %g passed", s)
		}
	}
}

func TestRegionSizeOf(t *testing.T) {
	for _, c := range []struct {
		spec         string
		rw, rh, w, h int
	}{
		{"1000", 4096, 4015, 1000, 980},
		{"1000,500", 4096, 4015, 1000, 500},
		{"4096", 4096, 4015, 4096, 4015},
	} {
		w, h, err := regionSizeOf(c.spec, c.rw, c.rh)
		if err != nil || w != c.w || h != c.h {
			t.Errorf("--size %s of %dx%d = %dx%d, %v; want %dx%d", c.spec, c.rw, c.rh, w, h, err, c.w, c.h)
		}
	}
	for _, spec := range []string{"5000", "100,5000", "0", "a", "1,2,3", "-5"} {
		if _, _, err := regionSizeOf(spec, 4096, 4015); err == nil {
			t.Errorf("--size %s passed", spec)
		}
	}
}

func TestCheckRegionFitsJPEGLimit(t *testing.T) {
	if err := checkRegionFits(regionJPEG, regionJPEGMax+1, 10, 3); err == nil {
		t.Error("a JPEG wider than 65535 passed")
	}
	if err := checkRegionFits(regionTIFF, regionJPEGMax+1, 10, 3); err != nil {
		t.Errorf("a wide TIFF was refused: %v", err)
	}
}

// TestJPEGWithICC splits a profile over APP2 segments after JFIF's APP0,
// and the segments join back into the profile.
func TestJPEGWithICC(t *testing.T) {
	jfif := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0, 0xFF, 0xDA, 0xFF, 0xD9}
	profile := bytes.Repeat([]byte{1, 2, 3, 4, 5, 6, 7}, 20000) // 140,000 bytes: 3 segments
	out := jpegWithICC(jfif, profile)
	if !bytes.Equal(out[:20], jfif[:20]) {
		t.Fatal("SOI and APP0 aren't first")
	}
	var got []byte
	pos, n := 20, 0
	for out[pos] == 0xFF && out[pos+1] == 0xE2 {
		l := int(binary.BigEndian.Uint16(out[pos+2:]))
		seg := out[pos+4 : pos+2+l]
		if string(seg[:12]) != "ICC_PROFILE\x00" || int(seg[12]) != n+1 || seg[13] != 3 {
			t.Fatalf("segment %d header %q %d/%d", n, seg[:12], seg[12], seg[13])
		}
		got = append(got, seg[14:]...)
		pos += 2 + l
		n++
	}
	if n != 3 || !bytes.Equal(got, profile) {
		t.Errorf("%d segments; profile back: %v", n, bytes.Equal(got, profile))
	}
	if !bytes.Equal(out[pos:], jfif[20:]) {
		t.Error("the rest of the JPEG moved")
	}
}

// TestWriteFlatTIFF writes RGB and RGBA images that another TIFF reader
// decodes to the same pixels, with the profile kept.
func TestWriteFlatTIFF(t *testing.T) {
	for _, f := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
		const w, h = 301, 997 // several strips, odd sizes
		img := decoder.NewImageFormat(w, h, f)
		for i := range img.Pix {
			img.Pix[i] = byte(i*7 + i/w)
		}
		if f == decoder.RGBA8 {
			for i := 3; i < len(img.Pix); i += 4 {
				img.Pix[i] = 255 // opaque, so the decoded NRGBA keeps the values
			}
		}
		profile := []byte("an ICC profile, unique enough to find")
		path := filepath.Join(t.TempDir(), "out.tif")
		if err := writeFlatTIFF(path, img, profile); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(data, profile) {
			t.Error("no profile")
		}
		dec, err := xtiff.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%v: decode: %v", f, err)
		}
		spp := f.BytesPerPixel()
		for y := 0; y < h; y += 37 {
			for x := 0; x < w; x += 13 {
				r, g, b, _ := dec.At(x, y).RGBA()
				o := y*img.Stride + x*spp
				if byte(r>>8) != img.Pix[o] || byte(g>>8) != img.Pix[o+1] || byte(b>>8) != img.Pix[o+2] {
					t.Fatalf("%v: pixel (%d,%d) differs", f, x, y)
				}
			}
		}
		if dec.Bounds() != image.Rect(0, 0, w, h) {
			t.Errorf("bounds %v", dec.Bounds())
		}
	}
}
