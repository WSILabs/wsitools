//go:build integration

package integration

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// assertL0BlockVerbatim checks that every level-0 tile of out decodes to
// exactly the pixels of source tile (stx0+x, sty0+y), at the source's tile
// size. Pixels rather than bytes: readers assemble a standalone tile
// differently (wsireader's SVS reader adds Aperio's APP14 marker, a DICOM
// frame is stored complete), but a re-encoded tile never decodes identically.
func assertL0BlockVerbatim(t *testing.T, srcPath, outPath string, stx0, sty0 int) {
	t.Helper()
	src, err := wsireader.OpenFile(srcPath)
	if err != nil {
		t.Fatalf("open %s: %v", srcPath, err)
	}
	defer src.Close()
	out, err := wsireader.OpenFile(outPath)
	if err != nil {
		t.Fatalf("open %s: %v", outPath, err)
	}
	defer out.Close()
	sl, ol := &src.Default().Levels[0], &out.Default().Levels[0]
	if ol.TileSize != sl.TileSize {
		t.Fatalf("%s: level-0 tile size %v, want the source's %v", outPath, ol.TileSize, sl.TileSize)
	}
	for y := 0; y < ol.Grid.H; y++ {
		for x := 0; x < ol.Grid.W; x++ {
			want, err := sl.DecodedTile(stx0+x, sty0+y)
			if err != nil {
				t.Fatalf("source tile %d,%d: %v", stx0+x, sty0+y, err)
			}
			got, err := ol.DecodedTile(x, y)
			if err != nil {
				t.Fatalf("%s tile %d,%d: %v", outPath, x, y, err)
			}
			if !bytes.Equal(got.Pix, want.Pix) {
				t.Fatalf("%s: level-0 tile %d,%d decodes differently from source tile %d,%d",
					outPath, x, y, stx0+x, sty0+y)
			}
		}
	}
}

// TestConvertRectLossless (wsitools#80): convert --rect --lossless crops into
// another container with the snapped level-0 tile block copied verbatim, and
// refuses up front where the target can't carry the source's tiles.
func TestConvertRectLossless(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs") // 240px JPEG tiles
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	dir := t.TempDir()

	// 300,300 snaps out to 240,240: source tile block origin (1,1).
	for _, to := range []string{"svs", "tiff", "ome-tiff", "cog-wsi", "dicom", "bif"} {
		out := filepath.Join(dir, "crop-"+to)
		runWSI(t, bin, "convert", "--to", to, "--rect", "300,300,1000,1000", "--lossless", "-q", "-f", "-o", out, src)
		assertL0BlockVerbatim(t, src, out, 1, 1)
	}

	// IFE needs 256px tiles: make a 256px JPEG source first.
	src256 := filepath.Join(dir, "src256.tiff")
	runWSI(t, bin, "convert", "--to", "tiff", "--tile-size", "256", "--codec", "jpeg", "-q", "-f", "-o", src256, src)
	ifeOut := filepath.Join(dir, "crop.ife")
	runWSI(t, bin, "convert", "--to", "ife", "--rect", "300,300,1000,1000", "--lossless", "-q", "-f", "-o", ifeOut, src256)
	assertL0BlockVerbatim(t, src256, ifeOut, 1, 1)

	// Refusals, before anything is written.
	lzw := filepath.Join(dir, "lzw.tiff")
	runWSI(t, bin, "convert", "--to", "tiff", "--codec", "lzw", "-q", "-f", "-o", lzw, src)
	for _, c := range []struct {
		name, in string
		args     []string
		want     string
	}{
		{"240px into ife", src, []string{"--to", "ife"}, "256px tiles"},
		{"lzw into dicom", lzw, []string{"--to", "dicom"}, "DICOM takes JPEG, JPEG 2000 or HTJ2K frames"},
		{"lzw into bif", lzw, []string{"--to", "bif"}, "BIF is a JPEG container"},
		{"with --codec", src, []string{"--to", "cog-wsi", "--codec", "jpeg"}, "drop --codec"},
		{"with --tile-size", src, []string{"--to", "cog-wsi", "--tile-size", "512"}, "drop --tile-size"},
		{"without --rect", src, []string{"--to", "cog-wsi"}, "needs --rect"},
	} {
		out := filepath.Join(dir, "refused")
		args := append([]string{"convert"}, c.args...)
		if c.name != "without --rect" {
			args = append(args, "--rect", "300,300,1000,1000")
		}
		args = append(args, "--lossless", "-f", "-o", out, c.in)
		b, err := exec.Command(bin, args...).CombinedOutput()
		if err == nil {
			t.Errorf("%s: succeeded, want a refusal", c.name)
			continue
		}
		if !strings.Contains(string(b), c.want) {
			t.Errorf("%s: want %q in the error, got:\n%s", c.name, c.want, b)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%s: wrote %s", c.name, out)
			_ = os.RemoveAll(out)
		}
	}
}
