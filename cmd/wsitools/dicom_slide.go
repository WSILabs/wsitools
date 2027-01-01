package main

import (
	"github.com/WSILabs/dicom"

	"image"
	"log/slog"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/dicomedit"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/source"
)

// dicomSlide keeps a DICOM source's slide coordinates in a DICOM write
// (wsitools#270); input is the path src was opened from, and region the part
// of src's level 0 that the output's level 0 covers (the zero Region: all of
// it). It is nil, for the placeholders, when src isn't DICOM or records no
// geometry for its level 0.
//
// Level 0's origin moves to region's corner along the source's orientation.
// With the whole slide, a level of a source level's size is on that level's
// pixel grid and keeps its geometry; every other level takes level 0's
// origin. Labels and overviews keep theirs; so does a thumbnail of the
// whole slide (a crop's is rendered from the crop). --anonymous writes a new
// Frame of Reference, still with the geometry.
func dicomSlide(src source.Source, input string, region wsireader.Region) *dicomwriter.SlidePlacement {
	if src.Format() != string(wsireader.FormatDICOM) || len(src.Levels()) == 0 {
		return nil
	}
	g := dicomedit.ReadSlideGeometry(input)
	if g == nil {
		return nil
	}
	l0 := src.Levels()[0].Size()
	base, ok := g.Volumes[l0]
	if !ok {
		slog.Warn("DICOM source records no slide geometry for level 0; writing placeholder slide coordinates", "size", l0)
		return nil
	}
	whole := region == (wsireader.Region{}) ||
		(region.Origin == wsireader.Point{} && region.Size == wsireader.Size{W: l0.X, H: l0.Y})
	p := &dicomwriter.SlidePlacement{
		FrameOfReference: g.FrameOfReference,
		Base:             base.Moved(region.Origin.X, region.Origin.Y),
		Associated:       map[dicomwriter.AssociatedKey]dicomwriter.Geometry{},
	}
	if dicomAnonymous {
		p.FrameOfReference = ""
	}
	if whole {
		p.Levels = g.Volumes
	}
	for k, v := range g.Associated {
		if k.Type != "thumbnail" || whole {
			p.Associated[k] = v
		}
	}
	return p
}

// fitAssociatedGeometry places an image of size that replaces one placed
// by old: at old's origin and orientation, its square pixels spaced to
// cover old's width.
func fitAssociatedGeometry(old dicomwriter.Geometry, oldSize, size image.Point) dicomwriter.Geometry {
	g := old
	if size.X > 0 && oldSize.X > 0 {
		s := old.SpacingX * float64(oldSize.X) / float64(size.X)
		g.SpacingX, g.SpacingY = s, s
	}
	return g
}

// dicomCarried is a DICOM source's patient, study, specimen and equipment
// attributes, which a DICOM write keeps (wsitools#261); input is the path src
// was opened from. nil, for the writer's own, when src isn't DICOM or under
// --anonymous (a new study, with the placeholder identifiers).
func dicomCarried(src source.Source, input string) []*dicom.Element {
	if dicomAnonymous || src.Format() != string(wsireader.FormatDICOM) {
		return nil
	}
	return dicomedit.CarriedAttributes(input)
}
