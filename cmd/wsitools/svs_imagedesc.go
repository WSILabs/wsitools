package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// AperioDescription represents a parsed Aperio SVS ImageDescription tag (270).
// Format reference: wsireader's formats/svs/metadata.go (the canonical reader).
//
// Wire format:
//
//	<SoftwareLine>\r\n<W>x<H> [...] <details>|key1 = value1|key2 = value2|...
//
// Parsing strategy: line 1 = software banner; everything after \n joined by
// pipes. The first pipe-separated chunk is the geometry+codec banner; subsequent
// chunks are key=value pairs.
//
// These helpers live caller-side (cmd/wsitools) because the Aperio-specific
// ImageDescription text format is a property of the SVS container, not of TIFF
// byte emission. They were previously co-located with the now-deleted
// internal/wsiwriter package.
type AperioDescription struct {
	SoftwareLine  string            // e.g. "Aperio Image Library v12.0.15"
	GeometryLine  string            // e.g. "46000x32914 [0,100 46000x32814] (240x240) JPEG/RGB Q=70"
	AppMag        float64           // mutated on downsample
	MPP           float64           // mutated on downsample
	Properties    map[string]string // all key=value pairs verbatim
	PropertyOrder []string          // preserve original order for round-tripping
}

func ParseImageDescription(desc string) (*AperioDescription, error) {
	if !strings.HasPrefix(desc, "Aperio") {
		return nil, fmt.Errorf("svs: not an Aperio ImageDescription")
	}
	desc = strings.ReplaceAll(desc, "\r\n", "\n")
	lines := strings.SplitN(desc, "\n", 2)
	if len(lines) < 2 {
		return nil, fmt.Errorf("svs: malformed Aperio ImageDescription (no second line)")
	}
	d := &AperioDescription{
		SoftwareLine: lines[0],
		Properties:   map[string]string{},
	}
	chunks := strings.Split(lines[1], "|")
	d.GeometryLine = chunks[0]
	for _, c := range chunks[1:] {
		eq := strings.Index(c, "=")
		if eq < 0 {
			continue
		}
		k := strings.TrimSpace(c[:eq])
		v := strings.TrimSpace(c[eq+1:])
		if _, dup := d.Properties[k]; !dup {
			d.PropertyOrder = append(d.PropertyOrder, k)
		}
		d.Properties[k] = v
	}
	if v, ok := d.Properties["AppMag"]; ok {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("svs: AppMag parse: %w", err)
		}
		d.AppMag = f
	}
	if v, ok := d.Properties["MPP"]; ok {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("svs: MPP parse: %w", err)
		}
		d.MPP = f
	}
	return d, nil
}

// MutateForDownsample updates AppMag, MPP, and the geometry line for a
// power-of-2 downsample factor. newW and newH are the L0 dimensions of the
// downsampled output (source dimensions / factor).
func (d *AperioDescription) MutateForDownsample(factor int, newW, newH uint32) {
	d.AppMag = d.AppMag / float64(factor)
	d.MPP = d.MPP * float64(factor)
	d.Properties["AppMag"] = formatAperioFloat(d.AppMag)
	d.Properties["MPP"] = formatAperioFloat(d.MPP)
	parts := strings.SplitN(d.GeometryLine, " ", 2)
	if strings.Contains(parts[0], "x") {
		newGeo := fmt.Sprintf("%dx%d", newW, newH)
		if len(parts) == 2 {
			d.GeometryLine = newGeo + " " + parts[1]
		} else {
			d.GeometryLine = newGeo
		}
	}
	if _, ok := d.Properties["OriginalWidth"]; ok {
		d.Properties["OriginalWidth"] = fmt.Sprintf("%d", newW)
	}
	if _, ok := d.Properties["OriginalHeight"]; ok {
		d.Properties["OriginalHeight"] = fmt.Sprintf("%d", newH)
	}
}

// Encode reconstructs the Aperio ImageDescription string in wire format.
func (d *AperioDescription) Encode() string {
	var b strings.Builder
	b.WriteString(d.SoftwareLine)
	b.WriteString("\r\n")
	b.WriteString(d.GeometryLine)
	for _, k := range d.PropertyOrder {
		b.WriteString("|")
		b.WriteString(k)
		b.WriteString(" = ")
		b.WriteString(d.Properties[k])
	}
	return b.String()
}

func formatAperioFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// aperioResTokenRE matches an Aperio "AppMag = <n>" or "MPP = <n>" resolution
// token. The key is anchored to a left boundary (start, '|', ';', or space) so
// it never matches inside another key. The numeric value is captured for scaling.
var aperioResTokenRE = regexp.MustCompile(`(^|[|;\s])(AppMag|MPP)(\s*=\s*)([0-9.]+)`)

// scaleAperioResolutionTokens scales every AppMag (÷factor) and MPP (×factor)
// value in an Aperio description so a downsampled crop reports the correct
// magnification/resolution. Pixel-dimension tokens (geometry "WxH",
// OriginalWidth/Height) are left untouched. factor <= 1 is the identity.
func scaleAperioResolutionTokens(desc string, factor int) string {
	if factor <= 1 {
		return desc
	}
	f := float64(factor)
	return aperioResTokenRE.ReplaceAllStringFunc(desc, func(m string) string {
		sub := aperioResTokenRE.FindStringSubmatch(m)
		v, err := strconv.ParseFloat(sub[4], 64)
		if err != nil {
			return m
		}
		switch sub[2] {
		case "AppMag":
			v = v / f
		case "MPP":
			v = v * f
		}
		return sub[1] + sub[2] + sub[3] + formatAperioFloat(v)
	})
}

// Quality extracts the JPEG quality (the "Q=<n>" token) from the geometry line,
// e.g. "... JPEG/RGB Q=30". Returns ok=false if absent or unparseable.
func (d *AperioDescription) Quality() (int, bool) {
	i := strings.Index(d.GeometryLine, "Q=")
	if i < 0 {
		return 0, false
	}
	rest := d.GeometryLine[i+2:]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	q, err := strconv.Atoi(rest[:end])
	if err != nil {
		return 0, false
	}
	return q, true
}

// aperioCodecDescriptor maps an output codec to the Aperio geometry-line codestream
// descriptor: jpeg → "JPEG/RGB", jpeg2000 → "J2K/YUV16" (per Aperio's J2K SVS, e.g.
// JP2K-33003-1.svs), lzw → "LZW" and none → "RAW" (as ImageScope's exports write
// them). Only the SVS codecs are handled.
func aperioCodecDescriptor(codec string) string {
	switch codec {
	case "jpeg2000":
		return "J2K/YUV16"
	case "lzw":
		return "LZW"
	case "none":
		return "RAW"
	}
	return "JPEG/RGB"
}

// aperioCodecToken is the geometry line's codec token: the descriptor with
// its quality ("JPEG/RGB Q=70"), or "LZW" or "RAW" alone, as ImageScope
// writes a lossless one.
func aperioCodecToken(codec string, quality int) string {
	if isLosslessTIFFCodec(codec) {
		return aperioCodecDescriptor(codec)
	}
	return fmt.Sprintf("%s Q=%d", aperioCodecDescriptor(codec), quality)
}

// aperioCodecTokenRE finds a geometry line's codec token and its quality.
var aperioCodecTokenRE = regexp.MustCompile(`(JPEG/RGB|J2K/YUV16|J2K/MIL|LZW|RAW)( Q=\d+)?`)

// svsTransformCodec reports whether the SVS crop/downsample writers take
// codec ("" for the default).
func svsTransformCodec(codec string) bool {
	switch codec {
	case "", "jpeg", "jpeg2000", "lzw":
		return true
	}
	return false
}

// setAperioCodecDescriptor rewrites the codestream descriptor token on a parsed
// Aperio description's geometry line (after MutateForDownsample, when the output
// codec differs from the source's).
func setAperioCodecDescriptor(d *AperioDescription, codec string) {
	want := aperioCodecDescriptor(codec)
	if strings.Contains(d.GeometryLine, want) {
		return
	}
	// A lossless token carries no quality; a lossy one gains or keeps one.
	m := aperioCodecTokenRE.FindStringSubmatchIndex(d.GeometryLine)
	if m == nil {
		return
	}
	q := ""
	if m[4] >= 0 {
		q = d.GeometryLine[m[4]:m[5]]
	}
	tok := want
	if !isLosslessTIFFCodec(codec) {
		if q == "" {
			q = " Q=85"
		}
		tok += q
	}
	d.GeometryLine = d.GeometryLine[:m[0]] + tok + d.GeometryLine[m[1]:]
}

