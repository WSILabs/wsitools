package main

import (
	"fmt"
	"strings"
	"time"
)

// OMEIdentity carries the source scanner-identity metadata emitted into the
// OME-XML: <Instrument><Microscope Manufacturer/Model/SerialNumber> and the
// primary <Image AcquisitionDate>. Zero-valued fields are omitted.
type OMEIdentity struct {
	Make, Model, SerialNumber string
	Acquired                  time.Time
}

// OMEAssoc describes one associated image (label/macro/thumbnail) to enumerate
// in the OME-XML. Name MUST be one of "label"/"macro"/"thumbnail" (the reader
// classifies any other Name as a main pyramid). W/H are pixel dimensions.
type OMEAssoc struct {
	Name string
	W, H uint32
}

// OMEPyramid is one pyramid <Image> of a multi-plane OME-TIFF (convert
// --to ome-tiff --z all / --pyramid all). SizeZ > 1 makes it a Z-stack: one
// top-level IFD per focal plane, from the glass toward the coverslip (the
// order wsireader and Bio-Formats take Z in), PhysicalSizeZ µm apart; 0
// leaves PhysicalSizeZ out, for a source that doesn't give the spacing.
type OMEPyramid struct {
	Name          string
	W, H          uint32
	SizeZ         int
	PhysicalSizeZ float64
}

// omePreamble is the OME-TIFF spec's recommended ImageDescription comment.
const omePreamble = `<!-- Warning: this comment is an OME-XML metadata block, which contains crucial dimensional parameters and other important metadata. Please edit cautiously (if at all), and back up the original data before doing so. -->`

// SyntheticOMEDescription builds a minimal OME-XML ImageDescription
// for OME-TIFF output written by wsitools from a non-OME source.
// wsireader's OME reader (a port of tifffile's is_ome predicate)
// detects OME files by the literal suffix "OME>" on the L0
// ImageDescription. After the match, the parser requires at least
// one <Image> with a <Pixels> element carrying Size{X,Y,Z,C,T} and
// at least one <Channel>; an Image whose Name is "label"/"macro"/
// "thumbnail" is treated as associated, so the main pyramid image
// must have a different Name.
//
// Output is a single-image RGB document: SizeC=3, SizeZ=1, SizeT=1,
// Type=uint8. mppX/mppY (micrometres per pixel) are written when
// non-zero so reader Magnification math succeeds. The Creator
// attribute records wsitools provenance. assoc lists additional
// associated images to enumerate as <Image> elements (IFD positions
// 1, 2, … matching the order writeAssociatedImages writes them).
func SyntheticOMEDescription(l0W, l0H uint32, mppX, mppY float64, name, srcSoftware string, assoc []OMEAssoc) string {
	return syntheticOMEDescriptionMag(l0W, l0H, mppX, mppY, 0, name, srcSoftware, OMEIdentity{}, assoc)
}

// SyntheticOMEDescriptionWithMag is like SyntheticOMEDescription but also emits
// an <Instrument> block (with <Objective NominalMagnification> when mag > 0 and
// <Microscope Manufacturer/Model/SerialNumber> from id), links the primary
// <Image> to it via <InstrumentRef>/<ObjectiveSettings>, and emits the primary
// <Image AcquisitionDate>. This lets wsireader's OME reader populate
// Magnification + AcquisitionDateTime on re-open (make/model/serial are emitted
// per the OME schema for Bio-Formats/QuPath; opentile's reader doesn't surface
// those yet — see wsitools#27).
func SyntheticOMEDescriptionWithMag(l0W, l0H uint32, mppX, mppY, mag float64, name, srcSoftware string, id OMEIdentity, assoc []OMEAssoc) string {
	return syntheticOMEDescriptionMag(l0W, l0H, mppX, mppY, mag, name, srcSoftware, id, assoc)
}

func syntheticOMEDescriptionMag(l0W, l0H uint32, mppX, mppY, mag float64, name, srcSoftware string, id OMEIdentity, assoc []OMEAssoc) string {
	return SyntheticOMEPyramidsDescription([]OMEPyramid{{Name: name, W: l0W, H: l0H}}, mppX, mppY, mag, srcSoftware, id, assoc)
}

