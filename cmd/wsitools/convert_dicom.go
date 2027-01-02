package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/derivedsource"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/osutil"
	"github.com/wsilabs/wsitools/internal/source"
)

var cvDICOMLevel int

func init() {
	convertCmd.Flags().IntVar(&cvDICOMLevel, "level", 0, "emit only this pyramid level (--to dicom; omit for the full pyramid)")
}

// runConvertDICOM emits DICOM WSM VOLUME instance(s) from a DICOM or non-DICOM
// JPEG-baseline source. Without --level it emits the full pyramid (one instance
// per level) into the -o directory as level-<n>.dcm; with --level it emits one
// instance to the -o file.
func runConvertDICOM(cmd *cobra.Command, input string, start time.Time) error {
	if cvOutput == "" {
		return fmt.Errorf("-o/--output is required")
	}
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("input %s: %w", input, err)
	}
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
	if src, err = keepConvertLevels(src); err != nil {
		return err
	}
	// DICOM would copy a TIFF-family archive's tiles without its restore
	// tags (wsitools#216). A DICOM archive needs none (wsitools#214).
	if cvCodec == "" && sourceIsArchive(src) {
		return errArchive("a copy into DICOM")
	}

	// Re-encode routing. Three triggers force a re-tile/re-encode through the engine
	// (which owns the jpeg2000/htj2k DICOM frame encoders and can change tile size):
	//   * --tile-size differs from the source tiling,
	//   * --codec selects a non-JPEG DICOM transfer syntax (jpeg2000 / htj2k), or
	//   * the source is stitched (a BIF, or a Leica SCN of several regions): its
	//     tiles don't tile the level, so only its composited pixels can be written.
	// A plain --codec jpeg stays on the 1:1 derivedsource re-encode (preserves the
	// source tiling); absent --codec is a verbatim frame-copy. The capability gate
	// (validateCodec) has already rejected any codec outside {jpeg,jpeg2000,htj2k}.
	srcL0 := source.WritePlane(slide).Levels[0]
	lossy, err := newDICOMLossy(src, input)
	if err != nil {
		return err
	}
	quality, xyb, err := dicomQuality()
	if err != nil {
		return err
	}
	if xyb {
		if (cvCodec != "" && cvCodec != "jpegxl") || cvArchive != nil {
			return unsupportedOp(errors.New("--quality xyb=true applies to --codec jpegxl, or to a copy of JPEG XL tiles"))
		}
		slog.Warn("--quality xyb=true: JPEG XL frames coded in XYB are labeled XYB, which the Whole Slide Microscopy image doesn't list until DICOM CP 2693 is final; strict validators may flag them")
	}
	reversible := knobReversible(cvQuality)
	if reversible && cvCodec != "jpeg2000" {
		return unsupportedOp(errors.New("--quality reversible=true applies to --codec jpeg2000 into dicom"))
	}
	retileForTileSize := cvTileSize > 0 && cvTileSize != srcL0.TileSize.W
	engineCodec := (cvCodec == "jpeg2000" || cvCodec == "htj2k" || cvCodec == "jpegxl") && cvArchive == nil
	stitched := sourceIsOverlapping(src)
	// --icc apply converts the pixels, so a copy becomes a re-encode through
	// the engine, in the source's codec (a lossless JPEG 2000 kept lossless).
	iccCodec := ""
	if source.WriteSRGB() && cvCodec == "" && cvArchive == nil {
		var extra map[string]string
		if iccCodec, extra, err = preservedSourceCodecOf(input, "dicom"); err != nil {
			return err
		}
		reversible = reversible || knobReversible(qualityWithKnobs("", extra))
	}
	if retileForTileSize || engineCodec || stitched || iccCodec != "" {
		if cmd.Flags().Changed("level") {
			return fmt.Errorf("--to dicom with --codec jpeg2000|htj2k, a differing --tile-size or a stitched source emits the full pyramid via the engine; --level is not supported there — omit --level")
		}
		if stitched && source.Selection().IsMulti() {
			return fmt.Errorf("--to dicom from a stitched source writes one pyramid; --z all and --pyramid all are not supported there")
		}
		codecName := cvCodec
		if codecName == "" {
			codecName = "jpeg"
		}
		if iccCodec != "" {
			codecName = iccCodec
		}
		workers := cvWorkers
		if workers == 0 {
			workers = runtime.NumCPU()
		}
		if convertPlanning != nil {
			if stitched || source.Selection().IsMulti() {
				return errNoConvertPlan("a stitched source, --z all or --pyramid all into dicom")
			}
			tile := resolveTileSize(srcL0.TileSize.W, srcL0.TileSize.H, cvTileSize)
			return planDICOM(cmd.Context(), slide, encodedSpecLevels(octaveLevelSpecsFor(srcL0.Size, tile)), codecName, quality, xyb)
		}
		slog.Warn("re-encoding pyramid via engine (lossy) for --to dicom", "codec", codecName, "quality", quality, "tile", cvTileSize)
		md := src.Metadata()
		assoc := src.Associated()
		if cvNoAssociated {
			assoc = nil
		}
		srcRegion := wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: srcL0.Size}
		return runDICOMEngine(cmd.Context(), slide, srcRegion, wsireader.Size{W: srcL0.Size.W, H: srcL0.Size.H},
			codecName, quality, workers, src.Format(), md, assoc,
			dicomwriter.Options{Associated: !cvNoAssociated, L0ImageType: []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"}, Identity: dicomIdentity(md, input), TileOrder: dicomTileOrder(cvTileOrder),
				LossyHistory: lossy.reencoded(false, image.Point{}), AllowXYB: xyb, Slide: dicomSlide(src, input, srcRegion), Carried: dicomCarried(src, input)},
			cvOutput, cvForce, &dicomEngineExtra{xyb: xyb && codecName == "jpegxl", reversible: reversible})
	}

	// --codec jpeg: 1:1 re-encode to JPEG-baseline preserving source tiling.
	// Absent --codec: verbatim frame-copy (a source whose tiles are not a DICOM
	// transfer syntax is rejected by the writer — no silent codec assumptions).
	transform := func(s source.Source) source.Source { return s }
	opts := dicomwriter.Options{Identity: dicomIdentity(src.Metadata(), input), TileOrder: dicomTileOrder(cvTileOrder),
		// Copied as stored (a verbatim copy, or a reversible archive or
		// restore) unless --codec jpeg re-encodes below.
		LossyHistory: lossy.asCopied(),
		// --quality xyb=true labels copied XYB-coded JPEG XL tiles XYB.
		AllowXYB: xyb,
		// A DICOM source's slide coordinates (wsitools#270).
		Slide: dicomSlide(src, input, wsireader.Region{}),
		// Its patient, study, specimen and equipment (wsitools#261).
		Carried: dicomCarried(src, input)}
	if cvArchive != nil {
		// --reversible: each frame archived as reversible JPEG XL, or
		// restored (wsitools#214).
		rs, err := cvArchive.dicomSource(src, opts.TileOrder)
		if err != nil {
			return err
		}
		// Its provenance, and the identity the restore gives back
		// (wsitools#260).
		withDICOMCopyRecords(&opts, src, input, cvArchive, false)
		src = rs
	} else if cvCodec == "jpeg" {
		workers := cvWorkers
		if workers == 0 {
			workers = runtime.NumCPU()
		}
		slog.Warn("re-encoding pyramid to JPEG-baseline (lossy) for --to dicom --codec jpeg",
			"quality", quality)
		// Honor the source's JPEG chroma subsampling (no-op for a non-JPEG source).
		sub := sourceJPEGSubsampling(slide)
		transform = func(s source.Source) source.Source {
			return derivedsource.TranscodeToJPEG(s, quality, workers, sub)
		}
		opts.LossyHistory = lossy.reencoded(false, image.Point{})
	}
	if cvArchive == nil {
		// A DICOM source's provenance, and its levels' Image Type where the
		// frames are copied (wsitools#260).
		withDICOMCopyRecords(&opts, src, input, nil, cvCodec == "jpeg")
	}

	if convertPlanning != nil {
		if source.Selection().IsMulti() {
			return errNoConvertPlan("--z all or --pyramid all into dicom")
		}
		levels := src.Levels()
		if cmd.Flags().Changed("level") {
			if cvDICOMLevel < 0 || cvDICOMLevel >= len(levels) {
				return fmt.Errorf("--level %d: the source has levels 0..%d", cvDICOMLevel, len(levels)-1)
			}
			levels = levels[cvDICOMLevel : cvDICOMLevel+1]
		}
		if cvCodec == "jpeg" {
			return planDICOM(cmd.Context(), slide, encodedSourceLevels(levels), "jpeg", quality, false)
		}
		for _, l := range levels {
			switch l.Compression() {
			case source.CompressionJPEG, source.CompressionJPEG2000, source.CompressionHTJ2K, source.CompressionJPEGXL:
			default:
				return unsupportedOp(fmt.Errorf("level %d: %s tiles aren't a DICOM transfer syntax, so they can't be copied into dicom; add --codec to re-encode", l.Index(), l.Compression()))
			}
		}
		return reportConvertPlan(cmd.Context(), nil, copiedLevels(levels), "", 1, nil, nil)
	}

	if sel := source.Selection(); sel.IsMulti() {
		// --z all / --pyramid all: every plane chosen, each re-encoded
		// alike, as a Z-stack or a series of pyramids.
		pyrs, err := dicomPyramids(src, slide, sel, transform)
		if err != nil {
			return err
		}
		if len(pyrs) == 1 && cmd.Flags().Changed("level") {
			opts.FocalPlanes, opts.FocalPlaneSpacingMicrons = pyrs[0].FocalPlanes, pyrs[0].FocalPlaneSpacingMicrons
			return writeDICOMSingle(pyrs[0].Src, opts, start)
		}
		opts.Associated = !cvNoAssociated
		if err := emitDICOMPyramids(pyrs, opts, cvOutput, cvForce); err != nil {
			return jpegxlColorHint(err)
		}
		reportDICOMDir(start)
		return nil
	}
	emit := transform(src)
	// A source's missing tiles (a sparse DICOM or IFE) stay missing: a level
	// with any is written TILED_SPARSE. One plane only (Options.EmptyTiles).
	opts.EmptyTiles = true
	if cmd.Flags().Changed("level") {
		return jpegxlColorHint(writeDICOMSingle(emit, opts, start))
	}
	opts.Associated = !cvNoAssociated
	return jpegxlColorHint(writeDICOMPyramid(emit, opts, start))
}

