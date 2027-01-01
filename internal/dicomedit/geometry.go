package dicomedit

import (
	"image"
	"strconv"
	"strings"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"

	"github.com/wsilabs/wsitools/internal/dicomwriter"
)

// SlideGeometry is where a WSM series places its images on the slide
// (wsitools#270): its Frame of Reference, and each instance's Total Pixel
// Matrix Origin, Image Orientation (Slide) and Pixel Spacing.
type SlideGeometry struct {
	FrameOfReference string
	// Volumes is each VOLUME instance's geometry by its Total Pixel Matrix
	// size; the first instance of a size wins.
	Volumes map[image.Point]dicomwriter.Geometry
	// Associated is each label's, overview's and thumbnail's, by its type
	// (lowercase, as wsireader names them) and size.
	Associated map[dicomwriter.AssociatedKey]dicomwriter.Geometry
}

// ReadSlideGeometry reads the slide geometry of the series path opens
// (SeriesFiles). An instance is left out when its geometry is missing or
// malformed, or its Frame of Reference isn't the series' (the first VOLUME
// instance's). It is nil when the series can't be read or has no VOLUME
// instance with a geometry. Pixel data is never read.
func ReadSlideGeometry(path string) *SlideGeometry {
	files, err := SeriesFiles(path)
	if err != nil {
		return nil
	}
	type inst struct {
		role string
		size image.Point
		for_ string
		geo  dicomwriter.Geometry
	}
	var insts []inst
	for_ := ""
	for _, f := range files {
		ds, err := dicom.ParseFile(f, nil, dicom.SkipPixelData())
		if err != nil {
			continue
		}
		it := stringValues(ds, tag.ImageType)
		if len(it) < 3 {
			continue
		}
		geo, ok := readGeometry(ds)
		if !ok {
			continue
		}
		in := inst{
			role: strings.ToLower(strings.TrimSpace(it[2])),
			size: image.Point{X: intValue(ds, tag.TotalPixelMatrixColumns), Y: intValue(ds, tag.TotalPixelMatrixRows)},
			geo:  geo,
		}
		if v := stringValues(ds, tag.FrameOfReferenceUID); len(v) > 0 {
			in.for_ = strings.TrimSpace(v[0])
		}
		if in.size.X <= 0 || in.size.Y <= 0 || in.for_ == "" {
			continue
		}
		if in.role == "volume" && for_ == "" {
			for_ = in.for_
		}
		insts = append(insts, in)
	}
	if for_ == "" {
		return nil
	}
	g := &SlideGeometry{
		FrameOfReference: for_,
		Volumes:          map[image.Point]dicomwriter.Geometry{},
		Associated:       map[dicomwriter.AssociatedKey]dicomwriter.Geometry{},
	}
	for _, in := range insts {
		if in.for_ != for_ {
			continue
		}
		switch in.role {
		case "volume":
			if _, seen := g.Volumes[in.size]; !seen {
				g.Volumes[in.size] = in.geo
			}
		case "label", "overview", "thumbnail":
			k := dicomwriter.AssociatedKey{Type: in.role, Size: in.size}
			if _, seen := g.Associated[k]; !seen {
				g.Associated[k] = in.geo
			}
		}
	}
	return g
}

// InstanceGeometry is the slide geometry, Total Pixel Matrix size and Frame
// of Reference UID of the instance at path; ok is false when any is missing
// or malformed. Pixel data is never read.
func InstanceGeometry(path string) (geo dicomwriter.Geometry, size image.Point, frameOfReference string, ok bool) {
	ds, err := dicom.ParseFile(path, nil, dicom.SkipPixelData())
	if err != nil {
		return geo, size, "", false
	}
	if geo, ok = readGeometry(ds); !ok {
		return geo, size, "", false
	}
	size = image.Point{X: intValue(ds, tag.TotalPixelMatrixColumns), Y: intValue(ds, tag.TotalPixelMatrixRows)}
	if v := stringValues(ds, tag.FrameOfReferenceUID); len(v) > 0 {
		frameOfReference = strings.TrimSpace(v[0])
	}
	return geo, size, frameOfReference, size.X > 0 && size.Y > 0 && frameOfReference != ""
}

// readGeometry is ds's origin, orientation and spacing; ok is false when any
// is missing or malformed.
func readGeometry(ds dicom.Dataset) (dicomwriter.Geometry, bool) {
	var g dicomwriter.Geometry
	o := floatValues(stringValues(ds, tag.ImageOrientationSlide))
	if len(o) != 6 {
		return g, false
	}
	copy(g.Orientation[:], o)
	el, err := ds.FindElementByTag(tag.TotalPixelMatrixOriginSequence)
	if err != nil {
		return g, false
	}
	items, ok := el.Value.GetValue().([]*dicom.SequenceItemValue)
	if !ok || len(items) == 0 {
		return g, false
	}
	elems, ok := items[0].GetValue().([]*dicom.Element)
	if !ok {
		return g, false
	}
	item := dicom.Dataset{Elements: elems}
	x := floatValues(stringValues(item, tag.XOffsetInSlideCoordinateSystem))
	y := floatValues(stringValues(item, tag.YOffsetInSlideCoordinateSystem))
	if len(x) != 1 || len(y) != 1 {
		return g, false
	}
	g.OriginX, g.OriginY = x[0], y[0]
	// Pixel Spacing is in the Shared Functional Groups' Pixel Measures
	// Sequence: row spacing (between rows, Y) then column spacing (X).
	sp, err := ds.FindElementByTagNested(tag.PixelSpacing)
	if err != nil {
		return g, false
	}
	s, _ := sp.Value.GetValue().([]string)
	ps := floatValues(s)
	if len(ps) != 2 || ps[0] <= 0 || ps[1] <= 0 {
		return g, false
	}
	g.SpacingY, g.SpacingX = ps[0], ps[1]
	return g, g.Valid()
}

// floatValues parses DS values; nil when any doesn't parse.
func floatValues(v []string) []float64 {
	out := make([]float64, 0, len(v))
	for _, s := range v {
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return nil
		}
		out = append(out, f)
	}
	return out
}

// CarriedAttributes is the patient, study, specimen and equipment
// attributes a DICOM → DICOM write keeps (dicomwriter.Carried;
// wsitools#261), from the first VOLUME instance of the series path opens
// (SeriesFiles). nil when the series can't be read.
func CarriedAttributes(path string) []*dicom.Element {
	files, err := SeriesFiles(path)
	if err != nil {
		return nil
	}
	for _, f := range files {
		ds, err := dicom.ParseFile(f, nil, dicom.SkipPixelData())
		if err != nil || !isVolume(ds) {
			continue
		}
		return dicomwriter.Carried(ds)
	}
	return nil
}
