package dicomedit

import (
	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// DerivationDescription is the Derivation Description (0008,2111) of the
// first VOLUME instance of the series path opens (SeriesFiles), or "" when it
// has none or can't be read. Pixel data is never read.
func DerivationDescription(path string) string {
	files, err := SeriesFiles(path)
	if err != nil {
		return ""
	}
	for _, f := range files {
		if role, err := classifyOne(f); err != nil || role != RoleLevel {
			continue
		}
		ds, err := dicom.ParseFile(f, nil, dicom.SkipPixelData())
		if err != nil {
			return ""
		}
		el, err := ds.FindElementByTag(tag.DerivationDescription)
		if err != nil {
			return ""
		}
		v, _ := el.Value.GetValue().([]string)
		if len(v) == 0 {
			return ""
		}
		return v[0]
	}
	return ""
}
