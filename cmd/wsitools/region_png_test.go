package main

import (
	"bytes"
	"image"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// TestWritePNG (wsitools#282): the parallel PNG writer's file decodes with
// image/png to the same pixels, RGB as truecolor and RGBA with its alpha,
// for odd sizes, one row or column, and an image over pzlib's 1 MiB chunk
// (several IDATs); a profile lands in an iCCP chunk before the first IDAT.
func TestWritePNG(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	dir := t.TempDir()
	profile := bytes.Repeat([]byte("icc-profile-bytes "), 100)
	for _, c := range []struct {
		w, h int
		f    decoder.PixelFormat
	}{
		{1, 1, decoder.RGB8}, {17, 1, decoder.RGB8}, {1, 23, decoder.RGBA8},
		{333, 251, decoder.RGB8}, {700, 600, decoder.RGB8}, {513, 700, decoder.RGBA8},
	} {
		spp := c.f.BytesPerPixel()
		pix := make([]byte, c.w*c.h*spp)
		// Smooth gradients with noise, so every filter gets chosen somewhere.
		for y := 0; y < c.h; y++ {
			for x := 0; x < c.w; x++ {
				for s := 0; s < spp; s++ {
					pix[(y*c.w+x)*spp+s] = byte(x*(s+1) + y*(3-s) + rng.Intn(9))
				}
			}
		}
		img := &decoder.Image{Width: c.w, Height: c.h, Stride: c.w * spp, Format: c.f, Pix: pix}
		path := filepath.Join(dir, "t.png")
		if err := writePNG(path, img, profile); err != nil {
			t.Fatalf("%dx%d: %v", c.w, c.h, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if i, j := bytes.Index(data, []byte("iCCP")), bytes.Index(data, []byte("IDAT")); i < 0 || i > j {
			t.Errorf("%dx%d: no iCCP chunk before the first IDAT", c.w, c.h)
		}
		got, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%dx%d: decode: %v", c.w, c.h, err)
		}
		if got.Bounds() != image.Rect(0, 0, c.w, c.h) {
			t.Fatalf("%dx%d: decoded bounds %v", c.w, c.h, got.Bounds())
		}
		for y := 0; y < c.h; y++ {
			for x := 0; x < c.w; x++ {
				var px []byte
				switch g := got.(type) {
				case *image.RGBA:
					if spp != 3 {
						t.Fatalf("%dx%d: RGBA8 decoded without alpha", c.w, c.h)
					}
					px = g.Pix[g.PixOffset(x, y) : g.PixOffset(x, y)+3]
				case *image.NRGBA:
					if spp != 4 {
						t.Fatalf("%dx%d: RGB8 decoded with alpha", c.w, c.h)
					}
					px = g.Pix[g.PixOffset(x, y) : g.PixOffset(x, y)+4]
				default:
					t.Fatalf("%dx%d: decoded to %T", c.w, c.h, got)
				}
				want := pix[(y*c.w+x)*spp : (y*c.w+x+1)*spp]
				if !bytes.Equal(px, want) {
					t.Fatalf("%dx%d: pixel (%d,%d) = %v, want %v", c.w, c.h, x, y, px, want)
				}
			}
		}
	}
}

// TestPaeth checks the predictor against PNG's definition on every
// tie-breaking case.
func TestPaeth(t *testing.T) {
	for _, c := range []struct{ a, b, c, want byte }{
		{10, 20, 10, 20}, // p=20: pb=0
		{20, 10, 10, 20}, // p=20: pa=0
		{10, 10, 20, 10}, // pa == pb: a wins
		{0, 0, 0, 0},
		{255, 0, 255, 0},
		{100, 200, 150, 150}, // p=150: pc=0
	} {
		if got := paeth(c.a, c.b, c.c); got != c.want {
			t.Errorf("paeth(%d,%d,%d) = %d, want %d", c.a, c.b, c.c, got, c.want)
		}
	}
}
