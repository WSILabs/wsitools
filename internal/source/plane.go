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

// FocalPlaneViews opens every focal plane of pyramid on src's slide
// (PlaneView), from the glass toward the coverslip, and returns them with
// the distance between adjacent planes in µm. The planes must be evenly
// spaced: DICOM records a single spacing (Spacing Between Slices). A
// pyramid of one plane gives that plane and spacing 0.
func FocalPlaneViews(src Source, pyramid int) ([]Source, float64, error) {
	s, ok := src.(*opentileSource)
	if !ok {
		return nil, 0, fmt.Errorf("source: %T has no planes to choose from", src)
	}
	pyrs := s.t.Pyramids()
	if pyramid < 0 || pyramid >= len(pyrs) {
		return nil, 0, fmt.Errorf("--pyramid %d: the slide has %s", pyramid, countRange(len(pyrs), "pyramid"))
	}
	fps := pyrs[pyramid].FocalPlanes
	var spacing float64
	for z := 1; z < len(fps); z++ {
		d := fps[z].OffsetMicrons - fps[z-1].OffsetMicrons
		if z == 1 {
			spacing = d
		}
		if !(d > 0) || math.Abs(d-spacing) > 1e-6 {
			return nil, 0, fmt.Errorf("pyramid %d: focal planes aren't evenly spaced from the glass up (%g µm then %g µm between planes %d and %d); a DICOM Z-stack records one spacing",
				pyramid, spacing, d, z-1, z)
		}
	}
	views := make([]Source, 0, len(fps))
	for z := range fps {
		v, err := PlaneView(src, PlaneSelection{Pyramid: pyramid, Z: z})
		if err != nil {
			return nil, 0, err
		}
		views = append(views, v)
	}
	return views, spacing, nil
}

// PlaneInfo is one plane of a PlaneSet: its selection (Z resolved, never
// NominalZ) and where it sits.
type PlaneInfo struct {
	PlaneSelection
	// OffsetMicrons is the plane's distance from its pyramid's nominal
	// focal plane.
	OffsetMicrons float64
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
