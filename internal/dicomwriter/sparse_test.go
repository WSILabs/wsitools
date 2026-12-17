package dicomwriter

import (
	"bytes"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/source"
)

// TestSparseFrameTiles: row-major (or no order) is TILED_FULL, so no frame
// list; any other order lists every tile once, in that order.
func TestSparseFrameTiles(t *testing.T) {
	grid := image.Point{X: 5, Y: 3}
	if sparseFrameTiles(grid, nil) != nil || sparseFrameTiles(grid, tileorder.RowMajor) != nil {
		t.Error("row-major: want nil (TILED_FULL)")
	}
	for _, o := range []tileorder.OrderStrategy{tileorder.ColumnMajor, tileorder.HilbertCurve, tileorder.Morton} {
		tiles := sparseFrameTiles(grid, o)
		if len(tiles) != grid.X*grid.Y {
			t.Fatalf("%s: %d frames, want %d", o.Name(), len(tiles), grid.X*grid.Y)
		}
		seen := map[image.Point]bool{}
		seq := make([]tileorder.Tile, len(tiles))
		for i, p := range tiles {
			if seen[p] || p.X < 0 || p.X >= grid.X || p.Y < 0 || p.Y >= grid.Y {
				t.Fatalf("%s: frame %d holds tile %v (repeated or off the grid)", o.Name(), i, p)
			}
			seen[p] = true
			seq[i] = tileorder.Tile{X: uint32(p.X), Y: uint32(p.Y)}
		}
		if !tileorder.InOrder(o, uint32(grid.X), uint32(grid.Y), seq) {
			t.Errorf("%s: frames not in order", o.Name())
		}
	}
}

// TestWriteVolumeInstanceSparse writes a Hilbert-ordered instance and checks
// the TILED_SPARSE headers: the organization type, a Dimension Index
// Sequence, and one Per-Frame Functional Groups item per frame whose Plane
// Position (Slide) names the tile that frame holds.
func TestWriteVolumeInstanceSparse(t *testing.T) {
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = "../../sample_files"
	}
	p := filepath.Join(dir, "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(p); err != nil {
		t.Skip("no CMU SVS fixture")
	}
	src, err := source.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	var buf bytes.Buffer
	if err := WriteVolumeInstance(&buf, src, 0, Options{TileOrder: tileorder.HilbertCurve}); err != nil {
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
	if _, err := ds.FindElementByTag(tag.DimensionIndexSequence); err != nil {
		t.Errorf("no DimensionIndexSequence: %v", err)
	}
	// dciodvfy requires the Optical Path Identification macro when frames
	// are not TILED_FULL; it is in the shared groups.
	shared, err := ds.FindElementByTag(tag.SharedFunctionalGroupsSequence)
	if err != nil {
		t.Fatalf("no SharedFunctionalGroupsSequence: %v", err)
	}
	hasOpticalPath := false
	for _, e := range shared.Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element) {
		hasOpticalPath = hasOpticalPath || e.Tag == tag.OpticalPathIdentificationSequence
	}
	if !hasOpticalPath {
		t.Error("shared functional groups lack OpticalPathIdentificationSequence")
	}
	pf, err := ds.FindElementByTag(tag.PerFrameFunctionalGroupsSequence)
	if err != nil {
		t.Fatalf("no PerFrameFunctionalGroupsSequence: %v", err)
	}
	items := pf.Value.GetValue().([]*dicom.SequenceItemValue)
	lvl := src.Levels()[0]
	want := sparseFrameTiles(lvl.Grid(), tileorder.HilbertCurve)
	if len(items) != len(want) {
		t.Fatalf("%d per-frame items, want %d", len(items), len(want))
	}
	ts := lvl.TileSize()
	intOf := func(elems []*dicom.Element, tg tag.Tag) int {
		for _, e := range elems {
			if e.Tag == tg {
				return e.Value.GetValue().([]int)[0]
			}
		}
		t.Fatalf("missing %v", tg)
		return 0
	}
	for i, it := range items {
		var pos []*dicom.Element
		for _, e := range it.GetValue().([]*dicom.Element) {
			if e.Tag == tag.PlanePositionSlideSequence {
				pos = e.Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element)
			}
		}
		if pos == nil {
			t.Fatalf("frame %d: no PlanePositionSlideSequence", i)
		}
		col := intOf(pos, tag.ColumnPositionInTotalImagePixelMatrix)
		row := intOf(pos, tag.RowPositionInTotalImagePixelMatrix)
		if col != want[i].X*ts.X+1 || row != want[i].Y*ts.Y+1 {
			t.Fatalf("frame %d at (%d,%d), want tile %v", i, col, row, want[i])
		}
	}
}

// checkTagOrder fails unless elems, and every sequence item inside them, are
// in ascending tag order, as DICOM requires. dciodvfy rejects a file that
// breaks this; wsireader's parser does not notice.
func checkTagOrder(t *testing.T, where string, elems []*dicom.Element) {
	t.Helper()
	for i, e := range elems {
		if i > 0 && !tagLess(elems[i-1].Tag, e.Tag) {
			t.Errorf("%s: %v follows %v", where, e.Tag, elems[i-1].Tag)
		}
		if items, ok := e.Value.GetValue().([]*dicom.SequenceItemValue); ok {
			for j, it := range items {
				checkTagOrder(t, fmt.Sprintf("%s > %v[%d]", where, e.Tag, j), it.GetValue().([]*dicom.Element))
			}
		}
	}
}

func tagLess(a, b tag.Tag) bool {
	return a.Group < b.Group || (a.Group == b.Group && a.Element < b.Element)
}
