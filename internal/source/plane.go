package source

import (
	"fmt"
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
	if z == NominalZ {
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
