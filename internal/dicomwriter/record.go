package dicomwriter

import (
	"image"
	"strconv"
	"time"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// InstanceRecord is an instance's identity and provenance as they were
// before a reversible JPEG XL archive rewrote it (wsitools#260). The
// archive keeps it in the Original Attributes Sequence (0400,0561), and
// the restore writes it back, so the restored series is the pre-archive one
// again.
type InstanceRecord struct {
	SOPInstanceUID, SeriesInstanceUID, PyramidUID string
	InstanceNumber                                int
	ImageType                                     []string
	ContentDate, ContentTime                      string
	// Derivation and Contributing are the Derivation Description and
	// Contributing Equipment Sequence as they were; nil when absent.
	Derivation, Contributing *dicom.Element
}

// RecordKey names an instance for an InstanceRecord: its role ("volume",
// "label", "overview", "thumbnail") and Total Pixel Matrix size.
type RecordKey struct {
	Role string
	Size image.Point
}

// Records are InstanceRecords by instance.
type Records map[RecordKey]*InstanceRecord

// of is r's record of role and size; nil for none (or a nil r).
func (r Records) of(role string, size image.Point) *InstanceRecord {
	if r == nil {
		return nil
	}
	return r[RecordKey{Role: role, Size: size}]
}

// recordModifyingSystem is the Modifying System (0400,0563) of the
// Original Attributes items wsitools writes.
const recordModifyingSystem = "wsitools"

// RecordFrom is the InstanceRecord ds holds: its own values (archiving),
// or, with original, those in its last Original Attributes item that
// wsitools wrote (restoring; nil when it has none).
func RecordFrom(ds dicom.Dataset, original bool) *InstanceRecord {
	if original {
		el, err := ds.FindElementByTag(tag.OriginalAttributesSequence)
		if err != nil {
			return nil
		}
		items, _ := el.Value.GetValue().([]*dicom.SequenceItemValue)
		for i := len(items) - 1; i >= 0; i-- {
			item := dicom.Dataset{Elements: items[i].GetValue().([]*dicom.Element)}
			if firstString(item, tag.ModifyingSystem) != recordModifyingSystem {
				continue
			}
			mod, err := item.FindElementByTag(tag.ModifiedAttributesSequence)
			if err != nil {
				return nil
			}
			m, _ := mod.Value.GetValue().([]*dicom.SequenceItemValue)
			if len(m) != 1 {
				return nil
			}
			return RecordFrom(dicom.Dataset{Elements: m[0].GetValue().([]*dicom.Element)}, false)
		}
		return nil
	}
	r := &InstanceRecord{
		SOPInstanceUID:    firstString(ds, tag.SOPInstanceUID),
		SeriesInstanceUID: firstString(ds, tag.SeriesInstanceUID),
		PyramidUID:        firstString(ds, tag.PyramidUID),
		ContentDate:       firstString(ds, tag.ContentDate),
		ContentTime:       firstString(ds, tag.ContentTime),
	}
	if el, err := ds.FindElementByTag(tag.ImageType); err == nil {
		r.ImageType, _ = el.Value.GetValue().([]string)
	}
	if n, err := strconv.Atoi(firstString(ds, tag.InstanceNumber)); err == nil {
		r.InstanceNumber = n
	}
	if el, err := ds.FindElementByTag(tag.DerivationDescription); err == nil {
		r.Derivation = el
	}
	if el, err := ds.FindElementByTag(tag.ContributingEquipmentSequence); err == nil {
		r.Contributing = el
	}
	if r.SOPInstanceUID == "" || r.SeriesInstanceUID == "" {
		return nil
	}
	return r
}

func firstString(ds dicom.Dataset, t tag.Tag) string {
	el, err := ds.FindElementByTag(t)
	if err != nil {
		return ""
	}
	v, _ := el.Value.GetValue().([]string)
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// originalAttributes is the Original Attributes Sequence recording r (PS3.3
// C.12.1.1.9): one item, its Modified Attributes Sequence holding r's
// values, by wsitools, at now.
func originalAttributes(r *InstanceRecord, now time.Time, mk func(tag.Tag, any) *dicom.Element) *dicom.Element {
	mod := []*dicom.Element{mk(tag.ImageType, r.ImageType)}
	if r.ContentDate != "" {
		mod = append(mod, mk(tag.ContentDate, []string{r.ContentDate}))
	}
	if r.ContentTime != "" {
		mod = append(mod, mk(tag.ContentTime, []string{r.ContentTime}))
	}
	mod = append(mod, mk(tag.SOPInstanceUID, []string{r.SOPInstanceUID}))
	if r.Derivation != nil {
		mod = append(mod, r.Derivation)
	}
	if r.Contributing != nil {
		mod = append(mod, r.Contributing)
	}
	mod = append(mod,
		mk(tag.SeriesInstanceUID, []string{r.SeriesInstanceUID}),
		mk(tag.InstanceNumber, []string{strconv.Itoa(r.InstanceNumber)}))
	if r.PyramidUID != "" {
		mod = append(mod, mk(tag.PyramidUID, []string{r.PyramidUID}))
	}
	sortByTag(mod)
	return mk(tag.OriginalAttributesSequence, [][]*dicom.Element{{
		mk(tag.ModifiedAttributesSequence, [][]*dicom.Element{mod}),
		mk(tag.AttributeModificationDateTime, []string{now.Format("20060102150405")}),
		mk(tag.ModifyingSystem, []string{recordModifyingSystem}),
		mk(tag.SourceOfPreviousValues, []string{}),
		mk(tag.ReasonForTheAttributeModification, []string{"COERCE"}),
	}})
}

// withRestored is elems with r's Derivation Description and Contributing
// Equipment in place of the writer's (left out when r has none).
func withRestored(elems []*dicom.Element, r *InstanceRecord) []*dicom.Element {
	out := elems[:0]
	for _, e := range elems {
		if e.Tag != tag.DerivationDescription && e.Tag != tag.ContributingEquipmentSequence {
			out = append(out, e)
		}
	}
	for _, e := range []*dicom.Element{r.Derivation, r.Contributing} {
		if e != nil {
			out = append(out, e)
		}
	}
	return out
}

// series is the Series Instance UID every record in r names; "" when r is
// empty or they differ.
func (r Records) series() string {
	s := ""
	for _, rec := range r {
		switch {
		case s == "":
			s = rec.SeriesInstanceUID
		case rec.SeriesInstanceUID != s:
			return ""
		}
	}
	return s
}

// restoredShared is shared with the Series Instance UID the restore gives
// back, so an instance with no record of its own joins the restored series.
func (r Records) restoredShared(shared SharedUIDs) SharedUIDs {
	if s := r.series(); s != "" {
		shared.Series = s
	}
	return shared
}
