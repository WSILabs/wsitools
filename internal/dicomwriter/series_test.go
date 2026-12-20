package dicomwriter

import (
	"bytes"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"

	"github.com/wsilabs/wsitools/internal/source"
)

// memFile is an in-memory instance WriteSeries writes into.
type memFile struct{ bytes.Buffer }

func (*memFile) Close() error { return nil }

// TestWriteSeries: two pyramids written as one series share the Study,
// Series and Frame of Reference, each has its own Pyramid UID, and
// Instance Numbers run on across them.
func TestWriteSeries(t *testing.T) {
	src, planes, spacing := openZStackPlanes(t)
	edf, err := source.PlaneView(src, source.PlaneSelection{Pyramid: 0, Z: 0})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*memFile{}
	var names []string
	err = WriteSeries([]Pyramid{
		{Src: edf},
		{Src: src, FocalPlanes: planes, FocalPlaneSpacingMicrons: spacing},
	}, Options{}, func(name string) (io.WriteCloser, error) {
		f := &memFile{}
		files[name] = f
		names = append(names, name)
		return f, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	levels := len(src.Levels())
	if len(names) != 2*levels || names[0] != "pyramid-0-level-0" || names[levels] != "pyramid-1-level-0" {
		t.Fatalf("instances %v, want pyramid-0-level-0.. then pyramid-1-level-0..", names)
	}

	val := func(ds dicom.Dataset, tg tag.Tag) string {
		e, err := ds.FindElementByTag(tg)
		if err != nil {
			t.Fatalf("missing %v", tg)
		}
		return strings.Trim(e.Value.String(), "[]")
	}
	series, pyramids := map[string]bool{}, map[string]bool{}
	for i, name := range names {
		b := files[name].Bytes()
		ds, err := dicom.Parse(bytes.NewReader(b), int64(len(b)), nil, dicom.SkipPixelData())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		series[val(ds, tag.StudyInstanceUID)+"/"+val(ds, tag.SeriesInstanceUID)+"/"+val(ds, tag.FrameOfReferenceUID)] = true
		pyramids[val(ds, tag.PyramidUID)] = true
		if got, want := val(ds, tag.InstanceNumber), strconv.Itoa(i+1); got != want {
			t.Errorf("%s: Instance Number %s, want %s", name, got, want)
		}
		wantEDF, wantPlanes := "YES", "1"
		if i >= levels {
			wantEDF, wantPlanes = "NO", "5"
		}
		if got := val(ds, tag.ExtendedDepthOfField); got != wantEDF {
			t.Errorf("%s: EDF %s, want %s", name, got, wantEDF)
		}
		if got := val(ds, tag.TotalPixelMatrixFocalPlanes); got != wantPlanes {
			t.Errorf("%s: %s focal planes, want %s", name, got, wantPlanes)
		}
	}
	if len(series) != 1 {
		t.Errorf("%d Study/Series/Frame of Reference combinations, want 1", len(series))
	}
	if len(pyramids) != 2 {
		t.Errorf("%d Pyramid UIDs, want 2 (one per pyramid)", len(pyramids))
	}
}
