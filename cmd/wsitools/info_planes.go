package main

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	"github.com/wsilabs/wsireader"
)

// infoPyramid describes one pyramid of the slide: its channels and focal
// planes, as wsireader's common model reports them for every format. A
// brightfield slide has one pyramid with one RGB channel and one focal
// plane; fluorescence slides (OME-TIFF, Leica SCN, DICOM) have a channel
// per stain, and Z-stacks (OME-TIFF, DICOM) a focal plane per Z. A DICOM
// Z-stack scanned with an extended-depth-of-field image adds that image as
// pyramid 0.
type infoPyramid struct {
	Index             int              `json:"index"`
	Name              string           `json:"name,omitempty"`
	Width             int              `json:"width"`
	Height            int              `json:"height"`
	Levels            int              `json:"levels"`
	Channels          []infoChannel    `json:"channels"`
	FocalPlanes       []infoFocalPlane `json:"focal_planes"`
	NominalFocalPlane int              `json:"nominal_focal_plane"`
	// FocalPlaneSpacingUnknown marks a Z-stack whose file gives the
	// planes' order but not their spacing (an OME-TIFF without
	// PhysicalSizeZ): every offset_microns is then 0.
	FocalPlaneSpacingUnknown bool `json:"focal_plane_spacing_unknown,omitempty"`
	// ExtendedDepthOfField marks an image the scanner combined from several
	// focal planes (DICOM stores one beside a Z-stack, as pyramid 0).
	ExtendedDepthOfField bool `json:"extended_depth_of_field,omitempty"`
	// EDFFocalPlanes and EDFFocalPlaneSpacingMicrons say how an
	// extended-depth-of-field image was made: the number of focal planes
	// combined and their spacing in µm. Omitted when the file doesn't
	// record them.
	EDFFocalPlanes              int     `json:"edf_focal_planes,omitempty"`
	EDFFocalPlaneSpacingMicrons float64 `json:"edf_focal_plane_spacing_microns,omitempty"`
	// Regions are the areas the scanner imaged, in level-0 pixels, in file
	// order: several for a Leica SCN of several regions or a BIF of several
	// scanned areas, else one covering level 0.
	Regions []infoRegion `json:"regions"`
}

// infoRegion is one scanned region, in level-0 pixels.
type infoRegion struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type infoChannel struct {
	Index int    `json:"index"`
	Name  string `json:"name,omitempty"`
	// Format is the pixel format the channel decodes to: RGB8 for
	// brightfield, Gray8 or Gray16 for a fluorescence channel.
	Format string `json:"format"`
	// BitsStored is the number of significant bits per sample, which can be
	// fewer than Format's (12 of 16, say).
	BitsStored int `json:"bits_stored"`
	// Color is the display color the file gives the channel, as #RRGGBB;
	// empty when it gives none.
	Color      string            `json:"color,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`
}

type infoFocalPlane struct {
	Index int `json:"index"`
	// OffsetMicrons is the distance from the nominal focal plane.
	OffsetMicrons float64 `json:"offset_microns"`
}

// infoPyramids collects every pyramid's channels and focal planes.
func infoPyramids(slide *wsireader.Slide) []infoPyramid {
	var out []infoPyramid
	for _, p := range slide.Pyramids() {
		sz := p.Size()
		ip := infoPyramid{
			Index:                p.Index,
			Name:                 p.Name,
			Width:                sz.W,
			Height:               sz.H,
			Levels:               p.LevelCount(),
			NominalFocalPlane:    p.NominalFocalPlane,
			ExtendedDepthOfField: p.ExtendedDepthOfField,
			// One plane has no spacing to know.
			FocalPlaneSpacingUnknown: len(p.FocalPlanes) > 1 && p.FocalPlaneSpacingUnknown,
		}
		if p.ExtendedDepthOfField {
			ip.EDFFocalPlanes = p.EDFFocalPlanes
			ip.EDFFocalPlaneSpacingMicrons = p.EDFFocalPlaneSpacingMicrons
		}
		for c, ch := range p.Channels {
			ic := infoChannel{
				Index:      c,
				Name:       ch.Name,
				Format:     channelFormat(p, c),
				BitsStored: ch.BitsStored,
				Properties: ch.Properties,
			}
			if ch.Color != nil {
				ic.Color = fmt.Sprintf("#%02X%02X%02X", ch.Color.R, ch.Color.G, ch.Color.B)
			}
			ip.Channels = append(ip.Channels, ic)
		}
		for z, fp := range p.FocalPlanes {
			ip.FocalPlanes = append(ip.FocalPlanes, infoFocalPlane{Index: z, OffsetMicrons: fp.OffsetMicrons})
		}
		for _, r := range p.Regions {
			ip.Regions = append(ip.Regions, infoRegion{X: r.Origin.X, Y: r.Origin.Y, Width: r.Size.W, Height: r.Size.H})
		}
		out = append(out, ip)
	}
	return out
}

// channelFormat is the pixel format channel c decodes to, read from its
// plane at the nominal focal plane (or any of its planes).
func channelFormat(p *wsireader.Pyramid, c int) string {
	if pl, err := p.Plane(c, p.NominalFocalPlane); err == nil {
		return pl.Format().String()
	}
	for i := range p.Planes {
		if p.Planes[i].C == c {
			return p.Planes[i].Format().String()
		}
	}
	return ""
}

