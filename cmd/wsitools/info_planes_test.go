package main

import (
	"bytes"
	"strings"
	"testing"
)

func brightfieldPyramid() infoPyramid {
	return infoPyramid{
		Width: 2220, Height: 2967, Levels: 1,
		Channels:    []infoChannel{{Format: "RGB8", BitsStored: 8}},
		FocalPlanes: []infoFocalPlane{{}},
	}
}

// TestRenderInfoPyramidsBrightfield: an ordinary slide (one pyramid, one RGB
// channel, one focal plane) adds nothing to the text output.
func TestRenderInfoPyramidsBrightfield(t *testing.T) {
	var buf bytes.Buffer
	renderInfoPyramids(&buf, []infoPyramid{brightfieldPyramid()})
	if buf.Len() != 0 {
		t.Errorf("brightfield: got %q, want nothing", buf.String())
	}
}

// TestRenderInfoPyramids: a fluorescence Z-stack lists its channels (format,
// stored bits when fewer, color, name) and summarizes its focal planes; a
// second brightfield pyramid is listed too.
func TestRenderInfoPyramids(t *testing.T) {
	fl := infoPyramid{
		Name: "stack", Width: 2048, Height: 1567, Levels: 3, NominalFocalPlane: 2,
		Channels: []infoChannel{
			{Index: 0, Name: "DAPI", Format: "Gray16", BitsStored: 12, Color: "#0000FF"},
			{Index: 1, Format: "Gray8", BitsStored: 8},
		},
	}
	for z := 0; z < 5; z++ {
		fl.FocalPlanes = append(fl.FocalPlanes, infoFocalPlane{Index: z, OffsetMicrons: float64(z-2) * 0.2})
	}
	bf := brightfieldPyramid()
	bf.Index = 1
	var buf bytes.Buffer
	renderInfoPyramids(&buf, []infoPyramid{fl, bf})
	got := buf.String()
	for _, want := range []string{
		"Pyramids: 2",
		`P0  "stack"  2048 × 1567, 3 levels`,
		"Channels: 2",
		"C0   Gray16 (12-bit)  #0000FF  DAPI",
		"C1   Gray8\n",
		"Focal planes: 5, -0.4 to 0.4 µm every 0.2 µm; nominal Z2",
		"P1  2220 × 2967, 1 level\n",
		"C0   RGB8\n",
		"Focal planes: 1\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

// TestFocalPlaneSummaryUneven: uneven spacing gives the range without a step.
func TestFocalPlaneSummaryUneven(t *testing.T) {
	p := infoPyramid{FocalPlanes: []infoFocalPlane{{0, -1}, {1, 0}, {2, 0.5}}, NominalFocalPlane: 1}
	if got, want := focalPlaneSummary(p), "3, -1 to 0.5 µm; nominal Z1"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestRenderInfoPyramidsEDF: an extended-depth-of-field pyramid is marked,
// and is spelled out even when it is the slide's only pyramid.
func TestRenderInfoPyramidsEDF(t *testing.T) {
	edf := brightfieldPyramid()
	edf.ExtendedDepthOfField = true
	var buf bytes.Buffer
	renderInfoPyramids(&buf, []infoPyramid{edf})
	if want := "P0  2220 × 2967, 1 level, extended depth of field\n"; !strings.Contains(buf.String(), want) {
		t.Errorf("missing %q in:\n%s", want, buf.String())
	}
}

// TestEDFSummary: how an extended-depth-of-field image was made, as far as
// the file records it.
func TestEDFSummary(t *testing.T) {
	for _, c := range []struct {
		n    int
		d    float64
		want string
	}{
		{5, 1, "extended depth of field from 5 focal planes 1 µm apart"},
		{3, 0.25, "extended depth of field from 3 focal planes 0.25 µm apart"},
		{5, 0, "extended depth of field from 5 focal planes"},
		{0, 2, "extended depth of field from focal planes 2 µm apart"},
		{0, 0, "extended depth of field"},
	} {
		p := infoPyramid{ExtendedDepthOfField: true, EDFFocalPlanes: c.n, EDFFocalPlaneSpacingMicrons: c.d}
		if got := edfSummary(p); got != c.want {
			t.Errorf("%d planes, %g µm: got %q, want %q", c.n, c.d, got, c.want)
		}
	}
}

// TestRenderInfoPyramidsRegions: a brightfield slide of several scanned
// regions gets a Pyramids section listing them; one region adds nothing.
func TestRenderInfoPyramidsRegions(t *testing.T) {
	p := brightfieldPyramid()
	p.Regions = []infoRegion{{0, 0, 2220, 2967}}
	if !plainBrightfield([]infoPyramid{p}) {
		t.Error("one region: not plain brightfield")
	}
	p.Regions = []infoRegion{{0, 0, 150, 100}, {170, 37, 120, 88}}
	var buf bytes.Buffer
	renderInfoPyramids(&buf, []infoPyramid{p})
	for _, want := range []string{"Regions: 2 (level-0 pixels)", "R0   0,0  150 × 100", "R1   170,37  120 × 88"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("missing %q in:\n%s", want, buf.String())
		}
	}
}
