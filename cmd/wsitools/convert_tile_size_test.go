package main

import (
	"testing"

	"github.com/wsilabs/wsitools/internal/source"
)

func TestResolveTileSize(t *testing.T) {
	cases := []struct {
		name       string
		w, h, flag int
		want       int
	}{
		{"flag set wins", 256, 256, 512, 512},
		{"unset matches source", 240, 240, 0, 240},
		{"unset, no source tile -> 256", 0, 0, 0, 256},
		{"flag set even with no source tile", 0, 0, 1024, 1024},
		// wsitools#278: an MRXS's 340×256 tiles aren't square or a
		// multiple of 16.
		{"not square -> 256", 340, 256, 0, 256},
		{"not a multiple of 16 -> 256", 250, 250, 0, 256},
		{"flag wins over an unusable source", 340, 256, 512, 512},
	}
	for _, c := range cases {
		if got := resolveTileSize(c.w, c.h, c.flag); got != c.want {
			t.Errorf("%s: resolveTileSize(%d,%d,%d) = %d, want %d", c.name, c.w, c.h, c.flag, got, c.want)
		}
	}
}

// TestCheckTileSizeForTarget (wsitools#278): a TIFF-based target refuses
// a tile edge that isn't a multiple of 16; the others take any.
func TestCheckTileSizeForTarget(t *testing.T) {
	for _, c := range []struct {
		target string
		size   int
		ok     bool
	}{
		{"tiff", 300, false}, {"svs", 340, false}, {"ome-tiff", 250, false}, {"cog-wsi", 100, false}, {"bif", 1000, false},
		{"tiff", 0, true}, {"tiff", 256, true}, {"svs", 240, true}, {"bif", 1024, true},
		{"dzi", 254, true}, {"szi", 300, true}, {"dicom", 300, true},
	} {
		err := checkTileSizeForTarget(c.target, c.size)
		if (err == nil) != c.ok {
			t.Errorf("%s --tile-size %d: err %v, want ok=%v", c.target, c.size, err, c.ok)
		}
		if code, _ := classifyError(err, ""); err != nil && code != codeUsage {
			t.Errorf("%s --tile-size %d: code %q, want usage", c.target, c.size, code)
		}
	}
}

func TestReencodeCodecFor(t *testing.T) {
	if name, err := reencodeCodecFor(source.CompressionJPEG2000, "jpeg"); err != nil || name != "jpeg" {
		t.Errorf("explicit flag: got (%q,%v), want (jpeg,nil)", name, err)
	}
	if name, err := reencodeCodecFor(source.CompressionJPEG2000, ""); err != nil || name != "jpeg2000" {
		t.Errorf("jp2k source: got (%q,%v), want (jpeg2000,nil)", name, err)
	}
	if name, err := reencodeCodecFor(source.CompressionJPEG, ""); err != nil || name != "jpeg" {
		t.Errorf("jpeg source: got (%q,%v), want (jpeg,nil)", name, err)
	}
	// Lossless sources keep their codec (wsitools#18).
	for c, want := range map[source.Compression]string{
		source.CompressionLZW:     "lzw",
		source.CompressionDeflate: "deflate",
		source.CompressionNone:    "none",
	} {
		if name, err := reencodeCodecFor(c, ""); err != nil || name != want {
			t.Errorf("%v source, no --codec: got (%q,%v), want (%s,nil)", c, name, err, want)
		}
	}
	// A source codec with no encoder still needs an explicit --codec.
	if _, err := reencodeCodecFor(source.CompressionIrisProprietary, ""); err == nil {
		t.Error("iris source, no --codec: expected error, got nil")
	}
}
