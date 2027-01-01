//go:build integration

package integration

import (
	"image"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsitools/internal/dicomedit"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
)

// slideInstances is every .dcm in dir's slide geometry, size and Frame of
// Reference, by file name.
type slideInstance struct {
	geo  dicomwriter.Geometry
	size image.Point
	fr   string
}

func slideInstances(t *testing.T, dir string) map[string]slideInstance {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]slideInstance{}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".dcm") {
			continue
		}
		g, size, fr, ok := dicomedit.InstanceGeometry(filepath.Join(dir, e.Name()))
		if !ok {
			t.Fatalf("%s: no slide geometry", e.Name())
		}
		out[e.Name()] = slideInstance{g, size, fr}
	}
	return out
}

func geoNear(a, b dicomwriter.Geometry, spacing bool) bool {
	n := func(x, y float64) bool { return math.Abs(x-y) < 1e-7 }
	ok := n(a.OriginX, b.OriginX) && n(a.OriginY, b.OriginY) && a.Orientation == b.Orientation
	if spacing {
		ok = ok && n(a.SpacingX, b.SpacingX) && n(a.SpacingY, b.SpacingY)
	}
	return ok
}

// TestDICOMKeepsSlideCoordinates (wsitools#270): a DICOM → DICOM write
// keeps the source's Frame of Reference, each copied level's origin,
// orientation and spacing, and the label's and overview's; a rebuilt or
// cropped level takes level 0's origin, moved to the crop's corner; a
// replaced label keeps the old one's place, spaced to its width. A
// non-DICOM source keeps the placeholders.
func TestDICOMKeepsSlideCoordinates(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "dicom", "Leica-4")
	if _, err := os.Stat(in); err != nil {
		t.Skip("Leica-4 missing")
	}
	src := dicomedit.ReadSlideGeometry(in)
	if src == nil {
		t.Fatal("Leica-4: no slide geometry")
	}
	l0 := src.Volumes[image.Point{X: 23374, Y: 22079}]
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out := filepath.Join(dir, args[0]+"-"+args[len(args)-1])
		args = append(args[:len(args)-1], "-o", out, in)
		if o, err := runCLI(bin, args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, o)
		}
		return out
	}
	check := func(name, out string, want func(slideInstance) (dicomwriter.Geometry, bool, bool)) {
		t.Helper()
		for f, got := range slideInstances(t, out) {
			if got.fr != src.FrameOfReference {
				t.Errorf("%s/%s: Frame of Reference %q, want the source's", name, f, got.fr)
			}
			if w, spacing, ok := want(got); ok && !geoNear(got.geo, w, spacing) {
				t.Errorf("%s/%s (%v): %+v, want %+v", name, f, got.size, got.geo, w)
			}
		}
	}
	// Copied levels and associated images keep the source's geometry.
	kept := func(i slideInstance) (dicomwriter.Geometry, bool, bool) {
		if g, ok := src.Volumes[i.size]; ok {
			return g, true, true
		}
		for k, g := range src.Associated {
			if k.Size == i.size {
				return g, true, true
			}
		}
		return dicomwriter.Geometry{}, false, false
	}
	for _, c := range [][]string{{"convert", "--to", "dicom", "conv"}, {"sparsify", "sp"}} {
		out := run(c...)
		n := 0
		check(c[0], out, func(i slideInstance) (dicomwriter.Geometry, bool, bool) {
			g, s, ok := kept(i)
			if !ok {
				t.Errorf("%s: an instance of size %v the source doesn't have", c[0], i.size)
			}
			n++
			return g, s, ok
		})
		if n != 6 {
			t.Errorf("%s: %d instances, want 6", c[0], n)
		}
	}
	// Downsampled and cropped levels: level 0's origin, moved to the crop.
	for _, c := range []struct {
		args     []string
		col, row int
	}{
		{[]string{"downsample", "--factor", "2", "ds"}, 0, 0},
		{[]string{"crop", "--rect", "1000,2000,4096,3072", "crop"}, 1000, 2000},
		{[]string{"crop", "--lossless", "--rect", "1024,2048,4096,3072", "cropll"}, 1024, 2048},
	} {
		base := l0.Moved(c.col, c.row)
		check(c.args[0], run(c.args...), func(i slideInstance) (dicomwriter.Geometry, bool, bool) {
			for k, g := range src.Associated {
				// A crop renders its own thumbnail; downsample keeps the
				// source's.
				if k.Size == i.size && (k.Type != "thumbnail" || c.args[0] == "downsample") {
					return g, true, true
				}
			}
			if _, isLevel := src.Volumes[i.size]; isLevel {
				t.Errorf("%s: a level of the source's size %v", c.args[0], i.size)
			}
			return base, false, true // every level, and the crop's thumbnail
		})
	}
	// A replaced label keeps the old label's place, spaced to its width.
	conv := filepath.Join(dir, "convert-conv")
	png := filepath.Join(dir, "label.png")
	if o, err := runCLI(bin, "extract", "--type", "overview", "-o", png, conv); err != nil {
		t.Fatalf("extract: %v\n%s", err, o)
	}
	rep := filepath.Join(dir, "rep")
	if o, err := runCLI(bin, "label", "replace", "--image", png, "-o", rep, conv); err != nil {
		t.Fatalf("label replace: %v\n%s", err, o)
	}
	var oldLabel dicomwriter.Geometry
	var oldSize image.Point
	for k, g := range src.Associated {
		if k.Type == "label" {
			oldLabel, oldSize = g, k.Size
		}
	}
	lab, ok := slideInstances(t, rep)["label.dcm"]
	if !ok {
		t.Fatal("no label.dcm after replace")
	}
	want := oldLabel
	want.SpacingX = oldLabel.SpacingX * float64(oldSize.X) / float64(lab.size.X)
	want.SpacingY = want.SpacingX
	if lab.fr != src.FrameOfReference || !geoNear(lab.geo, want, true) {
		t.Errorf("replaced label: %+v in %q, want %+v", lab.geo, lab.fr, want)
	}

	// A non-DICOM source: origin 0,0 and 0\1\0\1\0\0.
	svs := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	out := filepath.Join(dir, "svs")
	if o, err := runCLI(bin, "convert", "--to", "dicom", "-o", out, svs); err != nil {
		t.Fatalf("convert svs: %v\n%s", err, o)
	}
	for f, i := range slideInstances(t, out) {
		if i.geo.OriginX != 0 || i.geo.OriginY != 0 || i.geo.Orientation != [6]float64{0, 1, 0, 1, 0, 0} || i.fr == src.FrameOfReference {
			t.Errorf("svs/%s: %+v", f, i.geo)
		}
	}
}
