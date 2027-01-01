package retile

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestSkipIntermediate: a pass reading all of level 0 as it is skips its
// leading intermediate levels, up to three (wsitools#266); a crop, a
// rescale, a painted level 0 or a non-octave chain skips none.
func TestSkipIntermediate(t *testing.T) {
	l0 := wsireader.Size{W: 34281, H: 30002}
	plane := &wsireader.Plane{Levels: []wsireader.Level{{Size: l0}}}
	chain := func(intermediate int) []LevelSpec {
		c := ComputeLevels(l0, 256, 256, 0, 2, 6)
		for i := 0; i < intermediate; i++ {
			c[i].Intermediate = true
		}
		return c
	}
	whole := wsireader.Region{Size: l0}
	for _, c := range []struct {
		name string
		spec Spec
		want int
	}{
		{"2x pyramid", Spec{SrcRegion: whole, OutL0: l0, Levels: chain(1)}, 1},
		{"4x pyramid", Spec{SrcRegion: whole, OutL0: l0, Levels: chain(2)}, 2},
		{"capped at 8x", Spec{SrcRegion: whole, OutL0: l0, Levels: chain(5)}, 3},
		{"no intermediate", Spec{SrcRegion: whole, OutL0: l0, Levels: chain(0)}, 0},
		{"painted", Spec{SrcRegion: whole, OutL0: l0, Levels: chain(1), PrepareStrip: func(*RGBImage, int) {}}, 0},
		{"crop", Spec{SrcRegion: wsireader.Region{Origin: wsireader.Point{X: 1}, Size: l0}, OutL0: l0, Levels: chain(1)}, 0},
		{"rescale", Spec{SrcRegion: whole, OutL0: wsireader.Size{W: 8570, H: 7500}, Levels: chain(1)}, 0},
	} {
		if got := skipIntermediate(c.spec, plane); got != c.want {
			t.Errorf("%s: skip %d, want %d", c.name, got, c.want)
		}
	}
	odd := chain(2)
	odd[1].Width++ // not a 2x octave of level 0
	if got := skipIntermediate(Spec{SrcRegion: whole, OutL0: l0, Levels: odd}, plane); got != 0 {
		t.Errorf("non-octave chain: skip %d, want 0", got)
	}
}
