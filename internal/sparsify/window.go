package sparsify

import (
	"fmt"
	"image"

	"github.com/wsilabs/wsireader"
)

// Window is a crop of a plane, as crop --lossless makes one: level 0's tiles
// inside it are copied as stored, and the smaller levels are rebuilt from
// them, each half the one above. Rect is in level-0 pixels; its edges lie on
// level 0's tile grid, or on the slide's edge.
type Window struct {
	// Requested is the rectangle asked for, and Rect the one snapped
	// outward to level 0's tile grid, both in level-0 pixels.
	Requested, Rect wsireader.Region
	// Levels holds the cropped pyramid's levels, level 0 first.
	Levels []WindowLevel
}

// WindowLevel is one level of a Window's pyramid.
type WindowLevel struct {
	// Tiles is, for level 0, its tiles inside the window, in the source
	// level's tile grid; for a rebuilt level, its own grid, from 0,0.
	Tiles image.Rectangle
	// Size is the level's size in pixels, and TileSize its tiles'.
	Size, TileSize wsireader.Size
}

// Snap snaps r outward to level 0's tile grid of plane p, clipped to the
// slide, and lays out the cropped pyramid: level 0 at the snapped size, then
// levels each half the one above (odd sizes rounded up, as the retile engine
// that rebuilds them does), in square tiles
// as wide as level 0's, down to the first level whose smaller side fits in
// one tile. This is crop --lossless's crop and pyramid.
func Snap(p *wsireader.Plane, r wsireader.Region) (*Window, error) {
	if len(p.Levels) == 0 {
		return nil, fmt.Errorf("%w: the plane has no levels", ErrUnsupported)
	}
	l0 := &p.Levels[0]
	x0, y0 := max(r.Origin.X, 0), max(r.Origin.Y, 0)
	x1, y1 := min(r.Origin.X+r.Size.W, l0.Size.W), min(r.Origin.Y+r.Size.H, l0.Size.H)
	if r.Size.W <= 0 || r.Size.H <= 0 || x0 >= x1 || y0 >= y1 {
		return nil, fmt.Errorf("sparsify: the rectangle %d,%d %dx%d is outside the %dx%d slide",
			r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H, l0.Size.W, l0.Size.H)
	}
	tw, th := l0.TileSize.W, l0.TileSize.H
	x0, y0 = x0/tw*tw, y0/th*th
	x1, y1 = min((x1+tw-1)/tw*tw, l0.Size.W), min((y1+th-1)/th*th, l0.Size.H)
	w := &Window{
		Requested: r,
		Rect:      wsireader.Region{Origin: wsireader.Point{X: x0, Y: y0}, Size: wsireader.Size{W: x1 - x0, H: y1 - y0}},
	}
	size := w.Rect.Size
	w.Levels = append(w.Levels, WindowLevel{
		Tiles:    image.Rect(x0/tw, y0/th, (x1+tw-1)/tw, (y1+th-1)/th),
		Size:     size,
		TileSize: l0.TileSize,
	})
	tile := wsireader.Size{W: tw, H: tw}
	for n := levelCount(size.W, size.H, tw); len(w.Levels) < n; {
		size = wsireader.Size{W: (size.W + 1) / 2, H: (size.H + 1) / 2}
		w.Levels = append(w.Levels, WindowLevel{
			Tiles:    image.Rect(0, 0, (size.W+tw-1)/tw, (size.H+tw-1)/tw),
			Size:     size,
			TileSize: tile,
		})
	}
	return w, nil
}

// levelCount is how many levels a pyramid of a w x h level 0 has, halving
// down to the first level whose smaller side is at most tile (as the crop
// command's pyramid does).
func levelCount(w, h, tile int) int {
	n := 1
	for min(w, h) > tile {
		w, h = (w+1)/2, (h+1)/2
		n++
	}
	return n
}

// Whole reports whether w is the whole slide of plane p.
func (w *Window) Whole(p *wsireader.Plane) bool {
	return w.Rect.Origin == (wsireader.Point{}) && w.Rect.Size == p.Levels[0].Size
}

// crop is g's part inside r.
func (g *Grid) crop(r image.Rectangle) *Grid {
	out := NewGrid(r.Dx(), r.Dy())
	for y := range out.H {
		for x := range out.W {
			out.Set(x, y, g.At(r.Min.X+x, r.Min.Y+y))
		}
	}
	return out
}
