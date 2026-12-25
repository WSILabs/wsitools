package main

import (
	"strings"
	"testing"
)

func TestGuardRoutesTargetsErrorsBif(t *testing.T) {
	for _, tgt := range []string{"cog-wsi", "svs", "tiff", "ome-tiff", "ife", "dicom", "dzi", "szi", ""} {
		if !guardTargetHandlesOverlap(tgt) {
			t.Errorf("target %q should be overlap-capable (route, not error)", tgt)
		}
	}
	for _, tgt := range []string{"bif"} {
		if guardTargetHandlesOverlap(tgt) {
			t.Errorf("target %q should NOT be overlap-capable (still guarded)", tgt)
		}
	}
	err := overlapGuardError("x.bif", "bif")
	if err == nil || !strings.Contains(err.Error(), "re-tiling to bif") {
		t.Errorf("guarded-target error = %v, want mention of bif", err)
	}
}
