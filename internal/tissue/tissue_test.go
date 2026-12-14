package tissue

import (
	"math/rand"
	"testing"
)

// synthetic draws a w x h slide: glass (235,233,238) with ±2 noise, a strong
// H&E-like blob, a pale blob, and a pure-white unscanned margin on the right.
func synthetic(w, h int) (rgb []byte, strong, pale func(x, y int) bool) {
	rng := rand.New(rand.NewSource(1))
	strong = func(x, y int) bool { return (x-30)*(x-30)+(y-30)*(y-30) < 15*15 }
	pale = func(x, y int) bool { return x >= 60 && x < 80 && y >= 60 && y < 80 }
	rgb = make([]byte, w*h*3)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			p := [3]int{235, 233, 238}
			switch {
			case x >= w-10:
				p = [3]int{255, 255, 255}
			case strong(x, y):
				p = [3]int{150, 70, 140}
			case pale(x, y):
				p = [3]int{220, 200, 222}
			}
			if x < w-10 {
				for c := range p {
					p[c] = min(255, max(0, p[c]+rng.Intn(5)-2))
				}
			}
			for c := range p {
				rgb[3*(y*w+x)+c] = byte(p[c])
			}
		}
	}
	return
}

func TestMaskFindsStrongAndPaleTissueNotGlass(t *testing.T) {
	const w, h = 120, 100
	rgb, strong, pale := synthetic(w, h)
	m, thr := Mask(rgb, w, h)
	if thr < minAutoThreshold || thr > maxAutoThreshold {
		t.Fatalf("threshold %.2f outside [%g, %g]", thr, minAutoThreshold, maxAutoThreshold)
	}
	var strongHit, strongN, paleHit, paleN, glassFP, glassN, marginFP int
	for y := 2; y < h-2; y++ {
		for x := 2; x < w-2; x++ {
			on := m[y*w+x] == 255
			switch {
			case x >= w-10:
				if on {
					marginFP++
				}
			case strong(x, y):
				strongN++
				if on {
					strongHit++
				}
			case pale(x, y):
				paleN++
				if on {
					paleHit++
				}
			default:
				glassN++
				if on {
					glassFP++
				}
			}
		}
	}
	if float64(strongHit) < 0.95*float64(strongN) {
		t.Errorf("strong tissue: %d/%d px found", strongHit, strongN)
	}
	if float64(paleHit) < 0.9*float64(paleN) {
		t.Errorf("pale tissue: %d/%d px found", paleHit, paleN)
	}
	// Closing may add a ring of a pixel or two around each blob.
	if float64(glassFP) > 0.03*float64(glassN) {
		t.Errorf("glass: %d/%d px marked tissue", glassFP, glassN)
	}
	if marginFP != 0 {
		t.Errorf("pure-white margin: %d px marked tissue", marginFP)
	}
}

func TestMaskEmptyAndBlank(t *testing.T) {
	if m, _ := Mask(nil, 0, 0); len(m) != 0 {
		t.Errorf("empty input: got %d px", len(m))
	}
	blank := make([]byte, 50*40*3)
	for i := range blank {
		blank[i] = 240
	}
	m, _ := Mask(blank, 50, 40)
	for i, v := range m {
		if v != 0 {
			t.Fatalf("uniform glass: px %d marked tissue", i)
		}
	}
}