// jpegxlColorHint is err with what to do when the writer refused JPEG XL
// tiles it can't label (wsitools#230), as an unsupported operation.
func jpegxlColorHint(err error) error {
	switch {
	case errors.Is(err, dicomwriter.ErrJPEGXLXYB):
		return unsupportedOp(fmt.Errorf("%w; add --quality xyb=true to label them XYB, or --codec jpegxl to re-encode them in RGB", err))
	case errors.Is(err, dicomwriter.ErrJPEGXLColor):
		return unsupportedOp(fmt.Errorf("%w; add --codec jpegxl to re-encode them", err))
	}
	return err
}

// dicomPyramids opens the planes sel chooses (source.WriteGroups) on src's
// slide, each through transform (identity, or a re-encode), as the
// pyramids to write.
func dicomPyramids(src source.Source, slide *wsireader.Slide, sel source.PlaneSelection, transform func(source.Source) source.Source) ([]dicomwriter.Pyramid, error) {
	groups, err := source.WriteGroups(slide, sel)
	if err != nil {
		return nil, err
	}
	var out []dicomwriter.Pyramid
	for _, g := range groups {
		views, err := source.GroupViews(src, g)
		if err != nil {
			return nil, err
		}
		for i := range views {
			views[i] = transform(views[i])
		}
		pyr := dicomwriter.Pyramid{Src: views[g.Nominal]}
		if len(views) > 1 {
			pyr.FocalPlanes, pyr.FocalPlaneSpacingMicrons = views, g.SpacingMicrons
		}
		out = append(out, pyr)
	}
	return out, nil
}

