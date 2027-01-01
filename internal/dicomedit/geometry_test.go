package dicomedit

import (
	"image"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsitools/internal/dicomwriter"
)

// TestReadSlideGeometry_Leica: Leica-4's Frame of Reference, each level's
// own origin and spacing, and its label's own orientation (wsitools#270).
func TestReadSlideGeometry_Leica(t *testing.T) {
	dir := filepath.Join(testdir(t), "dicom", "Leica-4")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("Leica-4 fixture missing")
	}
	g := ReadSlideGeometry(dir)
	if g == nil {
		t.Fatal("no geometry")
	}
	if g.FrameOfReference != "1.3.6.1.4.1.36533.1131131071219512978431291415118715218513890" {
		t.Errorf("Frame of Reference %q", g.FrameOfReference)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
	for size, want := range map[image.Point][3]float64{
		{X: 23374, Y: 22079}: {23.206216812134, 48.337699890137, 0.00105105387047},
		{X: 5843, Y: 5519}:   {23.203063964844, 48.337699890137, 0.00420421548188},
		{X: 1460, Y: 1379}:   {23.190450668335, 48.337699890137, 0.01681686192751},
	} {
		v, ok := g.Volumes[size]
		if !ok || !near(v.OriginX, want[0]) || !near(v.OriginY, want[1]) || !near(v.SpacingX, want[2]) || !near(v.SpacingY, want[2]) {
			t.Errorf("level %v: %+v, want origin %v,%v spacing %v", size, v, want[0], want[1], want[2])
		}
		if v.Orientation != [6]float64{0, -1, 0, -1, 0, 0} {
			t.Errorf("level %v orientation %v", size, v.Orientation)
		}
	}
	label, ok := g.Associated[dicomwriter.AssociatedKey{Type: "label", Size: image.Point{X: 608, Y: 547}}]
	if !ok || label.Orientation != [6]float64{1, 0, 0, 0, -1, 0} || !near(label.OriginY, 76.199996948242) {
		t.Errorf("label %+v", label)
	}
	if _, ok := g.Associated[dicomwriter.AssociatedKey{Type: "overview", Size: image.Point{X: 1491, Y: 605}}]; !ok {
		t.Error("no overview geometry")
	}
}
