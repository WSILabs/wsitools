package sparsify

import (
	"context"
	"errors"
	"image"
	"testing"

	"github.com/wsilabs/wsireader"
)

// plane is a plane of levels of the given sizes, all with tile x tile tiles.
func plane(tile int, sizes ...[2]int) *wsireader.Plane {
	p := &wsireader.Plane{}
	for _, s := range sizes {
		p.Levels = append(p.Levels, wsireader.Level{
			Size:     wsireader.Size{W: s[0], H: s[1]},
			TileSize: wsireader.Size{W: tile, H: tile},
			Grid:     wsireader.Size{W: (s[0] + tile - 1) / tile, H: (s[1] + tile - 1) / tile},
		})
	}
	return p
}

func region(x, y, w, h int) wsireader.Region {
	return wsireader.Region{Origin: wsireader.Point{X: x, Y: y}, Size: wsireader.Size{W: w, H: h}}
}

func TestSnap(t *testing.T) {
	// 10000x8000, levels 4x apart with 256-pixel tiles: the coarsest level's
	// tile is 4096 level-0 pixels.
	p := plane(256, [2]int{10000, 8000}, [2]int{2500, 2000}, [2]int{625, 500})
	for _, c := range []struct {
		name  string
		r     wsireader.Region
		want  wsireader.Region
		tiles []image.Rectangle
		sizes [][2]int
	}{
		{"inside", region(5000, 100, 100, 100), region(4096, 0, 4096, 4096),
			[]image.Rectangle{image.Rect(16, 0, 32, 16), image.Rect(4, 0, 8, 4), image.Rect(1, 0, 2, 1)},
			[][2]int{{4096, 4096}, {1024, 1024}, {256, 256}}},
		{"to the edge", region(9000, 7000, 5000, 5000), region(8192, 4096, 1808, 3904),
			[]image.Rectangle{image.Rect(32, 16, 40, 32), image.Rect(8, 4, 10, 8), image.Rect(2, 1, 3, 2)},
			[][2]int{{1808, 3904}, {452, 976}, {113, 244}}},
		{"whole", region(0, 0, 10000, 8000), region(0, 0, 10000, 8000),
			[]image.Rectangle{image.Rect(0, 0, 40, 32), image.Rect(0, 0, 10, 8), image.Rect(0, 0, 3, 2)},
			[][2]int{{10000, 8000}, {2500, 2000}, {625, 500}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, err := Snap(p, c.r)
			if err != nil {
				t.Fatal(err)
			}
			if w.Rect != c.want {
				t.Errorf("rect %+v, want %+v", w.Rect, c.want)
			}
			for i, l := range w.Levels {
				if l.Tiles != c.tiles[i] || l.Size != (wsireader.Size{W: c.sizes[i][0], H: c.sizes[i][1]}) {
					t.Errorf("level %d: tiles %v size %v; want %v, %v", i, l.Tiles, l.Size, c.tiles[i], c.sizes[i])
				}
			}
			if w.Whole(p) != (c.name == "whole") {
				t.Errorf("whole: %v", w.Whole(p))
			}
		})
	}

	// A level rounded up: 1001 / 2 = 500.5, stored as 501.
	if _, err := Snap(plane(100, [2]int{1001, 1001}, [2]int{501, 501}), region(0, 0, 10, 10)); err != nil {
		t.Errorf("rounded-up level: %v", err)
	}
	if _, err := Snap(plane(100, [2]int{1000, 1000}, [2]int{300, 300}), region(0, 0, 10, 10)); !errors.Is(err, ErrUncroppable) {
		t.Errorf("a 3.33x level: err %v, want ErrUncroppable", err)
	}
	for _, r := range []wsireader.Region{region(20000, 0, 10, 10), region(0, 0, 0, 10), region(-50, -50, 40, 40)} {
		if _, err := Snap(p, r); err == nil {
			t.Errorf("%+v: accepted", r)
		}
	}
}

// TestWindowPlan: a plan made with a window is the whole slide's plan cut to
// it, and checks only the tiles inside.
func TestWindowPlan(t *testing.T) {
	p := fixture(t, "svs/CMU-1-Small-Region.svs").Default()
	l := &p.Levels[0]
	bg, err := BackgroundColor(l)
	if err != nil {
		t.Fatal(err)
	}
	empty := NewGrid(l.Grid.W, l.Grid.H)
	whole, err := Make(context.Background(), p, Options{Keep: empty, Check: CheckAll, Background: &bg})
	if err != nil {
		t.Fatal(err)
	}
	w, err := Snap(p, region(500, 700, 1000, 1000))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Make(context.Background(), p, Options{Keep: empty, Check: CheckAll, Background: &bg, Window: w})
	if err != nil {
		t.Fatal(err)
	}
	tr := w.Levels[0].Tiles
	if plan.Window != w || plan.Checked != tr.Dx()*tr.Dy() {
		t.Errorf("window %v, checked %d; want %d", plan.Window, plan.Checked, tr.Dx()*tr.Dy())
	}
	if want := whole.Levels[0].Dropped.crop(tr); !equal(plan.Levels[0].Dropped, want) {
		t.Errorf("dropped %v, want %v", plan.Levels[0].Dropped, want)
	}
	for _, r := range plan.Rescued {
		if !image.Pt(r.X+tr.Min.X, r.Y+tr.Min.Y).In(tr) || r.Rect.Origin != (wsireader.Point{X: r.X * l.TileSize.W, Y: r.Y * l.TileSize.H}) {
			t.Errorf("rescue %+v: not in the window's coordinates", r)
		}
	}
	if b := plan.Bytes(p, true); !b.Known || b.Stored >= whole.Bytes(p, true).Stored {
		t.Errorf("bytes %+v: should count only the window", b)
	}

	// A window over glass alone keeps nothing.
	glass := NewGrid(l.Grid.W, l.Grid.H)
	wg, _ := Snap(p, region(0, 0, 1, 1))
	if _, err := Make(context.Background(), p, Options{Keep: glass, Check: CheckOff, Window: wg}); !errors.Is(err, ErrNoTissueInWindow) {
		t.Errorf("empty window: err %v, want ErrNoTissueInWindow", err)
	}
}

func equal(a, b *Grid) bool {
	if a.W != b.W || a.H != b.H {
		return false
	}
	for i := range a.Bits {
		if a.Bits[i] != b.Bits[i] {
			return false
		}
	}
	return true
}
