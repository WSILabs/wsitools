//go:build integration

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestTIFFTileOrderLargeLevel (wsitools#84): --tile-order hilbert/morton on
// TIFF-family output used to deadlock once a level had more tiles than the
// streamwriter's 1024-tile reorder buffer (239551.svs L0 is 100×34 = 3400
// tiles), and on smaller levels recorded tiles at their strategy index instead
// of their grid position, scrambling the image. Each order must finish, decode
// to row-major's pixels, and be byte-identical run to run. Covers the tile-copy
// path and the retile engine (--factor).
func TestTIFFTileOrderLargeLevel(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "239551.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	dir := t.TempDir()
	convert := func(name string, args ...string) string {
		t.Helper()
		out := filepath.Join(dir, name+".tiff")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, append([]string{"convert", "--to", "tiff", "-q", "-f", "-o", out}, append(args, src)...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			if ctx.Err() != nil {
				t.Fatalf("%s: timed out (reorder deadlock?)", name)
			}
			t.Fatalf("%s: %v\n%s", name, err, b)
		}
		return out
	}
	for _, mode := range []struct {
		name string
		args []string
	}{
		{"copy", nil},
		{"factor2", []string{"--factor", "2"}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			want := pixelHash(t, bin, convert(mode.name+"-row-major", mode.args...))
			for _, order := range []string{"hilbert", "morton"} {
				args := append([]string{"--tile-order", order}, mode.args...)
				a := convert(mode.name+"-"+order+"-a", args...)
				if got := pixelHash(t, bin, a); got != want {
					t.Errorf("%s: pixel hash %s, want row-major's %s", order, got, want)
				}
				b := convert(mode.name+"-"+order+"-b", args...)
				ab, _ := os.ReadFile(a)
				bb, _ := os.ReadFile(b)
				if string(ab) != string(bb) {
					t.Errorf("%s: two runs gave different bytes", order)
				}
			}
		})
	}
}
