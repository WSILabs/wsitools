package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/tileorder"
	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

// A multi-plane OME-TIFF (--z all, --pyramid all) stores each chosen
// pyramid as one OME <Image>: its focal planes are consecutive top-level
// IFDs from the glass toward the coverslip, each holding its levels as
// SubIFDs, and the associated images follow. The OME-XML gives SizeZ and
// PhysicalSizeZ, the spacing wsireader needs to read the planes back.
// convert copies the planes' tiles or re-encodes them (runConvertOMEZ);
// downsample, --factor and crop rebuild every plane through the retile
// engine (downsampleToOMETIFFZ, cropToOMETIFFZ).

// checkOMEMultiPlane refuses what convert --to ome-tiff can't combine with
// --z all or --pyramid all (flag): --level writes one level of one plane.
// The rest is checked as for DICOM (checkMultiPlane).
func checkOMEMultiPlane(cmd *cobra.Command, flag string) error {
	if cmd.Flags().Changed("level") {
		return unsupportedOp(fmt.Errorf("%s into OME-TIFF writes every plane's full pyramid; it can't be combined with --level", flag))
	}
	return nil
}

// omeZGroups resolves the selection to the pyramids a multi-plane OME-TIFF
// stores. OME marks no nominal plane (readers take the middle one), so a
// pyramid whose nominal plane isn't the middle one is refused.
func omeZGroups(slide *wsireader.Slide) ([]source.PlaneGroup, error) {
	groups, err := source.WriteGroupsOME(slide, source.Selection())
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		if n := len(g.Planes); n > 1 && g.Nominal != (n-1)/2 {
			return nil, unsupportedOp(fmt.Errorf("pyramid %d: its nominal focal plane is Z%d, not the middle one (Z%d); OME-TIFF marks no nominal plane, so readers would take Z%d", g.Pyramid.Index, g.Nominal, (n-1)/2, (n-1)/2))
		}
	}
	return groups, nil
}

// omeZImages returns the OME <Image> of each group, size giving group gi's
// level-0 size in the output. OME has no extended-depth-of-field flag: such
// a pyramid is named so, with a note, and reads back as an ordinary one.
func omeZImages(groups []source.PlaneGroup, size func(gi int) (w, h int)) []OMEPyramid {
	out := make([]OMEPyramid, 0, len(groups))
	for gi, g := range groups {
		name := "Image"
		if g.Pyramid.ExtendedDepthOfField {
			name = "Extended depth of field"
			fmt.Fprintf(os.Stderr, "note: OME-TIFF has no extended-depth-of-field flag; pyramid %d is written as an Image named %q and reads back as an ordinary pyramid\n", g.Pyramid.Index, name)
		}
		w, h := size(gi)
		// An unknown spacing leaves PhysicalSizeZ out (OMEPyramid), as the
		// source did.
		out = append(out, OMEPyramid{Name: name, W: uint32(w), H: uint32(h), SizeZ: len(g.Planes), PhysicalSizeZ: g.SpacingMicrons})
	}
	return out
}

// nominalL0 is the level-0 size of g's nominal plane.
func nominalL0(g source.PlaneGroup) wsireader.Size {
	return g.Planes[g.Nominal].Levels[0].Size
}

// omeZBigTIFF resolves --bigtiff for a multi-plane OME-TIFF of about pixels
// pixels in all: auto writes BigTIFF past 2 Gi pixels.
func omeZBigTIFF(flag string, pixels int64) tiff.BigTIFFMode {
	switch {
	case flag == "on", flag == "auto" && pixels > 2<<30:
		return tiff.BigTIFFOn
	}
	return tiff.BigTIFFOff
}

