package tileverify

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"

	"github.com/wsilabs/wsitools/internal/blanktile"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/sparsify"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

func fixture(t *testing.T, rel string) string {
	t.Helper()
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "sample_files")
	}
	p := filepath.Join(dir, rel)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture %s not present", p)
	}
	return p
}

func open(t *testing.T, p string) *wsireader.Slide {
	t.Helper()
	s, err := wsireader.OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// plan is what the test writes at each slot of level 0.
type plan struct {
	blank     map[[2]int]bool // background slots, and one tissue slot
	tissue    [2]int          // the tissue slot made blank
	wrong     [2]int          // a slot given another tile's bytes
	wrongFrom [2]int
}

// makePlan marks the source's background tiles (under 1% content against
// the background color), picks its tile with the most content to blank, and
// a pair of tissue tiles to swap.
func makePlan(t *testing.T, l *wsireader.Level, bg [3]uint8) plan {
	t.Helper()
	p := plan{blank: map[[2]int]bool{}}
	best := -1.0
	var tissue [][2]int
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			img, err := l.DecodedTile(x, y, wsireader.WithFormat(decoder.RGB8))
			if err != nil {
				t.Fatal(err)
			}
			c := content(l, img, x, y, bg)
			if c < 0.01 {
				p.blank[[2]int{x, y}] = true
			} else if c > 0.5 {
				tissue = append(tissue, [2]int{x, y})
			}
			if c > best {
				best, p.tissue = c, [2]int{x, y}
			}
		}
	}
	if len(p.blank) == 0 || len(tissue) < 3 {
		t.Fatalf("fixture has %d background and %d tissue tiles", len(p.blank), len(tissue))
	}
	p.blank[p.tissue] = true
	for _, c := range tissue {
		if c != p.tissue {
			if p.wrong == ([2]int{}) {
				p.wrong = c
			} else if p.wrongFrom == ([2]int{}) {
				p.wrongFrom = c
			}
		}
	}
	return p
}

