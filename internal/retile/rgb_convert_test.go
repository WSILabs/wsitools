package retile

import (
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// TestDecoderImageToRGB: RGB is aliased, RGBA loses its alpha, gray is
// replicated (a fluorescence channel once indexed past the end of its
// row, read as RGBA), and a format with no RGB8 conversion is an error.
func TestDecoderImageToRGB(t *testing.T) {
	rgb := &decoder.Image{Width: 2, Height: 1, Stride: 6, Format: decoder.RGB8, Pix: []byte{1, 2, 3, 4, 5, 6}}
	got, err := decoderImageToRGB(rgb)
	if err != nil || &got.Pix[0] != &rgb.Pix[0] {
		t.Fatalf("RGB8: want an alias, got %v %v", got, err)
	}
	for _, c := range []struct {
		name string
		img  *decoder.Image
		want []byte
	}{
		{"RGBA8", &decoder.Image{Width: 2, Height: 2, Stride: 8, Format: decoder.RGBA8,
			Pix: []byte{1, 2, 3, 9, 4, 5, 6, 9, 7, 8, 9, 9, 10, 11, 12, 9}},
			[]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}},
		{"Gray8", &decoder.Image{Width: 2, Height: 2, Stride: 3, Format: decoder.Gray8,
			Pix: []byte{10, 20, 0, 30, 40}},
			[]byte{10, 10, 10, 20, 20, 20, 30, 30, 30, 40, 40, 40}},
	} {
		got, err := decoderImageToRGB(c.img)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for y := 0; y < 2; y++ {
			if row := got.Pix[y*got.Stride : y*got.Stride+6]; string(row) != string(c.want[y*6:y*6+6]) {
				t.Errorf("%s row %d: got %v, want %v", c.name, y, row, c.want[y*6:y*6+6])
			}
		}
	}
	g16 := &decoder.Image{Width: 1, Height: 1, Stride: 2, Format: decoder.Gray16, Pix: []byte{0, 1}}
	if _, err := decoderImageToRGB(g16); !errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		t.Errorf("Gray16: want ErrUnsupportedPixelFormat, got %v", err)
	}
}