// omeZOptions is the streamwriter options of a multi-plane OME-TIFF of
// images from src: its OME-XML (pixel size mppX × mppY µm, magnification
// mag, associated images assoc) and src's scanner identity.
func omeZOptions(src source.Source, images []OMEPyramid, mppX, mppY, mag float64, assoc []OMEAssoc, bigtiff tiff.BigTIFFMode, order tileorder.OrderStrategy, ycbcr []uint16) streamwriter.Options {
	md := src.Metadata()
	desc := SyntheticOMEPyramidsDescription(images, mppX, mppY, mag,
		strings.TrimSpace(md.Make+" "+md.Model),
		OMEIdentity{Make: md.Make, Model: md.Model, SerialNumber: md.SerialNumber, Acquired: md.AcquisitionDateTime},
		assoc)
	return streamwriter.Options{
		BigTIFF:              bigtiff,
		ImageDescription:     desc,
		ToolsVersion:         Version,
		SourceFormat:         src.Format(),
		FormatName:           "ome-tiff",
		AcceptedOrders:       acceptedOrdersForFormat("ome-tiff"),
		DefaultOrder:         order,
		MPPX:                 mppX,
		MPPY:                 mppY,
		Magnification:        mag,
		ICCProfile:           md.ICCProfile,
		Make:                 md.Make,
		Model:                md.Model,
		Software:             md.Software,
		DateTime:             md.AcquisitionDateTime,
		YCbCrSubSampling:     ycbcr,
		SubResolutionPyramid: true,
		SampleFormat:         1,
	}
}

// writeOMEZ creates output with opts and writes every plane of every group
// in turn, as series 0, 1, … (writePlane gets the group's index and the
// plane's), then the associated images (writeAssoc, when set). A failure
// removes the partial output. It returns the number of planes written.
func writeOMEZ(output string, opts streamwriter.Options, groups []source.PlaneGroup, writePlane func(w *streamwriter.Writer, gi, z, series int) error, writeAssoc func(w *streamwriter.Writer) error) (int, error) {
	w, err := createStream(output, opts)
	if err != nil {
		return 0, fmt.Errorf("create output: %w", err)
	}
	series := 0
	for gi, g := range groups {
		for z := range g.Planes {
			if err := writePlane(w, gi, z, series); err != nil {
				w.Abort()
				return 0, err
			}
			series++
		}
	}
	if writeAssoc != nil {
		if err := writeAssoc(w); err != nil {
			w.Abort()
			return 0, err
		}
	}
	if err := w.Close(); err != nil {
		return 0, fmt.Errorf("close output: %w", err)
	}
	return series, nil
}

// reportOMEZ logs and prints what a multi-plane OME-TIFF write made.
func reportOMEZ(output string, planes int, start time.Time) {
	stat, _ := os.Stat(output)
	if stat == nil {
		return
	}
	elapsed := time.Since(start).Round(time.Millisecond)
	slog.Info("write complete", "output", output, "planes", planes, "size", formatBytes(stat.Size()), "elapsed", elapsed)
	infof("wrote %s (%d planes, %s, %s)\n", output, planes, formatBytes(stat.Size()), elapsed)
}

// writeOMEAssociated writes slide's associated images that OME names
// (label, macro, thumbnail), in the order omeAssocs lists them; thumbnail,
// when set, writes the thumbnail instead (a crop's, regenerated).
func writeOMEAssociated(w *streamwriter.Writer, slide *wsireader.Slide, thumbnail func(w *streamwriter.Writer) error) error {
	for _, a := range source.WriteAssociated(slide) {
		if omeAssocName(string(a.Type())) == "" {
			continue
		}
		if a.Type() == wsireader.AssociatedThumbnail && thumbnail != nil {
			if err := thumbnail(w); err != nil {
				return fmt.Errorf("regenerate thumbnail: %w", err)
			}
			continue
		}
		if err := writeOneAssociated(w, a); err != nil {
			return fmt.Errorf("write associated %s: %w", a.Type(), err)
		}
	}
	return nil
}

