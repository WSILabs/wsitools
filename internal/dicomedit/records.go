package dicomedit

import (
	"image"
	"strings"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"

	"github.com/wsilabs/wsitools/internal/dicomwriter"
)

// InstanceRecords is each instance's identity and provenance in the series
// path opens (SeriesFiles), by role and Total Pixel Matrix size
// (wsitools#260): its own values, or, with original, the pre-archive ones
// a reversible archive recorded in its Original Attributes Sequence. An
// instance sharing its role and size with another (a concatenation, or a
// Z-stack beside its EDF image) has none, since it can't be told apart.
// nil when the series can't be read. Pixel data is never read.
func InstanceRecords(path string, original bool) dicomwriter.Records {
	files, err := SeriesFiles(path)
	if err != nil {
		return nil
	}
	out := dicomwriter.Records{}
	seen := map[dicomwriter.RecordKey]int{}
	for _, f := range files {
		ds, err := dicom.ParseFile(f, nil, dicom.SkipPixelData())
		if err != nil {
			continue
		}
		it := stringValues(ds, tag.ImageType)
		if len(it) < 3 {
			continue
		}
		k := dicomwriter.RecordKey{
			Role: strings.ToLower(strings.TrimSpace(it[2])),
			Size: image.Point{X: intValue(ds, tag.TotalPixelMatrixColumns), Y: intValue(ds, tag.TotalPixelMatrixRows)},
		}
		seen[k]++
		if r := dicomwriter.RecordFrom(ds, original); r != nil {
			out[k] = r
		}
	}
	for k, n := range seen {
		if n > 1 {
			delete(out, k)
		}
	}
	return out
}

// VolumeImageTypes is the Image Type of each VOLUME level in records, by
// size.
func VolumeImageTypes(records dicomwriter.Records) map[image.Point][]string {
	out := map[image.Point][]string{}
	for k, r := range records {
		if k.Role == "volume" && len(r.ImageType) == 4 {
			out[k.Size] = r.ImageType
		}
	}
	return out
}
