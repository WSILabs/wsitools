package dicomwriter

import (
	"testing"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

func el(t *testing.T, tg tag.Tag, v any) *dicom.Element {
	t.Helper()
	e, err := dicom.NewElement(tg, v)
	if err != nil {
		t.Fatalf("%v: %v", tg, err)
	}
	return e
}

func strVal(e *dicom.Element) string {
	v, _ := e.Value.GetValue().([]string)
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// TestCarried: the patient, study, specimen and equipment attributes are
// kept, others aren't; an Acquisition DateTime with a broken offset loses
// it, and a specimen item gets its missing Type 2 sequences (wsitools#261).
func TestCarried(t *testing.T) {
	ds := dicom.Dataset{Elements: []*dicom.Element{
		el(t, tag.AcquisitionDateTime, []string{"20221007073017+429496728900"}),
		el(t, tag.PatientName, []string{"Doe^Jane"}),
		el(t, tag.PatientID, []string{"P1"}),
		el(t, tag.Rows, []int{256}),
		el(t, tag.DeviceSerialNumber, []string{"SS1"}),
		el(t, tag.StudyInstanceUID, []string{"1.2.3"}),
		el(t, tag.SeriesInstanceUID, []string{"1.2.3.4"}),
		el(t, tag.SpecimenDescriptionSequence, [][]*dicom.Element{{
			el(t, tag.SpecimenIdentifier, []string{"S1"}),
			el(t, tag.SpecimenUID, []string{"1.2.5"}),
		}}),
	}}
	got := map[tag.Tag]*dicom.Element{}
	for _, e := range Carried(ds) {
		got[e.Tag] = e
	}
	for _, tg := range []tag.Tag{tag.PatientName, tag.PatientID, tag.DeviceSerialNumber, tag.StudyInstanceUID} {
		if got[tg] == nil {
			t.Errorf("%v not carried", tg)
		}
	}
	for _, tg := range []tag.Tag{tag.Rows, tag.SeriesInstanceUID} {
		if got[tg] != nil {
			t.Errorf("%v carried", tg)
		}
	}
	if v := strVal(got[tag.AcquisitionDateTime]); v != "20221007073017" {
		t.Errorf("Acquisition DateTime %q", v)
	}
	item := got[tag.SpecimenDescriptionSequence].Value.GetValue().([]*dicom.SequenceItemValue)[0].GetValue().([]*dicom.Element)
	var tags []tag.Tag
	for _, e := range item {
		tags = append(tags, e.Tag)
	}
	want := []tag.Tag{tag.SpecimenIdentifier, tag.SpecimenUID, tag.IssuerOfTheSpecimenIdentifierSequence, tag.SpecimenPreparationSequence}
	if len(tags) != len(want) {
		t.Fatalf("specimen item %v, want %v", tags, want)
	}
	for i := range want {
		if tags[i] != want[i] {
			t.Errorf("specimen item %v, want %v", tags, want)
		}
	}
	if !validDT.MatchString("20221007073017.123+0100") || !validDT.MatchString("2022") || validDT.MatchString("20221007073017+42949") {
		t.Error("validDT")
	}
}

// TestWithCarried: carried attributes replace the writer's or are added in
// tag order; the Slide Label's stay off an image without the label; the
// source's Contributing Equipment items come before the writer's; a
// non-ASCII value declares UTF-8.
func TestWithCarried(t *testing.T) {
	mk := func(tg tag.Tag, v any) *dicom.Element { return el(t, tg, v) }
	ours := func() []*dicom.Element {
		return []*dicom.Element{
			mk(tag.StudyDate, []string{"20270101"}),
			mk(tag.PatientID, []string{"WSITOOLS"}),
			mk(tag.ContributingEquipmentSequence, [][]*dicom.Element{{mk(tag.Manufacturer, []string{"wsitools"})}}),
		}
	}
	carried := []*dicom.Element{
		mk(tag.StudyDate, []string{"20220918"}),
		mk(tag.PatientName, []string{"Müller^Anna"}),
		mk(tag.PatientID, []string{"P1"}),
		mk(tag.ContributingEquipmentSequence, [][]*dicom.Element{{mk(tag.Manufacturer, []string{"earlier"})}}),
		mk(tag.BarcodeValue, []string{"B1"}),
	}
	got := withCarried(ours(), carried, false, mk)
	var tags []tag.Tag
	vals := map[tag.Tag]*dicom.Element{}
	for _, e := range got {
		tags = append(tags, e.Tag)
		vals[e.Tag] = e
	}
	want := []tag.Tag{tag.SpecificCharacterSet, tag.StudyDate, tag.PatientName, tag.PatientID, tag.ContributingEquipmentSequence}
	if len(tags) != len(want) {
		t.Fatalf("tags %v, want %v", tags, want)
	}
	for i := range want {
		if tags[i] != want[i] {
			t.Fatalf("tags %v, want %v", tags, want)
		}
	}
	if strVal(vals[tag.StudyDate]) != "20220918" || strVal(vals[tag.PatientID]) != "P1" || strVal(vals[tag.SpecificCharacterSet]) != "ISO_IR 192" {
		t.Errorf("values: %v %v %v", vals[tag.StudyDate], vals[tag.PatientID], vals[tag.SpecificCharacterSet])
	}
	items := vals[tag.ContributingEquipmentSequence].Value.GetValue().([]*dicom.SequenceItemValue)
	if len(items) != 2 || strVal(items[0].GetValue().([]*dicom.Element)[0]) != "earlier" || strVal(items[1].GetValue().([]*dicom.Element)[0]) != "wsitools" {
		t.Errorf("contributing equipment %d items", len(items))
	}
	withLabel := withCarried(ours(), carried, true, mk)
	if withLabel[len(withLabel)-1].Tag != tag.BarcodeValue {
		t.Error("a label image keeps the Barcode Value")
	}
	if got := withCarried(ours(), nil, false, mk); len(got) != 3 {
		t.Error("nothing carried: unchanged")
	}
}
