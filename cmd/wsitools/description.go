package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/pflag"

	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

// outDescription is the text of --description for the command running, ""
// for none (wsitools#135). Commands set it with applyDescription; the writers
// read it where they write their descriptions.
var outDescription string

// descriptionTargets are the targets that carry --description, each where
// its readers look for one:
//
//   - svs: a ';' segment after the geometry in L0's and the thumbnail's
//     ImageDescription, where Aperio ImageScope's Extract Image Region puts it
//   - tiff, cog-wsi: description="..." in L0's provenance ImageDescription
//   - ome-tiff: the main Image's <Description> in the OME-XML
//   - dicom: Image Comments (0020,4000) on every instance
var descriptionTargets = map[string]bool{"svs": true, "tiff": true, "cog-wsi": true, "ome-tiff": true, "dicom": true}

// addDescriptionFlag registers --description on f.
func addDescriptionFlag(f *pflag.FlagSet, dst *string) {
	f.StringVar(dst, "description", "",
		"a description of the image, written where its format keeps one: SVS (as Aperio ImageScope does),\n"+
			"TIFF, COG-WSI, OME-TIFF and DICOM (Image Comments). Not for DZI, SZI, IFE or BIF, nor with --anonymous")
}

// applyDescription checks text and sets it as the description for the
// command running; reset clears it. The target is checked later, by
// checkDescriptionTarget, once the command knows it.
func applyDescription(text string) (reset func(), err error) {
	if text == "" {
		return func() {}, nil
	}
	if i := strings.IndexFunc(text, func(r rune) bool { return r == '|' || unicode.IsControl(r) }); i >= 0 {
		return nil, withCode(codeUsage, "", fmt.Errorf("--description can't contain %q: SVS readers split the description on it", text[i:i+1]))
	}
	if dicomAnonymous {
		return nil, withCode(codeUsage, "", errors.New("--description can't be used with --anonymous"))
	}
	outDescription = text
	return func() { outDescription = "" }, nil
}

// asciiDescriptionTargets keep the description in a TIFF ASCII field, which
// is 7-bit: Aperio ImageScope reads its bytes in the Windows code page, so
// UTF-8 shows garbled there ("café" as "cafÃ©"). OME-XML is UTF-8, and DICOM
// declares its character set.
var asciiDescriptionTargets = map[string]bool{"svs": true, "tiff": true, "cog-wsi": true}

// checkDescriptionTarget refuses --description for a target with no place
// for it, and text outside ASCII for a target that keeps it as ASCII.
func checkDescriptionTarget(target string) error {
	if outDescription == "" {
		return nil
	}
	if !descriptionTargets[target] {
		return withCode(codeUsage, "", fmt.Errorf("--description: %s has no place for a description", target))
	}
	if asciiDescriptionTargets[target] {
		if i := strings.IndexFunc(outDescription, func(r rune) bool { return r > unicode.MaxASCII }); i >= 0 {
			r, _ := utf8.DecodeRuneInString(outDescription[i:])
			return withCode(codeUsage, "", fmt.Errorf("--description: %s keeps the description as ASCII, so it can't contain %q "+
				"(Aperio ImageScope would show it garbled); OME-TIFF and DICOM take any text", target, r))
		}
	}
	return nil
}

// describedL0 is L0's ImageDescription desc with the description added, by
// what desc is: an Aperio (SVS) description, an OME-XML document, or a
// wsitools provenance line.
func describedL0(desc string) string {
	switch {
	case outDescription == "":
		return desc
	case strings.HasPrefix(desc, "Aperio"):
		return withAperioSegment(desc, outDescription)
	case strings.Contains(desc, "<OME"):
		return withOMEDescription(desc, outDescription)
	case desc == "":
		return "description=" + strconv.Quote(outDescription)
	}
	return desc + " description=" + strconv.Quote(outDescription)
}

