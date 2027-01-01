package dicomwriter

import (
	"regexp"
	"slices"
	"unicode"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// carriedTags are the attributes a DICOM → DICOM write copies from the
// source as they are (wsitools#261): the output is the same patient, study,
// slide and specimen, scanned by the same equipment, in a new series. Every
// attribute of groups 0010 (Patient, Patient Study) and 0012 (Clinical
// Trial Subject, Patient Identity Removed) is carried too.
var carriedTags = map[tag.Tag]bool{
	// General Study
	tag.StudyDate: true, tag.StudyTime: true, tag.AccessionNumber: true,
	tag.IssuerOfAccessionNumberSequence: true, tag.ReferringPhysicianName: true,
	tag.StudyDescription: true, tag.ProcedureCodeSequence: true,
	tag.PhysiciansOfRecord: true, tag.NameOfPhysiciansReadingStudy: true,
	tag.StudyInstanceUID: true, tag.StudyID: true,
	// General Series: the source's number and description (a new Series
	// Instance UID)
	tag.SeriesNumber: true, tag.SeriesDescription: true,
	// General and Enhanced General Equipment: the scanner's
	tag.Manufacturer: true, tag.InstitutionName: true, tag.InstitutionAddress: true,
	tag.StationName: true, tag.InstitutionalDepartmentName: true,
	tag.ManufacturerModelName: true, tag.DeviceSerialNumber: true, tag.DeviceUID: true,
	tag.SoftwareVersions: true, tag.DateOfLastCalibration: true, tag.TimeOfLastCalibration: true,
	// When the slide was scanned
	tag.AcquisitionDateTime: true,
	// Specimen (the Container Identifier is the writer's own: the source's,
	// or --container-id)
	tag.IssuerOfTheContainerIdentifierSequence: true, tag.AlternateContainerIdentifierSequence: true,
	tag.ContainerTypeCodeSequence: true, tag.ContainerDescription: true,
	tag.ContainerComponentSequence: true, tag.SpecimenDescriptionSequence: true,
	// Slide Label, on an image that shows the label
	tag.LabelText: true, tag.BarcodeValue: true,
	// The source's own modifying equipment; wsitools is added after it
	tag.ContributingEquipmentSequence: true,
}

// Carried is the attributes of ds, a DICOM source's instance, that a write
// keeps (carriedTags), in tag order. Two of a scanner's known faults are
// repaired rather than copied (both Leica GT450's): an Acquisition DateTime
// whose UTC offset isn't four digits loses the offset, and a specimen item
// without the Type 2 Issuer of the Specimen Identifier or Specimen
// Preparation Sequence gets it empty.
func Carried(ds dicom.Dataset) []*dicom.Element {
	var out []*dicom.Element
	for _, e := range ds.Elements {
		if !(e.Tag.Group == 0x0010 || e.Tag.Group == 0x0012 || carriedTags[e.Tag]) {
			continue
		}
		switch e.Tag {
		case tag.AcquisitionDateTime:
			v, _ := e.Value.GetValue().([]string)
			if len(v) == 1 && !validDT.MatchString(v[0]) {
				m := dtPrefix.FindString(v[0])
				if m == "" {
					continue // unreadable: the writer's own
				}
				if fixed, err := dicom.NewElement(tag.AcquisitionDateTime, []string{m}); err == nil {
					e = fixed
				}
			}
		case tag.SpecimenDescriptionSequence:
			e = withSpecimenType2(e)
		}
		out = append(out, e)
	}
	return out
}

// validDT is a DT value (PS3.5 6.2): YYYY[MM[DD[HH[MM[SS[.F{1,6}]]]]]], then
// an optional &ZZXX UTC offset; dtPrefix is its date and time alone.
var (
	validDT  = regexp.MustCompile(`^\d{4}(\d{2}){0,5}(\.\d{1,6})?([+-]\d{4})?\s*$`)
	dtPrefix = regexp.MustCompile(`^\d{4}(\d{2}){0,5}(\.\d{1,6})?`)
)

// withSpecimenType2 is e, a Specimen Description Sequence, with an empty
// Issuer of the Specimen Identifier Sequence and Specimen Preparation
// Sequence in any item that lacks them (Type 2, PS3.3 Table 10-29).
func withSpecimenType2(e *dicom.Element) *dicom.Element {
	items, ok := e.Value.GetValue().([]*dicom.SequenceItemValue)
	if !ok {
		return e
	}
	changed := false
	fixed := make([][]*dicom.Element, len(items))
	for i, it := range items {
		elems := slices.Clone(it.GetValue().([]*dicom.Element))
		for _, t := range []tag.Tag{tag.IssuerOfTheSpecimenIdentifierSequence, tag.SpecimenPreparationSequence} {
			if slices.ContainsFunc(elems, func(x *dicom.Element) bool { return x.Tag == t }) {
				continue
			}
			if empty, err := dicom.NewElement(t, [][]*dicom.Element{}); err == nil {
				elems = append(elems, empty)
				changed = true
			}
		}
		sortByTag(elems)
		fixed[i] = elems
	}
	if !changed {
		return e
	}
	out, err := dicom.NewElement(tag.SpecimenDescriptionSequence, fixed)
	if err != nil {
		return e
	}
	return out
}

// sortByTag sorts elems into ascending tag order, as DICOM requires.
func sortByTag(elems []*dicom.Element) {
	slices.SortStableFunc(elems, func(a, b *dicom.Element) int {
		if a.Tag.Group != b.Tag.Group {
			return int(a.Tag.Group) - int(b.Tag.Group)
		}
		return int(a.Tag.Element) - int(b.Tag.Element)
	})
}

// withCarried is elems with carried's attributes in place of the writer's
// own, in tag order. The Slide Label's are left out of an image without the
// label. The source's Contributing Equipment items come before the
// writer's, which is kept. SpecificCharacterSet is UTF-8 when a carried
// value isn't ASCII (the parser has decoded it from the source's).
func withCarried(elems, carried []*dicom.Element, hasLabel bool, mk func(tag.Tag, any) *dicom.Element) []*dicom.Element {
	if len(carried) == 0 {
		return elems
	}
	at := map[tag.Tag]int{}
	for i, e := range elems {
		at[e.Tag] = i
	}
	utf8 := false
	for _, c := range carried {
		if !hasLabel && (c.Tag == tag.LabelText || c.Tag == tag.BarcodeValue) {
			continue
		}
		utf8 = utf8 || nonASCIIElement(c)
		i, ok := at[c.Tag]
		switch {
		case ok && c.Tag == tag.ContributingEquipmentSequence:
			items, _ := c.Value.GetValue().([]*dicom.SequenceItemValue)
			ours, _ := elems[i].Value.GetValue().([]*dicom.SequenceItemValue)
			var merged [][]*dicom.Element
			for _, it := range append(slices.Clone(items), ours...) {
				merged = append(merged, it.GetValue().([]*dicom.Element))
			}
			elems[i] = mk(tag.ContributingEquipmentSequence, merged)
		case ok:
			elems[i] = c
		default:
			at[c.Tag] = len(elems)
			elems = append(elems, c)
		}
	}
	if _, ok := at[tag.SpecificCharacterSet]; utf8 && !ok {
		elems = append(elems, mk(tag.SpecificCharacterSet, []string{"ISO_IR 192"}))
	}
	sortByTag(elems)
	return elems
}

// nonASCIIElement reports whether e, or an element of a sequence it holds,
// has a text value that isn't ASCII.
func nonASCIIElement(e *dicom.Element) bool {
	switch v := e.Value.GetValue().(type) {
	case []string:
		for _, s := range v {
			for _, r := range s {
				if r > unicode.MaxASCII {
					return true
				}
			}
		}
	case []*dicom.SequenceItemValue:
		for _, it := range v {
			for _, sub := range it.GetValue().([]*dicom.Element) {
				if nonASCIIElement(sub) {
					return true
				}
			}
		}
	}
	return false
}
