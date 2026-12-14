//go:build integration

package integration

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/tiff/tileorder"
)

// TestIFETileOrder (wsitools#85): --tile-order hilbert|morton for IFE output.
// On 239551.svs (IFE L0 94×32 tiles, past the writer's 1024-tile in-memory cap)
// each path — the retile engine (convert from SVS), the verbatim copy (IFE →
// IFE), downsample and lossless crop — must decode to row-major's pixels, be
// byte-identical run to run, and lay L0's tile data out along the curve.
func TestIFETileOrder(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "239551.svs")
	if _, err := os.Stat(src); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	dir := t.TempDir()
	rowMajorIFE := filepath.Join(dir, "src.iris")
	runWSI(t, bin, "convert", "--to", "ife", "--codec", "jpeg", "-q", "-f", "-o", rowMajorIFE, src)

	paths := []struct {
		name string
		args func(order, out string) []string
	}{
		{"engine", func(o, out string) []string {
			return []string{"convert", "--to", "ife", "--codec", "jpeg", "--tile-order", o, "-q", "-f", "-o", out, src}
		}},
		{"verbatim", func(o, out string) []string {
			return []string{"convert", "--to", "ife", "--tile-order", o, "-q", "-f", "-o", out, rowMajorIFE}
		}},
		{"downsample", func(o, out string) []string {
			return []string{"downsample", "--factor", "2", "--tile-order", o, "-q", "-f", "-o", out, rowMajorIFE}
		}},
		{"crop-lossless", func(o, out string) []string {
			return []string{"crop", "--lossless", "--rect", "1000,500,20000,7000", "--tile-order", o, "-q", "-f", "-o", out, rowMajorIFE}
		}},
	}
	for _, p := range paths {
		t.Run(p.name, func(t *testing.T) {
			ref := filepath.Join(dir, p.name+"-row-major.iris")
			runWSI(t, bin, p.args("row-major", ref)...)
			want := pixelHash(t, bin, ref)
			for _, order := range []tileorder.OrderStrategy{tileorder.HilbertCurve, tileorder.Morton} {
				a := filepath.Join(dir, p.name+"-"+order.Name()+"-a.iris")
				b := filepath.Join(dir, p.name+"-"+order.Name()+"-b.iris")
				runWSI(t, bin, p.args(order.Name(), a)...)
				runWSI(t, bin, p.args(order.Name(), b)...)
				if got := pixelHash(t, bin, a); got != want {
					t.Errorf("%s: pixel hash %s, want row-major's %s", order.Name(), got, want)
				}
				ab, _ := os.ReadFile(a)
				bb, _ := os.ReadFile(b)
				if !bytes.Equal(ab, bb) {
					t.Errorf("%s: two runs gave different bytes", order.Name())
				}
				checkCurveLayout(t, a, order, p.name == "engine")
			}
		})
	}
}

// checkCurveLayout checks that L0's tile data sits in the file in order's
// sequence (offsets increase along the curve). needBig asserts that L0 is past
// the writer's 1024-tile in-memory cap, so the spill path was exercised.
func checkCurveLayout(t *testing.T, path string, order tileorder.OrderStrategy, needBig bool) {
	t.Helper()
	sl, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sl.Close()
	lv := sl.Levels()[0]
	offs := map[[2]int]int64{}
	for p, r := range lv.TileLocations(context.Background()) {
		if r.Err != nil {
			t.Fatalf("%s: TileLocation %v: %v", path, p, r.Err)
		}
		offs[[2]int{p.X, p.Y}] = r.Location.Offset
	}
	gx, gy := uint32(lv.Grid.W), uint32(lv.Grid.H)
	if needBig && gx*gy <= 1024 {
		t.Fatalf("%s: L0 is %dx%d tiles; the test needs more than the 1024-tile in-memory cap", path, gx, gy)
	}
	prev := int64(-1)
	for i := uint32(0); i < gx*gy; i++ {
		x, y := order.IndexToXY(i, gx, gy)
		off := offs[[2]int{int(x), int(y)}]
		if off <= prev {
			t.Fatalf("%s: L0 tile data not in %s order at index %d", path, order.Name(), i)
		}
		prev = off
	}
}
