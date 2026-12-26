//go:build integration

package integration

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
)

// levelTables is a level's JPEGTables tag (347), or nil.
func levelTables(l *wsireader.Level) []byte {
	if tags, ok := l.TIFFTags(); ok {
		if t, ok := tags.Tag(347); ok {
			return t.Raw
		}
	}
	return nil
}

// body is the stored bytes of l's tile (x, y).
func body(t *testing.T, l *wsireader.Level, x, y int) []byte {
	t.Helper()
	buf := make([]byte, l.TileBodyMaxSize())
	n, err := l.TileBodyInto(x, y, buf)
	if err != nil {
		t.Fatalf("L%d (%d,%d): %v", l.Index, x, y, err)
	}
	return buf[:n]
}

// TestCopyKeepsJPEGTables (WSILabs/wsitools#192): a tile copy stores JPEG
// tiles abbreviated, as the source stores them, with the source's
// JPEGTables. Into SVS from an SVS the stored tiles are the source's bytes
// and the file is no larger; into TIFF, OME-TIFF and COG-WSI each tile
// gains only the Adobe APP14 marker the SVS reader adds, so it decodes as
// RGB without it. A YCbCr source keeps its bytes into TIFF and goes
// standalone into SVS, whose reader would decode it as RGB. The pixels
// stay the source's throughout.
func TestCopyKeepsJPEGTables(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	src, err := wsireader.OpenFile(in)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	sl := src.Default().Levels
	inHash := pixelHash(t, bin, in)

	for _, c := range []struct{ to, ext string }{
		{"svs", ".svs"}, {"tiff", ".tiff"}, {"ome-tiff", ".ome.tiff"}, {"cog-wsi", ".tiff"},
	} {
		t.Run(c.to, func(t *testing.T) {
			out := filepath.Join(dir, "copy-"+c.to+c.ext)
			if o, err := runCLI(bin, "convert", "--to", c.to, "-o", out, in); err != nil {
				t.Fatalf("convert: %v\n%s", err, o)
			}
			dst, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatal(err)
			}
			defer dst.Close()
			dl := dst.Default().Levels
			if len(dl) != len(sl) {
				t.Fatalf("%d levels, want %d", len(dl), len(sl))
			}
			for i := range sl {
				if !bytes.Equal(levelTables(&dl[i]), levelTables(&sl[i])) {
					t.Fatalf("L%d: JPEGTables differ from the source's", i)
				}
				g := sl[i].Grid
				for y := range g.H {
					for x := range g.W {
						sb, ob := body(t, &sl[i], x, y), body(t, &dl[i], x, y)
						if c.to == "svs" {
							if !bytes.Equal(ob, sb) {
								t.Fatalf("L%d (%d,%d): stored tile differs from the source's", i, x, y)
							}
							continue
						}
						// The source's bytes with one segment before SOS.
						sos := bytes.Index(sb, []byte{0xFF, 0xDA})
						k := len(ob) - len(sb)
						if sos < 0 || k <= 0 || k > 32 || !bytes.Equal(ob[:sos], sb[:sos]) || !bytes.Equal(ob[sos+k:], sb[sos:]) ||
							!bytes.Equal(ob[sos:sos+2], []byte{0xFF, 0xEE}) {
							t.Fatalf("L%d (%d,%d): stored tile isn't the source's plus an APP14 marker (%d → %d bytes)", i, x, y, len(sb), len(ob))
						}
					}
				}
			}
			if c.to == "svs" {
				if a, b := fileSize(t, in), fileSize(t, out); b > a+4096 {
					t.Errorf("SVS copy is %d bytes, the source %d", b, a)
				}
			}
			if h := pixelHash(t, bin, out); h != inHash {
				t.Errorf("pixels %s, the source's %s", h, inHash)
			}
		})
	}

	t.Run("ycbcr", func(t *testing.T) {
		ycc := filepath.Join(dir, "ycc.tiff")
		if o, err := runCLI(bin, "convert", "--to", "tiff", "--codec", "jpeg", "-o", ycc, in); err != nil {
			t.Fatalf("build the source: %v\n%s", err, o)
		}
		ys, err := wsireader.OpenFile(ycc)
		if err != nil {
			t.Fatal(err)
		}
		defer ys.Close()
		yl := ys.Default().Levels[0]
		if levelTables(&yl) == nil {
			t.Fatal("the re-encoded source has no JPEGTables")
		}
		want := pixelHash(t, bin, ycc)
		for _, to := range []string{"tiff", "svs"} {
			out := filepath.Join(dir, "ycc-copy."+to)
			if o, err := runCLI(bin, "convert", "--to", to, "-o", out, ycc); err != nil {
				t.Fatalf("convert --to %s: %v\n%s", to, err, o)
			}
			d, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatal(err)
			}
			dl := d.Default().Levels[0]
			tables, b := levelTables(&dl), body(t, &dl, 0, 0)
			sb := body(t, &yl, 0, 0)
			d.Close()
			switch to {
			case "tiff":
				if !bytes.Equal(tables, levelTables(&yl)) || !bytes.Equal(b, sb) {
					t.Errorf("into TIFF: tables or tile (0,0) differ from the source's")
				}
			case "svs":
				if tables != nil || len(b) <= len(sb) {
					t.Errorf("into SVS: want standalone tiles and no JPEGTables (tables %d bytes, tile %d bytes, source tile %d)", len(tables), len(b), len(sb))
				}
			}
			if h := pixelHash(t, bin, out); h != want {
				t.Errorf("into %s: pixels %s, the source's %s", to, h, want)
			}
		}
	})
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

// TestCopyPhilipsBuiltTiles: the background tiles a Philips TIFF leaves out
// (wsireader fills them with a white tile) are stored once per level in
// the TIFF family and left out of COG-WSI and DICOM, so a copy is about the
// source's size, not one blank tile per left-out slot; the pixels stay the
// source's. Philips-4 isn't in CI's fixtures, so this runs locally only.
func TestCopyPhilipsBuiltTiles(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "philips-tiff/Philips-4.tiff")
	if _, err := os.Stat(in); err != nil {
		t.Skip("Philips-4.tiff missing")
	}
	want := pixelHash(t, bin, in)
	srcSize := fileSize(t, in)
	dir := t.TempDir()
	for _, c := range []struct {
		to, name string
		slack    float64
	}{
		{"tiff", "p.tiff", 1.01}, {"svs", "p.svs", 1.05}, {"cog-wsi", "p.cog.tiff", 1.01}, {"dicom", "p-dicom", 1.06},
	} {
		t.Run(c.to, func(t *testing.T) {
			out := filepath.Join(dir, c.name)
			if o, err := runCLI(bin, "convert", "--to", c.to, "-o", out, in); err != nil {
				t.Fatalf("convert: %v\n%s", err, o)
			}
			size := fileSize(t, out)
			if c.to == "dicom" {
				size = 0
				entries, _ := os.ReadDir(out)
				for _, e := range entries {
					fi, _ := e.Info()
					size += fi.Size()
				}
			}
			if float64(size) > c.slack*float64(srcSize) {
				t.Errorf("%d bytes, the source %d", size, srcSize)
			}
			if h := pixelHash(t, bin, out); h != want {
				t.Errorf("pixels %s, the source's %s", h, want)
			}
		})
	}
}
