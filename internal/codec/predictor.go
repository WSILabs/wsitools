package codec

import "fmt"

// TIFF Predictor (tag 317) values.
const (
	PredictorNone       uint16 = 1
	PredictorHorizontal uint16 = 2
)

// predictorEncoder is implemented by encoders whose tiles are written with a
// TIFF Predictor (the lossless lzw and deflate encoders).
type predictorEncoder interface {
	TIFFPredictor() uint16
}

// TIFFPredictor returns the Predictor (tag 317) a TIFF level must carry for
// enc's tiles: 2 when enc applies horizontal differencing, else 0 (no tag).
func TIFFPredictor(enc Encoder) uint16 {
	if p, ok := enc.(predictorEncoder); ok && p.TIFFPredictor() > PredictorNone {
		return p.TIFFPredictor()
	}
	return 0
}

// ParsePredictorKnob reads the "predictor" knob for the lossless encoders:
// "2" (horizontal differencing, the default) or "1" (none).
func ParsePredictorKnob(q Quality, codecName string) (uint16, error) {
	v, ok := q.Knobs["predictor"]
	if !ok {
		return PredictorHorizontal, nil
	}
	switch v {
	case "1":
		return PredictorNone, nil
	case "2":
		return PredictorHorizontal, nil
	}
	return 0, fmt.Errorf("codec/%s: predictor must be 1 (none) or 2 (horizontal), got %q", codecName, v)
}

// HorizontalDifference writes rgb's w×h interleaved 8-bit samples (spp per
// pixel, tight rows) into dst with TIFF Predictor 2 applied: within each row,
// every sample after the first pixel becomes its difference (mod 256) from the
// same sample of the pixel to its left. dst is grown as needed and returned.
func HorizontalDifference(dst, rgb []byte, w, h, spp int) []byte {
	n := w * h * spp
	if cap(dst) < n {
		dst = make([]byte, n)
	}
	dst = dst[:n]
	row := w * spp
	for y := 0; y < h; y++ {
		src, out := rgb[y*row:(y+1)*row], dst[y*row:(y+1)*row]
		copy(out[:spp], src[:spp])
		for i := spp; i < row; i++ {
			out[i] = src[i] - src[i-spp]
		}
	}
	return dst
}
