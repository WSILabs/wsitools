package dicomwriter

import (
	"bytes"
	"errors"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/source"
)

// holeySource is a source whose level 0 reports some tiles empty
// (wsireader.ErrSparseTile), as a sparse source does.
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

// TestEmptyTiles (wsitools#144 scaffolding): with Options.EmptyTiles, tiles a
// source reports empty are left out and the instance is TILED_SPARSE, its
// frames the other tiles in the tile order, each at its own position; it
// reads back with the empty tiles empty and the rest byte for byte. Without
// it, an empty tile fails the write, as before.
func TestEmptyTiles(t *testing.T) {
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = "../../sample_files"
	}
	p := filepath.Join(dir, "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(p); err != nil {
		t.Skip("no CMU SVS fixture")
	}
	base, err := source.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	empty := func(x, y int) bool { return (x+2*y)%3 == 0 }
	src := holeySource{Source: base, empty: empty}

	if err := WriteVolumeInstance(&bytes.Buffer{}, src, 0, Options{}); !errors.Is(err, wsireader.ErrSparseTile) {
		t.Fatalf("without EmptyTiles: err %v, want ErrSparseTile", err)
	}

	lvl := base.Levels()[0]
	grid, ts := lvl.Grid(), lvl.TileSize()
	for _, order := range []tileorder.OrderStrategy{tileorder.RowMajor, tileorder.HilbertCurve} {
		t.Run(order.Name(), func(t *testing.T) {
			var buf bytes.Buffer
			if err := WriteVolumeInstance(&buf, src, 0, Options{TileOrder: order, EmptyTiles: true}); err != nil {
				t.Fatal(err)
			}
			ds, err := dicom.Parse(bytes.NewReader(buf.Bytes()), int64(buf.Len()), nil)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			checkTagOrder(t, "dataset", ds.Elements)
			if got := firstStrA(t, ds, tag.DimensionOrganizationType); got != "TILED_SPARSE" {
				t.Errorf("DimensionOrganizationType = %q, want TILED_SPARSE", got)
			}
			var want []image.Point
			for i := uint32(0); i < uint32(grid.X*grid.Y); i++ {
				x, y := order.IndexToXY(i, uint32(grid.X), uint32(grid.Y))
				if !empty(int(x), int(y)) {
					want = append(want, image.Point{X: int(x), Y: int(y)})
				}
			}
			pf, err := ds.FindElementByTag(tag.PerFrameFunctionalGroupsSequence)
			if err != nil {
				t.Fatal(err)
			}
			items := pf.Value.GetValue().([]*dicom.SequenceItemValue)
			if len(items) != len(want) {
				t.Fatalf("%d frames, want %d", len(items), len(want))
			}
			for i, it := range items {
				for _, e := range it.GetValue().([]*dicom.Element) {
					if e.Tag != tag.PlanePositionSlideSequence {
						continue
					}
					var col, row int
					for _, pe := range e.Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element) {
						switch pe.Tag {
						case tag.ColumnPositionInTotalImagePixelMatrix:
							col = pe.Value.GetValue().([]int)[0]
						case tag.RowPositionInTotalImagePixelMatrix:
							row = pe.Value.GetValue().([]int)[0]
						}
					}
					if col != want[i].X*ts.X+1 || row != want[i].Y*ts.Y+1 {
						t.Fatalf("frame %d at (%d,%d), want tile %v", i, col, row, want[i])
					}
				}
			}

			// Read back.
			out := filepath.Join(t.TempDir(), "level0.dcm")
			if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			sl, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatal(err)
			}
			defer sl.Close()
			rl := &sl.Default().Levels[0]
			tb := make([]byte, lvl.TileMaxSize())
			for y := 0; y < grid.Y; y++ {
				for x := 0; x < grid.X; x++ {
					got, err := rl.Tile(x, y)
					if empty(x, y) {
						if !errors.Is(err, wsireader.ErrSparseTile) {
							t.Fatalf("empty tile (%d,%d): err %v, want ErrSparseTile", x, y, err)
						}
						continue
					}
					if err != nil {
						t.Fatalf("tile (%d,%d): %v", x, y, err)
					}
					n, err := lvl.TileInto(x, y, tb)
					if err != nil {
						t.Fatal(err)
					}
					// An odd-length frame is padded with one 0x00.
					if !bytes.Equal(bytes.TrimSuffix(got, []byte{0}), bytes.TrimSuffix(tb[:n], []byte{0})) {
						t.Fatalf("tile (%d,%d): bytes differ from the source", x, y)
					}
				}
			}
		})
	}
}

// TestEmptyTilesAllEmpty: a level whose every tile is empty can't be an
// instance (it needs a frame).
func TestEmptyTilesAllEmpty(t *testing.T) {
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = "../../sample_files"
	}
	p := filepath.Join(dir, "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(p); err != nil {
		t.Skip("no CMU SVS fixture")
	}
	base, err := source.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	src := holeySource{Source: base, empty: func(int, int) bool { return true }}
	if err := WriteVolumeInstance(&bytes.Buffer{}, src, 0, Options{EmptyTiles: true}); err == nil {
		t.Fatal("an all-empty level was written")
	}
}
