package none

import (
	"bytes"
	"testing"

	"github.com/wsilabs/wsitools/internal/codec"
)

func TestCopiesSamples(t *testing.T) {
	fac, err := codec.Lookup("none")
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := fac.NewEncoder(codec.LevelGeometry{}, codec.Quality{})
	if enc.TIFFCompressionTag() != 1 || enc.TIFFPhotometric() != codec.PhotometricRGB {
		t.Fatalf("tags: %d %d", enc.TIFFCompressionTag(), enc.TIFFPhotometric())
	}
	rgb := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 99}
	tile, err := enc.EncodeTile(rgb, 2, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tile, rgb[:12]) {
		t.Fatalf("got %v", tile)
	}
	rgb[0] = 0
	if tile[0] != 1 {
		t.Fatal("tile aliases the input buffer")
	}
	if _, err := enc.EncodeTile(rgb[:5], 2, 2, nil); err == nil {
		t.Fatal("short buffer accepted")
	}
}
