package codec

import (
	"math/rand"
	"testing"
)

// TestHorizontalDifferenceInverts: undoing the differencing the way a TIFF
// reader does (running sum per row) restores the input exactly.
func TestHorizontalDifferenceInverts(t *testing.T) {
	const w, h, spp = 37, 5, 3
	src := make([]byte, w*h*spp)
	rand.New(rand.NewSource(1)).Read(src)
	d := HorizontalDifference(nil, src, w, h, spp)
	if len(d) != len(src) {
		t.Fatalf("len %d, want %d", len(d), len(src))
	}
	for y := 0; y < h; y++ {
		row := d[y*w*spp : (y+1)*w*spp]
		for i := spp; i < len(row); i++ {
			row[i] += row[i-spp]
		}
	}
	for i := range src {
		if d[i] != src[i] {
			t.Fatalf("byte %d: %d, want %d", i, d[i], src[i])
		}
	}
}

func TestParsePredictorKnob(t *testing.T) {
	for _, c := range []struct {
		knobs map[string]string
		want  uint16
		ok    bool
	}{
		{nil, PredictorHorizontal, true},
		{map[string]string{"predictor": "2"}, PredictorHorizontal, true},
		{map[string]string{"predictor": "1"}, PredictorNone, true},
		{map[string]string{"predictor": "3"}, 0, false},
	} {
		got, err := ParsePredictorKnob(Quality{Knobs: c.knobs}, "lzw")
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("%v: got (%d, %v), want (%d, ok=%v)", c.knobs, got, err, c.want, c.ok)
		}
	}
}
