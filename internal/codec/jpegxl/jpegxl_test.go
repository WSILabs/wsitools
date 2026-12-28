//go:build !nojxl

package jpegxl

import (
	"bytes"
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
