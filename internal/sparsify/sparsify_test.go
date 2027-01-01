package sparsify

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"

	"github.com/wsilabs/wsitools/internal/tissue"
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

// judgeAll decodes and judges every tile of level l against bg.
func judgeAll(t *testing.T, l *wsireader.Level, bg [3]uint8) []Judgment {
	t.Helper()
	minPx, _ := MinPixels(l, wsireader.MPP{}, MinObject)
	cls := NewClasses(bg)
	c := make([]Judgment, l.Grid.W*l.Grid.H)
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				t.Fatal(err)
			}
			c[y*l.Grid.W+x] = Judge(l, img, x, y, cls, minPx)
		}
	}
	return c
}

// TestSmallCrop runs the detector on CMU-1-Small-Region, a 2220x2967 crop.
// Its thumbnail is near full resolution, where JPEG noise on the glass would
// score above the detector's lowest automatic threshold; MinThreshold keeps
// the detector working there, so the plan still drops the empty glass.
func TestSmallCrop(t *testing.T) {
	p := fixture(t, "svs/CMU-1-Small-Region.svs").Default()
	plan, err := Make(context.Background(), p, Options{Check: CheckAll})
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
	for i, c := range judgeAll(t, l, bg) {
		if d.Bits[i] != !c.Keep {
			t.Errorf("tile %d,%d: %+v, dropped %v", i%d.W, i/d.W, c, d.Bits[i])
		}
		if c.Keep {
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
	c := judgeAll(t, l, bg)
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
			tissue := c[y*d.W+x].Keep
			want := !(x == 0 && y == 0) && (!near || !tissue)
			if d.At(x, y) != want {
				t.Errorf("tile %d,%d (near %v, %+v): dropped %v, want %v", x, y, near, c[y*d.W+x], d.At(x, y), want)
			}
		}
	}
}

// TestPyramid sparsifies CMU-1 (three levels, 4x apart) with the detector
// and checks the dropped tiles in their own pixels: at level 0, none holds a
// stained object the check would keep; at every level, none is more than
// MaxStained stained. (A lower level can merge dust specks into one object.)
func TestPyramid(t *testing.T) {
	if testing.Short() {
		t.Skip("decodes CMU-1's level 0")
	}
	p := fixture(t, "svs/CMU-1.svs").Default()
	plan, err := Make(context.Background(), p, Options{Check: CheckAll})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Levels) != len(p.Levels) {
		t.Fatalf("%d level plans for %d levels", len(plan.Levels), len(p.Levels))
	}
	t.Logf("background %v, threshold %.1f on %dx%d; checked %d, rescued %d",
		plan.Background, plan.Threshold, plan.DetectorW, plan.DetectorH, plan.Checked, len(plan.Rescued))
	if !plan.Detected || plan.Threshold < MinThreshold || plan.Threshold > 30 {
		t.Errorf("detected %v, threshold %v", plan.Detected, plan.Threshold)
	}
	if plan.Fallback {
		t.Errorf("fell back to threshold %.1f on a clean slide (rescued %d of %d)", plan.FallbackThreshold, len(plan.Rescued), plan.Checked)
	}
	cls := NewClasses(plan.Background)
	for i := range p.Levels {
		l := &p.Levels[i]
		d := plan.Levels[i].Dropped
		if d.W != l.Grid.W || d.H != l.Grid.H {
			t.Fatalf("level %d: plan is %dx%d, grid %dx%d", i, d.W, d.H, l.Grid.W, l.Grid.H)
		}
		worst := 0.0
		minPx, _ := MinPixels(l, wsireader.MPP{}, plan.MinObject)
		for y := range d.H {
			for x := range d.W {
				if !d.At(x, y) {
					continue
				}
				img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
				if err != nil {
					t.Fatal(err)
				}
				j := Judge(l, img, x, y, cls, minPx)
				if i == 0 && j.Keep {
					t.Errorf("level 0 tile %d,%d dropped: %+v", x, y, j)
				}
				worst = max(worst, j.Stained)
			}
		}
		t.Logf("level %d: dropped %d of %d, most stained %.4f", i, d.Count(), len(d.Bits), worst)
		if d.Count() == 0 || worst > MaxStained {
			t.Errorf("level %d: dropped %d, most stained %.4f", i, d.Count(), worst)
		}
	}
}