// runConvertOMEZ writes convert --to ome-tiff --z all / --pyramid all. Like
// a single-plane convert, it copies the tiles when it can; otherwise
// (--codec, a source codec OME-TIFF can't hold) it re-encodes each level
// tile for tile, and a differing --tile-size re-tiles every plane through
// the retile engine.
func runConvertOMEZ(cmd *cobra.Command, input string, start time.Time) error {
	if !cvForce {
		if _, err := os.Stat(cvOutput); err == nil {
			return outputExists(cvOutput)
		}
	}
	src, slide, err := source.OpenWithSlide(input)
	if err != nil {
		return source.OpenFailed(input, err)
	}
	defer src.Close()
	groups, err := omeZGroups(slide)
	if err != nil {
		return err
	}
	views := make([][]source.Source, len(groups))
	var tiles, pixels int64
	for gi, g := range groups {
		if views[gi], err = source.GroupViews(src, g); err != nil {
			return err
		}
		for _, v := range views[gi] {
			tiles += tileCount(v)
			for _, lvl := range v.Levels() {
				sz := lvl.Size()
				pixels += int64(sz.X) * int64(sz.Y)
			}
		}
	}
	order, err := tileorder.ByName(cvTileOrder)
	if err != nil {
		return fmt.Errorf("--tile-order: %w", err)
	}
	workers := cvWorkers
	if workers == 0 {
		workers = runtime.NumCPU()
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	var bar *progressBar
	var ycbcr []uint16
	var writePlane func(w *streamwriter.Writer, gi, z, series int) error
	label := "copying"
	l0 := views[0][0].Levels()[0]
	retileTo := 0
	if cvTileSize > 0 && cvTileSize != l0.TileSize().X {
		retileTo = cvTileSize
	}
	if !source.WriteSRGB() && tileCopyEligible("ome-tiff", cvCodec, l0.Compression(), nativelyTiled(src.Format()), cvTileSize, l0.TileSize().X) {
		for _, vs := range views {
			for _, lvl := range vs[0].Levels() {
				warn, err := checkTileCopyCodec("ome-tiff", lvl.Compression(), cvAllowNonconformant)
				if err != nil {
					return fmt.Errorf("level %d: %w", lvl.Index(), err)
				}
				if warn != "" {
					fmt.Fprintln(os.Stderr, "warning:", warn)
				}
			}
		}
		noop := func(int) error { return nil }
		writePlane = func(w *streamwriter.Writer, gi, z, series int) error {
			v := views[gi][z]
			return copyTIFFLevels(w, v, rawJP2KTileCopyTag(input, v), "ome-tiff", "", series, false, bar, nil, nil, noop)
		}
	} else {
		fac, knobs, err := omeZEncoder(slide, l0.Compression())
		if err != nil {
			return err
		}
		extra, err := iccApplyKnobs(input, l0.Compression(), "ome-tiff")
		if err != nil {
			return err
		}
		knobs = withKnobs(knobs, extra)
		label = "encoding"
		if retileTo == 0 {
			if sub, ok := encoderChromaSubsampling(fac, knobs); ok {
				ycbcr = sub
			}
			writePlane = func(w *streamwriter.Writer, gi, z, series int) error {
				for _, lvl := range views[gi][z].Levels() {
					if err := transcodeLevel(ctx, lvl, w, fac, knobs, workers, "ome-tiff", "", series, bar); err != nil {
						return fmt.Errorf("level %d: %w", lvl.Index(), err)
					}
				}
				return nil
			}
		} else {
			// Re-tile: rebuild each plane from its level 0, keeping the
			// source's level ratios where they are octaves.
			levels := make([][]retile.LevelSpec, len(groups))
			tiles = 0
			for gi, g := range groups {
				levels[gi] = retileLevels(g.Planes[g.Nominal], retileTo)
				tiles += sumLevelTiles(levels[gi]) * int64(len(g.Planes))
			}
			ycbcr = engineYCbCrSubSampling(fac, knobs, slide)
			writePlane = func(w *streamwriter.Writer, gi, z, series int) error {
				g := groups[gi]
				size := nominalL0(g)
				return buildEnginePyramidAt(ctx, slide, enginePlane{plane: g.Planes[z], series: series, bar: bar}, w,
					wsireader.Region{Size: size}, size, levels[gi], retileTo, fac, knobs, workers, nil)
			}
		}
	}

	md := src.Metadata()
	mppX, mppY := md.MPPX, md.MPPY
	if mppX == 0 {
		mppX = md.MPP
	}
	if mppY == 0 {
		mppY = md.MPP
	}
	plan := omeEditPlan{dropAll: cvNoAssociated}
	images := omeZImages(groups, func(gi int) (int, int) {
		s := nominalL0(groups[gi])
		return s.W, s.H
	})
	opts := omeZOptions(src, images, mppX, mppY, md.Magnification, omeAssociatedSpecs(src, plan),
		omeZBigTIFF(cvBigTIFFFlag, pixels), order, ycbcr)

	bar = newTileProgress(label, tiles)
	n, err := writeOMEZ(cvOutput, opts, groups, writePlane, func(w *streamwriter.Writer) error {
		return writeAssociatedImages(src, w, "ome-tiff", true, plan)
	})
	bar.Wait()
	if err != nil {
		return err
	}
	reportOMEZ(cvOutput, n, start)
	return nil
}

// omeZEncoder resolves the codec convert re-encodes a multi-plane OME-TIFF
// with: --codec, else the source's own codec (srcComp), which must be one
// OME-TIFF holds. --quality sets its knobs; without it the source's quality
// is a floor, and a JPEG keeps the source's chroma subsampling.
func omeZEncoder(slide *wsireader.Slide, srcComp source.Compression) (codec.EncoderFactory, map[string]string, error) {
	name, err := reencodeCodecFor(srcComp, cvCodec)
	if err != nil {
		return nil, nil, err
	}
	if cvCodec == "" {
		warn, verr := validateCodec("ome-tiff", name, cvAllowNonconformant)
		if verr != nil {
			return nil, nil, fmt.Errorf("source codec %s is non-conformant for --to ome-tiff (%s); "+
				"pass --allow-nonconformant to write it anyway, or --codec jpeg to re-encode",
				name, nonconformantReason("ome-tiff", name))
		}
		if warn != "" {
			fmt.Fprintln(os.Stderr, "warning:", warn)
		}
	}
	knobs, err := parseQualityKnobs(cvQuality)
	if err != nil {
		return nil, nil, err
	}
	fac, err := codec.Lookup(name)
	if err != nil {
		return nil, nil, fmt.Errorf("--codec %q: %w", name, err)
	}
	knobs = withSourceSubsampling(knobs, fac.Name(), slide)
	if cvQuality == "" {
		knobs = withSourceQualityFloor(knobs, slide)
	}
	return fac, knobs, nil
}

// retileLevels is the engine level chain that rebuilds pl at tile × tile
// tiles: pl's own level sizes where they are octaves of level 0, else a
// full octave pyramid.
func retileLevels(pl *wsireader.Plane, tile int) []retile.LevelSpec {
	levels, ok := transcodeOctaveLevels(planeLevelDims(pl))
	if !ok {
		return octaveLevelSpecsFor(pl.Levels[0].Size, tile)
	}
	for i := range levels {
		if levels[i].Intermediate {
			continue
		}
		levels[i].TileW, levels[i].TileH = tile, tile
		levels[i].Cols = (levels[i].Width + tile - 1) / tile
		levels[i].Rows = (levels[i].Height + tile - 1) / tile
	}
	return levels
}

// downsampleToOMETIFFZ is downsampleToOMETIFF for several planes: each
// plane reduced by factor through the retile engine, as its own series.
func downsampleToOMETIFFZ(ctx context.Context, r *reduceSource, input, output string, workers int, bigtiffFlag string, order tileorder.OrderStrategy, noAssociated bool, assoc []OMEAssoc, fac codec.EncoderFactory, knobs map[string]string) error {
	start := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	slide, factor := r.src, r.factor
	groups, err := omeZGroups(slide)
	if err != nil {
		return err
	}
	type reduced struct {
		out    wsireader.Size
		levels []retile.LevelSpec
		tile   int
	}
	plans := make([]reduced, len(groups))
	var tiles, pixels int64
	for gi, g := range groups {
		l0 := g.Planes[g.Nominal].Levels[0]
		out := wsireader.Size{W: l0.Size.W / factor, H: l0.Size.H / factor}
		if out.W <= 0 || out.H <= 0 {
			return fmt.Errorf("pyramid %d: output level 0 would be %dx%d (factor %d too large)", g.Pyramid.Index, out.W, out.H, factor)
		}
		tile := resolveTileSize(l0.TileSize.W, l0.TileSize.H, cvTileSize)
		levels := octaveLevelSpecsFor(out, tile)
		if dl, ok := downsampleSelectOctaveLevels(planeLevelDims(g.Planes[g.Nominal]), out.W, out.H, tile, factor); ok {
			levels = dl
		}
		plans[gi] = reduced{out: out, levels: levels, tile: tile}
		n := int64(len(g.Planes))
		tiles += sumLevelTiles(levels) * n
		pixels += int64(out.W) * int64(out.H) * n * 4 / 3
	}
	mppX, mppY, mag := r.scaled()
	images := omeZImages(groups, func(gi int) (int, int) { return plans[gi].out.W, plans[gi].out.H })
	opts := omeZOptions(source.FromSlide(slide, input), images, mppX, mppY, mag, assoc,
		omeZBigTIFF(bigtiffFlag, pixels), order, engineYCbCrSubSampling(fac, knobs, slide))

	bar := newTileProgress("encoding", tiles)
	n, err := writeOMEZ(output, opts, groups, func(w *streamwriter.Writer, gi, z, series int) error {
		g, p := groups[gi], plans[gi]
		return buildEnginePyramidAt(ctx, slide, enginePlane{plane: g.Planes[z], series: series, bar: bar}, w,
			wsireader.Region{Size: nominalL0(g)}, p.out, p.levels, p.tile, fac, knobs, workers, nil)
	}, func(w *streamwriter.Writer) error {
		if noAssociated {
			return nil
		}
		return writeOMEAssociated(w, slide, nil)
	})
	bar.Wait()
	if err != nil {
		return err
	}
	reportOMEZ(output, n, start)
	return nil
}

// cropToOMETIFFZ is cropToOMETIFF for several planes: the same rectangle of
// each plane through the retile engine, as its own series, and a thumbnail
// of the crop. A lossless crop was refused (checkMultiPlane).
func cropToOMETIFFZ(p cropEmitParams, mppX, mppY, mag float64, assoc []OMEAssoc) error {
	groups, err := omeZGroups(p.src)
	if err != nil {
		return err
	}
	rect := wsireader.Region{Origin: wsireader.Point{X: p.ex, Y: p.ey}, Size: wsireader.Size{W: p.l0W, H: p.l0H}}
	out := wsireader.Size{W: p.outW, H: p.outH}
	levels := make([][]retile.LevelSpec, len(groups))
	var tiles, pixels int64
	for gi, g := range groups {
		l0 := nominalL0(g)
		if err := validateCropBounds(p.ex, p.ey, p.l0W, p.l0H, l0.W, l0.H); err != nil {
			return fmt.Errorf("pyramid %d: %w", g.Pyramid.Index, err)
		}
		lv, ok := selectOctaveLevelsFor(planeLevelDims(g.Planes[g.Nominal]), p.outW, p.outH, p.outTile)
		if !ok {
			lv = octaveLevelSpecsFor(out, p.outTile)
		}
		levels[gi] = lv
		n := int64(len(g.Planes))
		tiles += sumLevelTiles(lv) * n
		pixels += int64(p.outW) * int64(p.outH) * n * 4 / 3
	}
	images := omeZImages(groups, func(int) (int, int) { return p.outW, p.outH })
	opts := omeZOptions(source.FromSlide(p.src, p.input), images, mppX, mppY, mag, assoc,
		omeZBigTIFF(p.bigtiffFlag, pixels), p.order, engineYCbCrSubSampling(p.fac, p.knobs, p.src))

	ctx := p.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	bar := newTileProgress("encoding", tiles)
	n, err := writeOMEZ(p.output, opts, groups, func(w *streamwriter.Writer, gi, z, series int) error {
		return buildEnginePyramidAt(ctx, p.src, enginePlane{plane: groups[gi].Planes[z], series: series, bar: bar}, w,
			rect, out, levels[gi], p.outTile, p.fac, p.knobs, p.workers, nil)
	}, func(w *streamwriter.Writer) error {
		if p.noAssociated {
			return nil
		}
		return writeOMEAssociated(w, p.src, func(w *streamwriter.Writer) error {
			jpegBytes, tw, th, err := streamCropThumbnail(p.src, rect, p.l0W, p.l0H, p.quality)
			if err != nil {
				return err
			}
			return addCropThumbnailStripped(w, jpegBytes, tw, th)
		})
	})
	bar.Wait()
	if err != nil {
		return err
	}
	reportOMEZ(p.output, n, p.start)
	return nil
}
