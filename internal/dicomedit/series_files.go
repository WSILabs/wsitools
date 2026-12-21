package dicomedit

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
	wsidicom "github.com/wsilabs/wsireader/formats/dicom"
)

// SeriesFiles returns the files of the WSM series that path opens: path is a
// series directory, or one instance, which opens its series from the files
// beside it. They are the DICOM files (DICM preamble, any name) in that
// directory with the series' Series Instance UID, sorted by path. The series
// is the one wsireader opens (the dominant one of a directory). Pixel data is
// never read.
func SeriesFiles(path string) ([]string, error) {
	infos, err := wsidicom.ListWSMSeries(path)
	if err != nil {
		return nil, err
	}
	uid := ""
	for _, s := range infos {
		if s.Dominant {
			uid = s.SeriesUID
		}
	}
	if uid == "" {
		return nil, fmt.Errorf("dicomedit: %s: no WSM series", path)
	}
	dir := path
	if fi, err := os.Stat(path); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		dir = filepath.Dir(path)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if hasDICMPreamble(p) && seriesUID(p) == uid {
			out = append(out, p)
		}
	}
	return out, nil
}

// hasDICMPreamble reports whether the file has the "DICM" magic at offset
// 128, as wsireader requires of a DICOM file.
func hasDICMPreamble(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [132]byte
	if _, err := f.ReadAt(buf[:], 0); err != nil {
		return false
	}
	return string(buf[128:132]) == "DICM"
}

// seriesUID is the file's Series Instance UID (0020,000E), or "" when it
// can't be read.
func seriesUID(path string) string {
	ds, err := dicom.ParseFile(path, nil, dicom.SkipPixelData())
	if err != nil {
		return ""
	}
	el, err := ds.FindElementByTag(tag.SeriesInstanceUID)
	if err != nil {
		return ""
	}
	v, _ := el.Value.GetValue().([]string)
	if len(v) == 0 {
		return ""
	}
	return v[0]
}
