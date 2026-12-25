package retile

import (
	"bytes"
	"testing"
)

// makeRGB returns an *RGBImage of size w×h where pixel (x,y) =
// (id, byte(x), byte(y)) — encodes id+col+row for traceable assertions.
func makeRGB(w, h int, id byte) *RGBImage {
	img := &RGBImage{Pix: make([]byte, w*h*3), Stride: w * 3, W: w, H: h}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*img.Stride + x*3
			img.Pix[i+0] = id
			img.Pix[i+1] = byte(x)
			img.Pix[i+2] = byte(y)
		}
	}
	return img
}

func TestBoxDownsample2xHalvesDimensions(t *testing.T) {
	dst := boxDownsample2x(makeRGB(8, 8, 0xAA))
	if dst.W != 4 || dst.H != 4 {
		t.Errorf("dst dims: %dx%d, want 4x4", dst.W, dst.H)
	}
}

func TestBoxDownsample2xAverages2x2(t *testing.T) {
	src := &RGBImage{Pix: make([]byte, 4*4*3), Stride: 4 * 3, W: 4, H: 4}
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			i := y*src.Stride + x*3
			src.Pix[i+0] = byte(y * 64)
			src.Pix[i+1] = byte(x * 64)
			src.Pix[i+2] = 100
		}
	}
	dst := boxDownsample2x(src)
	if dst.W != 2 || dst.H != 2 {
		t.Fatalf("dst dims: %dx%d, want 2x2", dst.W, dst.H)
	}
	i := 0
	if rr, gg, bb := dst.Pix[i+0], dst.Pix[i+1], dst.Pix[i+2]; rr != 32 || gg != 32 || bb != 100 {
		t.Errorf("dst(0,0) = R=%d G=%d B=%d; want R=32 G=32 B=100", rr, gg, bb)
	}
}

func TestBoxDownsample2xOddDimsRoundUp(t *testing.T) {
	dst := boxDownsample2x(makeRGB(9, 7, 0x11))
	if dst.W != 5 || dst.H != 4 {
		t.Errorf("dst dims: %dx%d, want 5x4 (ceil(9/2)×ceil(7/2))", dst.W, dst.H)
	}
}

// boxDownsample2xRef is the per-pixel 2×2 box average boxDownsample2x
// replaced (wsitools#143), kept as the reference it must match.
func boxDownsample2xRef(src *RGBImage) *RGBImage {
	w, h := (src.W+1)/2, (src.H+1)/2
	dst := &RGBImage{Pix: make([]byte, w*h*3), Stride: w * 3, W: w, H: h}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sx0, sy0 := x*2, y*2
			sx1, sy1 := min(sx0+1, src.W-1), min(sy0+1, src.H-1)
			for c := 0; c < 3; c++ {
				s := uint32(src.Pix[sy0*src.Stride+sx0*3+c]) + uint32(src.Pix[sy0*src.Stride+sx1*3+c]) +
					uint32(src.Pix[sy1*src.Stride+sx0*3+c]) + uint32(src.Pix[sy1*src.Stride+sx1*3+c])
				dst.Pix[y*dst.Stride+x*3+c] = byte((s + 2) / 4)
			}
		}
	}
	return dst
}

// TestBoxDownsample2xMatchesReference: the row-split box average equals the
// per-pixel one, for odd and even sizes and strips large enough to split
// across cores.
func TestBoxDownsample2xMatchesReference(t *testing.T) {
	for _, sz := range [][2]int{{1, 1}, {3, 1}, {1, 5}, {7, 9}, {256, 256}, {1001, 513}, {4097, 240}} {
		src := &RGBImage{Pix: make([]byte, sz[0]*sz[1]*3), Stride: sz[0] * 3, W: sz[0], H: sz[1]}
		for i := range src.Pix {
			src.Pix[i] = byte(i*7 + i/5)
		}
		got, want := boxDownsample2x(src), boxDownsample2xRef(src)
		if got.W != want.W || got.H != want.H || !bytes.Equal(got.Pix, want.Pix) {
			t.Errorf("%dx%d: row-split box average differs from the per-pixel one", sz[0], sz[1])
		}
	}
}

// TestBoxDownsample2xRounds: a 2×2 block averages rounded half up, as
// wsireader's resample.Box does (wsitools#183), and repeated halving keeps
// a mean instead of drifting down.
func TestBoxDownsample2xRounds(t *testing.T) {
	for _, c := range []struct {
		px   [4]byte
		want byte
	}{
		{[4]byte{1, 1, 1, 2}, 1}, // 1.25
		{[4]byte{1, 1, 2, 2}, 2}, // 1.5 rounds up
		{[4]byte{1, 2, 2, 2}, 2}, // 1.75; truncation gave 1
		{[4]byte{254, 255, 255, 255}, 255},
		{[4]byte{0, 0, 0, 1}, 0},
	} {
		src := &RGBImage{W: 2, H: 2, Stride: 6, Pix: make([]byte, 12)}
		for i, v := range c.px {
			src.Pix[i*3], src.Pix[i*3+1], src.Pix[i*3+2] = v, v, v
		}
		got := boxDownsample2x(src).Pix
		if got[0] != c.want || got[1] != c.want || got[2] != c.want {
			t.Errorf("%v: got %v, want %d", c.px, got[:3], c.want)
		}
	}

	// A 16×16 pattern of 100s and 101s (mean 100.5) halved four times.
	src := &RGBImage{W: 16, H: 16, Stride: 48, Pix: make([]byte, 16*16*3)}
	for i := range src.Pix {
		src.Pix[i] = byte(100 + (i/3)%2)
	}
	img := src
	for range 4 {
		img = boxDownsample2x(img)
	}
	if img.W != 1 || img.H != 1 || img.Pix[0] < 100 || img.Pix[0] > 101 {
		t.Errorf("after 4 halvings: %dx%d %v", img.W, img.H, img.Pix)
	}
}
