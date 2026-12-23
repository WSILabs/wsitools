// Package tissue finds stained tissue in a low-resolution RGB picture of a
// slide. It is a port of openscope-qt's tissue detector (src/Tissue.cpp:
// tissue::score + tissue::mask with default Params), used to write the
// Probability_Image of a BIF (wsitools#13).
//
// Each pixel scores its CIELAB distance from the glass color, counting lightness
// only when darker (tissue absorbs light; brighter glass isn't tissue). The glass
// is the commonest lightness among the bright pixels. A pixel keeps the lesser of
// its score and its smoothed score, so lone noisy pixels drop out without strong
// edges spreading. The threshold is where the glass's peak in the score
// histogram ends (the triangle method, clamped to 3..30 ΔE): Otsu splits strong
// stain from pale on a tissue-rich slide and fails on sparse tissue. A
// radius-1 closing bridges 2-px gaps.
//
// The input should be a picture of the scanned image itself (e.g. a pyramid
// thumbnail), which is what the method is designed for. A camera photo of the
// whole slide (an overview/macro) carries holders, labels, drawn annotations
// and compression noise it is not meant to handle.
package tissue

import (
	"math"
)

const (
	minAutoThreshold = 3.0  // ΔE floor: clean glass would put the triangle at 1-2
	maxAutoThreshold = 30.0 // ΔE ceiling
	closeRadius      = 1    // px
)

// Mask returns a w*h tissue mask (255 = tissue, 0 = not) for packed RGB888
// pixels rgb, and the ΔE threshold it used. Pure white and pure black pixels
// (outside the scanned area) are never tissue.
func Mask(rgb []byte, w, h int) ([]byte, float64) { return MaskAt(rgb, w, h, 0) }

// MaskAt is Mask with the ΔE threshold set: a pixel scoring above threshold is
// tissue. A threshold of 0 or less picks it automatically, as Mask does.
func MaskAt(rgb []byte, w, h int, threshold float64) ([]byte, float64) {
	s := Score(rgb, w, h)
	t := threshold
	if t <= 0 {
		t = s.Auto()
	}
	return s.Mask(t), t
}

// Scores are a picture's per-pixel ΔE scores, which Mask thresholds. Score a
// picture once to make masks at several thresholds.
type Scores struct {
	w, h int
	de   []float64
	fill []bool
}

// Score scores packed RGB888 pixels rgb (w x h).
func Score(rgb []byte, w, h int) *Scores {
	n := w * h
	s := &Scores{w: w, h: h, de: make([]float64, n), fill: make([]bool, n)}
	if n == 0 || len(rgb) < n*3 {
		for i := range s.fill {
			s.fill[i] = true
		}
		return s
	}
	lab := make([][3]float64, n)
	fill := s.fill
	for i := 0; i < n; i++ {
		r, g, b := rgb[3*i], rgb[3*i+1], rgb[3*i+2]
		fill[i] = (r == 255 && g == 255 && b == 255) || (r == 0 && g == 0 && b == 0)
		lab[i][0], lab[i][1], lab[i][2] = toLab(r, g, b)
	}

	// The glass: the commonest lightness among the bright pixels (by half an
	// L unit), averaged over the pixels near it.
	const bins = 200
	var hist [bins + 1]int
	for i := 0; i < n; i++ {
		if !fill[i] && lab[i][0] >= 50 {
			hist[clamp(int(lab[i][0]*2), 0, bins)]++
		}
	}
	peak := 0
	for i := range hist {
		if hist[i] > hist[peak] {
			peak = i
		}
	}
	var gL, ga, gb float64
	if hist[peak] > 0 {
		L0 := float64(peak) / 2
		var sl, sa, sb float64
		cnt := 0
		for i := 0; i < n; i++ {
			if !fill[i] && math.Abs(lab[i][0]-L0) <= 1 {
				sl += lab[i][0]
				sa += lab[i][1]
				sb += lab[i][2]
				cnt++
			}
		}
		gL, ga, gb = sl/float64(cnt), sa/float64(cnt), sb/float64(cnt)
	}

	de := s.de
	for i := 0; i < n; i++ {
		if fill[i] {
			continue
		}
		dl := math.Max(0, gL-lab[i][0])
		da, db := lab[i][1]-ga, lab[i][2]-gb
		de[i] = math.Sqrt(dl*dl + da*da + db*db)
	}
	smooth := binomialBlur(de, w, h, []float64{1, 4, 6, 4, 1}, 16)
	for i := range de {
		de[i] = math.Min(de[i], smooth[i])
	}
	return s
}

// Auto is the automatic threshold: the triangle method, clamped to 3..30 ΔE.
func (s *Scores) Auto() float64 { return triangleThreshold(s.de, s.fill) }

