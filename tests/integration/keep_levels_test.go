//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
)

// keepSource builds a 5-level SVS: CMU-1-Small-Region converted to IFE,
// which builds a full pyramid of 256-pixel tiles (2220×2967 down to
// 139×185), then tile-copied back to SVS.
func keepSource(t *testing.T, bin string) string {
	t.Helper()
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	iris := filepath.Join(dir, "pyramid.iris")
	if o, err := runCLI(bin, "convert", "--to", "ife", "-o", iris, in); err != nil {
		t.Fatalf("build the source: %v\n%s", err, o)
	}
	out := filepath.Join(dir, "pyramid.svs")
	if o, err := runCLI(bin, "convert", "--to", "svs", "-o", out, iris); err != nil {
		t.Fatalf("build the source: %v\n%s", err, o)
	}
	return out
}

// sameLevelTiles compares every decoded tile of src's level from with out's
// level to.
func sameLevelTiles(t *testing.T, src, out *wsireader.Slide, from, to int) {
	t.Helper()
	sl, err := src.Default().Level(from)
	if err != nil {
		t.Fatal(err)
	}
	ol, err := out.Default().Level(to)
	if err != nil {
		t.Fatalf("output level %d: %v", to, err)
	}
	if sl.Size != ol.Size || sl.Grid != ol.Grid {
		t.Fatalf("output L%d is %v grid %v; source L%d %v grid %v", to, ol.Size, ol.Grid, from, sl.Size, sl.Grid)
	}
	for y := range sl.Grid.H {
		for x := range sl.Grid.W {
			a, err := sl.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				t.Fatal(err)
			}
			b, err := ol.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(a.Pix, b.Pix) {
				t.Fatalf("output L%d tile (%d,%d) differs from source L%d", to, x, y, from)
			}
		}
	}
}

// TestConvertKeepLevels: convert --keep-levels copies the named levels into
// every target, renumbered from 0, each tile decoding as the source's; the
// associated images stay; validate passes.
func TestConvertKeepLevels(t *testing.T) {
	bin := buildOnce(t)
	in := keepSource(t, bin)
	src, err := wsireader.OpenFile(in)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if n := len(src.Default().Levels); n != 5 {
		t.Fatalf("source has %d levels, want 5", n)
	}
	for _, c := range []struct {
		to, ext string
		keep    []int
	}{
		{"svs", ".svs", []int{0}},
		{"svs", ".svs", []int{0, 2}},
		{"tiff", ".tiff", []int{0, 1, 3}},
		{"ome-tiff", ".ome.tiff", []int{0, 2}},
		{"cog-wsi", ".tiff", []int{0, 4}},
		{"dicom", "", []int{0, 1}},
	} {
		list := strings.Trim(fmtInts(c.keep), "[]")
		t.Run(c.to+" "+list, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "kept"+c.ext)
			if o, err := runCLI(bin, "convert", "--to", c.to, "--keep-levels", list, "-o", out, in); err != nil {
				t.Fatalf("convert: %v\n%s", err, o)
			}
			o, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatal(err)
			}
			defer o.Close()
			if n := len(o.Default().Levels); n != len(c.keep) {
				t.Fatalf("%d levels, want %d", n, len(c.keep))
			}
			for i, k := range c.keep {
				sameLevelTiles(t, src, o, k, i)
			}
			if len(o.AssociatedImages()) != len(src.AssociatedImages()) {
				t.Errorf("%d associated images, source %d", len(o.AssociatedImages()), len(src.AssociatedImages()))
			}
			if vo, err := runCLI(bin, "validate", out); err != nil && !strings.Contains(vo, "valid") {
				t.Errorf("validate: %v\n%s", err, vo)
			}
		})
	}

	t.Run("ife 0", func(t *testing.T) {
		ifeIn := filepath.Join(t.TempDir(), "source.iris")
		if o, err := runCLI(bin, "convert", "--to", "ife", "-o", ifeIn, in); err != nil {
			t.Fatalf("convert --to ife: %v\n%s", err, o)
		}
		out := filepath.Join(t.TempDir(), "kept.iris")
		if o, err := runCLI(bin, "convert", "--to", "ife", "--keep-levels", "0", "-o", out, ifeIn); err != nil {
			t.Fatalf("convert --keep-levels 0: %v\n%s", err, o)
		}
		s, err := wsireader.OpenFile(ifeIn)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		o, err := wsireader.OpenFile(out)
		if err != nil {
			t.Fatal(err)
		}
		defer o.Close()
		if n := len(o.Default().Levels); n != 1 {
			t.Fatalf("%d levels, want 1", n)
		}
		sameLevelTiles(t, s, o, 0, 0)
	})
}

