package dicomwriter

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"

	"github.com/wsilabs/wsitools/internal/source"
)

func openGrundium(t *testing.T) source.Source {
	t.Helper()
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = "../../sample_files"
	}
	p := filepath.Join(dir, "dicom", "scan_621_grundium_dicom")
	if _, err := os.Stat(p); err != nil {
		t.Skip("no dicom fixture")
	}
	src, err := source.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

// emitsAssociated reports whether writeAssociated would emit (vs skip) the image
// based on its codec (uses the production predicate so the rule lives in one place).
func emitsAssociated(a source.AssociatedImage) bool {
	return associatedSupported(a.Compression())
}

func TestWriteAssociated(t *testing.T) {
	src := openGrundium(t)
	defer src.Close()
	assoc := src.Associated()
	if len(assoc) == 0 {
		t.Skip("fixture has no associated images")
	}
	shared := newSharedUIDs()
	flavors := map[string]string{"label": "LABEL", "overview": "OVERVIEW", "macro": "OVERVIEW", "thumbnail": "THUMBNAIL"}
	for i, a := range assoc {
		if !emitsAssociated(a) {
			continue // non-JPEG associated image is skipped by writeAssociated
		}
		var buf bytes.Buffer
		if err := writeAssociated(&buf, src, a, shared, 100+i, Identity{}); err != nil {
			t.Fatalf("writeAssociated(%s): %v", a.Type(), err)
		}
		ds, err := dicom.Parse(bytes.NewReader(buf.Bytes()), int64(buf.Len()), nil)
		if err != nil {
			t.Fatalf("parse %s: %v", a.Type(), err)
		}
		it, err := ds.FindElementByTag(tag.ImageType)
		if err != nil {
			t.Fatalf("%s ImageType: %v", a.Type(), err)
		}
		got := it.Value.GetValue().([]string)
		if len(got) < 3 || got[2] != flavors[a.Type()] {
			t.Errorf("%s ImageType[2] = %v, want %s", a.Type(), got, flavors[a.Type()])
		}
		if nf := firstStrA(t, ds, tag.NumberOfFrames); nf != "1" {
			t.Errorf("%s NumberOfFrames = %q, want 1", a.Type(), nf)
		}
		if s := firstStrA(t, ds, tag.SeriesInstanceUID); s != shared.Series {
			t.Errorf("%s SeriesInstanceUID = %q, want shared %q", a.Type(), s, shared.Series)
		}
		if fr := firstStrA(t, ds, tag.FrameOfReferenceUID); fr != shared.FrameOfReference {
			t.Errorf("%s FrameOfReferenceUID not shared", a.Type())
		}
	}
}

func TestWritePyramidWithAssociated(t *testing.T) {
	src := openGrundium(t)
	defer src.Close()
	if len(src.Associated()) == 0 {
		t.Skip("fixture has no associated images")
	}
	bufs := map[string]*bytes.Buffer{}
	factory := func(name string) (io.WriteCloser, error) {
		b := &bytes.Buffer{}
		bufs[name] = b
		return nopWriteCloser{b}, nil
	}
	if err := WritePyramid(src, Options{Associated: true}, factory); err != nil {
		t.Fatalf("WritePyramid: %v", err)
	}
	// Levels present.
	for level := range src.Levels() {
		if bufs[fmt.Sprintf("level-%d", level)] == nil {
			t.Errorf("missing level-%d", level)
		}
	}
	// Associated present + shared Series + unique contiguous InstanceNumbers.
	var series string
	seen := map[string]bool{}
	insts := map[int]bool{}
	for name, b := range bufs {
		ds, err := dicom.Parse(bytes.NewReader(b.Bytes()), int64(b.Len()), nil)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		s := firstStrA(t, ds, tag.SeriesInstanceUID)
		if series == "" {
			series = s
		} else if s != series {
			t.Errorf("%s SeriesInstanceUID %q != %q", name, s, series)
		}
		sop := firstStrA(t, ds, tag.SOPInstanceUID)
		if seen[sop] {
			t.Errorf("duplicate SOPInstanceUID at %s", name)
		}
		seen[sop] = true
		inst, _ := strconv.Atoi(firstStrA(t, ds, tag.InstanceNumber))
		if insts[inst] {
			t.Errorf("duplicate InstanceNumber %d at %s", inst, name)
		}
		insts[inst] = true
	}
	for _, a := range src.Associated() {
		if !emitsAssociated(a) {
			continue // non-JPEG associated image is skipped (logged), no .dcm expected
		}
		if bufs[a.Type()] == nil {
			t.Errorf("missing associated %s.dcm", a.Type())
		}
	}
}

