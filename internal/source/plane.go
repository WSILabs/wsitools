package source

import (
	"fmt"
	"math"
	"sync/atomic"

	"github.com/wsilabs/wsireader"
)

// PlaneSelection chooses the plane the write commands (convert, downsample,
// crop) read: a pyramid and one of its focal planes, always channel 0
// (fluorescence is refused). The zero value with Z unset is the slide's
// default plane: pyramid 0 at its nominal focal plane.
type PlaneSelection struct {
	Pyramid int
	// Z is the focal plane, an index into the pyramid's FocalPlanes; -1
	// (NominalZ) selects the pyramid's nominal plane.
	Z int
}

// NominalZ selects a pyramid's nominal focal plane.
const NominalZ = -1

// AllPyramids selects every pyramid (--pyramid all), for a writer that
// stores them all in one output, each with every focal plane. Where one
// plane is read, it stands for the slide's default plane.
const AllPyramids = -1

// AllZ selects every focal plane of the pyramid (--z all), for a writer
// that stores a Z-stack. Where one plane is read (the source's Levels and
// Metadata), it stands for the nominal plane; FocalPlaneViews opens them
// all.
const AllZ = -2

// DefaultSelection is the slide's default plane.
var DefaultSelection = PlaneSelection{Pyramid: 0, Z: NominalZ}

// IsDefault reports whether sel is the slide's default plane.
func (sel PlaneSelection) IsDefault() bool { return sel == DefaultSelection }

// IsMulti reports whether sel chooses several planes (--pyramid all or
// --z all), which only the DICOM writer stores.
func (sel PlaneSelection) IsMulti() bool { return sel.Pyramid == AllPyramids || sel.Z == AllZ }

var selection atomic.Pointer[PlaneSelection]

// SelectPlane sets the plane the write commands read, for the rest of the
// command (--pyramid, --z). Commands set it at their entry and reset it to
// DefaultSelection when they finish.
func SelectPlane(sel PlaneSelection) { selection.Store(&sel) }

// Selection is the plane selection in force.
func Selection() PlaneSelection {
	if p := selection.Load(); p != nil {
		return *p
	}
	return DefaultSelection
}

// ResolvePlane returns s's plane for sel, or an error naming what s holds
// when sel is out of range.
func ResolvePlane(s *wsireader.Slide, sel PlaneSelection) (*wsireader.Plane, error) {
	if sel.Pyramid == AllPyramids {
		sel = DefaultSelection
	}
	if sel.IsDefault() {
		if pl := s.Default(); pl != nil {
			return pl, nil
		}
		return nil, fmt.Errorf("%w: %s has no planes", ErrUnsupportedFormat, s.Format())
	}
	pyrs := s.Pyramids()
	if sel.Pyramid < 0 || sel.Pyramid >= len(pyrs) {
		return nil, fmt.Errorf("--pyramid %d: the slide has %s", sel.Pyramid, countRange(len(pyrs), "pyramid"))
	}
	p := pyrs[sel.Pyramid]
	z := sel.Z
	if z == NominalZ || z == AllZ {
		z = p.NominalFocalPlane
	}
	if z < 0 || z >= len(p.FocalPlanes) {
		return nil, fmt.Errorf("--z %d: pyramid %d has %s", sel.Z, p.Index, countRange(len(p.FocalPlanes), "focal plane"))
	}
	pl, err := p.Plane(0, z)
	if err != nil {
		return nil, fmt.Errorf("pyramid %d, focal plane %d: %w", p.Index, z, err)
	}
	return pl, nil
}

// WritePlane is the plane the write commands read from s: the selected one
// (SelectPlane), or the default plane when the selection doesn't resolve.
// Commands validate the selection up front (ResolvePlane), so the fallback
// only serves callers outside a write command.
func WritePlane(s *wsireader.Slide) *wsireader.Plane {
	if pl, err := ResolvePlane(s, Selection()); err == nil {
		return pl
	}
	return s.Default()
}

// PlaneView returns a Source over the same open slide as src that reads
// the plane sel chooses, for a command that reads several planes of one
// slide (hash; the multi-plane writers). It shares src's slide: closing it
// does nothing, and it is valid until src is closed. It refuses a
// selection out of range and, unless src is a read-only source
// (OpenAnyWithSlide), a plane that isn't RGB brightfield.
func PlaneView(src Source, sel PlaneSelection) (Source, error) {
	s, ok := src.(*opentileSource)
	if !ok {
		return nil, fmt.Errorf("source: %T has no planes to choose from", src)
	}
	pl, err := ResolvePlane(s.t, sel)
	if err != nil {
		return nil, err
	}
	if !s.anyPixels {
		if err := checkPlaneBrightfield(s.t, pl); err != nil {
			return nil, err
		}
	}
	return &opentileSource{t: s.t, path: s.path, desc: s.desc, plane: pl, anyPixels: s.anyPixels, view: true}, nil
}

