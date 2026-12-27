package source

import (
	"fmt"
	"math"
)

// mppTolerance is how far apart X and Y pixel sizes can be and still count
// as one (wsitools#203): scanners report slightly different axes (NDPI,
// MIRAX, Philips and 3DHISTECH slides differ by up to 0.3%), and no real
// slide we know of has non-square pixels.
const mppTolerance = 0.01

// OneMPP is the single pixel size (µm/px) for a slide whose axes are x and
// y, for writers with room for one value (SVS, BIF, IFE) and the Metadata
// MPP field:
//   - equal: that value
//   - within 1%: their mean
//   - one unknown (0): the other
//   - both unknown: 0
//
// Farther apart, the pixels aren't square, and one value would misstate an
// axis: it returns 0 and an error.
func OneMPP(x, y float64) (float64, error) {
	switch {
	case x == y:
		return x, nil
	case x == 0:
		return y, nil
	case y == 0:
		return x, nil
	case math.Abs(x-y) <= mppTolerance*math.Max(x, y):
		return (x + y) / 2, nil
	}
	return 0, fmt.Errorf("its pixels aren't square (%g × %g µm, more than %g%% apart)", x, y, mppTolerance*100)
}