func fmtInts(v []int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// TestConvertKeepLevelsRefusals: what --keep-levels can't do is refused
// before any work, with the error code front ends and scripts read.
func TestConvertKeepLevelsRefusals(t *testing.T) {
	bin := buildOnce(t)
	td := testdir(t)
	small := filepath.Join(td, "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(small); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	out := filepath.Join(t.TempDir(), "out.svs")
	for _, c := range []struct {
		name    string
		args    []string
		fixture string
		code    string
	}{
		{"without level 0", []string{"--to", "svs", "--keep-levels", "1"}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"not ascending", []string{"--to", "svs", "--keep-levels", "0,0"}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"not a number", []string{"--to", "svs", "--keep-levels", "0,x"}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"no such level", []string{"--to", "svs", "--keep-levels", "0,3"}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"with --codec", []string{"--to", "svs", "--keep-levels", "0", "--codec", "jpeg"}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"with --factor", []string{"--to", "svs", "--keep-levels", "0", "--factor", "2"}, "svs/CMU-1-Small-Region.svs", "usage"},
		{"dzi", []string{"--to", "dzi", "--keep-levels", "0"}, "svs/CMU-1-Small-Region.svs", "unsupported_operation"},
		{"bif", []string{"--to", "bif", "--keep-levels", "0"}, "svs/CMU-1-Small-Region.svs", "unsupported_operation"},
		{"ife beyond level 0", []string{"--to", "ife", "--keep-levels", "0,1"}, "svs/CMU-1-Small-Region.svs", "unsupported_operation"},
		{"ndpi would re-encode", []string{"--to", "tiff", "--keep-levels", "0"}, "ndpi/CMU-1.ndpi", "unsupported_operation"},
		{"stitched", []string{"--to", "tiff", "--keep-levels", "0"}, "bif/Ventana-1.bif", "unsupported_operation"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := filepath.Join(td, c.fixture)
			if _, err := os.Stat(src); err != nil {
				t.Skipf("%s missing", c.fixture)
			}
			args := append([]string{"convert", "--error-format", "json", "-o", out}, c.args...)
			cmd := exec.Command(bin, append(args, src)...)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			if err := cmd.Run(); err == nil {
				t.Fatal("accepted")
			}
			var e struct {
				Error struct{ Code, Message string } `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr.String()), &e); err != nil {
				t.Fatalf("error report: %v\n%s", err, stderr.String())
			}
			if e.Error.Code != c.code {
				t.Errorf("code %q, want %q: %s", e.Error.Code, c.code, e.Error.Message)
			}
		})
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a refused run wrote the output")
	}
}

// TestConvertKeepLevelsSparse: a sparsified slide's shared blank tiles stay
// one stored copy per kept level.
func TestConvertKeepLevelsSparse(t *testing.T) {
	bin := buildOnce(t)
	in := keepSource(t, bin)
	dir := t.TempDir()
	sparse := filepath.Join(dir, "sparse.svs")
	if o, err := runCLI(bin, "sparsify", "-o", sparse, in); err != nil {
		t.Fatalf("sparsify: %v\n%s", err, o)
	}
	out := filepath.Join(dir, "kept.svs")
	if o, err := runCLI(bin, "convert", "--to", "svs", "--keep-levels", "0,1", "-o", out, sparse); err != nil {
		t.Fatalf("convert: %v\n%s", err, o)
	}
	src, got := infoLevels(t, bin, sparse), infoLevels(t, bin, out)
	if len(got) != 2 {
		t.Fatalf("%d levels, want 2", len(got))
	}
	for i := range got {
		if got[i].StoredTiles == nil || src[i].StoredTiles == nil || *got[i].StoredTiles != *src[i].StoredTiles || got[i].Tiles != src[i].Tiles {
			t.Errorf("L%d: %d cells, %v stored; source %d cells, %v stored", i, got[i].Tiles, deref(got[i].StoredTiles), src[i].Tiles, deref(src[i].StoredTiles))
		}
	}
	if *src[0].StoredTiles >= src[0].Tiles {
		t.Error("the sparsified source shares no tiles: the test checks nothing")
	}
}
