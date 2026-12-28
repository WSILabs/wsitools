package main

import "testing"

// TestDICOMQuality (wsitools#230): DICOM's --quality is an integer 1..100
// (default 90) or knobs q and xyb; anything else is refused.
func TestDICOMQuality(t *testing.T) {
	defer func(q string) { cvQuality = q }(cvQuality)
	for _, c := range []struct {
		in      string
		q       int
		xyb, ok bool
	}{
		{"", 90, false, true},
		{"85", 85, false, true},
		{"xyb=true", 90, true, true},
		{"q=80, xyb=true", 80, true, true},
		{"q=80,xyb=false", 80, false, true},
		{"xyb=maybe", 0, false, false},
		{"effort=7", 0, false, false},
		{"q=90,reversible=true", 90, false, true},
		{"reversible=maybe", 0, false, false},
		{"q=101", 0, false, false},
		{"0", 0, false, false},
		{"high", 0, false, false},
	} {
		cvQuality = c.in
		q, xyb, err := dicomQuality()
		if (err == nil) != c.ok || (c.ok && (q != c.q || xyb != c.xyb)) {
			t.Errorf("%q: %d, %v, %v; want %d, %v, ok %v", c.in, q, xyb, err, c.q, c.xyb, c.ok)
		}
	}
}
