package main

import "testing"

// TestWithoutRecord: a joined provenance loses one command's records.
func TestWithoutRecord(t *testing.T) {
	for in, want := range map[string]string{
		"wsitools/0.52.0 depyramidize kept=0 | wsitools/0.52.0 transcode reversible-jpegxl libjxl=0.13.0": "wsitools/0.52.0 depyramidize kept=0",
		"wsitools/0.52.0 transcode reversible-jpegxl libjxl=0.13.0":                                       "",
		"wsitools/0.52.0 sparsify mask=detector":                                                          "wsitools/0.52.0 sparsify mask=detector",
		"":                                                                                                "",
	} {
		if got := withoutRecord(in, "transcode"); got != want {
			t.Errorf("withoutRecord(%q) = %q, want %q", in, got, want)
		}
	}
}
