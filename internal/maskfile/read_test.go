//go:build !nowsiannotations

package maskfile

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	wa "github.com/wsilabs/wsiannotations/go"
	"github.com/wsilabs/wsireader"
)

// slide is 1000x1000 in 256-pixel tiles: a 4x4 grid whose last row and
// column are 232 pixels.
var slide = Options{Slide: wsireader.Size{W: 1000, H: 1000}, Tile: wsireader.Size{W: 256, H: 256}}

func write(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mask.geojson")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func box(x0, y0, x1, y1 float64) string {
	return fmt.Sprintf("[[%g,%g],[%g,%g],[%g,%g],[%g,%g],[%g,%g]]", x0, y0, x1, y0, x1, y1, x0, y1, x0, y0)
}

func feature(class, geom string) string {
	props := "{}"
	if class != "" {
		props = fmt.Sprintf(`{"classification":{"name":%q}}`, class)
	}
	return fmt.Sprintf(`{"type":"Feature","properties":%s,"geometry":%s}`, props, geom)
}

func collection(fs ...string) string {
	return `{"type":"FeatureCollection","features":[` + strings.Join(fs, ",") + `]}`
}

func polygon(rings ...string) string {
	return `{"type":"Polygon","coordinates":[` + strings.Join(rings, ",") + `]}`
}

// kept is the grid as rows of "#" (kept) and "." (dropped).
func kept(m *Mask) string {
	var b strings.Builder
	for y := range m.Keep.H {
		for x := range m.Keep.W {
			if m.Keep.At(x, y) {
				b.WriteByte('#')
			} else {
				b.WriteByte('.')
			}
		}
		b.WriteByte('/')
	}
	return b.String()
}

func TestRead(t *testing.T) {
	for _, c := range []struct {
		name, json, class, want string
		ignored, outside        int
	}{
		// Edges on the tile grid: the tiles it only touches aren't kept.
		{name: "on the grid", json: collection(feature("", polygon(box(256, 256, 768, 512)))),
			want: "..../.##./..../..../"},
		// A sliver in a tile's corner keeps it.
		{name: "sliver", json: collection(feature("", polygon("[[999,999],[999.5,999],[999,999.5],[999,999]]"))),
			want: "..../..../..../...#/"},
		// The hole drops the tile wholly inside it.
		{name: "hole", json: collection(feature("Tissue", polygon(box(0, 0, 1000, 1000), box(300, 300, 800, 800)))),
			want: "####/####/##.#/####/"},
		// ... unless another feature covers it.
		{name: "hole covered", json: collection(
			feature("Tissue", polygon(box(0, 0, 1000, 1000), box(300, 300, 800, 800))),
			feature("Tumor", polygon(box(600, 600, 650, 650)))),
			want: "####/####/####/####/"},
		{name: "class", class: "Tumor", json: collection(
			feature("Tissue", polygon(box(0, 0, 1000, 1000), box(300, 300, 800, 800))),
			feature("Tumor", polygon(box(600, 600, 650, 650)))),
			want: "..../..../..#./..../"},
		// Points and lines are left out; a bow tie is repaired.
		{name: "points, lines and a bow tie", json: collection(
			feature("", `{"type":"Point","coordinates":[10,10]}`),
			feature("", `{"type":"LineString","coordinates":[[10,10],[900,900]]}`),
			feature("", polygon("[[0,0],[100,100],[100,0],[0,100],[0,0]]"))),
			want: "#.../..../..../..../", ignored: 2},
		// Parts outside the slide are clipped; a polygon wholly outside is counted.
		{name: "outside", json: collection(
			feature("", polygon(box(900, -500, 1500, 100))),
			feature("", polygon(box(2000, 2000, 2100, 2100)))),
			want: "...#/..../..../..../", outside: 1},
		// A bare geometry and a single feature are read as well.
		{name: "single feature", json: feature("", polygon(box(10, 10, 20, 20))), want: "#.../..../..../..../"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := slide
			o.Class = c.class
			m, err := Read(write(t, c.json), o)
			if err != nil {
				t.Fatal(err)
			}
			if got := kept(m); got != c.want {
				t.Errorf("kept %s, want %s", got, c.want)
			}
			if m.Ignored != c.ignored || m.Outside != c.outside {
				t.Errorf("ignored %d outside %d, want %d %d", m.Ignored, m.Outside, c.ignored, c.outside)
			}
		})
	}
}

