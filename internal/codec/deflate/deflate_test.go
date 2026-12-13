package deflate

import (
	"bytes"
	"compress/zlib"
	"io"
	"testing"

	"github.com/wsilabs/wsitools/internal/codec"
)

func TestRoundTrip(t *testing.T) {
	for _, knobs := range []map[string]string{nil, {"level": "1"}, {"level": "9", "predictor": "1"}, {"predictor": "2"}} {
		fac, err := codec.Lookup("deflate")
		if err != nil {
			t.Fatal(err)
		}
		enc, err := fac.NewEncoder(codec.LevelGeometry{}, codec.Quality{Knobs: knobs})
		if err != nil {
			t.Fatal(err)
		}
		if enc.TIFFCompressionTag() != 8 || enc.TIFFPhotometric() != codec.PhotometricRGB {
			t.Fatalf("tags: %d %d", enc.TIFFCompressionTag(), enc.TIFFPhotometric())
		}
		const w, h = 64, 32
		rgb := make([]byte, w*h*3+5)
		for i := range rgb {
			rgb[i] = byte(i * 13 / 7)
		}
		tile, err := enc.EncodeTile(rgb, w, h, nil)
		if err != nil {
			t.Fatal(err)
		}
		zr, err := zlib.NewReader(bytes.NewReader(tile))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		if codec.TIFFPredictor(enc) == 2 {
			undoPredictor(got, w, h)
		} else if knobs["predictor"] != "1" {
			t.Fatalf("knobs %v: TIFFPredictor %d, want 2 by default", knobs, codec.TIFFPredictor(enc))
		}
		if !bytes.Equal(got, rgb[:w*h*3]) {
			t.Fatalf("knobs %v: round-trip mismatch", knobs)
		}
	}
}

func TestBadLevel(t *testing.T) {
	for _, v := range []string{"0", "10", "x"} {
		if _, err := (Factory{}).NewEncoder(codec.LevelGeometry{}, codec.Quality{Knobs: map[string]string{"level": v}}); err == nil {
			t.Errorf("level %q accepted", v)
		}
	}
}

func TestShortBuffer(t *testing.T) {
	enc, _ := (Factory{}).NewEncoder(codec.LevelGeometry{}, codec.Quality{})
	if _, err := enc.EncodeTile(make([]byte, 3), 4, 4, nil); err == nil {
		t.Fatal("short buffer accepted")
	}
}

// undoPredictor reverses TIFF Predictor 2 in place (as a TIFF reader does).
func undoPredictor(b []byte, w, h int) {
	for y := 0; y < h; y++ {
		row := b[y*w*3 : (y+1)*w*3]
		for i := 3; i < len(row); i++ {
			row[i] += row[i-3]
		}
	}
}
