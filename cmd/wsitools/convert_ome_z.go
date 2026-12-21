package main

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader/tileorder"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

// checkOMEMultiPlane refuses what convert --to ome-tiff can't combine with
// --z all or --pyramid all (flag): those copy every plane's tiles verbatim,
// so a re-encode, a reduction, a crop or a single level is refused.
func checkOMEMultiPlane(cmd *cobra.Command, flag string) error {
	var bad []string
	for _, f := range []string{"codec", "factor", "target-mag", "tile-size", "level", "lossless"} {
		if cmd.Flags().Changed(f) {
			bad = append(bad, "--"+f)
		}
	}
	if rectFlagsSet(cmd) {
		bad = append(bad, "--rect")
	}
	if len(bad) > 0 {
		return unsupportedOp(fmt.Errorf("%s into OME-TIFF copies every plane's tiles verbatim; it can't be combined with %s yet", flag, strings.Join(bad, ", ")))
	}
	return nil
}

// runConvertOMEZ writes convert --to ome-tiff --z all / --pyramid all: each
// chosen pyramid as one OME <Image>, its focal planes as consecutive
// top-level IFDs from the glass toward the coverslip, each with its levels
// as SubIFDs, copied verbatim; then the associated images. The OME-XML
// gives SizeZ and PhysicalSizeZ, the spacing wsireader needs to read the
// planes back. OME marks no nominal plane (readers take the middle one), so
// a source whose nominal plane isn't the middle is refused.
func runConvertOMEZ(input string, start time.Time) error {
	if !cvForce {
		if _, err := os.Stat(cvOutput); err == nil {
			return outputExists(cvOutput, "output %s already exists (use --force)", cvOutput)
		}
	}
	src, slide, err := source.OpenWithSlide(input)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer src.Close()
	groups, err := source.WriteGroupsOME(slide, source.Selection())
	if err != nil {
		return err
	}

	type pyramid struct {
		views []source.Source
		xml   OMEPyramid
	}
	var pyrs []pyramid
	var tiles, pixels int64
	for _, g := range groups {
		if n := len(g.Planes); n > 1 && g.Nominal != (n-1)/2 {
			return unsupportedOp(fmt.Errorf("pyramid %d: its nominal focal plane is Z%d, not the middle one (Z%d); OME-TIFF marks no nominal plane, so readers would take Z%d", g.Pyramid.Index, g.Nominal, (n-1)/2, (n-1)/2))
		}
		views, err := source.GroupViews(src, g)
		if err != nil {
			return err
		}
		for _, v := range views {
			for _, lvl := range v.Levels() {
				warn, err := checkTileCopyCodec("ome-tiff", lvl.Compression(), cvAllowNonconformant)
				if err != nil {
					return fmt.Errorf("pyramid %d, level %d: %w", g.Pyramid.Index, lvl.Index(), err)
				}
				if warn != "" {
					fmt.Fprintln(os.Stderr, "warning:", warn)
				}
				sz := lvl.Size()
				pixels += int64(sz.X) * int64(sz.Y)
			}
			tiles += tileCount(v)
		}
		l0 := views[0].Levels()[0].Size()
		name := "Image"
		if g.Pyramid.ExtendedDepthOfField {
			// OME has no EDF flag: name the Image, though it reads back as an
			// ordinary pyramid.
			name = "Extended depth of field"
			fmt.Fprintf(os.Stderr, "note: OME-TIFF has no extended-depth-of-field flag; pyramid %d is written as an Image named %q and reads back as an ordinary pyramid\n", g.Pyramid.Index, name)
		}
		pyrs = append(pyrs, pyramid{views: views, xml: OMEPyramid{
			Name: name, W: uint32(l0.X), H: uint32(l0.Y),
			SizeZ: len(views), PhysicalSizeZ: g.SpacingMicrons,
		}})
	}

	order, err := tileorder.ByName(cvTileOrder)
	if err != nil {
		return fmt.Errorf("--tile-order: %w", err)
	}
	md := src.Metadata()
	bigtiff := tiff.BigTIFFOff
	switch {
	case cvBigTIFFFlag == "on", cvBigTIFFFlag == "auto" && pixels > 2<<30:
		bigtiff = tiff.BigTIFFOn
	}
	opts := streamwriter.Options{
		BigTIFF:              bigtiff,
		ToolsVersion:         Version,
		SourceFormat:         src.Format(),
		FormatName:           "ome-tiff",
		AcceptedOrders:       acceptedOrdersForFormat("ome-tiff"),
		DefaultOrder:         order,
		MPPX:                 md.MPPX,
		MPPY:                 md.MPPY,
		Magnification:        md.Magnification,
		ICCProfile:           md.ICCProfile,
		Make:                 md.Make,
		Model:                md.Model,
		Software:             md.Software,
		DateTime:             md.AcquisitionDateTime,
		SubResolutionPyramid: true,
		SampleFormat:         1,
	}
	var xmlPyrs []OMEPyramid
	for _, p := range pyrs {
		xmlPyrs = append(xmlPyrs, p.xml)
	}
	plan := omeEditPlan{dropAll: cvNoAssociated}
	desc := SyntheticOMEPyramidsDescription(xmlPyrs, md.MPP, md.MPP, md.Magnification,
		strings.TrimSpace(md.Make+" "+md.Model),
		OMEIdentity{Make: md.Make, Model: md.Model, SerialNumber: md.SerialNumber, Acquired: md.AcquisitionDateTime},
		omeAssociatedSpecs(src, plan))

	w, err := streamwriter.Create(cvOutput, opts)
	if err != nil {
		return fmt.Errorf("create output: %w", err)
	}
	bar := newTileProgress("copying", tiles)
	series := 0
	noop := func(int) error { return nil }
	for _, p := range pyrs {
		for _, v := range p.views {
			d := ""
			if series == 0 {
				d = desc
			}
			if err := copyTIFFLevels(w, v, rawJP2KTileCopyTag(input, v), "ome-tiff", d, series, false, bar, noop); err != nil {
				bar.Wait()
				w.Abort()
				return err
			}
			series++
		}
	}
	bar.Wait()
	if err := writeAssociatedImages(src, w, "ome-tiff", true, plan); err != nil {
		w.Abort()
		return err
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close output: %w", err)
	}
	if stat, _ := os.Stat(cvOutput); stat != nil {
		slog.Info("convert complete", "output", cvOutput, "planes", series,
			"size", formatBytes(stat.Size()), "elapsed", time.Since(start).Round(time.Millisecond))
		infof("wrote %s (%d planes, %s, %s)\n", cvOutput, series, formatBytes(stat.Size()), time.Since(start).Round(time.Millisecond))
	}
	return nil
}