// withAperioSegment adds text to an Aperio ImageDescription as a ';'
// segment right after the geometry on its second line, before any segment
// already there:
//
//	Aperio Image Library v12.4.7
//	49152x40960 [14633,18984 8105x7398] (256x256) JPEG/RGB Q=70;<text>;Aperio Image, Grundium Ocus|MPP = ...
func withAperioSegment(desc, text string) string {
	nl := strings.IndexByte(desc, '\n')
	if nl < 0 {
		return desc + "\r\n;" + text
	}
	line2 := desc[nl+1:]
	end := strings.IndexAny(line2, ";|")
	if end < 0 {
		end = len(line2)
	}
	at := nl + 1 + end
	return desc[:at] + ";" + text + desc[at:]
}

// svsThumbnailDescription is an SVS thumbnail's ImageDescription with the
// description added. ImageScope writes the thumbnail's as "<L0 W>x<L0 H> ->
// <W>x<H> - ;<text>;..."; a thumbnail with none gets that line.
func svsThumbnailDescription(im streamwriter.Image) string {
	if strings.HasPrefix(im.Desc, "Aperio") {
		return withAperioSegment(im.Desc, outDescription)
	}
	return fmt.Sprintf("%s%s%dx%d -> %dx%d - ;%s", wsitoolsAperioBanner(), aperioBannerEnd, im.L0W, im.L0H, im.W, im.H, outDescription)
}

// describeImage is the streamwriter Describe hook: it adds the description
// to L0's ImageDescription and, in an SVS, the thumbnail's.
func describeImage(im streamwriter.Image) string {
	switch {
	case outDescription == "":
		return im.Desc
	case im.L0:
		return describedL0(im.Desc)
	case im.Type == tiff.WSIImageTypeThumbnail && strings.HasPrefix(im.L0Desc, "Aperio"):
		return svsThumbnailDescription(im)
	}
	return im.Desc
}

// createStream is streamwriter.Create with the description hook set.
func createStream(path string, opts streamwriter.Options) (*streamwriter.Writer, error) {
	if outDescription != "" {
		opts.Describe = describeImage
	}
	return streamwriter.Create(path, opts)
}

// withOMEDescription sets text as the <Description> of the first Image in
// an OME-XML document, replacing one there. The OME schema puts Description
// after AcquisitionDate and ExperimenterRef in an Image.
func withOMEDescription(xml, text string) string {
	i := strings.Index(xml, "<Image ")
	if i < 0 {
		return xml
	}
	gt := strings.IndexByte(xml[i:], '>')
	if gt < 0 {
		return xml
	}
	at := i + gt + 1
	skip := func(open, close string) bool {
		rest := strings.TrimLeft(xml[at:], " \t\r\n")
		if !strings.HasPrefix(rest, open) {
			return false
		}
		start := len(xml) - len(rest)
		end := -1
		if j := strings.Index(xml[start:], close); j >= 0 {
			end = start + j + len(close)
		}
		if j := strings.Index(xml[start:], "/>"); j >= 0 && (end < 0 || start+j+2 < end) && !strings.Contains(xml[start:start+j], ">") {
			end = start + j + 2
		}
		if end < 0 {
			return false
		}
		at = end
		return true
	}
	skip("<AcquisitionDate", "</AcquisitionDate>")
	skip("<ExperimenterRef", "</ExperimenterRef>")
	elem := "<Description>" + xmlEscape(text) + "</Description>"
	before := at
	if skip("<Description", "</Description>") {
		return xml[:before] + elem + xml[at:]
	}
	return xml[:at] + elem + xml[at:]
}

// createCOG is cogwsiwriter.Create with the description added to L0's.
func createCOG(path string, opts cogwsiwriter.Options) (*cogwsiwriter.Writer, error) {
	if outDescription != "" {
		opts.Metadata.SourceImageDesc = describedL0(opts.Metadata.SourceImageDesc)
	}
	return cogwsiwriter.Create(path, opts)
}