func TestWriteAssociatedLZWLabelNative(t *testing.T) {
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = "../../sample_files"
	}
	p := filepath.Join(dir, "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(p); err != nil {
		t.Skip("no CMU SVS fixture")
	}
	src, err := source.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	var label source.AssociatedImage
	for _, a := range src.Associated() {
		if a.Type() == "label" {
			label = a
		}
	}
	if label == nil || associatedSupported(label.Compression()) {
		t.Skip("no non-tile-copyable label in fixture")
	}
	var buf bytes.Buffer
	if err := writeAssociated(&buf, src, label, newSharedUIDs(), 5, Identity{}); err != nil {
		t.Fatalf("writeAssociated(label): %v", err)
	}
	ds, err := dicom.Parse(bytes.NewReader(buf.Bytes()), int64(buf.Len()), nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if ts := firstStrA(t, ds, tag.TransferSyntaxUID); ts != explicitVRLE {
		t.Errorf("TransferSyntaxUID = %q, want %q (native uncompressed)", ts, explicitVRLE)
	}
	if ph := firstStrA(t, ds, tag.PhotometricInterpretation); ph != "RGB" {
		t.Errorf("PhotometricInterpretation = %q, want RGB", ph)
	}
	if lc := firstStrA(t, ds, tag.LossyImageCompression); lc != "00" {
		t.Errorf("LossyImageCompression = %q, want 00 (lossless)", lc)
	}
	it, _ := ds.FindElementByTag(tag.ImageType)
	if got := it.Value.GetValue().([]string); len(got) < 3 || got[2] != "LABEL" {
		t.Errorf("ImageType[2] = %v, want LABEL", got)
	}
}

func TestWriteAssociatedInstance_Native(t *testing.T) {
	src := openGrundium(t)
	defer src.Close()
	assoc := src.Associated()
	if len(assoc) == 0 {
		t.Skip("fixture has no associated images")
	}
	// Find a supported (tile-copyable) associated image.
	var a source.AssociatedImage
	for _, ai := range assoc {
		if emitsAssociated(ai) {
			a = ai
			break
		}
	}
	if a == nil {
		t.Skip("no tile-copyable associated image in fixture")
	}
	shared := SharedUIDs{
		Study:            "1.2.3.1",
		Series:           "1.2.3.2",
		FrameOfReference: "1.2.3.3",
		DimensionOrg:     "1.2.3.4",
	}
	var buf bytes.Buffer
	if err := WriteAssociatedInstance(&buf, src, a, shared, 99, AssociatedExtra{}); err != nil {
		t.Fatalf("WriteAssociatedInstance: %v", err)
	}
	ds, err := dicom.Parse(bytes.NewReader(buf.Bytes()), int64(buf.Len()), nil)
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	el, err := ds.FindElementByTag(tag.SeriesInstanceUID)
	if err != nil {
		t.Fatalf("SeriesInstanceUID missing: %v", err)
	}
	if got := el.Value.GetValue().([]string)[0]; got != shared.Series {
		t.Errorf("SeriesInstanceUID = %q, want %q", got, shared.Series)
	}
}

func firstStrA(t *testing.T, ds dicom.Dataset, tg tag.Tag) string {
	t.Helper()
	e, err := ds.FindElementByTag(tg)
	if err != nil {
		t.Fatalf("missing %v: %v", tg, err)
	}
	return e.Value.GetValue().([]string)[0]
}

func TestSlideLabelModuleOnlyForLabelImages(t *testing.T) {
	src := openGrundium(t)
	defer src.Close()
	uids := newSharedUIDs()
	base := func(specimenLabel string) instanceSpec {
		lvl := src.Levels()[0]
		g := lvl.Grid()
		return instanceSpec{
			Size: lvl.Size(), TileSize: lvl.TileSize(), NumFrames: g.X * g.Y,
			ImageType: []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"}, SpecimenLabelInImage: specimenLabel,
			InstanceNumber:  1,
			ImageDescriptor: ImageDescriptor{TransferSyntax: jpegBaselineTS, Photometric: "YBR_FULL_422", SamplesPerPixel: 3, ICCProfile: src.Metadata().ICCProfile, Lossy: true, LossyMethod: "ISO_10918_1", LossyRatio: 10.0},
		}
	}
	// SpecimenLabelInImage=YES → SlideLabel module (LabelText + BarcodeValue) present.
	uidsY := UIDSet{SOP: NewUID(), Study: uids.Study, Series: uids.Series, FrameOfReference: uids.FrameOfReference, DimensionOrg: uids.DimensionOrg}
	dsY, err := assembleWSMDataset(src, uidsY, base("YES"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dsY.FindElementByTag(tag.LabelText); err != nil {
		t.Error("LabelText missing on a SpecimenLabelInImage=YES instance")
	}
	if _, err := dsY.FindElementByTag(tag.BarcodeValue); err != nil {
		t.Error("BarcodeValue missing on a SpecimenLabelInImage=YES instance")
	}
	// SpecimenLabelInImage=NO (VOLUME / thumbnail) → SlideLabel module omitted.
	uidsN := UIDSet{SOP: NewUID(), Study: uids.Study, Series: uids.Series, FrameOfReference: uids.FrameOfReference, DimensionOrg: uids.DimensionOrg}
	dsN, err := assembleWSMDataset(src, uidsN, base("NO"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dsN.FindElementByTag(tag.LabelText); err == nil {
		t.Error("LabelText present on a SpecimenLabelInImage=NO instance (must be omitted)")
	}
	if _, err := dsN.FindElementByTag(tag.BarcodeValue); err == nil {
		t.Error("BarcodeValue present on a SpecimenLabelInImage=NO instance (must be omitted)")
	}
}