// Mask is the tissue mask (255 = tissue, 0 = not) at ΔE threshold t.
func (s *Scores) Mask(t float64) []byte {
	m := make([]bool, len(s.de))
	for i := range m {
		m[i] = s.de[i] > t
	}
	m = dilate(m, s.w, s.h, closeRadius) // closing: grow, then shrink back
	m = invert(dilate(invert(m), s.w, s.h, closeRadius))

	out := make([]byte, len(m))
	for i, v := range m {
		if v {
			out[i] = 255
		}
	}
	return out
}

// triangleThreshold finds where the glass's peak in the ΔE histogram ends: the
// bin farthest below the line from the peak to the tail's end (the 99.5th
// percentile, so a few outliers don't stretch the line).
func triangleThreshold(de []float64, fill []bool) float64 {
	const perDE, deBins = 4, 400 // 0-100 ΔE
	dh := make([]float64, deBins)
	total := 0.0
	for i, v := range de {
		if !fill[i] {
			dh[clamp(int(v*perDE), 0, deBins-1)]++
			total++
		}
	}
	if total == 0 {
		return minAutoThreshold
	}
	top := 0
	for i := range dh {
		if dh[i] > dh[top] {
			top = i
		}
	}
	end := deBins - 1
	for above := 0.0; end > top; end-- {
		above += dh[end]
		if above > total*0.005 {
			break
		}
	}
	best, bestBelow := top, 0.0
	for b := top + 1; b < end; b++ {
		f := float64(b-top) / float64(end-top)
		line := dh[top] + f*(dh[end]-dh[top])
		if below := line - dh[b]; below > bestBelow {
			bestBelow, best = below, b
		}
	}
	return math.Min(math.Max(float64(best+1)/perDE, minAutoThreshold), maxAutoThreshold)
}

var linear [256]float64

func init() {
	for i := range linear {
		c := float64(i) / 255
		if c <= 0.04045 {
			linear[i] = c / 12.92
		} else {
			linear[i] = math.Pow((c+0.055)/1.055, 2.4)
		}
	}
}

// Lab converts an sRGB color to CIELAB (D65), as the detector scores pixels.
func Lab(r, g, b uint8) (L, a, bb float64) { return toLab(r, g, b) }

// toLab converts sRGB to CIELAB (D65).
func toLab(r, g, b uint8) (L, a, bb float64) {
	R, G, B := linear[r], linear[g], linear[b]
	X := (0.4124564*R + 0.3575761*G + 0.1804375*B) / 0.95047
	Y := 0.2126729*R + 0.7151522*G + 0.0721750*B
	Z := (0.0193339*R + 0.1191920*G + 0.9503041*B) / 1.08883
	fx, fy, fz := labF(X), labF(Y), labF(Z)
	return 116*fy - 16, 500 * (fx - fy), 200 * (fy - fz)
}

func labF(t float64) float64 {
	const d = 6.0 / 29.0
	if t > d*d*d {
		return math.Cbrt(t)
	}
	return t/(3*d*d) + 4.0/29.0
}

// binomialBlur smooths v (w x h) with the separable kernel k (weights summing
// to norm); edges repeat the border pixel.
func binomialBlur(v []float64, w, h int, k []float64, norm float64) []float64 {
	r := len(k) / 2
	tmp := make([]float64, len(v))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			s := 0.0
			for j := -r; j <= r; j++ {
				s += k[j+r] * v[y*w+clamp(x+j, 0, w-1)]
			}
			tmp[y*w+x] = s / norm
		}
	}
	out := make([]float64, len(v))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			s := 0.0
			for j := -r; j <= r; j++ {
				s += k[j+r] * tmp[clamp(y+j, 0, h-1)*w+x]
			}
			out[y*w+x] = s / norm
		}
	}
	return out
}

// dilate grows the set pixels of m by a (2r+1)-px square.
func dilate(m []bool, w, h, r int) []bool {
	rows := make([]bool, len(m))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			for xx := max(0, x-r); xx <= min(w-1, x+r); xx++ {
				if m[y*w+xx] {
					rows[y*w+x] = true
					break
				}
			}
		}
	}
	out := make([]bool, len(m))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			for yy := max(0, y-r); yy <= min(h-1, y+r); yy++ {
				if rows[yy*w+x] {
					out[y*w+x] = true
					break
				}
			}
		}
	}
	return out
}

func invert(m []bool) []bool {
	o := make([]bool, len(m))
	for i, v := range m {
		o[i] = !v
	}
	return o
}

func clamp(v, lo, hi int) int { return min(max(v, lo), hi) }