// emitDICOMPyramids writes pyrs into outDir: one pyramid (a Z-stack when it
// has several planes) as emitDICOM does, or several as one series
// (dicomwriter.WriteSeries).
func emitDICOMPyramids(pyrs []dicomwriter.Pyramid, opts dicomwriter.Options, outDir string, force bool) error {
	if len(pyrs) == 1 {
		opts.FocalPlanes, opts.FocalPlaneSpacingMicrons = pyrs[0].FocalPlanes, pyrs[0].FocalPlaneSpacingMicrons
		return emitDICOM(pyrs[0].Src, opts, outDir, force)
	}
	var total int64
	for _, p := range pyrs {
		total += dicomwriter.FrameCount(p.Src, 0, len(p.Src.Levels())-1, len(p.FocalPlanes))
	}
	bar := newTileProgress("writing", total)
	defer bar.Wait()
	opts.OnFrame = bar.Tick
	return emitDICOMDir(outDir, force, func(newWriter func(string) (io.WriteCloser, error)) error {
		if err := dicomwriter.WriteSeries(pyrs, opts, newWriter); err != nil {
			return fmt.Errorf("write DICOM series: %w", err)
		}
		return nil
	})
}

// checkAllZ refuses --z all and --pyramid all where convert can't write
// them (checkMultiPlane). --pyramid all writes every focal plane of every
// pyramid, so it takes no --z but all, and no --level.
func checkAllZ(cmd *cobra.Command) error {
	if cvPyramid == source.AllPyramids {
		if cmd.Flags().Changed("z") && cvZ != source.AllZ {
			return fmt.Errorf("--pyramid all writes every focal plane of every pyramid; drop --z %d", cvZ)
		}
		if cmd.Flags().Changed("level") {
			return fmt.Errorf("--pyramid all writes every pyramid's full pyramid; drop --level")
		}
	}
	if sel := source.Selection(); cvTo == "ome-tiff" && sel.IsMulti() {
		if err := checkOMEMultiPlane(cmd, multiPlaneFlag(sel)); err != nil {
			return err
		}
	}
	return checkMultiPlane(cvTo, cvLossless, cvTileOrder)
}

