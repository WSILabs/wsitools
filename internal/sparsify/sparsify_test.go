package sparsify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"
)

func fixture(t *testing.T, rel string) *wsireader.Slide {
	t.Helper()
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "sample_files")
	}
	p := filepath.Join(dir, rel)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture %s not present", p)
	}
	s, err := wsireader.OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func grid(w, h int, set ...[2]int) *Grid {
	g := NewGrid(w, h)
	for _, c := range set {
		g.Set(c[0], c[1], true)
	}
	return g
}

func TestDilate(t *testing.T) {
	g := Dilate(grid(5, 4, [2]int{0, 0}, [2]int{4, 3}), 1)
	want := grid(5, 4, [2]int{0, 0}, [2]int{1, 0}, [2]int{0, 1}, [2]int{1, 1},
		[2]int{3, 2}, [2]int{4, 2}, [2]int{3, 3}, [2]int{4, 3})
	for i := range g.Bits {
		if g.Bits[i] != want.Bits[i] {
			t.Fatalf("Dilate = %v, want %v", g.Bits, want.Bits)
		}
	}
	if Dilate(g, 0).Count() != g.Count() {
		t.Error("Dilate by 0 changed the grid")
	}
}

func TestInherit(t *testing.T) {
	s := func(w, h int) wsireader.Size { return wsireader.Size{W: w, H: h} }
	// Level 0: 1000x600 in 100 px tiles, a 10x6 grid. Columns 0-3 dropped.
	d0 := NewGrid(10, 6)
	for y := range 6 {
		for x := range 4 {
			d0.Set(x, y, true)
		}
	}
	for _, c := range []struct {
		name       string
		size, tile wsireader.Size
		want       []bool // row 0; every row is the same
	}{
		// 2x: each tile covers 2x2 level-0 tiles: columns 0-1 and 2-3 dropped.
		{"2x", s(500, 300), s(100, 100), []bool{true, true, false, false, false}},
		// 4x: 250 px, tile 0 covers level-0 columns 0-3, tile 1 covers 4-9.
		{"4x", s(250, 150), s(100, 100), []bool{true, false, false}},
		// 3x, not a power of two: tile 0 covers level-0 px 0-300, so column 3
		// too: still dropped. Tile 1 covers 300-600: kept.
		{"3x", s(333, 200), s(100, 100), []bool{true, false, false, false}},
		// 4.17x: tile 0 covers level-0 px 0-417, reaching kept column 4: kept.
		{"4.17x", s(240, 144), s(100, 100), []bool{false, false, false}},
	} {
		g := Inherit(d0, s(1000, 600), s(100, 100), c.size, c.tile)
		for y := range g.H {
			for x := range g.W {
				if g.At(x, y) != c.want[x] {
					t.Errorf("%s: tile %d,%d dropped = %v, want %v", c.name, x, y, g.At(x, y), c.want[x])
				}
			}
		}
	}
}

func TestParseCheck(t *testing.T) {
	for _, c := range []Check{CheckAll, CheckNear, CheckOff} {
		if got, err := ParseCheck(c.String()); err != nil || got != c {
			t.Errorf("ParseCheck(%q) = %v, %v", c, got, err)
		}
	}
	if _, err := ParseCheck("some"); err == nil {
		t.Error("ParseCheck(some) succeeded")
	}
}

// contents decodes every tile of level l and returns its content against bg.
func contents(t *testing.T, l *wsireader.Level, bg [3]uint8) []float64 {
	t.Helper()
	c := make([]float64, l.Grid.W*l.Grid.H)
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				t.Fatal(err)
			}
			c[y*l.Grid.W+x] = Content(l, img, x, y, bg)
		}
	}
	return c
}

// TestSmallCrop runs the detector on CMU-1-Small-Region, a 2220x2967 crop.
// Its thumbnail is near full resolution, where JPEG noise on the glass scores
// above the detector's lowest threshold, so the detector keeps everything:
// safe, with no savings.
func TestSmallCrop(t *testing.T) {
	p := fixture(t, "svs/CMU-1-Small-Region.svs").Default()
	plan, err := Make(context.Background(), p, Options{Margin: 1, Check: CheckAll})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("threshold %.1f on %dx%d; dropped %d", plan.Threshold, plan.DetectorW, plan.DetectorH, plan.Levels[0].DroppedN())
	if !plan.Detected {
		t.Error("the detector didn't run")
	}
}

