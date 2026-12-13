package lzw

import (
	"bytes"
	"io"
	"math/rand"
	"testing"

	xlzw "golang.org/x/image/tiff/lzw"

	"github.com/wsilabs/wsitools/internal/codec"
)

func decode(t *testing.T, enc []byte) []byte {
	t.Helper()
	r := xlzw.NewReader(bytes.NewReader(enc), xlzw.MSB, 8)
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("x/image/tiff/lzw decode: %v", err)
	}
	return got
}

// TestRoundTrip decodes with x/image's TIFF LZW reader (the libtiff dialect)
// across inputs that exercise every code width, table clears, and short tails.
func TestRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	random := func(n int) []byte { b := make([]byte, n); r.Read(b); return b }
	lowEntropy := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(r.Intn(4) * 60)
		}
		return b
	}
	gradient := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i / 97)
		}
		return b
	}
	cases := map[string][]byte{
		"empty":        {},
		"one":          {42},
		"two":          {1, 2},
		"run":          bytes.Repeat([]byte{7}, 100000),
		"random-small": random(300),
		"random-tile":  random(256 * 256 * 3),
		"lowent-tile":  lowEntropy(256 * 256 * 3),
		"gradient":     gradient(512 * 512 * 3),
	}
	// Lengths around each width change and the clear point.
	for _, n := range []int{253, 254, 255, 256, 257, 509, 510, 511, 512, 1021, 1022, 1023, 2045, 2046, 2047, 4090, 4093, 4094, 4095, 4096, 9000} {
		cases["random-"+itoa(n)] = random(n)
	}
	for name, src := range cases {
		got := decode(t, Encode(nil, src))
		if !bytes.Equal(got, src) {
			t.Errorf("%s: round-trip mismatch (%d bytes in, %d out)", name, len(src), len(got))
		}
	}
}

// TestEveryPrefixLength guards the EOI width edge: every input length up to
// past the first two width changes must round-trip.
func TestEveryPrefixLength(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	src := make([]byte, 1300)
	r.Read(src)
	for n := 0; n <= len(src); n++ {
		if got := decode(t, Encode(nil, src[:n])); !bytes.Equal(got, src[:n]) {
			t.Fatalf("length %d: round-trip mismatch", n)
		}
	}
}

func TestEncoderInterface(t *testing.T) {
	fac, err := codec.Lookup("lzw")
	if err != nil {
		t.Fatal(err)
	}
	// Default: Predictor 2 (wsitools#67); predictor=1: none.
	for _, c := range []struct {
		knobs map[string]string
		pred  uint16
	}{{nil, 2}, {map[string]string{"predictor": "1"}, 0}} {
		enc, err := fac.NewEncoder(codec.LevelGeometry{TileWidth: 16, TileHeight: 8}, codec.Quality{Knobs: c.knobs})
		if err != nil {
			t.Fatal(err)
		}
		if enc.TIFFCompressionTag() != 5 || enc.TIFFPhotometric() != codec.PhotometricRGB {
			t.Fatalf("tags: compression %d photometric %d", enc.TIFFCompressionTag(), enc.TIFFPhotometric())
		}
		if got := codec.TIFFPredictor(enc); got != c.pred {
			t.Fatalf("knobs %v: TIFFPredictor %d, want %d", c.knobs, got, c.pred)
		}
		rgb := make([]byte, 16*8*3+10) // extra bytes past w*h*3 must be ignored
		for i := range rgb {
			rgb[i] = byte(i * 7)
		}
		tile, err := enc.EncodeTile(rgb, 16, 8, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := decode(t, tile)
		if c.pred == 2 {
			undoPredictor(got, 16, 8)
		}
		if !bytes.Equal(got, rgb[:16*8*3]) {
			t.Fatalf("knobs %v: tile round-trip mismatch", c.knobs)
		}
		if _, err := enc.EncodeTile(rgb[:10], 16, 8, nil); err == nil {
			t.Fatal("short buffer accepted")
		}
	}
	if _, err := fac.NewEncoder(codec.LevelGeometry{}, codec.Quality{Knobs: map[string]string{"predictor": "3"}}); err == nil {
		t.Fatal("predictor=3 accepted")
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

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
