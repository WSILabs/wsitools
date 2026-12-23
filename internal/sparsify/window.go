package sparsify

import (
	"errors"
	"fmt"
	"image"

	"github.com/wsilabs/wsireader"
)

// Window is a crop of a plane that every level can copy as stored: Rect in
// level-0 pixels, and each level's tiles under it. Its edges lie on every
// level's tile grid, or on the slide's edge.
type Window struct {
	// Requested is the rectangle asked for, and Rect the one snapped
	// outward to the grid, both in level-0 pixels.
	Requested, Rect wsireader.Region
	// Levels holds each level's part, level 0 first.
	Levels []WindowLevel
}

// WindowLevel is one level's part of a Window.
type WindowLevel struct {
	// Tiles is the level's tiles inside the window, in its tile grid.
	Tiles image.Rectangle
	// Size is the cropped level's size in pixels.
	Size wsireader.Size
}

// ErrUncroppable is returned for a plane whose levels can't be cropped
// without re-encoding.
var ErrUncroppable = errors.New("sparsify: can't crop without re-encoding")

// Snap snaps r outward to a window of plane p that every level can copy as
// stored: onto the tile grid of every level, which for a pyramid is the
// coarsest level's grid. Each level must be level 0 reduced by a whole
// factor. r is clipped to the slide first.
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

	// Each level's tile, in level-0 pixels; the window's edges must fall on
	// a multiple of every one.
	unitX, unitY := 1, 1
	span := make([]image.Point, len(p.Levels))
	for i := range p.Levels {
		l := &p.Levels[i]
		f, err := factorOf(l0.Size, l.Size)
		if err != nil {
			return nil, fmt.Errorf("%w: level %d: %v", ErrUncroppable, i, err)
		}
		span[i] = image.Point{X: f * l.TileSize.W, Y: f * l.TileSize.H}
		unitX, unitY = lcm(unitX, span[i].X), lcm(unitY, span[i].Y)
	}
	x0, y0 = x0/unitX*unitX, y0/unitY*unitY
	x1, y1 = min((x1+unitX-1)/unitX*unitX, l0.Size.W), min((y1+unitY-1)/unitY*unitY, l0.Size.H)

	w := &Window{
		Requested: r,
		Rect:      wsireader.Region{Origin: wsireader.Point{X: x0, Y: y0}, Size: wsireader.Size{W: x1 - x0, H: y1 - y0}},
	}
	for i := range p.Levels {
		l := &p.Levels[i]
		tx0, ty0 := x0/span[i].X, y0/span[i].Y
		tx1, ty1 := l.Grid.W, l.Grid.H
		if x1 < l0.Size.W {
			tx1 = min(x1/span[i].X, tx1)
		}
		if y1 < l0.Size.H {
			ty1 = min(y1/span[i].Y, ty1)
		}
		w.Levels = append(w.Levels, WindowLevel{
			Tiles: image.Rect(tx0, ty0, tx1, ty1),
			Size: wsireader.Size{
				W: min((tx1-tx0)*l.TileSize.W, l.Size.W-tx0*l.TileSize.W),
				H: min((ty1-ty0)*l.TileSize.H, l.Size.H-ty0*l.TileSize.H),
			},
		})
	}
	return w, nil
}

// Whole reports whether w is the whole slide of plane p.
func (w *Window) Whole(p *wsireader.Plane) bool {
	return w.Rect.Origin == (wsireader.Point{}) && w.Rect.Size == p.Levels[0].Size
}

// factorOf is the whole factor that reduces size0 to size, as a pyramid
// rounds it (down or up), or an error.
func factorOf(size0, size wsireader.Size) (int, error) {
	if size.W <= 0 || size.H <= 0 {
		return 0, errors.New("it is empty")
	}
	f := (size0.W + size.W/2) / size.W
	fits := func(a, b int) bool { return f > 0 && (a/f == b || (a+f-1)/f == b) }
	if !fits(size0.W, size.W) || !fits(size0.H, size.H) {
		return 0, fmt.Errorf("%dx%d isn't level 0's %dx%d reduced by a whole factor", size.W, size.H, size0.W, size0.H)
	}
	return f, nil
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func lcm(a, b int) int { return a / gcd(a, b) * b }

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
