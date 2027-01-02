package retile

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestExactReduction: an integer reduction of a size rounded down reads
// exactly factor × out (wsitools#265); anything else is read as it is.
func TestExactReduction(t *testing.T) {
	r := func(x, y, w, h int) wsireader.Region {
		return wsireader.Region{Origin: wsireader.Point{X: x, Y: y}, Size: wsireader.Size{W: w, H: h}}
	}
	for _, c := range []struct {
		src  wsireader.Region
		out  wsireader.Size
		want wsireader.Region
	}{
		{r(0, 0, 34281, 30002), wsireader.Size{W: 8570, H: 7500}, r(0, 0, 34280, 30000)},     // c021b, --factor 4
		{r(0, 0, 108071, 84441), wsireader.Size{W: 27017, H: 21110}, r(0, 0, 108068, 84440)}, // NEMA GT450, 4
		{r(100, 200, 4097, 4099), wsireader.Size{W: 2048, H: 2049}, r(100, 200, 4096, 4098)}, // a crop, 2
		{r(0, 0, 4096, 4096), wsireader.Size{W: 512, H: 512}, r(0, 0, 4096, 4096)},           // exact already
		{r(0, 0, 1000, 1000), wsireader.Size{W: 1000, H: 1000}, r(0, 0, 1000, 1000)},         // identity
		{r(0, 0, 1000, 1000), wsireader.Size{W: 400, H: 400}, r(0, 0, 1000, 1000)},           // 2.5: not integer
		{r(0, 0, 1000, 800), wsireader.Size{W: 500, H: 200}, r(0, 0, 1000, 800)},             // 2 and 4: anisotropic
		{r(0, 0, 1000, 1000), wsireader.Size{}, r(0, 0, 1000, 1000)},
	} {
		if got := exactReduction(c.src, c.out); got != c.want {
			t.Errorf("exactReduction(%v, %v) = %v, want %v", c.src, c.out, got, c.want)
		}
	}
}
