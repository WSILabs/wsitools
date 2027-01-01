package dicomwriter

import (
	"bytes"
	"image"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/source"
)

// leica is Leica-4's level 0 (openslide-testdata, a GT450 DICOM): origin
// 23.206, 48.338 mm, rows running toward -X and columns toward -Y.
var leica = Geometry{
	OriginX: 23.206216812134, OriginY: 48.337699890137,
	Orientation: [6]float64{0, -1, 0, -1, 0, 0},
	SpacingX:    0.00105105387047, SpacingY: 0.00105105387047,
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// TestGeometryAt: a pixel's slide position follows the orientation from
// the origin, and Moved puts the origin at a pixel. Leica-4's level 0 ends
// at X = 0 (its last row), and its per-frame positions say so too.
func TestGeometryAt(t *testing.T) {
	x, y := leica.At(0, 0, leica.SpacingX, leica.SpacingY)
	if !near(x, leica.OriginX) || !near(y, leica.OriginY) {
		t.Errorf("pixel 0,0 at %v,%v, want the origin", x, y)
	}
	// Leica-4's level-0 frame at column 18945, row 22017 (1-based) is
	// recorded at 0.06621717834473, 28.426... mm.
	x, y = leica.At(18944, 22016, leica.SpacingX, leica.SpacingY)
	if math.Abs(x-0.0662172) > 1e-5 || math.Abs(y-(48.337699890137-18944*0.00105105387047)) > 1e-9 {
		t.Errorf("frame at %v,%v", x, y)
	}
	m := leica.Moved(1000, 2000)
	if !near(m.OriginX, 23.206216812134-2000*0.00105105387047) || !near(m.OriginY, 48.337699890137-1000*0.00105105387047) {
		t.Errorf("moved origin %v,%v", m.OriginX, m.OriginY)
	}
	if !leica.Valid() {
		t.Error("Leica's geometry is valid")
	}
	if (Geometry{Orientation: [6]float64{1, 0, 0, 1, 0, 0}}).Valid() || (Geometry{}).Valid() {
		t.Error("parallel or zero direction cosines are not valid")
	}
}

// TestSlidePlacement: a level of a source level's size keeps that level's
// geometry, with its spacing; any other takes Base, at the writer's own
// spacing. An associated image takes the source's of its type and size;
// an unmatched thumbnail takes Base, any other unmatched one nothing.
func TestSlidePlacement(t *testing.T) {
	l1 := leica
	l1.OriginX, l1.SpacingX, l1.SpacingY = 23.203063964844, 0.0042042, 0.0042042
	label := Geometry{OriginY: 76.2, Orientation: [6]float64{1, 0, 0, 0, -1, 0}, SpacingX: 0.039, SpacingY: 0.039}
	p := &SlidePlacement{
		FrameOfReference: "1.2.3",
		Base:             leica,
		Levels:           map[image.Point]Geometry{{X: 5843, Y: 5519}: l1},
		Associated:       map[AssociatedKey]Geometry{{Type: "label", Size: image.Point{X: 608, Y: 547}}: label},
	}
	if g, _ := p.level(image.Point{X: 5843, Y: 5519}); g != l1 {
		t.Errorf("level 1: %+v", g)
	}
	g, ok := p.level(image.Point{X: 11687, Y: 11040})
	if !ok || g.OriginX != leica.OriginX || g.SpacingX != 0 || g.Orientation != leica.Orientation {
		t.Errorf("a rebuilt level: %+v", g)
	}
	if g, ok := p.associated("label", image.Point{X: 608, Y: 547}); !ok || g != label {
		t.Errorf("label: %+v", g)
	}
	if g, ok := p.associated("thumbnail", image.Point{X: 1024, Y: 768}); !ok || g.OriginX != leica.OriginX || g.SpacingX != 0 {
		t.Errorf("thumbnail: %+v", g)
	}
	if _, ok := p.associated("overview", image.Point{X: 10, Y: 10}); ok {
		t.Error("an unmatched overview has no geometry")
	}
	if got := p.sharedFor(SharedUIDs{FrameOfReference: "new"}).FrameOfReference; got != "1.2.3" {
		t.Errorf("Frame of Reference %q", got)
	}
	var none *SlidePlacement
	if _, ok := none.level(image.Point{X: 1, Y: 1}); ok {
		t.Error("no placement: no geometry")
	}
	if got := none.sharedFor(SharedUIDs{FrameOfReference: "new"}).FrameOfReference; got != "new" {
		t.Errorf("no placement: Frame of Reference %q", got)
	}
}

// TestWriteVolumeInstanceSlide: with a placement, the instance carries its
// Frame of Reference, origin and orientation, and each sparse frame's
// Plane Position (Slide) is its top-left pixel's place along them
// (wsitools#270).
func TestWriteVolumeInstanceSlide(t *testing.T) {
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = "../../sample_files"
	}
	path := filepath.Join(dir, "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(path); err != nil {
		t.Skip("no CMU SVS fixture")
	}
	src, err := source.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	base := leica
	base.SpacingX, base.SpacingY = 0, 0
	var buf bytes.Buffer
	if err := WriteVolumeInstance(&buf, src, 0, Options{
		TileOrder: tileorder.HilbertCurve,
		Slide:     &SlidePlacement{FrameOfReference: "1.2.826.0.1.270", Base: base},
	}); err != nil {
		t.Fatal(err)
	}
	ds, err := dicom.Parse(bytes.NewReader(buf.Bytes()), int64(buf.Len()), nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	checkTagOrder(t, "dataset", ds.Elements)
	if got := firstStrA(t, ds, tag.FrameOfReferenceUID); got != "1.2.826.0.1.270" {
		t.Errorf("Frame of Reference %q", got)
	}
	ds0, _ := ds.FindElementByTag(tag.ImageOrientationSlide)
	if got := ds0.Value.GetValue().([]string); len(got) != 6 || got[0] != "0" || got[1] != "-1" || got[3] != "-1" || got[5] != "0" {
		t.Errorf("Image Orientation (Slide) %v", got)
	}
	origin, _ := ds.FindElementByTag(tag.TotalPixelMatrixOriginSequence)
	oi := dicom.Dataset{Elements: origin.Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element)}
	if ox := dsFloat(t, oi, tag.XOffsetInSlideCoordinateSystem); !near(ox, leica.OriginX) {
		t.Errorf("origin X %v", ox)
	}
	sp, _ := ds.FindElementByTagNested(tag.PixelSpacing)
	spv := sp.Value.GetValue().([]string)
	psY, _ := strconv.ParseFloat(spv[0], 64)
	psX, _ := strconv.ParseFloat(spv[1], 64)
	pf, _ := ds.FindElementByTag(tag.PerFrameFunctionalGroupsSequence)
	for i, it := range pf.Value.GetValue().([]*dicom.SequenceItemValue) {
		item := dicom.Dataset{Elements: it.GetValue().([]*dicom.Element)}
		pos, _ := item.FindElementByTag(tag.PlanePositionSlideSequence)
		p := dicom.Dataset{Elements: pos.Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element)}
		col, _ := p.FindElementByTag(tag.ColumnPositionInTotalImagePixelMatrix)
		row, _ := p.FindElementByTag(tag.RowPositionInTotalImagePixelMatrix)
		wx, wy := base.At(col.Value.GetValue().([]int)[0]-1, row.Value.GetValue().([]int)[0]-1, psX, psY)
		if x, y := dsFloat(t, p, tag.XOffsetInSlideCoordinateSystem), dsFloat(t, p, tag.YOffsetInSlideCoordinateSystem); math.Abs(x-wx) > 1e-6 || math.Abs(y-wy) > 1e-6 {
			t.Fatalf("frame %d at %v,%v, want %v,%v", i, x, y, wx, wy)
		}
	}
}

func dsFloat(t *testing.T, ds dicom.Dataset, tg tag.Tag) float64 {
	t.Helper()
	el, err := ds.FindElementByTag(tg)
	if err != nil {
		t.Fatalf("missing %v", tg)
	}
	f, err := strconv.ParseFloat(el.Value.GetValue().([]string)[0], 64)
	if err != nil {
		t.Fatalf("%v: %v", tg, err)
	}
	return f
}
