package main

import (
	"strings"
	"testing"
)

func TestCheckRasterFits(t *testing.T) {
	old := rasterBudget
	t.Cleanup(func() { rasterBudget = old })

	rasterBudget = func() int64 { return 1 << 30 } // 1 GiB
	if err := checkRasterFits("a lossless crop", "do less", 10000, 10000); err != nil { // 450 MB
		t.Errorf("450 MB under a 1 GiB budget: %v", err)
	}
	err := checkRasterFits("a lossless crop", "do less", 46000, 32914) // 6.3 GB
	if err == nil || !strings.Contains(err.Error(), "46000x32914") || !strings.Contains(err.Error(), "do less") ||
		!strings.Contains(err.Error(), "wsitools#212") {
		t.Errorf("6.3 GB under a 1 GiB budget: %v", err)
	}
	if code, _ := classifyError(err, ""); code != codeUnsupportedOperation {
		t.Errorf("code %v, want unsupported_operation", code)
	}

	rasterBudget = func() int64 { return 0 } // unknown: no check
	if err := checkRasterFits("a lossless crop", "do less", 100000, 100000); err != nil {
		t.Errorf("unknown budget: %v", err)
	}
}