// plainBrightfield reports whether pyrs is the ordinary case of one
// pyramid with one RGB channel, one focal plane and one scanned region,
// which the text output doesn't spell out (an extended-depth-of-field
// image is spelled out).
func plainBrightfield(pyrs []infoPyramid) bool {
	return len(pyrs) == 1 && len(pyrs[0].Channels) == 1 && len(pyrs[0].FocalPlanes) <= 1 &&
		len(pyrs[0].Regions) <= 1 && pyrs[0].Channels[0].Format == "RGB8" && !pyrs[0].ExtendedDepthOfField
}

// renderInfoPyramids writes the Pyramids section of the text output: each
// pyramid's size, channels and focal planes, and which plane the Levels
// section that follows describes.
func renderInfoPyramids(w io.Writer, pyrs []infoPyramid) {
	if len(pyrs) == 0 || plainBrightfield(pyrs) {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Pyramids: %d\n", len(pyrs))
	for _, p := range pyrs {
		name := ""
		if p.Name != "" {
			name = fmt.Sprintf("  %q", p.Name)
		}
		edf := ""
		if p.ExtendedDepthOfField {
			edf = ", " + edfSummary(p)
		}
		fmt.Fprintf(w, "  P%d%s  %d × %d, %s%s\n", p.Index, name, p.Width, p.Height, plural(p.Levels, "level"), edf)
		fmt.Fprintf(w, "    Channels: %d\n", len(p.Channels))
		for _, c := range p.Channels {
			line := fmt.Sprintf("      C%-3d %-6s", c.Index, c.Format)
			if bits := formatBits(c.Format); c.BitsStored > 0 && bits > 0 && c.BitsStored != bits {
				line += fmt.Sprintf(" (%d-bit)", c.BitsStored)
			}
			if c.Color != "" {
				line += "  " + c.Color
			}
			if c.Name != "" {
				line += "  " + c.Name
			}
			fmt.Fprintln(w, strings.TrimRight(line, " "))
		}
		fmt.Fprintf(w, "    Focal planes: %s\n", focalPlaneSummary(p))
		if len(p.Regions) > 1 {
			fmt.Fprintf(w, "    Regions: %d (level-0 pixels)\n", len(p.Regions))
			for i, r := range p.Regions {
				fmt.Fprintf(w, "      R%-3d %d,%d  %d × %d\n", i, r.X, r.Y, r.Width, r.Height)
			}
		}
	}
}

// edfSummary describes an extended-depth-of-field image and, as far as the
// file records it, how it was made: "extended depth of field from 5 focal
// planes 1 µm apart".
func edfSummary(p infoPyramid) string {
	s := "extended depth of field"
	switch n, d := p.EDFFocalPlanes, p.EDFFocalPlaneSpacingMicrons; {
	case n > 0 && d > 0:
		s += fmt.Sprintf(" from %s %s µm apart", plural(n, "focal plane"), fmtMicrons(d))
	case n > 0:
		s += " from " + plural(n, "focal plane")
	case d > 0:
		s += fmt.Sprintf(" from focal planes %s µm apart", fmtMicrons(d))
	}
	return s
}

// plural renders n with a singular or plural noun ("1 level", "3 levels").
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// formatBits is the bits per sample of a decoder pixel format name
// ("Gray16" → 16), or 0 when unknown.
func formatBits(f string) int {
	switch {
	case strings.HasSuffix(f, "16"):
		return 16
	case strings.HasSuffix(f, "8"):
		return 8
	}
	return 0
}

// focalPlaneSummary describes a pyramid's focal planes in one line: the
// count, the offset range and spacing, and the nominal plane.
func focalPlaneSummary(p infoPyramid) string {
	n := len(p.FocalPlanes)
	if n <= 1 {
		return "1"
	}
	if p.FocalPlaneSpacingUnknown {
		return fmt.Sprintf("%d, spacing unknown; nominal Z%d", n, p.NominalFocalPlane)
	}
	offs := make([]float64, n)
	for i, fp := range p.FocalPlanes {
		offs[i] = fp.OffsetMicrons
	}
	sorted := append([]float64(nil), offs...)
	sort.Float64s(sorted)
	s := fmt.Sprintf("%d, %s to %s µm", n, fmtMicrons(sorted[0]), fmtMicrons(sorted[n-1]))
	if step, ok := uniformStep(offs); ok {
		s += fmt.Sprintf(" every %s µm", fmtMicrons(math.Abs(step)))
	}
	return s + fmt.Sprintf("; nominal Z%d", p.NominalFocalPlane)
}

// uniformStep returns the spacing between consecutive offsets when it is
// the same throughout.
func uniformStep(offs []float64) (float64, bool) {
	step := offs[1] - offs[0]
	for i := 2; i < len(offs); i++ {
		if math.Abs(offs[i]-offs[i-1]-step) > 1e-6 {
			return 0, false
		}
	}
	return step, true
}

// fmtMicrons renders a micron value compactly, rounded to the nanometer.
func fmtMicrons(v float64) string {
	v = math.Round(v*1000) / 1000
	if v == 0 {
		v = 0 // no "-0"
	}
	return fmt.Sprintf("%g", v)
}
