package source

import (
	"fmt"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

// CheckBrightfield refuses a slide whose pixels aren't RGB: a fluorescence
// slide whose channels wsireader (v0.82.0+) opens as gray planes, one per
// channel. wsitools' writers and edits handle RGB brightfield only, and
// reading just the default plane would silently drop every other channel.
// It checks the selected plane (SelectPlane), and fails too when the
// selection is out of range. The error wraps ErrUnsupportedFormat.
func CheckBrightfield(s *wsireader.Slide) error {
	pl, err := ResolvePlane(s, Selection())
	if err != nil {
		return err
	}
	return checkPlaneBrightfield(s, pl)
}

// checkPlaneBrightfield is CheckBrightfield for plane pl of s.
func checkPlaneBrightfield(s *wsireader.Slide, pl *wsireader.Plane) error {
	pyr := pl.Pyramid()
	if n := len(pyr.Channels); n > 1 {
		return fmt.Errorf("%w: %s is a fluorescence slide with %d channels; wsitools handles RGB brightfield slides only",
			ErrUnsupportedFormat, s.Format(), n)
	}
	if f := pl.Format(); f != decoder.RGB8 {
		return fmt.Errorf("%w: %s stores %d-sample %d-bit pixels (a fluorescence channel); wsitools handles RGB brightfield slides only",
			ErrUnsupportedFormat, s.Format(), f.Samples, f.Bits)
	}
	return nil
}