// BuildCropImageDescription constructs the ImageDescription (tag 270) for a
// crop, following Aperio ImageScope's recipe (docs/aperio-svs-crop-analysis.md):
//
//	Aperio Image, wsitools/<wsitools-version>
//	<baseW>x<baseH> [x,y cropWxcropH] (tileWxtileH) <codec> Q=q;<SOURCE-DESC-VERBATIM>|OriginalWidth = baseW|OriginalHeight = baseH
//
// The new header line is wsitoolsAperioBanner: it starts "Aperio", so
// wsireader's SVS detector (matchSVS: HasPrefix "Aperio") recognizes the
// output, and it names wsitools as the writer. The entire source description is appended verbatim after the ';'
// (the provenance chain), so MPP/AppMag/ImageID/Left/Top and all scanner fields
// are preserved unchanged. A fresh OriginalWidth/OriginalHeight pair (the
// pre-crop base dims) is appended at the end.
// aperioBannerEnd ends the first line of an Aperio ImageDescription that
// wsitools writes. ImageScope 12.4.7 ends it with a space ("Aperio Image
// Library v12.4.7 \r\n"), and its Image Information shows the description
// without the line break: without the space, the version runs into the
// slide size ("v0.47.149152x40960"). Readers trim it.
const aperioBannerEnd = " \r\n"

// wsitoolsAperioBanner is the first line of an Aperio ImageDescription
// wsitools writes, without aperioBannerEnd: "Aperio Image, wsitools/<v>",
// in the form third-party writers use ("Aperio Image, Grundium Ocus"). It
// starts "Aperio", as SVS readers require, and doesn't pass wsitools off as
// Aperio's library ("Aperio Image Library v<v>"), which readers report as
// the writer, with Aperio as the scanner's maker.
func wsitoolsAperioBanner() string { return "Aperio Image, wsitools/" + Version }

func BuildCropImageDescription(srcDesc string, baseW, baseH, x, y, cropW, cropH, tileW, tileH, quality int, codec string) string {
	chain := strings.ReplaceAll(srcDesc, "\r\n", "\n")
	var b strings.Builder
	b.WriteString(wsitoolsAperioBanner())
	b.WriteString(aperioBannerEnd)
	fmt.Fprintf(&b, "%dx%d [%d,%d %dx%d] (%dx%d) %s;", baseW, baseH, x, y, cropW, cropH, tileW, tileH, aperioCodecToken(codec, quality))
	b.WriteString(chain)
	fmt.Fprintf(&b, "|OriginalWidth = %d|OriginalHeight = %d", baseW, baseH)
	return b.String()
}

// SyntheticAperioDescription builds an Aperio-shaped ImageDescription
// for SVS output written by wsitools from a non-SVS source. Follows
// the third-party-vendor convention (e.g. Grundium's "Aperio Image,
// Grundium Ocus"): keep the literal "Aperio" prefix so wsireader's
// detection passes, append the wsitools provenance after a comma.
//
// MPP / AppMag are emitted only when src.Metadata() provides them
// (non-zero); a missing key is preferable to a fake value.
func SyntheticAperioDescription(l0W, l0H, tileW, tileH uint32, quality int, mpp, appMag float64, srcSoftware string, codec string) *AperioDescription {
	soft := "Aperio Image, wsitools/" + Version
	if srcSoftware != "" {
		soft += " (from " + srcSoftware + ")"
	}
	soft += " " // see aperioBannerEnd
	geom := fmt.Sprintf("%dx%d (%dx%d) %s", l0W, l0H, tileW, tileH, aperioCodecToken(codec, quality))
	d := &AperioDescription{
		SoftwareLine: soft,
		GeometryLine: geom,
		Properties:   map[string]string{},
	}
	if appMag != 0 {
		d.AppMag = appMag
		d.Properties["AppMag"] = formatAperioFloat(appMag)
		d.PropertyOrder = append(d.PropertyOrder, "AppMag")
	}
	if mpp != 0 {
		d.MPP = mpp
		d.Properties["MPP"] = formatAperioFloat(mpp)
		d.PropertyOrder = append(d.PropertyOrder, "MPP")
	}
	return d
}