// SyntheticOMEPyramidsDescription is SyntheticOMEDescriptionWithMag for
// several pyramid Images, each of one or several focal planes: the
// pyramids' planes are the first top-level IFDs, in order, and the
// associated images follow. Every <TiffData> names its IFD, so a later
// Image never falls back to IFD 0.
func SyntheticOMEPyramidsDescription(pyrs []OMEPyramid, mppX, mppY, mag float64, srcSoftware string, id OMEIdentity, assoc []OMEAssoc) string {
	hasInstrument := mag > 0 || id.Make != "" || id.Model != "" || id.SerialNumber != ""
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(omePreamble + "\n")
	b.WriteString(`<OME xmlns="http://www.openmicroscopy.org/Schemas/OME/2016-06"`)
	b.WriteString(` Creator="wsitools/` + Version)
	if srcSoftware != "" {
		b.WriteString(` (from ` + xmlEscape(srcSoftware) + `)`)
	}
	b.WriteString(`">` + "\n")
	// <Instrument> carries the scanner identity (<Microscope>) and the objective
	// (<Objective NominalMagnification>) so wsireader can populate Magnification
	// and OME-aware tools can read the manufacturer/model/serial.
	if hasInstrument {
		b.WriteString(`  <Instrument ID="Instrument:0">` + "\n")
		if id.Make != "" || id.Model != "" || id.SerialNumber != "" {
			b.WriteString(`    <Microscope`)
			if id.Make != "" {
				fmt.Fprintf(&b, ` Manufacturer="%s"`, xmlEscape(id.Make))
			}
			if id.Model != "" {
				fmt.Fprintf(&b, ` Model="%s"`, xmlEscape(id.Model))
			}
			if id.SerialNumber != "" {
				fmt.Fprintf(&b, ` SerialNumber="%s"`, xmlEscape(id.SerialNumber))
			}
			b.WriteString(`/>` + "\n")
		}
		if mag > 0 {
			fmt.Fprintf(&b, `    <Objective ID="Objective:0" NominalMagnification="%g"/>`+"\n", mag)
		}
		b.WriteString(`  </Instrument>` + "\n")
	}
	img, ifd := 0, 0
	for _, p := range pyrs {
		name := p.Name
		if name == "" {
			name = "Image"
		}
		writeOMEImage(&b, img, ifd, name, p.W, p.H, p.SizeZ, p.PhysicalSizeZ, mppX, mppY, mag > 0, hasInstrument, id.Acquired)
		img++
		ifd += max(p.SizeZ, 1)
	}
	for _, a := range assoc {
		writeOMEImage(&b, img, ifd, a.Name, a.W, a.H, 1, 0, 0, 0, false, false, time.Time{})
		img++
		ifd++
	}
	b.WriteString(`</OME>`)
	return b.String()
}

// writeOMEImage writes <Image> number img, whose <Pixels> start at top-level
// IFD ifd: one plane, or sizeZ focal planes in consecutive IFDs, physZ µm
// apart. mppX/mppY are emitted as PhysicalSize only when non-zero. Child
// element order follows the OME schema: AcquisitionDate, InstrumentRef,
// ObjectiveSettings, Pixels. hasObjective/hasInstrument gate the respective
// links; acquired is emitted as <AcquisitionDate> when non-zero (pyramid
// images only).
func writeOMEImage(b *strings.Builder, img, ifd int, name string, w, h uint32, sizeZ int, physZ, mppX, mppY float64, hasObjective, hasInstrument bool, acquired time.Time) {
	fmt.Fprintf(b, `  <Image ID="Image:%d" Name="%s">`+"\n", img, xmlEscape(name))
	if !acquired.IsZero() {
		fmt.Fprintf(b, `    <AcquisitionDate>%s</AcquisitionDate>`+"\n", acquired.UTC().Format("2006-01-02T15:04:05"))
	}
	if hasInstrument {
		b.WriteString(`    <InstrumentRef ID="Instrument:0"/>` + "\n")
	}
	if hasObjective {
		b.WriteString(`    <ObjectiveSettings ID="Objective:0"/>` + "\n")
	}
	sizeZ = max(sizeZ, 1)
	fmt.Fprintf(b, `    <Pixels ID="Pixels:%d:0" DimensionOrder="XYCZT" Type="uint8"`, img)
	fmt.Fprintf(b, ` SizeX="%d" SizeY="%d" SizeZ="%d" SizeC="3" SizeT="1"`, w, h, sizeZ)
	if mppX != 0 {
		fmt.Fprintf(b, ` PhysicalSizeX="%g" PhysicalSizeXUnit="µm"`, mppX)
	}
	if mppY != 0 {
		fmt.Fprintf(b, ` PhysicalSizeY="%g" PhysicalSizeYUnit="µm"`, mppY)
	}
	if sizeZ > 1 && physZ > 0 {
		fmt.Fprintf(b, ` PhysicalSizeZ="%g" PhysicalSizeZUnit="µm"`, physZ)
	}
	b.WriteString(`>` + "\n")
	// One RGB channel of 3 interleaved samples, as Bio-Formats writes RGB.
	// Three 1-sample <Channel>s describe three separate planes, which is not
	// how the pixels are stored: tifffile refuses such an Image as OME
	// ("discontiguous storage"), and with several focal planes a reader
	// counting <Channel>s would expect three planes per focal plane.
	fmt.Fprintf(b, `      <Channel ID="Channel:%d:0" SamplesPerPixel="3"/>`+"\n", img)
	fmt.Fprintf(b, `      <TiffData FirstC="0" FirstZ="0" FirstT="0" IFD="%d" PlaneCount="%d"/>`+"\n", ifd, sizeZ)
	b.WriteString(`    </Pixels>` + "\n")
	b.WriteString(`  </Image>` + "\n")
}

func xmlEscape(s string) string {
	r := strings.NewReplacer(
		`&`, `&amp;`,
		`<`, `&lt;`,
		`>`, `&gt;`,
		`"`, `&quot;`,
		`'`, `&apos;`,
	)
	return r.Replace(s)
}
