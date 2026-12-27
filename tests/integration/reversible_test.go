//go:build integration

package integration

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"
)

// levelTag is the raw value of l's TIFF tag, or nil.
func levelTag(l *wsireader.Level, tag uint16) []byte {
	if tags, ok := l.TIFFTags(); ok {
		if t, ok := tags.Tag(tag); ok {
			return t.Raw
		}
	}
	return nil
}

// levelShort is l's one-SHORT TIFF tag.
func levelShort(t *testing.T, l *wsireader.Level, tag uint16) uint16 {
	t.Helper()
	tags, ok := l.TIFFTags()
	if !ok {
		t.Fatalf("L%d: no TIFF tags", l.Index)
	}
	tg, ok := tags.Tag(tag)
	if !ok {
		t.Fatalf("L%d: no tag %d", l.Index, tag)
	}
	v, ok := tg.Uints()
	if !ok || len(v) != 1 {
		t.Fatalf("L%d: tag %d isn't one SHORT", l.Index, tag)
	}
	return uint16(v[0])
}

// checkArchive checks that archive is a reversible JPEG XL archive of src:
// each level JPEG XL, its tags 65088–65090 holding the source level's
// JPEGTables, tile prefix and Photometric, and each tile rebuilding, with
// the prefix taken out, to the source's stored tile.
func checkArchive(t *testing.T, src, archive string) {
	t.Helper()
	s, err := wsireader.OpenFile(src)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, err := wsireader.OpenFile(archive)
	if err != nil {
		t.Fatalf("open the archive: %v", err)
	}
	defer a.Close()
	sl, al := s.Default().Levels, a.Default().Levels
	if len(al) != len(sl) {
		t.Fatalf("%d levels, the source %d", len(al), len(sl))
	}
	if n, m := len(a.AssociatedImages()), len(s.AssociatedImages()); n != m {
		t.Errorf("%d associated images, the source %d", n, m)
	}
	for i := range sl {
		sv, av := &sl[i], &al[i]
		if c := levelShort(t, av, 259); c != 50002 {
			t.Fatalf("L%d: compression %d, want JPEG XL (50002)", i, c)
		}
		if levelTag(av, 347) != nil {
			t.Errorf("L%d: an archived level has JPEGTables", i)
		}
		if p, want := levelShort(t, av, 65090), levelShort(t, sv, 262); p != want {
			t.Errorf("L%d: tag 65090 %d, the source's Photometric %d", i, p, want)
		}
		tables := levelTag(av, 65088)
		if !bytes.Equal(tables, levelTag(sv, 347)) {
			t.Fatalf("L%d: tag 65088 isn't the source's JPEGTables", i)
		}
		prefix := levelTag(av, 65089)
		if (prefix == nil) != (tables == nil) || !bytes.Equal(prefix, sv.TilePrefix()) {
			t.Fatalf("L%d: tag 65089 isn't the source's tile prefix", i)
		}
		tw, th := sv.TileSize.W, sv.TileSize.H
		g := sv.Grid
		for y := range g.H {
			for x := range g.W {
				jxl := body(t, av, x, y)
				if !wsijxl.HasJPEGReconstruction(jxl) {
					t.Fatalf("L%d (%d,%d): no JPEG reconstruction data", i, x, y)
				}
				jpg, err := wsijxl.ReconstructJPEG(jxl, tw, th)
				if err != nil {
					t.Fatalf("L%d (%d,%d): rebuild the JPEG: %v", i, x, y, err)
				}
				got := jpg
				if prefix != nil {
					ref, err := wsireader.ReferencedJPEGTables(prefix, jpg)
					if err != nil {
						t.Fatalf("L%d (%d,%d): %v", i, x, y, err)
					}
					if got, err = wsireader.UnspliceJPEGTile(ref, jpg); err != nil {
						t.Fatalf("L%d (%d,%d): take the tables out: %v", i, x, y, err)
					}
				}
				if !bytes.Equal(got, body(t, sv, x, y)) {
					t.Fatalf("L%d (%d,%d): the rebuilt tile isn't the source's", i, x, y)
				}
			}
		}
	}
}

