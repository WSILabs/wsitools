package dicomedit

import (
	"image"
	"strconv"
	"strings"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// LevelLossy is one VOLUME instance's recorded lossy compression: Lossy
// Image Compression (0028,2110), and its Method (0028,2114) and Ratio
// (0028,2112) values, earliest step first.
type LevelLossy struct {
	Lossy   bool
	Methods []string
	Ratios  []float64
}

// LossyHistory is the recorded lossy compression of each VOLUME instance of
// the series path opens (SeriesFiles), by its Total Pixel Matrix size; the
// first instance of a size wins. It is nil when the series can't be read.
// Pixel data is never read.
func LossyHistory(path string) map[image.Point]LevelLossy {
	files, err := SeriesFiles(path)
	if err != nil {
		return nil
	}
	out := map[image.Point]LevelLossy{}
	for _, f := range files {
		ds, err := dicom.ParseFile(f, nil, dicom.SkipPixelData())
		if err != nil {
			continue
		}
		if !isVolume(ds) {
			continue
		}
		size := image.Point{X: intValue(ds, tag.TotalPixelMatrixColumns), Y: intValue(ds, tag.TotalPixelMatrixRows)}
		if _, seen := out[size]; seen || size.X == 0 || size.Y == 0 {
			continue
		}
		var l LevelLossy
		if v := stringValues(ds, tag.LossyImageCompression); len(v) > 0 {
			l.Lossy = strings.TrimSpace(v[0]) == "01"
		}
		for _, m := range stringValues(ds, tag.LossyImageCompressionMethod) {
			if m = strings.TrimSpace(m); m != "" {
				l.Methods = append(l.Methods, m)
			}
		}
		for _, r := range stringValues(ds, tag.LossyImageCompressionRatio) {
			if f, err := strconv.ParseFloat(strings.TrimSpace(r), 64); err == nil {
				l.Ratios = append(l.Ratios, f)
			}
		}
		if len(l.Ratios) != len(l.Methods) {
			// The two lists must correspond; without that, keep the methods
			// and drop ratios that can't be matched to them.
			l.Ratios = fitRatios(l.Ratios, len(l.Methods))
		}
		out[size] = l
	}
	return out
}

// fitRatios is ratios cut or padded (repeating the last, or 1 when there is
// none) to n values.
func fitRatios(ratios []float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		switch {
		case i < len(ratios):
			out[i] = ratios[i]
		case len(ratios) > 0:
			out[i] = ratios[len(ratios)-1]
		default:
			out[i] = 1
		}
	}
	return out
}

func isVolume(ds dicom.Dataset) bool {
	v := stringValues(ds, tag.ImageType)
	return len(v) >= 3 && strings.EqualFold(strings.TrimSpace(v[2]), "VOLUME")
}

func stringValues(ds dicom.Dataset, t tag.Tag) []string {
	el, err := ds.FindElementByTag(t)
	if err != nil {
		return nil
	}
	v, _ := el.Value.GetValue().([]string)
	return v
}

func intValue(ds dicom.Dataset, t tag.Tag) int {
	el, err := ds.FindElementByTag(t)
	if err != nil {
		return 0
	}
	switch v := el.Value.GetValue().(type) {
	case []int:
		if len(v) > 0 {
			return v[0]
		}
	}
	return 0
}