// multiPlaneFlag names the flag that chose several planes.
func multiPlaneFlag(sel source.PlaneSelection) string {
	if sel.Pyramid == source.AllPyramids {
		return "--pyramid all"
	}
	return "--z all"
}

// checkMultiPlane refuses --z all and --pyramid all (the selection in
// force, source.Selection) where they can't be written: any target but
// DICOM and OME-TIFF, a lossless crop (whose verbatim L0 and decoded raster
// serve one plane), and, for DICOM, a tile order other than row-major (a
// DICOM Z-stack is TILED_FULL). convert, downsample and crop all check it
// once they know their target.
func checkMultiPlane(target string, lossless bool, tileOrderName string) error {
	return unsupportedOp(checkMultiPlaneRefusal(target, lossless, tileOrderName))
}

func checkMultiPlaneRefusal(target string, lossless bool, tileOrderName string) error {
	sel := source.Selection()
	if !sel.IsMulti() {
		return nil
	}
	flag := multiPlaneFlag(sel)
	if target != "dicom" && target != "ome-tiff" {
		return fmt.Errorf("%s: only DICOM and OME-TIFF output hold several planes; %s holds one", flag, target)
	}
	if lossless {
		return fmt.Errorf("%s can't be combined with --lossless yet", flag)
	}
	if o := dicomTileOrder(tileOrderName); target == "dicom" && o != nil && o != tileorder.RowMajor {
		return fmt.Errorf("%s: a DICOM Z-stack is TILED_FULL, whose frames are row-major; drop --tile-order %s", flag, tileOrderName)
	}
	return nil
}

// dicomQuality parses --quality for DICOM output: an integer 1..100
// (default 90), or knobs q=1..100, xyb=true|false (lossy JPEG XL coded
// and labeled XYB, wsitools#230) and reversible=true|false (lossless JPEG
// 2000, wsitools#218).
func dicomQuality() (quality int, xyb bool, err error) {
	quality = 90
	s := strings.TrimSpace(cvQuality)
	if s == "" {
		return quality, false, nil
	}
	if !strings.Contains(s, "=") {
		if quality, err = strconv.Atoi(s); err != nil {
			return 0, false, fmt.Errorf("--quality %q: must be an integer 1..100, or knobs q=N,xyb=true", cvQuality)
		}
	} else {
		for _, kv := range strings.Split(s, ",") {
			k, v, _ := strings.Cut(kv, "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			switch k {
			case "q":
				if quality, err = strconv.Atoi(v); err != nil {
					return 0, false, fmt.Errorf("--quality q=%q: must be an integer 1..100", v)
				}
			case "xyb":
				if xyb, err = strconv.ParseBool(v); err != nil {
					return 0, false, fmt.Errorf("--quality xyb=%q: want true or false", v)
				}
			case "reversible", "lossless":
				// Lossless JPEG 2000 (wsitools#218); read by knobReversible.
				if _, err = strconv.ParseBool(v); err != nil {
					return 0, false, fmt.Errorf("--quality %s=%q: want true or false", k, v)
				}
			default:
				return 0, false, fmt.Errorf("--quality knob %q: DICOM output takes q, xyb and reversible", kv)
			}
		}
	}
	if quality < 1 || quality > 100 {
		return 0, false, fmt.Errorf("--quality must be 1..100")
	}
	return quality, xyb, nil
}

