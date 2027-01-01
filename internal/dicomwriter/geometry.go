package dicomwriter

import (
	"image"
	"math"
)

// Geometry places an image in the slide coordinate system (PS3.3 C.8.12.2):
// where its pixel 1\1 is, which way its rows and columns run, and how far
// apart its pixels are.
type Geometry struct {
	// OriginX, OriginY are the Total Pixel Matrix Origin (0048,0008), in mm.
	OriginX, OriginY float64
	// Orientation is Image Orientation (Slide) (0048,0102): the direction
	// cosines of the first row (the way columns increase), then of the first
	// column (the way rows increase).
	Orientation [6]float64
	// SpacingX is the distance between columns and SpacingY between rows, in
	// mm (Pixel Spacing is Y\X). Zero: the writer's own, from the MPP.
	SpacingX, SpacingY float64
}

// defaultOrientation is the orientation written for a source with no slide
// coordinates: slide X runs down the rows and slide Y along the columns.
var defaultOrientation = [6]float64{0, 1, 0, 1, 0, 0}

// Valid reports whether g's orientation is two orthogonal unit vectors.
func (g Geometry) Valid() bool {
	r, c := g.Orientation[:3], g.Orientation[3:]
	dot := func(a, b []float64) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
	const tol = 1e-4
	return math.Abs(dot(r, r)-1) < tol && math.Abs(dot(c, c)-1) < tol && math.Abs(dot(r, c)) < tol &&
		!math.IsNaN(g.OriginX) && !math.IsNaN(g.OriginY)
}

// At is the slide position (mm) of the top-left corner of pixel (col, row),
// 0-based, of an image placed by g whose pixels are spacingX by spacingY mm
// apart.
func (g Geometry) At(col, row int, spacingX, spacingY float64) (x, y float64) {
	dc, dr := float64(col)*spacingX, float64(row)*spacingY
	return g.OriginX + dc*g.Orientation[0] + dr*g.Orientation[3],
		g.OriginY + dc*g.Orientation[1] + dr*g.Orientation[4]
}

// Moved is g with its origin at its pixel (col, row), 0-based: the geometry
// of a crop whose top-left pixel that is. The spacing is g's own.
func (g Geometry) Moved(col, row int) Geometry {
	g.OriginX, g.OriginY = g.At(col, row, g.SpacingX, g.SpacingY)
	return g
}

// AssociatedKey names one associated image: its type (label, overview,
// thumbnail) and pixel size.
type AssociatedKey struct {
	Type string
	Size image.Point
}

// SlidePlacement keeps a DICOM source's slide coordinates in a DICOM write
// (wsitools#270). A level takes its geometry from Levels when the source
// has a level of its size over the same region (a level copied through,
// or rebuilt on the same pixel grid), else Base: level 0's, moved to the
// region the output covers, as 3DHISTECH, Grundium and the IDC give every
// level of a pyramid one origin. An associated image takes the source's of
// its type and size; a thumbnail with none takes Base, at its own spacing.
type SlidePlacement struct {
	// FrameOfReference is the source's Frame of Reference UID, shared by
	// every instance written. "": a new one (the geometry is still kept).
	FrameOfReference string
	Base             Geometry
	Levels           map[image.Point]Geometry
	Associated       map[AssociatedKey]Geometry
}

// level is the geometry of a VOLUME level of size; ok is false with no
// placement.
func (p *SlidePlacement) level(size image.Point) (Geometry, bool) {
	if p == nil {
		return Geometry{}, false
	}
	if g, ok := p.Levels[size]; ok {
		return g, true
	}
	g := p.Base
	g.SpacingX, g.SpacingY = 0, 0
	return g, true
}

// associated is the geometry of an associated image of type typ and size.
func (p *SlidePlacement) associated(typ string, size image.Point) (Geometry, bool) {
	if p == nil {
		return Geometry{}, false
	}
	if g, ok := p.Associated[AssociatedKey{Type: typ, Size: size}]; ok {
		return g, true
	}
	if typ == "thumbnail" {
		g := p.Base
		g.SpacingX, g.SpacingY = 0, 0
		return g, true
	}
	return Geometry{}, false
}

// sharedFor is shared with p's Frame of Reference, when it has one.
func (p *SlidePlacement) sharedFor(shared SharedUIDs) SharedUIDs {
	if p != nil && p.FrameOfReference != "" {
		shared.FrameOfReference = p.FrameOfReference
	}
	return shared
}
