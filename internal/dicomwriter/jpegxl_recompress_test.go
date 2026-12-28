//go:build !nojxl

package dicomwriter

import (
	"image"
	"testing"

	"github.com/wsilabs/wsitools/internal/codec"
	jpegcodec "github.com/wsilabs/wsitools/internal/codec/jpeg"
	"github.com/wsilabs/wsitools/internal/codec/jpegxl"
	"github.com/wsilabs/wsitools/internal/source"
)

// testJPEG encodes a w×h gradient as a standalone JPEG with knobs.
func testJPEG(t *testing.T, w, h int, knobs map[string]string) []byte {
	t.Helper()
	enc, err := jpegcodec.New(codec.LevelGeometry{}, codec.Quality{Knobs: knobs})
	if err != nil {
		t.Fatal(err)
	}
	rgb := make([]byte, w*h*3)
	for i := range rgb {
		rgb[i] = byte(i*7 + i/(w*3))
	}
	jpg, err := enc.EncodeStandalone(rgb, w, h)
	if err != nil {
		t.Fatal(err)
	}
	return jpg
}

// TestRecompressedJPEGColor (wsitools#214): a JPEG XL frame with JPEG
// reconstruction data is labeled JPEG XL JPEG Recompression (.111) with the
// JPEG's Photometric Interpretation, YBR_FULL as YBR_FULL_422 (.111 allows
// no YBR_FULL), and the JPEG's lossy method; a plain JPEG XL frame isn't.
func TestRecompressedJPEGColor(t *testing.T) {
	const w, h = 64, 64
	ts := image.Point{X: w, Y: h}
	for _, c := range []struct {
		name  string
		knobs map[string]string
		photo string
	}{
		{"420", map[string]string{"q": "90", "subsampling": "420"}, "YBR_FULL_422"},
		{"444", map[string]string{"q": "90", "subsampling": "444"}, "YBR_FULL_422"},
		{"rgb", map[string]string{"q": "90", "subsampling": "444", "colorspace": "rgb"}, "RGB"},
	} {
		t.Run(c.name, func(t *testing.T) {
			jpg := testJPEG(t, w, h, c.knobs)
			if c.name == "444" {
				// The JPEG itself is YBR_FULL, which .111 relabels.
				if d, err := codecColor(jpg, source.CompressionJPEG, nil, 1); err != nil || d.Photometric != "YBR_FULL" {
					t.Fatalf("the 4:4:4 JPEG is %q (%v), want YBR_FULL", d.Photometric, err)
				}
			}
			jxl, err := jpegxl.RecompressJPEG(jpg, w, h, 0)
			if err != nil {
				t.Fatal(err)
			}
			d, err := frameColor(jxl, source.CompressionJPEGXL, ts, nil, 10)
			if err != nil {
				t.Fatal(err)
			}
			if d.TransferSyntax != jpegxlRecompressionTS || d.Photometric != c.photo || !d.Lossy || d.LossyMethod != "ISO_10918_1" {
				t.Errorf("%+v, want .111 %s lossy ISO_10918_1", d, c.photo)
			}
			// The ratio is the JPEG's: smaller than the JPEG XL frames'.
			if want := 10 * float64(len(jxl)) / float64(len(jpg)); d.LossyRatio != want {
				t.Errorf("ratio %v, want %v", d.LossyRatio, want)
			}
		})
	}
	t.Run("plain", func(t *testing.T) {
		enc, err := jpegxl.Factory{}.NewEncoder(codec.LevelGeometry{}, codec.Quality{Knobs: map[string]string{"q": "85"}})
		if err != nil {
			t.Fatal(err)
		}
		rgb := make([]byte, w*h*3)
		jxl, err := enc.EncodeTile(rgb, w, h, nil)
		if err != nil {
			t.Fatal(err)
		}
		d, err := frameColor(jxl, source.CompressionJPEGXL, ts, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		if d.TransferSyntax != jpegxlTS {
			t.Errorf("a plain JPEG XL frame is %s, want %s", d.TransferSyntax, jpegxlTS)
		}
	})
}
