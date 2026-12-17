package main

import (
	"strings"
	"testing"
)

// TestCheckTileOrderForTarget: targets with a fixed tile order reject hilbert
// and morton up front instead of ignoring them (BIF, DZI, SZI) or failing
// mid-write (SVS); the TIFF family, IFE and DICOM (TILED_SPARSE) accept every
// order.
func TestCheckTileOrderForTarget(t *testing.T) {
	for _, target := range []string{"cog-wsi", "tiff", "ome-tiff", "ife", "svs", "dicom", "bif", "dzi", "szi"} {
		fixed := rowMajorOnlyTargets[target] != ""
		for _, order := range []string{"row-major", "hilbert", "morton"} {
			err := checkTileOrderForTarget(target, order)
			if want := fixed && order != "row-major"; (err != nil) != want {
				t.Errorf("%s/%s: err = %v, want error %v", target, order, err, want)
			}
			if err != nil && !strings.Contains(err.Error(), "supports only row-major") {
				t.Errorf("%s/%s: unexpected message %q", target, order, err)
			}
		}
	}
	for _, target := range []string{"svs", "bif", "dzi", "szi"} {
		if rowMajorOnlyTargets[target] == "" {
			t.Errorf("%s should be row-major only", target)
		}
	}
	if err := checkTileOrderForTarget("tiff", "spiral"); err == nil {
		t.Error("unknown order accepted")
	}
}