func TestLargestObject(t *testing.T) {
	// 6x5: a 2x2 object inside, and a 2-pixel diagonal touching the edge,
	// which counts double.
	m := []bool{
		false, false, false, false, false, true,
		false, true, true, false, true, false,
		false, true, true, false, false, false,
		false, false, false, false, false, false,
		false, false, false, false, false, false,
	}
	if got := largestObject(m, 6, 5); got != 4 {
		t.Errorf("largestObject = %d, want 4", got)
	}
	m[3*6+3] = true // joins the square diagonally: 5 pixels, inside
	if got := largestObject(m, 6, 5); got != 5 {
		t.Errorf("largestObject = %d, want 5", got)
	}
}

// TestClasses checks the lookup table against the ΔE it stands for.
func TestClasses(t *testing.T) {
	bg := [3]uint8{243, 243, 243}
	cls := NewClasses(bg)
	gL, ga, gb := tissue.Lab(bg[0], bg[1], bg[2])
	for i := 0; i < 1<<24; i += 997 {
		r, g, b := uint8(i>>16), uint8(i>>8), uint8(i)
		L, a, bb := tissue.Lab(r, g, b)
		dl := math.Max(0, gL-L)
		d := math.Sqrt(dl*dl + (a-ga)*(a-ga) + (bb-gb)*(bb-gb))
		want := uint8(glass)
		if d > CoreDE {
			want = core
		} else if d > StainDE {
			want = stained
		}
		if got := cls.t[i]; got != want {
			t.Fatalf("%d,%d,%d (ΔE %.2f): class %d, want %d", r, g, b, d, got, want)
		}
	}
	if cls.t[int(bg[0])<<16|int(bg[1])<<8|int(bg[2])] != glass {
		t.Error("the background isn't glass")
	}
}

// TestFillHoles keeps small enclosed groups of dropped tiles and leaves large
// ones and those reaching the edge dropped.
func TestFillHoles(t *testing.T) {
	// 1 dropped, 0 kept. A: a 2-tile hole; B: a 6-tile hole; C: reaches the
	// edge. Diagonal contact (D) doesn't connect a hole to the outside.
	rows := []string{
		"1111111111",
		"1000000001",
		"1011000001",
		"1000011101",
		"1000011101",
		"1010000001",
		"0100000001",
	}
	d := NewGrid(len(rows[0]), len(rows))
	for y, r := range rows {
		for x, c := range r {
			d.Set(x, y, c == '1')
		}
	}
	before := d.Count()
	f := FillHoles(d, 4)
	want := [][2]int{{2, 2}, {3, 2}, {2, 5}}
	if f.Count() != len(want) {
		t.Fatalf("filled %d tiles, want %d", f.Count(), len(want))
	}
	for _, w := range want {
		if !f.At(w[0], w[1]) || d.At(w[0], w[1]) {
			t.Errorf("tile %v not filled", w)
		}
	}
	if d.Count() != before-len(want) {
		t.Errorf("dropped %d, want %d", d.Count(), before-len(want))
	}
	if !d.At(5, 3) {
		t.Error("the 6-tile hole was filled")
	}
}

// TestFallback runs OS-2.ndpi, a pale IHC section of fatty tissue, where the
// detector's mask at MinThreshold misses much of the tissue and the check
// rescues over half the candidates: the plan falls back to the detector's own
// lower threshold as well, so it drops no more than with the floor alone.
func TestFallback(t *testing.T) {
	if testing.Short() {
		t.Skip("decodes OS-2's level 0")
	}
	p := fixture(t, "ndpi/OS-2.ndpi").Default()
	auto, err := Make(context.Background(), p, Options{Check: CheckAll})
	if err != nil {
		t.Fatal(err)
	}
	floor, err := Make(context.Background(), p, Options{Check: CheckAll, Threshold: MinThreshold})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("auto: threshold %.1f, fallback %v at %.1f, rescued %d of %d, dropped %d; floor alone: dropped %d",
		auto.Threshold, auto.Fallback, auto.FallbackThreshold, len(auto.Rescued), auto.Checked,
		auto.Levels[0].DroppedN(), floor.Levels[0].DroppedN())
	if !auto.Fallback || auto.FallbackThreshold >= MinThreshold {
		t.Fatalf("no fallback: %v at %.1f", auto.Fallback, auto.FallbackThreshold)
	}
	if floor.Fallback {
		t.Error("fell back with an explicit threshold")
	}
	a, f := auto.Levels[0].Dropped, floor.Levels[0].Dropped
	for i := range a.Bits {
		if a.Bits[i] && !f.Bits[i] {
			t.Fatalf("tile %d dropped only with the fallback", i)
		}
	}
	if a.Count() >= f.Count() {
		t.Errorf("the fallback kept nothing more: %d dropped, %d without", a.Count(), f.Count())
	}
}
