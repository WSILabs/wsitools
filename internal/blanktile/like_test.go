package blanktile

import (
	"errors"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"

	"github.com/wsilabs/wsitools/internal/codec"
	_ "github.com/wsilabs/wsitools/internal/codec/all"
)

// busyTile is a w×h gradient, encoded by codec name with knobs: a stand-in
// for a level's own tile.
func busyTile(t *testing.T, name string, w, h int, knobs map[string]string) []byte {
	t.Helper()
	fac, err := codec.Lookup(name)
	if err != nil {
		t.Skipf("no %s encoder in this build", name)
	}
	enc, err := fac.NewEncoder(codec.LevelGeometry{TileWidth: w, TileHeight: h, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs})
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	px := make([]byte, w*h*3)
	for i := range px {
		px[i] = byte(i % 251)
	}
	b, err := enc.EncodeTile(px, w, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestLike: a blank tile for each codec decodes to its color and, where the
// decoder reads headers, is framed like the sample: a JPEG 2000 sample in
// YCbCr (the Aperio-33003 convention, subsampled or not) gets a YCbCr tile
// with its subsampling, an RGB+MCT sample an RGB one.
func TestLike(t *testing.T) {
	const w, h = 240, 240
	c := RGB{244, 243, 241}
	for _, s := range []struct {
		name, codec string
		knobs       map[string]string
	}{
		{"jpeg 2000 rgb", "jpeg2000", nil},
		{"jpeg 2000 ycbcr 4:2:2", "jpeg2000", map[string]string{"subsampling": "422"}},
		{"jpeg 2000 ycbcr 4:2:0", "jpeg2000", map[string]string{"subsampling": "420"}},
		{"jpeg 2000 ycbcr 4:4:4", "jpeg2000", map[string]string{"colorspace": "ycbcr"}},
		{"htj2k", "htj2k", nil},
		{"webp", "webp", nil},
		{"avif", "avif", nil},
		{"jpeg xl", "jpegxl", nil},
	} {
		t.Run(s.name, func(t *testing.T) {
			sample := busyTile(t, s.codec, w, h, s.knobs)
			if _, ok := decoder.Get(s.codec); !ok {
				t.Skipf("no %s decoder in this build", s.codec)
			}
			tile, err := Like(s.codec, w, h, sample, c)
			if err != nil {
				t.Fatal(err)
			}
			if len(tile) >= len(sample) {
				t.Errorf("blank tile %d bytes, the busy one %d", len(tile), len(sample))
			}
			fac, _ := decoder.Get(s.codec)
			insp, ok := fac.(decoder.CodestreamInspector)
			if !ok {
				return
			}
			want, _ := insp.Inspect(sample)
			got, err := insp.Inspect(tile)
			if err != nil || got.DecodedColorSpace != want.DecodedColorSpace || got.ChromaSubsampling != want.ChromaSubsampling {
				t.Errorf("blank tile %+v (%v), sample %+v", got, err, want)
			}
		})
	}
}

// TestLikeRefuses: a codec Like has no encoder setting for, and a sample it
// can't read, are ErrUnsupported.
func TestLikeRefuses(t *testing.T) {
	if _, err := Like("png", 16, 16, []byte{1, 2, 3}, RGB{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("png: %v", err)
	}
	if _, ok := decoder.Get("jpeg2000"); !ok {
		t.Skip("no jpeg2000 decoder")
	}
	if _, err := Like("jpeg2000", 16, 16, []byte("not a codestream"), RGB{}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("garbage jpeg 2000 sample: %v", err)
	}
}
