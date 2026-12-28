//go:build !nojxl

package jpegxl

import (
	"bytes"
	stdjpeg "image/jpeg"
	"os"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/jpegxl"

	"github.com/wsilabs/wsitools/internal/codec"
)

func TestJPEGXLEncoderRoundTrip(t *testing.T) {
	rgb := make([]byte, 256*256*3)
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			off := (y*256 + x) * 3
			rgb[off+0] = byte(x)
			rgb[off+1] = byte(y)
			rgb[off+2] = 128
		}
	}

	enc, err := (Factory{}).NewEncoder(codec.LevelGeometry{
		TileWidth: 256, TileHeight: 256,
		PixelFormat: codec.PixelFormatRGB8,
	}, codec.Quality{Knobs: map[string]string{"q": "85"}})
	if err != nil {
		t.Fatalf("NewEncoder: %v", err)
	}
	defer enc.Close()

	tile, err := enc.EncodeTile(rgb, 256, 256, nil)
	if err != nil {
		t.Fatalf("EncodeTile: %v", err)
	}
	if len(tile) == 0 {
		t.Fatal("encoded tile is empty")
	}
	if enc.TIFFCompressionTag() != 50002 {
		t.Errorf("TIFFCompressionTag: got %d, want 50002 (Adobe-allocated draft for JPEG-XL)", enc.TIFFCompressionTag())
	}

	// JPEG-XL codestream signature checks: FF 0A (codestream) OR an "JXL "
	// FourCC at bytes 4-7 (boxed container).
	if len(tile) < 12 {
		t.Fatal("tile too short for signature check")
	}
	hasJxlSignature := (tile[0] == 0xFF && tile[1] == 0x0A) ||
		(string(tile[4:8]) == "JXL ")
	if !hasJxlSignature {
		end := 16
		if end > len(tile) {
			end = len(tile)
		}
		t.Errorf("tile bytes don't start with a recognized JPEG-XL signature: % X", tile[:end])
	}
}

// TestJPEGXLLossless: q=100 (distance 0) is lossless, so a tile decodes back
// to exactly its pixels. libjxl refuses lossless without the original color
// profile (uses_original_profile).
func TestJPEGXLLossless(t *testing.T) {
	const w, h = 96, 64
	rgb := make([]byte, w*h*3)
	for i := range rgb {
		rgb[i] = byte(i * 7)
	}
	enc, err := (Factory{}).NewEncoder(codec.LevelGeometry{TileWidth: w, TileHeight: h, PixelFormat: codec.PixelFormatRGB8},
		codec.Quality{Knobs: map[string]string{"q": "100"}})
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	tile, err := enc.EncodeTile(rgb, w, h, nil)
	if err != nil {
		t.Fatalf("EncodeTile: %v", err)
	}
	fac, ok := decoder.Get("jpegxl")
	if !ok {
		t.Skip("no jpegxl decoder")
	}
	d := fac.New()
	defer d.Close()
	img, err := d.Decode(tile, decoder.DecodeOptions{Format: decoder.RGB8})
	if err != nil {
		t.Fatal(err)
	}
	for y := range h {
		if got, want := img.Pix[y*img.Stride:y*img.Stride+w*3], rgb[y*w*3:(y+1)*w*3]; !bytes.Equal(got, want) {
			t.Fatalf("row %d differs: lossless isn't", y)
		}
	}
}

// TestXYBKnob: xyb=false codes a lossy stream without XYB; lossless never
// uses it; a bad value is refused.
func TestXYBKnob(t *testing.T) {
	for _, c := range []struct {
		knobs map[string]string
		xyb   bool
	}{
		{map[string]string{"q": "85"}, true},
		{map[string]string{"q": "85", "xyb": "false"}, false},
		{map[string]string{"q": "100"}, false},
	} {
		enc, err := Factory{}.NewEncoder(codec.LevelGeometry{}, codec.Quality{Knobs: c.knobs})
		if err != nil {
			t.Fatal(err)
		}
		if got := enc.(*Encoder).XYB(); got != c.xyb {
			t.Errorf("%v: XYB %v, want %v", c.knobs, got, c.xyb)
		}
	}
	if _, err := (Factory{}).NewEncoder(codec.LevelGeometry{}, codec.Quality{Knobs: map[string]string{"xyb": "maybe"}}); err == nil {
		t.Error("xyb=maybe accepted")
	}
}

// TestRGBLossyAccuracy: a lossy stream coded without XYB stays close to its
// source in every channel. libjxl's VarDCT, coded in RGB at effort 7 or
// more, quantizes the first channel (X in XYB, red in RGB) as coarsely as
// XYB's X: this tile's dark nuclei came back up to about 100 levels off in
// red, and less distance made it worse. The tile is 3DHISTECH-1's (CC0)
// level-1 frame (1,0) of the JPEG XL DICOM samples (wsitools#185).
func TestRGBLossyAccuracy(t *testing.T) {
	jpg, err := os.ReadFile("testdata/3dhistech-1-nuclei.jpg")
	if err != nil {
		t.Fatal(err)
	}
	src, err := stdjpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		t.Fatal(err)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	rgb := make([]byte, 0, w*h*3)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := src.At(x, y).RGBA()
			rgb = append(rgb, byte(r>>8), byte(g>>8), byte(bl>>8))
		}
	}
	f, ok := decoder.Get("jpegxl")
	if !ok {
		t.Skip("no JPEG XL decoder in this build")
	}
	for _, knobs := range []map[string]string{
		{"xyb": "false"},
		{"xyb": "false", "distance": "0.5"},
		{"xyb": "false", "q": "85"},
		{"xyb": "false", "effort": "9"},
		{},
	} {
		enc, err := Factory{}.NewEncoder(codec.LevelGeometry{}, codec.Quality{Knobs: knobs})
		if err != nil {
			t.Fatal(err)
		}
		jxl, err := enc.EncodeTile(rgb, w, h, nil)
		if err != nil {
			t.Fatal(err)
		}
		d := f.New()
		img, err := d.Decode(jxl, decoder.DecodeOptions{Format: decoder.RGB8})
		d.Close()
		if err != nil {
			t.Fatal(err)
		}
		var worst [3]int
		var sum [3]int
		for y := range h {
			for x := range w {
				for c := range 3 {
					diff := int(img.Pix[y*img.Stride+x*3+c]) - int(rgb[(y*w+x)*3+c])
					diff = max(diff, -diff)
					worst[c] = max(worst[c], diff)
					sum[c] += diff
				}
			}
		}
		for c, name := range []string{"R", "G", "B"} {
			if mean := float64(sum[c]) / float64(w*h); worst[c] > 32 || mean > 3 {
				t.Errorf("%v: %s off by up to %d, mean %.2f; want at most 32, mean 3", knobs, name, worst[c], mean)
			}
		}
	}
}
