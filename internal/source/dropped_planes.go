package source

import (
	"fmt"
	"strings"

	"github.com/wsilabs/wsireader"
)

// DroppedPlanes describes what of s a write command leaves out, or "" when
// it leaves out nothing. The writers read the default plane only (the
// default pyramid at its nominal focal plane), so without a word a DICOM
// Z-stack's focal planes, stored as a pyramid beside its
// extended-depth-of-field image, would vanish from the output. Fluorescence
// channels are refused earlier (CheckBrightfield).
func DroppedPlanes(s *wsireader.Slide) string {
	pl := s.Default()
	if pl == nil {
		return ""
	}
	def := pl.Pyramid()
	var left []string
	plural := false
	switch n := len(def.FocalPlanes); {
	case n == 2:
		left = append(left, "its other focal plane")
	case n > 2:
		left = append(left, fmt.Sprintf("its other %d focal planes", n-1))
		plural = true
	}
	for _, p := range s.Pyramids() {
		if p.Index != def.Index {
			left = append(left, fmt.Sprintf("pyramid %d (%s)", p.Index, describePyramid(p)))
		}
	}
	if len(left) == 0 {
		return ""
	}
	kept := fmt.Sprintf("pyramid %d", def.Index)
	if def.ExtendedDepthOfField {
		kept += " (extended depth of field)"
	}
	if len(def.FocalPlanes) > 1 {
		kept += fmt.Sprintf(" at focal plane Z%d", def.NominalFocalPlane)
	}
	verb := "is"
	if plural || len(left) > 1 {
		verb = "are"
	}
	return fmt.Sprintf("the output holds only %s of the input; %s %s left out (choose another with --pyramid and --z)", kept, joinAnd(left), verb)
}

// joinAnd joins items as "a", "a and b" or "a, b and c".
func joinAnd(items []string) string {
	if len(items) <= 2 {
		return strings.Join(items, " and ")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// describePyramid names what a pyramid holds: a Z-stack's plane count, a
// fluorescence pyramid's channel count, or else its size.
func describePyramid(p *wsireader.Pyramid) string {
	var parts []string
	if n := len(p.FocalPlanes); n > 1 {
		parts = append(parts, fmt.Sprintf("a Z-stack of %d focal planes", n))
	}
	if n := len(p.Channels); n > 1 {
		parts = append(parts, fmt.Sprintf("%d channels", n))
	}
	if p.ExtendedDepthOfField {
		parts = append(parts, "extended depth of field")
	}
	if len(parts) == 0 {
		sz := p.Size()
		parts = append(parts, fmt.Sprintf("%d × %d", sz.W, sz.H))
	}
	return strings.Join(parts, ", ")
}
