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
	// 10000x8000 with 256-pixel tiles (odd sizes halve rounding up, 625 to
	// 313, as the engine rebuilds them); the levels below don't matter, since
	// the crop's are rebuilt.
	p := plane(256, [2]int{10000, 8000}, [2]int{2500, 2000}, [2]int{625, 500})
	for _, c := range []struct {
		name  string
		r     wsireader.Region
		want  wsireader.Region
		tiles image.Rectangle
		sizes [][2]int
	}{
		{"inside", region(5000, 100, 100, 100), region(4864, 0, 256, 256), image.Rect(19, 0, 20, 1),
			[][2]int{{256, 256}}},
		{"to the edge", region(9000, 7000, 5000, 5000), region(8960, 6912, 1040, 1088), image.Rect(35, 27, 40, 32),
			[][2]int{{1040, 1088}, {520, 544}, {260, 272}, {130, 136}}},
		{"aligned", region(512, 256, 512, 768), region(512, 256, 512, 768), image.Rect(2, 1, 4, 4),
			[][2]int{{512, 768}, {256, 384}}},
		{"whole", region(0, 0, 10000, 8000), region(0, 0, 10000, 8000), image.Rect(0, 0, 40, 32),
			[][2]int{{10000, 8000}, {5000, 4000}, {2500, 2000}, {1250, 1000}, {625, 500}, {313, 250}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, err := Snap(p, c.r)
			if err != nil {
				t.Fatal(err)
			}
			if w.Rect != c.want {
				t.Errorf("rect %+v, want %+v", w.Rect, c.want)
			}
			if w.Levels[0].Tiles != c.tiles {
				t.Errorf("level 0 tiles %v, want %v", w.Levels[0].Tiles, c.tiles)
			}
			if len(w.Levels) != len(c.sizes) {
				t.Fatalf("%d levels, want %d", len(w.Levels), len(c.sizes))
			}
			for i, l := range w.Levels {
				size := wsireader.Size{W: c.sizes[i][0], H: c.sizes[i][1]}
				grid := image.Rect(0, 0, (size.W+255)/256, (size.H+255)/256)
				if l.Size != size || l.TileSize != (wsireader.Size{W: 256, H: 256}) || (i > 0 && l.Tiles != grid) {
					t.Errorf("level %d: %+v; want size %v, grid %v", i, l, size, grid)
				}
			}
			if w.Whole(p) != (c.name == "whole") {
				t.Errorf("whole: %v", w.Whole(p))
			}
		})
	}

	// Levels that aren't level 0 halved don't matter.
	if _, err := Snap(plane(100, [2]int{1000, 1000}, [2]int{300, 300}), region(0, 0, 10, 10)); err != nil {
		t.Errorf("a 3.33x level: %v", err)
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
	if len(plan.Levels) != len(w.Levels) {
		t.Fatalf("%d levels planned, the window has %d", len(plan.Levels), len(w.Levels))
	}
	for i := 1; i < len(w.Levels); i++ {
		wl := w.Levels[i]
		want := Inherit(plan.Levels[0].Dropped, w.Levels[0].Size, w.Levels[0].TileSize, wl.Size, wl.TileSize)
		if g := plan.Levels[i].Dropped; g.W != wl.Tiles.Dx() || g.H != wl.Tiles.Dy() || !equal(g, want) {
			t.Errorf("level %d: dropped %v, want %v", i, g, want)
		}
	}
	if b := plan.Bytes(p, true); !b.Known || len(b.Levels) != 1 || b.Stored >= whole.Bytes(p, true).Stored {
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