// PlaneGroup is one pyramid's planes for a writer to store: a single
// plane, or every focal plane (a Z-stack) from the glass toward the
// coverslip, SpacingMicrons apart. SpacingUnknown marks a Z-stack whose
// file gives the planes' order but not their spacing (an OME-TIFF without
// PhysicalSizeZ, wsireader#125); SpacingMicrons is then 0. Nominal indexes
// the plane that stands for the pyramid (its levels and metadata).
type PlaneGroup struct {
	Pyramid        *wsireader.Pyramid
	Planes         []*wsireader.Plane
	SpacingMicrons float64
	SpacingUnknown bool
	Nominal        int
}

// WriteGroups resolves sel to the pyramids and planes a DICOM writer
// stores: one group of one plane for a single plane, one group of every
// focal plane for --z all, and a group per pyramid for --pyramid all. The
// several-plane cases are checked against what DICOM can hold: evenly
// spaced focal planes whose spacing the file gives (one Spacing Between
// Slices), and at most two pyramids in a series, an extended-depth-of-field
// image and another of the same size, the only pairing a reader can split
// back apart.
func WriteGroups(s *wsireader.Slide, sel PlaneSelection) ([]PlaneGroup, error) {
	return writeGroups(s, sel, true)
}

// WriteGroupsOME is WriteGroups for OME-TIFF output, which stores each
// pyramid as its own Image: focal planes must still be evenly spaced (one
// PhysicalSizeZ), or of unknown spacing (no PhysicalSizeZ), and --pyramid
// all takes any pyramids.
func WriteGroupsOME(s *wsireader.Slide, sel PlaneSelection) ([]PlaneGroup, error) {
	return writeGroups(s, sel, false)
}

