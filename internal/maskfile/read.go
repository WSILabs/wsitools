//go:build !nowsiannotations

package maskfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	wa "github.com/wsilabs/wsiannotations/go"

	"github.com/wsilabs/wsitools/internal/sparsify"
)

// Read reads the GeoJSON (or wsiannotations canonical JSON) mask at path,
// in level-0 pixels, and finds the level-0 tiles it keeps: those its merged
// areas overlap. Points and lines are left out; holes are honored. A tile
// the mask only touches along its edge isn't kept.
func Read(path string, o Options) (*Mask, error) {
	if o.Slide.W <= 0 || o.Slide.H <= 0 || o.Tile.W <= 0 || o.Tile.H <= 0 {
		return nil, fmt.Errorf("maskfile: slide %v, tiles %v", o.Slide, o.Tile)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	doc, err := wa.ReadJSON(data, nil)
	if err != nil {
		if errors.Is(err, &wa.Error{Status: wa.ErrParse}) {
			return nil, fmt.Errorf("%s isn't GeoJSON (%w); convert other formats to GeoJSON with wsiannotations first", path, err)
		}
		return nil, err
	}
	defer doc.Close()

	m := &Mask{}
	for _, is := range doc.Issues() {
		s := is.Code + ": " + is.Message
		if is.Path != "" {
			s += " (at " + is.Path + ")"
		}
		m.Issues = append(m.Issues, s)
	}
	var areas []*wa.Geometry
	defer func() {
		for _, a := range areas {
			a.Close()
		}
	}()
	classes := map[string]bool{}
	W, H := float64(o.Slide.W), float64(o.Slide.H)
	for layer := range doc.LayerCount() {
		fs, err := doc.Features(layer)
		if err != nil {
			return nil, err
		}
		for _, f := range fs {
			classes[f.Class()] = true
			if o.Class != "" && f.Class() != o.Class {
				continue
			}
			g, err := f.Geometry()
			if err != nil {
				return nil, fmt.Errorf("%s: feature %q: %w", path, f.ID, err)
			}
			kind, err := geometryType(g)
			if err != nil || (kind != "Polygon" && kind != "MultiPolygon") {
				g.Close()
				m.Ignored++
				continue
			}
			v, err := g.MakeValid()
			g.Close()
			if err != nil {
				return nil, fmt.Errorf("%s: feature %q: %w", path, f.ID, err)
			}
			m.Features++
			if x0, y0, x1, y1, err := v.Bounds(); err != nil || x1 <= 0 || y1 <= 0 || x0 >= W || y0 >= H {
				m.Outside++
			}
			areas = append(areas, v)
		}
	}
	if o.Class != "" && m.Features+m.Ignored == 0 {
		names := make([]string, 0, len(classes))
		for c := range classes {
			if c == "" {
				c = "(none)"
			}
			names = append(names, fmt.Sprintf("%q", c))
		}
		slices.Sort(names)
		return nil, fmt.Errorf("%s has no features of class %q; its classes are %s", path, o.Class, strings.Join(names, ", "))
	}
	if m.Features == 0 {
		return nil, ErrNoAreas
	}

	u, err := wa.Union(areas...)
	if err != nil {
		return nil, err
	}
	mask, err := u.ClipByRect(0, 0, W, H)
	u.Close()
	if err != nil {
		return nil, err
	}
	defer mask.Close()
	if a, err := mask.Area(nil); err != nil {
		return nil, err
	} else if a <= 0 {
		if m.Outside == m.Features {
			return nil, ErrOutside
		}
		return nil, ErrNoAreas
	}
	if m.Pieces, m.Small, err = pieces(mask, float64(o.Tile.W*o.Tile.H)); err != nil {
		return nil, err
	}

	t := &tiler{o: o, gw: (o.Slide.W + o.Tile.W - 1) / o.Tile.W, gh: (o.Slide.H + o.Tile.H - 1) / o.Tile.H}
	t.keep = sparsify.NewGrid(t.gw, t.gh)
	x0, y0, x1, y1, err := mask.Bounds()
	if err != nil {
		return nil, err
	}
	tx0, ty0 := max(0, int(x0)/o.Tile.W), max(0, int(y0)/o.Tile.H)
	tx1, ty1 := min(t.gw, int(x1)/o.Tile.W+1), min(t.gh, int(y1)/o.Tile.H+1)
	if err := t.cover(mask, tx0, ty0, tx1, ty1); err != nil {
		return nil, err
	}
	m.Keep = t.keep
	return m, nil
}

// tiler finds the tiles an area overlaps, by halving the tile range: a part
// of the area that misses a range, or covers it so nearly that no tile can
// be left out, settles every tile in it with one clip.
type tiler struct {
	o      Options
	gw, gh int
	keep   *sparsify.Grid
}

// cover marks the tiles in [tx0,tx1) x [ty0,ty1) that g overlaps.
func (t *tiler) cover(g *wa.Geometry, tx0, ty0, tx1, ty1 int) error {
	tw, th := t.o.Tile.W, t.o.Tile.H
	x0, y0 := tx0*tw, ty0*th
	x1, y1 := min(tx1*tw, t.o.Slide.W), min(ty1*th, t.o.Slide.H)
	c, err := g.ClipByRect(float64(x0), float64(y0), float64(x1), float64(y1))
	if err != nil {
		return err
	}
	defer c.Close()
	a, err := c.Area(nil)
	if err != nil || a <= 0 {
		return err
	}
	// The smallest tile in the range: the slide's last row and column may
	// be narrower. If less than that is missing, every tile is overlapped.
	mw, mh := min(tw, x1-(tx1-1)*tw), min(th, y1-(ty1-1)*th)
	if tx1-tx0 == 1 && ty1-ty0 == 1 || float64((x1-x0)*(y1-y0))-a < float64(mw*mh) {
		for y := ty0; y < ty1; y++ {
			for x := tx0; x < tx1; x++ {
				t.keep.Set(x, y, true)
			}
		}
		return nil
	}
	if tx1-tx0 >= ty1-ty0 {
		mid := (tx0 + tx1) / 2
		if err := t.cover(c, tx0, ty0, mid, ty1); err != nil {
			return err
		}
		return t.cover(c, mid, ty0, tx1, ty1)
	}
	mid := (ty0 + ty1) / 2
	if err := t.cover(c, tx0, ty0, tx1, mid); err != nil {
		return err
	}
	return t.cover(c, tx0, mid, tx1, ty1)
}

// geometryType is g's GeoJSON type.
func geometryType(g *wa.Geometry) (string, error) {
	b, err := g.GeoJSON()
	if err != nil {
		return "", err
	}
	var v struct{ Type string }
	if err := json.Unmarshal(b, &v); err != nil {
		return "", err
	}
	return v.Type, nil
}

// pieces counts an area's polygons, and those of them smaller than small
// square pixels (outer ring less holes).
func pieces(g *wa.Geometry, small float64) (n, nSmall int, err error) {
	b, err := g.GeoJSON()
	if err != nil {
		return 0, 0, err
	}
	var v struct {
		Type        string
		Coordinates json.RawMessage
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return 0, 0, err
	}
	var polys [][][][2]float64
	switch v.Type {
	case "Polygon":
		var p [][][2]float64
		err = json.Unmarshal(v.Coordinates, &p)
		polys = append(polys, p)
	case "MultiPolygon":
		err = json.Unmarshal(v.Coordinates, &polys)
	default:
		err = fmt.Errorf("maskfile: the merged mask is a %s", v.Type)
	}
	if err != nil {
		return 0, 0, err
	}
	for _, p := range polys {
		a := 0.0
		for i, ring := range p {
			r := ringArea(ring)
			if i == 0 {
				a += r
			} else {
				a -= r
			}
		}
		if a < small {
			nSmall++
		}
	}
	return len(polys), nSmall, nil
}

// ringArea is a closed ring's area (shoelace), unsigned.
func ringArea(r [][2]float64) float64 {
	s := 0.0
	for i := 0; i+1 < len(r); i++ {
		s += r[i][0]*r[i+1][1] - r[i+1][0]*r[i][1]
	}
	if s < 0 {
		s = -s
	}
	return s / 2
}
