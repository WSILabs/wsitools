package main

import (
	"encoding/xml"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsitools/internal/source"
)

// omeXMLImage is the part of an OME <Image> that says what the file must hold.
type omeXMLImage struct {
	Pixels struct {
		SizeX int `xml:"SizeX,attr"`
		SizeY int `xml:"SizeY,attr"`
		SizeZ int `xml:"SizeZ,attr"`
		SizeT int `xml:"SizeT,attr"`
	} `xml:"Pixels"`
}

// omeXMLDescribes reports whether desc, an OME-TIFF source's OME-XML, still
// describes the file a tile copy writes from src: one single-plane Image the
// size of level 0, then one Image per associated image written, in the order
// written and at its size. Any other source (several pyramids or focal
// planes, associated images left out or stored first, as Leica's are) would
// get an OME-XML naming pages the output doesn't have, which no reader opens.
func omeXMLDescribes(desc string, src source.Source, noAssociated bool) bool {
	var doc struct {
		Images []omeXMLImage `xml:"Image"`
	}
	if err := xml.NewDecoder(strings.NewReader(desc)).Decode(&doc); err != nil {
		return false
	}
	type size struct{ x, y int }
	l0 := src.Levels()[0].Size()
	want := []size{{l0.X, l0.Y}}
	if !noAssociated {
		for _, a := range src.Associated() {
			want = append(want, size{a.Size().X, a.Size().Y})
		}
	}
	if len(doc.Images) != len(want) {
		return false
	}
	for i, im := range doc.Images {
		p := im.Pixels
		if p.SizeX != want[i].x || p.SizeY != want[i].y || p.SizeZ > 1 || p.SizeT > 1 {
			return false
		}
	}
	return true
}

// omeL0Description is the OME-XML for an OME-TIFF output's first page and
// whether it was synthesized: an OME-TIFF source's own when it still
// describes the output (omeXMLDescribes), else a minimal one from src.
func omeL0Description(src source.Source, noAssociated bool) (string, bool) {
	if src.Format() == string(wsireader.FormatOMETIFF) {
		if d := src.SourceImageDescription(); omeXMLDescribes(d, src, noAssociated) {
			return d, false
		}
	}
	md := src.Metadata()
	l0 := src.Levels()[0]
	return SyntheticOMEDescriptionWithMag(
		uint32(l0.Size().X), uint32(l0.Size().Y),
		md.MPPX, md.MPPY, md.Magnification, "Image", strings.TrimSpace(md.Make+" "+md.Model),
		OMEIdentity{Make: md.Make, Model: md.Model, SerialNumber: md.SerialNumber, Acquired: md.AcquisitionDateTime},
		omeAssociatedSpecs(src, omeEditPlan{dropAll: noAssociated}),
	), true
}