func TestReadRefuses(t *testing.T) {
	for _, c := range []struct {
		name, json, class string
		want              error
		says              string
	}{
		{name: "no areas", json: collection(feature("", `{"type":"Point","coordinates":[10,10]}`)), want: ErrNoAreas},
		{name: "empty", json: collection(), want: ErrNoAreas},
		{name: "all outside", json: collection(feature("", polygon(box(2000, 0, 2100, 100)))), want: ErrOutside},
		{name: "no such class", class: "Tumor", json: collection(feature("Tissue", polygon(box(0, 0, 10, 10))), feature("", polygon(box(0, 0, 10, 10)))),
			says: `no features of class "Tumor"; its classes are "(none)", "Tissue"`},
		{name: "not geojson", json: `<Annotations><Annotation/></Annotations>`, says: "isn't GeoJSON"},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := slide
			o.Class = c.class
			_, err := Read(write(t, c.json), o)
			if err == nil {
				t.Fatal("accepted")
			}
			if c.want != nil && !errors.Is(err, c.want) || c.says != "" && !strings.Contains(err.Error(), c.says) {
				t.Errorf("err %v", err)
			}
		})
	}
}

// TestReadFragmented: a mask of many small pieces is flagged.
func TestReadFragmented(t *testing.T) {
	var fs []string
	for i := range 60 {
		x, y := float64(i%10*90), float64(i/10*90)
		fs = append(fs, feature("", polygon(box(x, y, x+20, y+20))))
	}
	m, err := Read(write(t, collection(fs...)), slide)
	if err != nil {
		t.Fatal(err)
	}
	if m.Pieces != 60 || m.Small != 60 || !m.Fragmented() {
		t.Errorf("pieces %d small %d fragmented %v", m.Pieces, m.Small, m.Fragmented())
	}
	m, err = Read(write(t, collection(feature("", polygon(box(0, 0, 500, 500))))), slide)
	if err != nil || m.Pieces != 1 || m.Fragmented() {
		t.Errorf("one piece: %+v, %v", m, err)
	}
}

// TestReadMatchesTileByTile: the halving search keeps exactly the tiles a
// tile-by-tile intersection does, on a ragged slide and an awkward shape.
func TestReadMatchesTileByTile(t *testing.T) {
	o := Options{Slide: wsireader.Size{W: 3001, H: 2003}, Tile: wsireader.Size{W: 240, H: 240}}
	// A star with a hole and a far island.
	var star []string
	for i := range 23 {
		a, r := 2*math.Pi*float64(i)/22, 900.0
		if i%2 == 1 {
			r = 350
		}
		star = append(star, fmt.Sprintf("[%g,%g]", 1500+r*math.Cos(a), 1000+r*math.Sin(a)))
	}
	star[22] = star[0]
	js := collection(
		feature("", polygon("["+strings.Join(star, ",")+"]", box(1300, 800, 1700, 1200))),
		feature("", polygon(box(2950, 1990, 3001, 2003))))
	p := write(t, js)
	m, err := Read(p, o)
	if err != nil {
		t.Fatal(err)
	}

	doc, err := wa.ReadJSON([]byte(js), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	var gs []*wa.Geometry
	for i := range doc.FeatureCount(0) {
		f, _ := doc.Feature(0, i)
		g, err := f.Geometry()
		if err != nil {
			t.Fatal(err)
		}
		gs = append(gs, g)
	}
	u, err := wa.Union(gs...)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for y := range m.Keep.H {
		for x := range m.Keep.W {
			c, err := u.ClipByRect(float64(x*240), float64(y*240), float64(min((x+1)*240, 3001)), float64(min((y+1)*240, 2003)))
			if err != nil {
				t.Fatal(err)
			}
			a, _ := c.Area(nil)
			c.Close()
			if want := a > 0; m.Keep.At(x, y) != want {
				t.Errorf("tile %d,%d: kept %v, overlap %g", x, y, m.Keep.At(x, y), a)
			}
			if a > 0 {
				n++
			}
		}
	}
	if n == 0 || n == m.Keep.W*m.Keep.H || !m.Keep.At(12, 8) || m.Keep.At(6, 4) {
		t.Errorf("%d tiles kept: the shape should keep some, not all, with the island and the hole", n)
	}
}
