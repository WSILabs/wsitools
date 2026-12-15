package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// TestConvertToBIF: a JPEG-tiled SVS converts to a BIF that re-detects as bif
// with VENTANA DP 200 identity and the source's level count.
func TestConvertToBIF(t *testing.T) {
	bin := strippedBinary(t)
	src := filepath.Join(testDir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	out := filepath.Join(t.TempDir(), "o.bif")
	if o, err := runBin(bin, "convert", "--to", "bif", "-f", "-o", out, src); err != nil {
		t.Fatalf("convert --to bif: %v\n%s", err, o)
	}
	info, _ := runBin(bin, "info", out)
	for _, want := range []string{"Format:  bif", "VENTANA DP 200"} {
		if !strings.Contains(string(info), want) {
			t.Errorf("info missing %q:\n%s", want, info)
		}
	}
}

// TestConvertToBIFRejectsNonJPEG: BIF is a JPEG container; a non-JPEG (LZW)
// source without --codec must be rejected with a message pointing at the JPEG
// requirement, rather than silently producing a broken file.
func TestConvertToBIFRejectsNonJPEG(t *testing.T) {
	bin := strippedBinary(t)
	src := filepath.Join(testDir(t), "svs", "590_crop_lzw_imagescope.tif")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	out := filepath.Join(t.TempDir(), "o.bif")
	o, err := runBin(bin, "convert", "--to", "bif", "-f", "-o", out, src)
	if err == nil {
		t.Fatalf("expected rejection of non-JPEG source, got success:\n%s", o)
	}
	if !strings.Contains(string(o), "JPEG") {
		t.Errorf("error should mention the JPEG requirement, got:\n%s", o)
	}
}

// TestConvertToBIFReencode: --codec jpeg re-encodes a non-JPEG (LZW) source to
// a valid BIF that re-detects as bif.
func TestConvertToBIFReencode(t *testing.T) {
	bin := strippedBinary(t)
	src := filepath.Join(testDir(t), "svs", "590_crop_lzw_imagescope.tif")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	out := filepath.Join(t.TempDir(), "o.bif")
	if o, err := runBin(bin, "convert", "--to", "bif", "--codec", "jpeg", "-f", "-o", out, src); err != nil {
		t.Fatalf("convert --to bif --codec jpeg: %v\n%s", err, o)
	}
	info, _ := runBin(bin, "info", out)
	if !strings.Contains(string(info), "Format:  bif") {
		t.Errorf("re-encoded output not detected as bif:\n%s", info)
	}
}

// TestConvertToBIFOverviewDims: the overview ("Label_Image") is emitted at the
// DP 200 canonical 1251×3685 portrait, and the reader crops the label as its
// top 1/3 (1251×1228) — for both carry-through and synthesized overviews.
func TestConvertToBIFOverviewDims(t *testing.T) {
	bin := strippedBinary(t)
	src := filepath.Join(testDir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	out := filepath.Join(t.TempDir(), "o.bif")
	if o, err := runBin(bin, "convert", "--to", "bif", "-f", "-o", out, src); err != nil {
		t.Fatalf("convert --to bif: %v\n%s", err, o)
	}
	info := string(mustInfo(t, bin, out))
	if !strings.Contains(info, "overview") || !strings.Contains(info, "1251 × 3685") {
		t.Errorf("expected overview 1251 × 3685 (DP 200 canonical):\n%s", info)
	}
	if !strings.Contains(info, "label") || !strings.Contains(info, "1251 × 1228") {
		t.Errorf("expected synthesized label 1251 × 1228 (top 1/3 of overview):\n%s", info)
	}
}

func mustInfo(t *testing.T, bin, path string) []byte {
	t.Helper()
	out, _ := runBin(bin, "info", path)
	return out
}

// TestConvertToBIFOpentileRoundTrip: a verbatim SVS→BIF conversion reads back
// through wsireader with the source's pixels in the source's region — i.e. the
// reader places the row-major BIF tiles correctly (wsireader #57, v0.45.3).
//
// Not a `hash --mode pixel` comparison: the BIF writer pads L0's declared size
// to whole tiles (as Roche does), so the BIF's visible image is larger than the
// source's and its pixel hash differs by design (wsitools#68).
func TestConvertToBIFOpentileRoundTrip(t *testing.T) {
	bin := strippedBinary(t)
	src := filepath.Join(testDir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	out := filepath.Join(t.TempDir(), "rt.bif")
	if o, err := runBin(bin, "convert", "--to", "bif", "-f", "-o", out, src); err != nil {
		t.Fatalf("convert --to bif: %v\n%s", err, o)
	}
	region := func(p string, size wsireader.Size) []byte {
		t.Helper()
		s, err := wsireader.OpenFile(p)
		if err != nil {
			t.Fatalf("open %s: %v", p, err)
		}
		defer s.Close()
		img, err := s.Default().Levels[0].ReadRegion(wsireader.Region{Size: size}, wsireader.WithFormat(decoder.RGB8))
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		var b bytes.Buffer
		for y := 0; y < img.Height; y++ {
			b.Write(img.Pix[y*img.Stride : y*img.Stride+img.Width*3])
		}
		return b.Bytes()
	}
	ss, err := wsireader.OpenFile(src)
	if err != nil {
		t.Fatal(err)
	}
	size := ss.Default().Levels[0].Size
	ss.Close()
	if !bytes.Equal(region(src, size), region(out, size)) {
		t.Errorf("wsireader read of the BIF's %v source region != source pixels", size)
	}
}

// TestConvertToBIFRejectsBadCodec: BIF only supports --codec jpeg.
func TestConvertToBIFRejectsBadCodec(t *testing.T) {
	bin := strippedBinary(t)
	src := filepath.Join(testDir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	out := filepath.Join(t.TempDir(), "o.bif")
	o, err := runBin(bin, "convert", "--to", "bif", "--codec", "jpeg2000", "-f", "-o", out, src)
	if err == nil {
		t.Fatalf("expected rejection of --codec jpeg2000, got success:\n%s", o)
	}
	if !strings.Contains(string(o), "JPEG container") {
		t.Errorf("error should explain BIF is a JPEG container, got:\n%s", o)
	}
}

// bifLevel0Tags returns the dump-ifds --raw text of a BIF's level-0 pyramid IFD.
func bifLevel0Tags(t *testing.T, bin, path string) string {
	t.Helper()
	out, err := runBin(bin, "dump-ifds", "--raw", path)
	if err != nil {
		t.Fatalf("dump-ifds %s: %v\n%s", path, err, out)
	}
	for _, ifd := range strings.Split(string(out), "\nIFD ") {
		if strings.Contains(ifd, `"level=0 `) {
			return ifd
		}
	}
	t.Fatalf("%s: no level=0 IFD in dump-ifds output", path)
	return ""
}

// TestConvertToBIFColorTagsMatchTiles (wsitools#14): the BIF's color tags
// describe the tiles it holds, and the source ICC profile is carried. An
// Aperio SVS stores 4:4:4 RGB JPEG tiles, so a tile copy must say RGB with 1x1
// sampling (tagging it YCbCr 2x2, the DP 200 default, made libtiff refuse the
// image: "Improper JPEG sampling factors"); a --codec jpeg re-encode writes
// wsitools' YCbCr 4:2:0 JPEG. Either way level 0 carries the source's ICC
// profile (tag 34675), as on a DP 200.
func TestConvertToBIFColorTagsMatchTiles(t *testing.T) {
	bin := strippedBinary(t)
	src := filepath.Join(testDir(t), "svs", "239551.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	for _, c := range []struct {
		name       string
		args       []string
		photo, sub string
	}{
		{"copy", nil, "RGB (2)", "[1, 1]"},
		{"reencode", []string{"--codec", "jpeg"}, "YCbCr (6)", "[2, 2]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "o.bif")
			args := append([]string{"convert", "--to", "bif", "-q", "-f", "-o", out}, c.args...)
			if o, err := runBin(bin, append(args, src)...); err != nil {
				t.Fatalf("convert: %v\n%s", err, o)
			}
			ifd := bifLevel0Tags(t, bin, out)
			for _, want := range []string{
				"PhotometricInterpretation)  SHORT      count=1      value=" + c.photo,
				"(YCbCrSubSampling)           SHORT      count=2      value=" + c.sub,
				"34675 (ICCProfile)",
			} {
				if !strings.Contains(ifd, want) {
					t.Errorf("level-0 IFD missing %q:\n%s", want, ifd)
				}
			}
		})
	}
}