// writeDICOMSingle emits one WSM instance for cvDICOMLevel to the cvOutput file.
func writeDICOMSingle(src source.Source, opts dicomwriter.Options, start time.Time) error {
	f, err := os.Create(cvOutput)
	if err != nil {
		return fmt.Errorf("create %s: %w", cvOutput, err)
	}
	bar := newTileProgress("writing", dicomwriter.FrameCount(src, cvDICOMLevel, cvDICOMLevel, len(opts.FocalPlanes)))
	defer bar.Wait()
	opts.OnFrame = bar.Tick
	if err := dicomwriter.WriteVolumeInstance(f, src, cvDICOMLevel, opts); err != nil {
		f.Close()
		_ = os.Remove(cvOutput)
		return fmt.Errorf("write DICOM instance: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", cvOutput, err)
	}
	if stat, _ := os.Stat(cvOutput); stat != nil {
		slog.Info("convert complete",
			"output", cvOutput, "size", formatBytes(stat.Size()),
			"level", cvDICOMLevel, "elapsed", time.Since(start).Round(time.Millisecond))
		infof("wrote %s (%s, %s)\n", cvOutput, formatBytes(stat.Size()), time.Since(start).Round(time.Millisecond))
	}
	return nil
}

// dicomTileOrder resolves a --tile-order name for the DICOM writer, which
// writes TILED_SPARSE for any order but row-major (wsitools#93). The name was
// validated by checkTileOrderForTarget; an unknown one gives nil (row-major).
func dicomTileOrder(name string) tileorder.OrderStrategy {
	o, err := tileorder.ByName(name)
	if err != nil {
		return nil
	}
	return o
}

// emitDICOM writes a full DICOM-WSM pyramid for src into outDir (one
// level-<n>.dcm per instance, plus associated images). It writes into a temp
// sibling dir and renames into place so a failed run never leaves a partial
// pyramid. Shared by writeDICOMPyramid (convert --to dicom) and the
// downsample/crop DICOM emitters.
func emitDICOM(src source.Source, opts dicomwriter.Options, outDir string, force bool) error {
	if opts.EmptyTiles {
		// Tiles the reader fills in (a Philips TIFF's left-out
		// background) are left out, as missing ones are.
		src = source.BuiltAsMissing(context.Background(), src)
	}
	bar := newTileProgress("writing", dicomwriter.FrameCount(src, 0, len(src.Levels())-1, len(opts.FocalPlanes)))
	defer bar.Wait()
	opts.OnFrame = bar.Tick
	return emitDICOMDir(outDir, force, func(newWriter func(string) (io.WriteCloser, error)) error {
		if err := dicomwriter.WritePyramid(src, opts, newWriter); err != nil {
			return fmt.Errorf("write DICOM pyramid: %w", err)
		}
		return nil
	})
}

// emitDICOMDir runs write with a writer factory that creates <name>.dcm in
// a temp sibling of outDir, then renames the temp dir into place, so a
// failed run never leaves a partial output.
func emitDICOMDir(outDir string, force bool, write func(newWriter func(string) (io.WriteCloser, error)) error) error {
	parent := filepath.Dir(outDir)
	tmp, err := os.MkdirTemp(parent, osutil.TempPrefix+"dcm-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	factory := func(name string) (io.WriteCloser, error) {
		return os.Create(filepath.Join(tmp, name+".dcm"))
	}
	if err := write(factory); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if force {
		if err := os.RemoveAll(outDir); err != nil {
			_ = os.RemoveAll(tmp)
			return fmt.Errorf("remove existing %s: %w", outDir, err)
		}
	}
	if err := osutil.Rename(tmp, outDir); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("finalize %s: %w", outDir, err)
	}
	return nil
}

// writeDICOMPyramid emits the full pyramid into cvOutput (a directory) as
// level-<n>.dcm. It writes into a temp sibling dir and renames into place so a
// failed run never leaves a partial pyramid.
func writeDICOMPyramid(src source.Source, opts dicomwriter.Options, start time.Time) error {
	if err := emitDICOM(src, opts, cvOutput, cvForce); err != nil {
		return err
	}
	reportDICOMDir(start)
	return nil
}

// reportDICOMDir logs and prints what convert wrote into cvOutput.
func reportDICOMDir(start time.Time) {
	entries, _ := os.ReadDir(cvOutput)
	n := 0
	var total int64
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".dcm" {
			n++
			if info, err := e.Info(); err == nil {
				total += info.Size()
			}
		}
	}
	slog.Info("convert complete",
		"output", cvOutput, "instances", n, "size", formatBytes(total),
		"elapsed", time.Since(start).Round(time.Millisecond))
	infof("wrote %s (%d instances, %s, %s)\n", cvOutput, n, formatBytes(total), time.Since(start).Round(time.Millisecond))
}
