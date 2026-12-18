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
)

// TestSelectPlane: --pyramid and --z choose the plane convert, downsample
// and crop read. On the 3DHISTECH DICOM Z-stack (pyramid 0 the
// extended-depth-of-field image, pyramid 1 five focal planes), a tile-copy
// convert of pyramid 1 at Z3 holds exactly that plane's pixels, every
// level; a lossless crop copies that plane's tiles; a downsample of Z0
// differs from one of Z4; and an explicit selection doesn't warn.
func TestSelectPlane(t *testing.T) {
	bin := buildOnce(t)
	zstack := filepath.Join(testdir(t), "dicom", "3DHISTECH-ZSTACK-crop")
	if _, err := os.Stat(zstack); err != nil {
		t.Skip("dicom/3DHISTECH-ZSTACK-crop: fixture missing")
	}
	out := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, stderr.String())
		}
		return stderr.String()
	}
	src, err := wsireader.OpenFile(zstack)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	pyr, err := src.Pyramid(1)
	if err != nil {
		t.Fatal(err)
	}
	plane := func(z int) *wsireader.Plane {
		pl, err := pyr.Plane(0, z)
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}

	t.Run("convert tile-copy", func(t *testing.T) {
		dst := filepath.Join(out, "z3.tiff")
		if msg := run("convert", "--to", "tiff", "--pyramid", "1", "--z", "3", "-o", dst, zstack); strings.Contains(msg, "warning:") {
			t.Errorf("explicit selection warned:\n%s", msg)
		}
		got, err := wsireader.OpenFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		defer got.Close()
		samePixels(t, plane(3), got.Default(), image0)
	})

	t.Run("crop lossless", func(t *testing.T) {
		dst := filepath.Join(out, "crop")
		run("crop", "--pyramid", "1", "--z", "1", "--lossless", "--rect", "0,0,2048,2048", "-o", dst, zstack)
		got, err := wsireader.OpenFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		defer got.Close()
		samePixels(t, plane(1), got.Default(), level0Only)
	})

	t.Run("downsample differs by plane", func(t *testing.T) {
		var hashes []string
		for _, z := range []string{"0", "4"} {
			dst := filepath.Join(out, "ds"+z+".tiff")
			run("downsample", "--factor", "2", "--pyramid", "1", "--z", z, "-o", dst, zstack)
			h, err := exec.Command(bin, "hash", "--mode", "pixel", dst).Output()
			if err != nil {
				t.Fatal(err)
			}
			hashes = append(hashes, strings.Fields(string(h))[0])
		}
		if hashes[0] == hashes[1] {
			t.Errorf("Z0 and Z4 downsample to the same pixels (%s)", hashes[0])
		}
	})

	t.Run("out of range", func(t *testing.T) {
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"--pyramid", "2"}, "--pyramid 2: the slide has 2 pyramids (0–1)"},
			{[]string{"--pyramid", "1", "--z", "5"}, "--z 5: pyramid 1 has 5 focal planes (0–4)"},
			{[]string{"--z", "1"}, "--z 1: pyramid 0 has 1 focal plane (0)"},
		} {
			args := append([]string{"convert", "--to", "tiff", "-o", filepath.Join(out, "x.tiff")}, tc.args...)
			msg, err := exec.Command(bin, append(args, zstack)...).CombinedOutput()
			if err == nil || !strings.Contains(string(msg), tc.want) {
				t.Errorf("%v: err %v, want %q in:\n%s", tc.args, err, tc.want, msg)
			}
		}
	})
}

type levelScope int

const (
	image0     levelScope = iota // every level
	level0Only                   // level 0's top-left tiles (a crop)
)

// samePixels checks that got's levels decode to want's pixels: every tile
// of every level (image0), or the tiles of got's level 0 against the same
// tiles of want's (level0Only, for a crop at the origin).
func samePixels(t *testing.T, want, got *wsireader.Plane, scope levelScope) {
	t.Helper()
	levels := len(got.Levels)
	if scope == image0 && levels != len(want.Levels) {
		t.Fatalf("%d levels, want %d", levels, len(want.Levels))
	}
	if scope == level0Only {
		levels = 1
	}
	for i := 0; i < levels; i++ {
		gl, wl := &got.Levels[i], &want.Levels[i]
		if gl.TileSize != wl.TileSize {
			t.Fatalf("L%d tile %v, want %v", i, gl.TileSize, wl.TileSize)
		}
		if scope == image0 && gl.Size != wl.Size {
			t.Fatalf("L%d size %v, want %v", i, gl.Size, wl.Size)
		}
		for ty := 0; ty < gl.Grid.H; ty++ {
			for tx := 0; tx < gl.Grid.W; tx++ {
				g, err := gl.DecodedTile(tx, ty)
				if err != nil {
					t.Fatalf("L%d tile %d,%d: %v", i, tx, ty, err)
				}
				w, err := wl.DecodedTile(tx, ty)
				if err != nil {
					t.Fatalf("source L%d tile %d,%d: %v", i, tx, ty, err)
				}
				if !bytes.Equal(g.Pix, w.Pix) {
					t.Fatalf("L%d tile %d,%d: pixels differ from the source plane", i, tx, ty)
				}
			}
		}
	}
}
