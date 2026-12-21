package main

import (
	"encoding/xml"
	"strings"
	"testing"
)

// TestSyntheticOMEPyramidsDescription: an EDF pyramid, a 5-plane Z-stack and
// a label map to consecutive top-level IFDs (0; 1–5; 6). The Z-stack gives
// SizeZ, PhysicalSizeZ in µm and one <TiffData> for its 5 planes; every
// Image has one 3-sample <Channel> (RGB stored interleaved), and every
// <TiffData> names its IFD.
func TestSyntheticOMEPyramidsDescription(t *testing.T) {
	desc := SyntheticOMEPyramidsDescription([]OMEPyramid{
		{Name: "Extended depth of field", W: 64, H: 32},
		{Name: "Image", W: 64, H: 32, SizeZ: 5, PhysicalSizeZ: 1},
	}, 0.25, 0.25, 20, "", OMEIdentity{}, []OMEAssoc{{Name: "label", W: 8, H: 6}})

	var doc struct {
		Images []struct {
			Name   string `xml:"Name,attr"`
			Pixels struct {
				SizeX         int     `xml:"SizeX,attr"`
				SizeZ         int     `xml:"SizeZ,attr"`
				PhysicalSizeZ float64 `xml:"PhysicalSizeZ,attr"`
				ZUnit         string  `xml:"PhysicalSizeZUnit,attr"`
				Channels      []struct {
					Samples int `xml:"SamplesPerPixel,attr"`
				} `xml:"Channel"`
				TiffData []struct {
					IFD        *int `xml:"IFD,attr"`
					PlaneCount int  `xml:"PlaneCount,attr"`
				} `xml:"TiffData"`
			} `xml:"Pixels"`
		} `xml:"Image"`
	}
	if err := xml.Unmarshal([]byte(desc), &doc); err != nil {
		t.Fatalf("parse: %v\n%s", err, desc)
	}
	want := []struct {
		name               string
		sizeZ, ifd, planes int
		physZ              float64
	}{
		{"Extended depth of field", 1, 0, 1, 0},
		{"Image", 5, 1, 5, 1},
		{"label", 1, 6, 1, 0},
	}
	if len(doc.Images) != len(want) {
		t.Fatalf("%d Images, want %d:\n%s", len(doc.Images), len(want), desc)
	}
	for i, w := range want {
		im := doc.Images[i]
		p := im.Pixels
		if im.Name != w.name || p.SizeZ != w.sizeZ || p.PhysicalSizeZ != w.physZ {
			t.Errorf("Image %d: %q SizeZ %d PhysicalSizeZ %g, want %q %d %g", i, im.Name, p.SizeZ, p.PhysicalSizeZ, w.name, w.sizeZ, w.physZ)
		}
		if w.sizeZ > 1 && p.ZUnit != "µm" {
			t.Errorf("Image %d: PhysicalSizeZUnit %q, want µm", i, p.ZUnit)
		}
		if len(p.Channels) != 1 || p.Channels[0].Samples != 3 {
			t.Errorf("Image %d: channels %+v, want one of 3 samples", i, p.Channels)
		}
		if len(p.TiffData) != 1 || p.TiffData[0].IFD == nil || *p.TiffData[0].IFD != w.ifd || p.TiffData[0].PlaneCount != w.planes {
			t.Errorf("Image %d: TiffData %+v, want IFD %d PlaneCount %d", i, p.TiffData, w.ifd, w.planes)
		}
	}
}

// TestSyntheticOMEUnknownSpacing: a Z-stack whose spacing the source doesn't
// give (PhysicalSizeZ 0) is written without PhysicalSizeZ, as Bio-Formats
// writes one, so it reads back with its spacing unknown, not 0 µm.
func TestSyntheticOMEUnknownSpacing(t *testing.T) {
	desc := SyntheticOMEPyramidsDescription([]OMEPyramid{{Name: "Image", W: 64, H: 32, SizeZ: 5}},
		0.25, 0.25, 20, "", OMEIdentity{}, nil)
	if strings.Contains(desc, "PhysicalSizeZ") {
		t.Errorf("unknown spacing wrote PhysicalSizeZ:\n%s", desc)
	}
	if !strings.Contains(desc, `SizeZ="5"`) {
		t.Errorf("want SizeZ 5:\n%s", desc)
	}
}
