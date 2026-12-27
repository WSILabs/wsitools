//go:build !nojxl

package jpegxl

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// withoutDigest is jxl with wsireader's 65-byte JPEG digest box taken out.
func withoutDigest(t *testing.T, jxl []byte) []byte {
	t.Helper()
	uuid := []byte{0, 0, 0, 65, 'u', 'u', 'i', 'd', 0xB2, 0x21, 0x43, 0xD6}
	i := bytes.Index(jxl, uuid)
	if i < 0 {
		t.Fatal("no digest box")
	}
	return append(bytes.Clone(jxl[:i]), jxl[i+65:]...)
}

// TestRecompressJPEG: each test tile (testdata/README.md) recompresses to
// JPEG XL that rebuilds the JPEG byte for byte, with reconstruction data
// and a digest.
func TestRecompressJPEG(t *testing.T) {
	for _, c := range []struct {
		name string
		w, h int
	}{
		{"aperio.jpg", 240, 240},    // 4:4:4, Adobe APP14 (component IDs 0, 1, 2)
		{"philips.jpg", 512, 512},   // 4:2:0, the referenced tables only
		{"nonsquare.jpg", 288, 160}, // a whole JPEG, not square
	} {
		t.Run(c.name, func(t *testing.T) {
			jpg := read(t, c.name)
			jxl, err := RecompressJPEG(jpg, c.w, c.h, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !wsijxl.HasJPEGReconstruction(jxl) {
				t.Error("no JPEG reconstruction data")
			}
			if !HasJPEGDigest(jxl) {
				t.Error("no JPEG digest")
			}
			back, err := wsijxl.ReconstructJPEG(jxl, c.w, c.h)
			if err != nil || !bytes.Equal(back, jpg) {
				t.Errorf("rebuilt %d bytes (err %v), want the %d-byte JPEG", len(back), err, len(jpg))
			}
			withoutDigest(t, jxl)
			t.Logf("%d → %d bytes", len(jpg), len(jxl))
		})
	}
}

// TestRecompressJPEGSmoothingOff: on libjxl 0.13, the result is cjxl
// 0.13's --jpeg_reconstruction_lfs=0 output plus the digest box, not its
// default (smoothing on for a 4:4:4 JPEG), which libjxl 0.11 and 0.12
// rebuild to another JPEG (wsireader#166).
func TestRecompressJPEGSmoothingOff(t *testing.T) {
	if !strings.HasPrefix(EncoderVersion(), "0.13.") {
		t.Skipf("the cjxl files are libjxl 0.13's; linked %s", EncoderVersion())
	}
	jxl, err := RecompressJPEG(read(t, "aperio.jpg"), 240, 240, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := withoutDigest(t, jxl)
	if !bytes.Equal(got, read(t, "aperio-cjxl013-lfs0.jxl")) {
		t.Error("not cjxl 0.13's smoothing-off output")
	}
	if bytes.Equal(got, read(t, "aperio-cjxl013.jxl")) {
		t.Error("smoothing is on")
	}
}

// TestRecompressJPEGNotReversible: a Philips tile spliced with all its
// level's tables defines an unused quantization table libjxl can't keep
// (wsireader.ReferencedJPEGTables exists for this): refused, not written.
func TestRecompressJPEGNotReversible(t *testing.T) {
	full, err := wsireader.SpliceJPEGTile(read(t, "philips.prefix"), read(t, "philips.body"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RecompressJPEG(full, 512, 512, 0); !errors.Is(err, ErrNotReversible) {
		t.Errorf("full splice: %v, want ErrNotReversible", err)
	}
	if _, err := RecompressJPEG([]byte("not a JPEG"), 8, 8, 0); !errors.Is(err, ErrNotReversible) {
		t.Errorf("not a JPEG: %v, want ErrNotReversible", err)
	}
}

func TestRecompressJPEGArgs(t *testing.T) {
	jpg := read(t, "aperio.jpg")
	if _, err := RecompressJPEG(jpg, 240, 240, 10); err == nil {
		t.Error("effort 10 accepted")
	}
	if _, err := RecompressJPEG(nil, 240, 240, 0); err == nil {
		t.Error("empty JPEG accepted")
	}
	// The wrong size fails the check rather than returning unverified bytes.
	if _, err := RecompressJPEG(jpg, 240, 239, 0); err == nil {
		t.Error("the wrong size accepted")
	}
	for _, effort := range []int{1, 9} {
		if _, err := RecompressJPEG(jpg, 240, 240, effort); err != nil {
			t.Errorf("effort %d: %v", effort, err)
		}
	}
}

// TestRecompressJPEGStdlib: a 4:2:0 JFIF JPEG from Go's encoder.
func TestRecompressJPEGStdlib(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for y := 0; y < 48; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 5), 128, 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	if _, err := RecompressJPEG(b.Bytes(), 64, 48, 0); err != nil {
		t.Fatal(err)
	}
}

func TestEncoderVersion(t *testing.T) {
	if v := EncoderVersion(); strings.Count(v, ".") != 2 || v == "0.0.0" {
		t.Errorf("EncoderVersion() = %q", v)
	}
}