// TestTIFF writes level 0 of CMU-1-Small-Region as standalone tiles: the
// background slots and one tissue slot share a blanktile tile, one slot
// holds another tile's bytes, the rest are copies.
func TestTIFF(t *testing.T) {
	srcPath := fixture(t, "svs/CMU-1-Small-Region.svs")
	src := open(t, srcPath)
	sl := &src.Default().Levels[0]
	if len(src.Default().Levels) != 1 {
		t.Fatalf("fixture has %d levels; the test writes one", len(src.Default().Levels))
	}
	bg, err := sparsify.BackgroundColor(sl)
	if err != nil {
		t.Fatal(err)
	}
	p := makePlan(t, sl, bg)

	tile00, err := sl.Tile(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	blank, err := blanktile.JPEG(tile00, nil, true, blanktile.RGB(bg)) // Aperio tiles: R, G, B
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out.tiff")
	w, err := streamwriter.Create(out, streamwriter.Options{ToolsVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	h, err := w.AddLevel(streamwriter.LevelSpec{
		ImageWidth: uint32(sl.Size.W), ImageHeight: uint32(sl.Size.H),
		TileWidth: uint32(sl.TileSize.W), TileHeight: uint32(sl.TileSize.H),
		BitsPerSample: []uint16{8, 8, 8}, SamplesPerPixel: 3,
		Photometric: 2, Compression: 7, WSIImageType: "pyramid",
	})
	if err != nil {
		t.Fatal(err)
	}
	shared, err := h.NewSharedTile(blank)
	if err != nil {
		t.Fatal(err)
	}
	for y := range sl.Grid.H {
		for x := range sl.Grid.W {
			xy := [2]int{x, y}
			switch {
			case p.blank[xy]:
				err = h.WriteSharedTile(uint32(x), uint32(y), shared)
			case xy == p.wrong:
				var b []byte
				if b, err = sl.Tile(p.wrongFrom[0], p.wrongFrom[1]); err == nil {
					err = h.WriteTile(uint32(x), uint32(y), b)
				}
			default:
				var b []byte
				if b, err = sl.Tile(x, y); err == nil {
					err = h.WriteTile(uint32(x), uint32(y), b)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	r, err := Verify(context.Background(), src, open(t, out), Options{Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	l := r.Levels[0]
	n := sl.Grid.W * sl.Grid.H
	t.Logf("background %v; counts %v; max content %.2f", r.Background, l.Counts, l.MaxContent)
	if l.Counts[Blank] != len(p.blank) || l.Counts[Differs] != 1 || l.Counts[Failed] != 0 ||
		l.Counts[Copied]+l.Counts[Reframed] != n-len(p.blank)-1 {
		t.Fatalf("counts %v; want %d blank, 1 differs, the rest copied", l.Counts, len(p.blank))
	}
	if r.OK() {
		t.Error("OK with a wrong tile")
	}
	if len(l.Problems) != 1 || [2]int{l.Problems[0].X, l.Problems[0].Y} != p.wrong {
		t.Errorf("problems %+v; want slot %v", l.Problems, p.wrong)
	}
	if len(l.Colors) != 1 || dist(l.Colors[0], bg) > 2 {
		t.Errorf("blank colors %v; want one near %v", l.Colors, bg)
	}
	if l.DroppedN != 1 || [2]int{l.Dropped[0].X, l.Dropped[0].Y} != p.tissue || l.Dropped[0].Content < 0.5 {
		t.Errorf("dropped %+v (%d); want only the tissue slot %v", l.Dropped, l.DroppedN, p.tissue)
	}
}

// TestDICOMEmpty writes CMU-1-Small-Region as DICOM with its background
// frames left out: those slots are empty, the rest copies, and nothing is
// reported dropped.
func TestDICOMEmpty(t *testing.T) {
	srcPath := fixture(t, "svs/CMU-1-Small-Region.svs")
	src := open(t, srcPath)
	sl := &src.Default().Levels[0]
	bg, err := sparsify.BackgroundColor(sl)
	if err != nil {
		t.Fatal(err)
	}
	p := makePlan(t, sl, bg)
	delete(p.blank, p.tissue)

	s, err := source.Open(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dir := t.TempDir()
	holey := holeySource{Source: s, empty: func(x, y int) bool { return p.blank[[2]int{x, y}] }}
	if err := dicomwriter.WritePyramid(holey, dicomwriter.Options{EmptyTiles: true},
		func(name string) (io.WriteCloser, error) { return os.Create(filepath.Join(dir, name+".dcm")) }); err != nil {
		t.Fatal(err)
	}
	r, err := Verify(context.Background(), src, open(t, dir), Options{Background: &bg})
	if err != nil {
		t.Fatal(err)
	}
	l := r.Levels[0]
	t.Logf("counts %v; max content %.3f", l.Counts, l.MaxContent)
	if !r.OK() || l.Counts[Empty] != len(p.blank) || l.DroppedN != 0 {
		t.Fatalf("counts %v, dropped %d; want %d empty and none dropped", l.Counts, l.DroppedN, len(p.blank))
	}
}

func TestNotTileCopy(t *testing.T) {
	a := open(t, fixture(t, "svs/CMU-1-Small-Region.svs"))
	b := open(t, fixture(t, "svs/CMU-1.svs"))
	if _, err := Verify(context.Background(), a, b, Options{}); !errors.Is(err, ErrNotTileCopy) {
		t.Fatalf("err = %v, want ErrNotTileCopy", err)
	}
}

func dist(a, b [3]uint8) int {
	d := 0
	for k := range 3 {
		v := int(a[k]) - int(b[k])
		if v < 0 {
			v = -v
		}
		d = max(d, v)
	}
	return d
}

// holeySource reports level 0's chosen tiles empty, as a sparse source does.
type holeySource struct {
	source.Source
	empty func(x, y int) bool
}

func (s holeySource) Levels() []source.Level {
	ls := append([]source.Level(nil), s.Source.Levels()...)
	ls[0] = holeyLevel{Level: ls[0], empty: s.empty}
	return ls
}

type holeyLevel struct {
	source.Level
	empty func(x, y int) bool
}

func (l holeyLevel) TileInto(x, y int, dst []byte) (int, error) {
	if l.empty(x, y) {
		return 0, &wsireader.TileError{X: x, Y: y, Err: wsireader.ErrSparseTile}
	}
	return l.Level.TileInto(x, y, dst)
}
