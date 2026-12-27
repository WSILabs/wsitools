package dicomwriter

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/wsilabs/wsitools/internal/source"
)

// Identity is the slide identification written into every instance of a
// converted slide (wsitools#47).
//
// DICOM distinguishes the slide's identifier from its barcode:
//   - Container Identifier (0040,0512) is the identifier of the container being
//     imaged, i.e. the slide: in a lab, typically case-specimen-block-slide. It is
//     what viewers display to tell slides apart. Type 1.
//   - Barcode Value (2200,0005) holds what the label's barcode encodes, which is
//     often an internal number with no meaning to a reader. It lives in the Slide
//     Label module, present only on instances that contain the label.
type Identity struct {
	// ContainerID is Container Identifier (0040,0512), also written as the
	// Specimen Identifier (0040,0551) of the slide's one specimen. LO, ≤64 chars.
	ContainerID string
	// SeriesDescription (0008,103E), a display fallback for viewers. LO; omitted
	// when empty.
	SeriesDescription string
	// AccessionNumber (0008,0050), the case number. SH, ≤16 chars; only carried
	// from a DICOM source, never derived from a file name.
	AccessionNumber string
	// Barcode is Barcode Value (2200,0005), written on LABEL / OVERVIEW instances.
	Barcode string
	// PatientID (0010,0020). Type 2.
	PatientID string
	// ImageComments (0020,4000), user-supplied comments on the image
	// (wsitools --description). LT; omitted when empty.
	ImageComments string
}

const (
	// placeholderID is the Type-1 fallback when nothing identifies the slide
	// (a caller passing a zero Identity, e.g. tests and single-level writes of a
	// non-DICOM source). Also the long-standing anonymous Patient ID.
	placeholderID = "WSITOOLS"
	// AnonymousID replaces every identifying value under --anonymous.
	AnonymousID = "ANONYMOUS"

	maxLO = 64 // LO: Long String
	maxSH = 16 // SH: Short String
)

// ResolveIdentity picks the slide identity for a conversion of the file at
// inputPath. The Container Identifier is, in order: override (--container-id);
// the source's own Container Identifier (a DICOM source); the input's base name
// without extension (CMU-1.svs → "CMU-1"). Scanner barcodes are never used as the
// Container Identifier: they go to Barcode Value only.
//
// anonymous writes AnonymousID for the container/specimen and patient
// identifiers and drops the series description, accession number and barcode.
// An explicit override still wins: it is the caller's own choice of identifier.
// wsitools does not promise de-identification; --anonymous only suppresses the
// identifiers this function controls.
func ResolveIdentity(md source.Metadata, inputPath, override string, anonymous bool) Identity {
	if anonymous {
		id := Identity{ContainerID: AnonymousID, PatientID: AnonymousID}
		if override != "" {
			id.ContainerID = sanitizeLO(override)
		}
		return id
	}
	props := md.Properties
	stem := sanitizeLO(fileStem(inputPath))
	id := Identity{
		ContainerID:       firstNonEmpty(sanitizeLO(override), sanitizeLO(props["dicom.ContainerIdentifier"]), stem),
		SeriesDescription: firstNonEmpty(sanitizeLO(props["dicom.SeriesDescription"]), stem),
		Barcode:           sourceBarcode(props),
		PatientID:         placeholderID,
	}
	if acc := sanitizeLO(props["dicom.AccessionNumber"]); utf8.RuneCountInString(acc) <= maxSH {
		id.AccessionNumber = acc
	}
	return id
}

// withDefaults fills a zero (or partial) Identity so every Type-1 value is
// present: a DICOM source's own Container Identifier when the caller passed none
// (keeps an in-place associated-image edit in its series' identity), else the
// placeholder.
func (id Identity) withDefaults(md source.Metadata) Identity {
	if id.ContainerID == "" {
		id.ContainerID = firstNonEmpty(sanitizeLO(md.Properties["dicom.ContainerIdentifier"]), placeholderID)
		if id.SeriesDescription == "" {
			id.SeriesDescription = sanitizeLO(md.Properties["dicom.SeriesDescription"])
		}
		if id.AccessionNumber == "" {
			if acc := sanitizeLO(md.Properties["dicom.AccessionNumber"]); utf8.RuneCountInString(acc) <= maxSH {
				id.AccessionNumber = acc
			}
		}
	}
	if id.PatientID == "" {
		id.PatientID = placeholderID
	}
	return id
}

// nonASCII reports whether any identity value needs a non-default character
// repertoire (the writer then declares ISO_IR 192, UTF-8).
func (id Identity) nonASCII() bool {
	for _, s := range []string{id.ContainerID, id.SeriesDescription, id.AccessionNumber, id.Barcode, id.PatientID, id.ImageComments} {
		for _, r := range s {
			if r > unicode.MaxASCII {
				return true
			}
		}
	}
	return false
}

// sourceBarcode returns the scanner-recorded barcode, if the reader exposes one:
// Leica SCN's <barcode>, or Philips' PIM_DP_UFS_BARCODE (stored base64-encoded;
// decoded when it decodes to printable text, else kept as stored).
func sourceBarcode(props map[string]string) string {
	if b := strings.TrimSpace(props["leica.barcode"]); b != "" {
		return b
	}
	raw := strings.TrimSpace(props["philips.PIM_DP_UFS_BARCODE"])
	if raw == "" {
		return ""
	}
	if dec, err := base64.StdEncoding.DecodeString(raw); err == nil && len(dec) > 0 && utf8.Valid(dec) && printable(string(dec)) {
		return string(dec)
	}
	return raw
}

func printable(s string) bool {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// fileStem is the input's base name without its extension: "CMU-1.svs" →
// "CMU-1", "slide.ome.tiff" → "slide", a DICOM directory → its name.
func fileStem(p string) string {
	p = strings.TrimRight(p, `/\`)
	if p == "" {
		return ""
	}
	base := filepath.Base(p)
	lower := strings.ToLower(base)
	for _, ext := range []string{".ome.tiff", ".ome.tif"} {
		if strings.HasSuffix(lower, ext) && len(base) > len(ext) {
			return base[:len(base)-len(ext)]
		}
	}
	if ext := filepath.Ext(base); ext != "" && len(base) > len(ext) {
		return base[:len(base)-len(ext)]
	}
	return base
}

// sanitizeLO makes s a valid LO value: no backslash (DICOM's value delimiter) or
// control characters, surrounding spaces trimmed, at most 64 characters.
func sanitizeLO(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\\':
			return '_'
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxLO {
		s = strings.TrimSpace(string([]rune(s)[:maxLO]))
	}
	return s
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