// TestReversibleArchive (wsitools#176 phase 3): --codec jpegxl --reversible
// recompresses the JPEG tiles of an SVS, TIFF, OME-TIFF and COG-WSI, into
// the same format, so every tile and every level's JPEGTables can be had
// back byte for byte.
func TestReversibleArchive(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()

	for _, c := range []struct {
		to, ext string
		extra   []string
	}{
		{"svs", ".svs", []string{"--allow-nonconformant"}},
		{"tiff", ".tiff", nil},
		{"ome-tiff", ".ome.tiff", []string{"--allow-nonconformant"}},
		{"cog-wsi", ".tiff", nil},
	} {
		t.Run(c.to, func(t *testing.T) {
			src := in
			if c.to != "svs" {
				src = filepath.Join(dir, "src-"+c.to+c.ext)
				if o, err := runCLI(bin, "convert", "--to", c.to, "-o", src, in); err != nil {
					t.Fatalf("build the source: %v\n%s", err, o)
				}
			}
			out := filepath.Join(dir, "archive-"+c.to+c.ext)
			args := append([]string{"transcode", "--codec", "jpegxl", "--reversible", "-o", out}, c.extra...)
			if o, err := runCLI(bin, append(args, src)...); err != nil {
				t.Fatalf("archive: %v\n%s", err, o)
			}
			checkArchive(t, src, out)
			if a, b := fileSize(t, src), fileSize(t, out); b >= a {
				t.Errorf("archive %d bytes, the source %d", b, a)
			}
		})
	}

	t.Run("sparsified", func(t *testing.T) {
		sp := filepath.Join(dir, "sparse.svs")
		if o, err := runCLI(bin, "sparsify", "-o", sp, in); err != nil {
			t.Fatalf("sparsify: %v\n%s", err, o)
		}
		out := filepath.Join(dir, "archive-sparse.svs")
		if o, err := runCLI(bin, "transcode", "--codec", "jpegxl", "--reversible", "--allow-nonconformant", "-o", out, sp); err != nil {
			t.Fatalf("archive: %v\n%s", err, o)
		}
		checkArchive(t, sp, out)
	})

	t.Run("keep-levels", func(t *testing.T) {
		out := filepath.Join(dir, "archive-l0.svs")
		if o, err := runCLI(bin, "convert", "--codec", "jpegxl", "--reversible", "--allow-nonconformant", "--keep-levels", "0", "-o", out, in); err != nil {
			t.Fatalf("archive: %v\n%s", err, o)
		}
		a, err := wsireader.OpenFile(out)
		if err != nil {
			t.Fatal(err)
		}
		n := len(a.Default().Levels)
		a.Close()
		if n != 1 {
			t.Errorf("%d levels, want 1", n)
		}
	})

	t.Run("philips", func(t *testing.T) {
		ph := filepath.Join(testdir(t), "philips-tiff/Philips-1.tiff")
		if _, err := os.Stat(ph); err != nil {
			t.Skip("Philips-1.tiff missing")
		}
		out := filepath.Join(dir, "archive-philips.tiff")
		if o, err := runCLI(bin, "convert", "--to", "tiff", "--codec", "jpegxl", "--reversible", "-o", out, ph); err != nil {
			t.Fatalf("archive: %v\n%s", err, o)
		}
		checkArchive(t, ph, out)
	})
}

// TestReversibleRefusals: --reversible refuses what it can't keep exactly,
// and writes nothing.
func TestReversibleRefusals(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	jp2k := filepath.Join(testdir(t), "svs/590_crop_jp2k_imagescope.svs")
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		args []string
		in   string
		want string
	}{
		{"no codec", []string{"convert", "--reversible"}, in, "needs --codec jpegxl"},
		{"other codec", []string{"transcode", "--codec", "avif", "--reversible"}, in, "needs --codec jpegxl"},
		{"restore", []string{"transcode", "--codec", "jpeg", "--reversible"}, in, "isn't built yet"},
		{"cross format", []string{"convert", "--to", "tiff", "--codec", "jpegxl", "--reversible"}, in, "as svs only"},
		{"quality", []string{"transcode", "--codec", "jpegxl", "--reversible", "--quality", "90"}, in, "only --quality effort=N"},
		{"effort", []string{"transcode", "--codec", "jpegxl", "--reversible", "--quality", "effort=10"}, in, "want 1 to 9"},
		{"factor", []string{"convert", "--codec", "jpegxl", "--reversible", "--factor", "2"}, in, "--factor"},
		{"rect", []string{"convert", "--codec", "jpegxl", "--reversible", "--rect", "0,0,512,512"}, in, "--rect"},
		{"tile size", []string{"convert", "--codec", "jpegxl", "--reversible", "--tile-size", "512"}, in, "--tile-size"},
		{"svs gate", []string{"transcode", "--codec", "jpegxl", "--reversible"}, in, "non-conformant"},
		{"not jpeg", []string{"transcode", "--codec", "jpegxl", "--reversible", "--allow-nonconformant"}, jp2k, "level 0 is"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := os.Stat(c.in); err != nil {
				t.Skip(c.in + " missing")
			}
			out := filepath.Join(dir, strings.ReplaceAll(c.name, " ", "-")+".svs")
			o, err := runCLI(bin, append(append([]string{}, c.args...), "-o", out, c.in)...)
			if err == nil {
				t.Fatalf("accepted:\n%s", o)
			}
			if !strings.Contains(o, c.want) {
				t.Errorf("error doesn't say %q:\n%s", c.want, o)
			}
			if _, err := os.Stat(out); err == nil {
				t.Errorf("wrote %s", out)
			}
		})
	}
}
