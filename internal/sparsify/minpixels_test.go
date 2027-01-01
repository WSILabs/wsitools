package sparsify

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestMinPixels: the level's resolution, else the slide's (a DICOM level
// reports none, wsitools#262), else the 0.5 µm/px fallback, and which it
// was.
func TestMinPixels(t *testing.T) {
	for _, c := range []struct {
		level, slide wsireader.MPP
		px           int
		from         string
	}{
		{wsireader.MPP{X: 0.25, Y: 0.25}, wsireader.MPP{X: 1, Y: 1}, 640, MPPFromLevel},
		{wsireader.MPP{}, wsireader.MPP{X: 1.051, Y: 1.051}, 36, MPPFromSlide},
		{wsireader.MPP{}, wsireader.MPP{}, 160, MPPFromFallback},
		{wsireader.MPP{}, wsireader.MPP{X: 100, Y: 100}, 1, MPPFromSlide},
	} {
		l := &wsireader.Level{MPP: c.level}
		if px, from := MinPixels(l, c.slide, MinObject); px != c.px || from != c.from {
			t.Errorf("level %v, slide %v: %d px from %s, want %d from %s", c.level, c.slide, px, from, c.px, c.from)
		}
	}
}
