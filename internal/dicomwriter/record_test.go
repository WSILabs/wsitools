package dicomwriter

import (
	"image"
	"reflect"
	"testing"
	"time"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// TestRecordRoundTrip: an instance's record, kept in an Original Attributes
// item, reads back as it was; withRestored puts its provenance in place of
// the writer's (wsitools#260).
func TestRecordRoundTrip(t *testing.T) {
	mk := func(tg tag.Tag, v any) *dicom.Element { return el(t, tg, v) }
	src := dicom.Dataset{Elements: []*dicom.Element{
		mk(tag.ImageType, []string{"DERIVED", "PRIMARY", "VOLUME", "RESAMPLED"}),
		mk(tag.SOPInstanceUID, []string{"1.2.3.1"}),
		mk(tag.ContentDate, []string{"20220918"}),
		mk(tag.ContentTime, []string{"101500"}),
		mk(tag.DerivationDescription, []string{"wsitools/0.52.0 depyramidize kept=0"}),
		mk(tag.ContributingEquipmentSequence, [][]*dicom.Element{{mk(tag.Manufacturer, []string{"wsitools"})}}),
		mk(tag.SeriesInstanceUID, []string{"1.2.3"}),
		mk(tag.InstanceNumber, []string{"3"}),
	}}
	r := RecordFrom(src, false)
	if r == nil || r.SOPInstanceUID != "1.2.3.1" || r.SeriesInstanceUID != "1.2.3" || r.InstanceNumber != 3 || r.ImageType[3] != "RESAMPLED" || r.Derivation == nil || r.Contributing == nil {
		t.Fatalf("record %+v", r)
	}
	archived := dicom.Dataset{Elements: []*dicom.Element{
		mk(tag.SOPInstanceUID, []string{"2.25.9"}),
		originalAttributes(r, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), mk),
	}}
	checkTagOrder(t, "archived", archived.Elements)
	back := RecordFrom(archived, true)
	if back == nil {
		t.Fatal("no record in the Original Attributes Sequence")
	}
	if back.SOPInstanceUID != r.SOPInstanceUID || back.SeriesInstanceUID != r.SeriesInstanceUID || back.InstanceNumber != r.InstanceNumber ||
		!reflect.DeepEqual(back.ImageType, r.ImageType) || back.ContentDate != r.ContentDate || back.ContentTime != r.ContentTime ||
		strVal(back.Derivation) != strVal(r.Derivation) || back.Contributing == nil {
		t.Errorf("read back %+v, want %+v", back, r)
	}
	if RecordFrom(src, true) != nil {
		t.Error("an instance with no Original Attributes has no archived record")
	}
	ours := []*dicom.Element{
		mk(tag.DerivationDescription, []string{"transcode"}),
		mk(tag.ContributingEquipmentSequence, [][]*dicom.Element{{mk(tag.Manufacturer, []string{"x"})}, {mk(tag.Manufacturer, []string{"y"})}}),
	}
	got := withRestored(ours, &InstanceRecord{Derivation: r.Derivation})
	if len(got) != 1 || strVal(got[0]) != "wsitools/0.52.0 depyramidize kept=0" {
		t.Errorf("restored provenance %v", got)
	}
	recs := Records{{Role: "volume", Size: image.Point{X: 1, Y: 1}}: r, {Role: "label", Size: image.Point{X: 2, Y: 2}}: r}
	if s := recs.restoredShared(SharedUIDs{Series: "new"}).Series; s != "1.2.3" {
		t.Errorf("restored series %q", s)
	}
	if recs.of("volume", image.Point{X: 1, Y: 1}) != r || recs.of("volume", image.Point{X: 9, Y: 9}) != nil || Records(nil).of("volume", image.Point{}) != nil {
		t.Error("Records.of")
	}
}