// TestCheckRescues gives an empty mask: the check alone decides, so exactly
// the background tiles are dropped and the rest are rescued. Without the
// check, every tile would be dropped, which is refused.
func TestCheckRescues(t *testing.T) {
	p := fixture(t, "svs/CMU-1-Small-Region.svs").Default()
	l := &p.Levels[0]
	bg, err := BackgroundColor(l)
	if err != nil {
		t.Fatal(err)
	}
	empty := NewGrid(l.Grid.W, l.Grid.H)
	plan, err := Make(context.Background(), p, Options{Keep: empty, Check: CheckAll, Background: &bg})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Detected {
		t.Error("the detector ran with a mask supplied")
	}
	d := plan.Levels[0].Dropped
	nr := 0
	for i, c := range contents(t, l, bg) {
		if d.Bits[i] != (c <= MaxContent) {
			t.Errorf("tile %d,%d: content %.3f, dropped %v", i%d.W, i/d.W, c, d.Bits[i])
		}
		if c > MaxContent {
			nr++
		}
	}
	if len(plan.Rescued) != nr || plan.Checked != len(d.Bits) {
		t.Errorf("rescued %d, checked %d; want %d and %d", len(plan.Rescued), plan.Checked, nr, len(d.Bits))
	}
	for _, r := range plan.Rescued {
		if r.Rect.Origin != (wsireader.Point{X: r.X * l.TileSize.W, Y: r.Y * l.TileSize.H}) || r.Rect.Size.W <= 0 {
			t.Errorf("rescue %+v: wrong rectangle", r)
		}
	}
	if _, err := Make(context.Background(), p, Options{Keep: empty, Check: CheckOff}); !errors.Is(err, ErrNoTissue) {
		t.Errorf("empty mask without the check: err = %v, want ErrNoTissue", err)
	}
}

// TestCheckNear checks only near the mask: a tissue tile far from a one-tile
// mask is dropped unchecked, one next to it is rescued.
func TestCheckNear(t *testing.T) {
	p := fixture(t, "svs/CMU-1-Small-Region.svs").Default()
	l := &p.Levels[0]
	bg, err := BackgroundColor(l)
	if err != nil {
		t.Fatal(err)
	}
	c := contents(t, l, bg)
	keep := NewGrid(l.Grid.W, l.Grid.H)
	keep.Set(0, 0, true)
	plan, err := Make(context.Background(), p, Options{Keep: keep, Check: CheckNear, Background: &bg})
	if err != nil {
		t.Fatal(err)
	}
	d := plan.Levels[0].Dropped
	for y := range d.H {
		for x := range d.W {
			near := x <= NearTiles && y <= NearTiles
			tissue := c[y*d.W+x] > MaxContent
			want := !(x == 0 && y == 0) && (!near || !tissue)
			if d.At(x, y) != want {
				t.Errorf("tile %d,%d (near %v, content %.3f): dropped %v, want %v", x, y, near, c[y*d.W+x], d.At(x, y), want)
			}
		}
	}
}

// TestPyramid sparsifies CMU-1 (three levels, 4x apart) with the detector
// and checks that every dropped tile, at every level, is background in its
// own pixels.
func TestPyramid(t *testing.T) {
	if testing.Short() {
		t.Skip("decodes CMU-1's level 0")
	}
	p := fixture(t, "svs/CMU-1.svs").Default()
	plan, err := Make(context.Background(), p, Options{Margin: 1, Check: CheckAll})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Levels) != len(p.Levels) {
		t.Fatalf("%d level plans for %d levels", len(plan.Levels), len(p.Levels))
	}
	t.Logf("background %v, threshold %.1f on %dx%d; checked %d, rescued %d",
		plan.Background, plan.Threshold, plan.DetectorW, plan.DetectorH, plan.Checked, len(plan.Rescued))
	if !plan.Detected || plan.Threshold < 3 || plan.Threshold > 30 {
		t.Errorf("detected %v, threshold %v", plan.Detected, plan.Threshold)
	}
	for i := range p.Levels {
		l := &p.Levels[i]
		d := plan.Levels[i].Dropped
		if d.W != l.Grid.W || d.H != l.Grid.H {
			t.Fatalf("level %d: plan is %dx%d, grid %dx%d", i, d.W, d.H, l.Grid.W, l.Grid.H)
		}
		worst := 0.0
		for y := range d.H {
			for x := range d.W {
				if !d.At(x, y) {
					continue
				}
				img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
				if err != nil {
					t.Fatal(err)
				}
				worst = max(worst, Content(l, img, x, y, plan.Background))
			}
		}
		t.Logf("level %d: dropped %d of %d, worst content %.4f", i, d.Count(), len(d.Bits), worst)
		if d.Count() == 0 || worst > MaxContent {
			t.Errorf("level %d: dropped %d, worst content %.4f", i, d.Count(), worst)
		}
	}
}