func writeGroups(s *wsireader.Slide, sel PlaneSelection, dicomSeries bool) ([]PlaneGroup, error) {
	if !sel.IsMulti() {
		pl, err := ResolvePlane(s, sel)
		if err != nil {
			return nil, err
		}
		return []PlaneGroup{{Pyramid: pl.Pyramid(), Planes: []*wsireader.Plane{pl}}}, nil
	}
	pyrs := s.Pyramids()
	if sel.Pyramid != AllPyramids {
		if sel.Pyramid < 0 || sel.Pyramid >= len(pyrs) {
			return nil, fmt.Errorf("--pyramid %d: the slide has %s", sel.Pyramid, countRange(len(pyrs), "pyramid"))
		}
		g, err := focalPlaneGroup(s, pyrs[sel.Pyramid], dicomSeries)
		if err != nil {
			return nil, err
		}
		return []PlaneGroup{g}, nil
	}
	if dicomSeries && len(pyrs) > 2 {
		return nil, fmt.Errorf("--pyramid all: the slide has %d pyramids; a DICOM series holds at most two (an extended-depth-of-field image and a Z-stack), so write them one --pyramid at a time", len(pyrs))
	}
	if dicomSeries && len(pyrs) == 2 && (pyrs[0].ExtendedDepthOfField == pyrs[1].ExtendedDepthOfField || pyrs[0].Size() != pyrs[1].Size()) {
		return nil, fmt.Errorf("--pyramid all: a DICOM series holds two pyramids only as an extended-depth-of-field image and a Z-stack of the same size; write them one --pyramid at a time")
	}
	var out []PlaneGroup
	for _, p := range pyrs {
		g, err := focalPlaneGroup(s, p, dicomSeries)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, nil
}

// focalPlaneGroup is every focal plane of p (channel 0), which must be
// evenly spaced. A Z-stack whose spacing the file doesn't give
// (wsireader's FocalPlaneSpacingUnknown) is kept in order with its
// spacing marked unknown, except for DICOM (needSpacing), which must
// record it.
func focalPlaneGroup(s *wsireader.Slide, p *wsireader.Pyramid, needSpacing bool) (PlaneGroup, error) {
	fps := p.FocalPlanes
	unknown := len(fps) > 1 && p.FocalPlaneSpacingUnknown
	if unknown && needSpacing {
		return PlaneGroup{}, fmt.Errorf("pyramid %d: the file gives the order of its %d focal planes but not their spacing (no OME PhysicalSizeZ); a DICOM Z-stack must record it (Spacing Between Slices). Add PhysicalSizeZ to the file's OME-XML, or write one plane with --z", p.Index, len(fps))
	}
	var spacing float64
	for z := 1; z < len(fps) && !unknown; z++ {
		d := fps[z].OffsetMicrons - fps[z-1].OffsetMicrons
		if z == 1 {
			spacing = d
		}
		if !(d > 0) || math.Abs(d-spacing) > 1e-6 {
			return PlaneGroup{}, fmt.Errorf("pyramid %d: focal planes aren't evenly spaced from the glass up (%g µm then %g µm between planes %d and %d); a Z-stack records one spacing (DICOM Spacing Between Slices, OME PhysicalSizeZ)",
				p.Index, spacing, d, z-1, z)
		}
	}
	g := PlaneGroup{Pyramid: p, SpacingMicrons: spacing, SpacingUnknown: unknown, Nominal: p.NominalFocalPlane}
	for z := range fps {
		pl, err := p.Plane(0, z)
		if err != nil {
			return PlaneGroup{}, fmt.Errorf("pyramid %d, focal plane %d: %w", p.Index, z, err)
		}
		if err := checkPlaneBrightfield(s, pl); err != nil {
			return PlaneGroup{}, fmt.Errorf("pyramid %d: %w", p.Index, err)
		}
		g.Planes = append(g.Planes, pl)
	}
	return g, nil
}

// GroupViews opens a Source on src's slide for each plane of g
// (PlaneView), in g's order.
func GroupViews(src Source, g PlaneGroup) ([]Source, error) {
	views := make([]Source, 0, len(g.Planes))
	for _, pl := range g.Planes {
		v, err := PlaneView(src, PlaneSelection{Pyramid: g.Pyramid.Index, Z: pl.Z})
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

// FocalPlaneViews opens every focal plane of pyramid on src's slide
// (PlaneView), from the glass toward the coverslip, and returns them with
// the distance between adjacent planes in µm (WriteGroups with --z all).
func FocalPlaneViews(src Source, pyramid int) ([]Source, float64, error) {
	s, ok := src.(*opentileSource)
	if !ok {
		return nil, 0, fmt.Errorf("source: %T has no planes to choose from", src)
	}
	gs, err := WriteGroups(s.t, PlaneSelection{Pyramid: pyramid, Z: AllZ})
	if err != nil {
		return nil, 0, err
	}
	views, err := GroupViews(src, gs[0])
	return views, gs[0].SpacingMicrons, err
}

// PlaneInfo is one plane of a PlaneSet: its selection (Z resolved, never
// NominalZ) and where it sits.
type PlaneInfo struct {
	PlaneSelection
	// OffsetMicrons is the plane's distance from its pyramid's nominal
	// focal plane; 0 for every plane when SpacingUnknown.
	OffsetMicrons float64
	// SpacingUnknown marks a plane of a Z-stack whose file gives the
	// planes' order but not their spacing: tell planes apart by Z.
	SpacingUnknown bool
	// ExtendedDepthOfField marks a plane of an EDF pyramid.
	ExtendedDepthOfField bool
}

// PlaneSet is the ordered planes a command reads, pyramid by pyramid and,
// within a pyramid, focal plane by focal plane (channel 0: fluorescence is
// refused). Open a Source for each with PlaneView.
type PlaneSet []PlaneInfo

// AllPlanes is every plane of s: each pyramid's focal planes in order.
func AllPlanes(s *wsireader.Slide) PlaneSet {
	var out PlaneSet
	for _, p := range s.Pyramids() {
		for z, fp := range p.FocalPlanes {
			out = append(out, PlaneInfo{
				PlaneSelection:       PlaneSelection{Pyramid: p.Index, Z: z},
				OffsetMicrons:        fp.OffsetMicrons,
				SpacingUnknown:       len(p.FocalPlanes) > 1 && p.FocalPlaneSpacingUnknown,
				ExtendedDepthOfField: p.ExtendedDepthOfField,
			})
		}
	}
	return out
}

// countRange renders "1 pyramid (0)" or "5 focal planes (0–4)".
func countRange(n int, noun string) string {
	switch n {
	case 0:
		return "no " + noun + "s"
	case 1:
		return "1 " + noun + " (0)"
	}
	return fmt.Sprintf("%d %ss (0–%d)", n, noun, n-1)
}
