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

// TestEmptyTilesDimensionIndex (wsitools#269): with the first tile column
// and an inner tile row empty, the frames' Dimension Index Values still run
// 1, 2, ... with no gaps, each the ordinal of the frame's column (row) among
// those holding frames, in the order of their positions.
func TestEmptyTilesDimensionIndex(t *testing.T) {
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
	grid := base.Levels()[0].Grid()
	if grid.X < 3 || grid.Y < 3 {
		t.Skipf("level 0 is %v tiles; the test needs 3x3", grid)
	}
	const emptyRow = 1
	src := holeySource{Source: base, empty: func(x, y int) bool { return x == 0 || y == emptyRow }}
	var buf bytes.Buffer
	if err := WriteVolumeInstance(&buf, src, 0, Options{EmptyTiles: true}); err != nil {
		t.Fatal(err)
	}
	ds, err := dicom.Parse(bytes.NewReader(buf.Bytes()), int64(buf.Len()), nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	pf, err := ds.FindElementByTag(tag.PerFrameFunctionalGroupsSequence)
	if err != nil {
		t.Fatal(err)
	}
	ts := base.Levels()[0].TileSize()
	cols, rows := map[int]bool{}, map[int]bool{}
	for i, it := range pf.Value.GetValue().([]*dicom.SequenceItemValue) {
		var idx []int
		var col, row int
		for _, e := range it.GetValue().([]*dicom.Element) {
			switch e.Tag {
			case tag.FrameContentSequence:
				for _, fe := range e.Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element) {
					if fe.Tag == tag.DimensionIndexValues {
						idx = fe.Value.GetValue().([]int)
					}
				}
			case tag.PlanePositionSlideSequence:
				for _, pe := range e.Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element) {
					switch pe.Tag {
					case tag.ColumnPositionInTotalImagePixelMatrix:
						col = pe.Value.GetValue().([]int)[0]
					case tag.RowPositionInTotalImagePixelMatrix:
						row = pe.Value.GetValue().([]int)[0]
					}
				}
			}
		}
		tx, ty := (col-1)/ts.X, (row-1)/ts.Y
		// Tile column tx is the tx-th present column (column 0 is empty);
		// tile row ty is the ty+1-th present row above the empty one, the
		// ty-th below it.
		wantCol, wantRow := tx, ty+1
		if ty > emptyRow {
			wantRow = ty
		}
		if len(idx) != 2 || idx[0] != wantCol || idx[1] != wantRow {
			t.Fatalf("frame %d, tile (%d,%d): Dimension Index Values %v, want [%d %d]", i, tx, ty, idx, wantCol, wantRow)
		}
		cols[idx[0]], rows[idx[1]] = true, true
	}
	for n, set := range map[string]map[int]bool{"column": cols, "row": rows} {
		for i := 1; i <= len(set); i++ {
			if !set[i] {
				t.Errorf("%s index %d missing from 1..%d", n, i, len(set))
			}
		}
	}
	if len(cols) != grid.X-1 || len(rows) != grid.Y-1 {
		t.Errorf("%d column and %d row indices, want %d and %d", len(cols), len(rows), grid.X-1, grid.Y-1)
	}
}

// TestDimensionIndices: ordinals among the columns and rows present; with
// all present, the tile's own column and row plus 1.
func TestDimensionIndices(t *testing.T) {
	col, row := dimensionIndices([]image.Point{{X: 5, Y: 2}, {X: 2, Y: 2}, {X: 9, Y: 7}, {X: 2, Y: 7}})
	if col[2] != 1 || col[5] != 2 || col[9] != 3 || row[2] != 1 || row[7] != 2 || len(col) != 3 || len(row) != 2 {
		t.Errorf("col %v, row %v", col, row)
	}
	var full []image.Point
	for y := range 3 {
		for x := range 4 {
			full = append(full, image.Point{X: x, Y: y})
		}
	}
	col, row = dimensionIndices(full)
	for x := range 4 {
		if col[x] != x+1 {
			t.Errorf("full grid: column %d index %d", x, col[x])
		}
	}
	for y := range 3 {
		if row[y] != y+1 {
			t.Errorf("full grid: row %d index %d", y, row[y])
		}
	}
}
