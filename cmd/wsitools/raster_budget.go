package main

import (
	"fmt"

	"github.com/wsilabs/wsitools/internal/memlimit"
)

// rasterBudget returns the memory this run may use, for checkRasterFits;
// a variable so tests can set it.
var rasterBudget = memlimit.Budget

// checkRasterFits refuses a lossless crop (what) whose smaller levels would
// be built from a w × h RGB raster held in memory (instead: what to do
// rather), when that raster and the
// halved ones built from it (about 1.5 times its size) need more than this
// run may use (--max-memory, else physical RAM). Without the check such a
// crop runs out of memory (wsitools#212); a streaming rebuild, as IFE's
// lossless path has, will replace the raster.
func checkRasterFits(what, instead string, w, h int) error {
	budget := rasterBudget()
	if budget <= 0 {
		return nil
	}
	need := int64(w) * int64(h) * 3 * 3 / 2
	if need <= budget {
		return nil
	}
	return unsupportedOp(fmt.Errorf("%s of %dx%d pixels builds its smaller levels from the whole region in memory, "+
		"about %s, more than the %s this run may use (--max-memory); %s (a streaming rebuild is wsitools#212)",
		what, w, h, formatBytes(need), formatBytes(budget), instead))
}
