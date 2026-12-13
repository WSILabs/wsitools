package main

// convert_factor.go — runConvertFactor dispatches convert --factor/--target-mag
// for targets that support reduce-then-rebuild (svs, tiff, cog-wsi, ome-tiff).
//
// The SVS path reuses the exact same engine as runDownsample: it calls
// downsampleToSVS, a helper factored out of runDownsample that takes all
// parameters explicitly so both callers can share the body without flag-
// variable collisions.
//
// The TIFF path (downsampleToTIFF) mirrors downsampleToSVS but uses FormatName
// "tiff" and emits scaled MPP / magnification directly from metadata (no Aperio
// ImageDescription mutation).
//
// The COG-WSI path (downsampleToCOGWSI + buildPyramidCOGWSI) routes the same
// reduced L0 + pyramid through the cogwsiwriter instead of the streamwriter.
//
// dispatchDownsampleByTarget is the shared dispatch table used by both
// runConvertFactor (convert --to X --factor N) and runDownsample (format-
// preserving reduce). Both front-ends resolve their flags and call this
// function with explicit parameters — no global flag variables are read here.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"

	codec "github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
	"github.com/wsilabs/wsitools/internal/tiff/tileorder"
)

// downsampleTargetForFormat maps the four writable source formats to their
// matching downsample target string. Returns ("", false) for formats that have
// no writable target (ndpi, philips-tiff, bif, ife, leica-scn, dicom, szi, …).
func downsampleTargetForFormat(format string) (string, bool) {
	switch wsireader.Format(format) {
	case wsireader.FormatSVS:
		return "svs", true
	case wsireader.FormatOMETIFF:
		return "ome-tiff", true
	case wsireader.FormatGenericTIFF:
		return "tiff", true
	case wsireader.FormatCOGWSI:
		return "cog-wsi", true
	case wsireader.FormatDICOM:
		return "dicom", true
	default:
		return "", false
	}
}

// dispatchDownsampleByTarget is the shared dispatch used by both runConvertFactor
// (convert --to X --factor N) and runDownsample (format-preserving reduce).
// All parameters are explicit — no global flag variables are read here.
// qualityStr is the raw --quality string used to resolve the tile encoder's
// codec knobs (empty ⇒ per-codec default). It is threaded explicitly rather than
// read from the convert-global cvQuality so that the format-preserving downsample
// command (which has its own int --quality flag) reaches the encoder correctly.
func dispatchDownsampleByTarget(
	ctx context.Context,
	target, input, output string,
	factor, targetMag, quality, workers int,
	tileOrderName string,
	bigtiffFlag string,
	force, noAssociated bool,
	codecName string,
	qualityStr string,
) error {
	// SVS emitters support jpeg and jpeg2000 only. Reject any other explicit
	// --codec early so the user gets a clear error instead of silent fallback.
	if target == "svs" && codecName != "" && codecName != "jpeg" && codecName != "jpeg2000" {
		return fmt.Errorf("SVS crop/downsample supports jpeg or jpeg2000; use --to tiff for %s", codecName)
	}
	switch target {
	case "svs":
		return downsampleToSVS(ctx, input, output, factor, targetMag, quality, workers, tileOrderName, force, bigtiffFlag, noAssociated, codecName, qualityStr)
	case "tiff":
		return downsampleToTIFF(ctx, input, output, factor, targetMag, quality, workers, tileOrderName, force, bigtiffFlag, noAssociated, codecName, qualityStr)
	case "cog-wsi":
		return downsampleToCOGWSI(ctx, input, output, factor, targetMag, quality, workers, tileOrderName, force, bigtiffFlag, noAssociated, codecName, qualityStr)
	case "ome-tiff":
		return downsampleToOMETIFF(ctx, input, output, factor, targetMag, quality, workers, tileOrderName, force, bigtiffFlag, noAssociated, codecName, qualityStr)
	case "dicom":
		return downsampleToDICOM(ctx, input, output, factor, targetMag, quality, workers, tileOrderName, force, bigtiffFlag, noAssociated, codecName)
	default:
		return fmt.Errorf("--factor for --to %s not yet implemented", target)
	}
}

// runConvertFactor is called by runConvertTIFF when --factor or --target-mag is
// set (factor != 1 or targetMag != 0). Supported targets: svs, tiff, cog-wsi, ome-tiff.
func runConvertFactor(cmd *cobra.Command, input, target string, start time.Time) error {
	// Parse common flags shared by all targets.
	// --factor only scales — when the user gives no --codec, preserve the source
	// codec (jpeg/jpeg2000) rather than forcing jpeg.
	cn := cvCodec
	if cn == "" {
		cn = preservedSourceCodec(input, target)
	}
	var knobs map[string]string
	if cvQuality == "" {
		knobs = codecDefaultKnobs(cn)
		// Quality floor: no --quality → default is a floor; honor a higher-quality source.
		if q := sourceQualityEstimateFor(input); q > qFromKnobs(knobs) {
			knobs["q"] = strconv.Itoa(q)
		}
	} else {
		var qerr error
		knobs, qerr = parseQualityKnobs(cvQuality)
		if qerr != nil {
			return qerr
		}
	}
	quality := qFromKnobs(knobs)
	workers := cvWorkers
	if workers == 0 {
		workers = runtime.NumCPU()
	}

	return dispatchDownsampleByTarget(
		cmd.Context(),
		target,
		input,
		cvOutput,
		cvFactor,
		cvTargetMag,
		quality,
		workers,
		cvTileOrder,
		cvBigTIFFFlag,
		cvForce,
		cvNoAssociated,
		cn,
		cvQuality,
	)
}

// downsampleToSVS is the shared reduce-then-rebuild body used by both
// runConvertFactor (convert --to svs --factor N) and (eventually) runDownsample.
// All parameters are explicit — no global flag variables are read here.
// codecName selects the tile encoder (empty ⇒ jpeg); jpeg2000 is also supported.
func downsampleToSVS(
	ctx context.Context,
	input, output string,
	factor, targetMag int,
	quality, workers int,
	tileOrderName string,
	force bool,
	bigtiffFlag string,
	noAssociated bool,
	codecName string,
	qualityStr string,
) error {
	if quality < 1 || quality > 100 {
		return fmt.Errorf("--quality must be in [1, 100], got %d", quality)
	}
	if workers < 1 {
		workers = 1
	}
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	if !force {
		if _, err := os.Stat(output); err == nil {
			return fmt.Errorf("output exists (use --force to overwrite): %s", output)
		}
	}
	absIn, _ := filepath.Abs(input)
	absOut, _ := filepath.Abs(output)
	if absIn == absOut {
		return fmt.Errorf("input and output paths are the same")
	}

	// Resolve codec: empty codecName → jpeg. qualityStr carries the raw --quality
	// string (knobs); when empty, resolveTransformCodec seeds the per-codec default.
	fac, knobs, resolvedCodec, rerr := resolveTransformCodec(codecName, qualityStr)
	if rerr != nil {
		return rerr
	}

	src, err := wsireader.OpenFile(input)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer src.Close()

	// Resolve source MPP and magnification. Prefer the source's Aperio
	// ImageDescription (SVS sources) so AppMag/MPP and every scanner property
	// round-trip verbatim via MutateForDownsample; fall back to opentile
	// metadata for any other source, mirroring the tiff/ome-tiff/cog-wsi
	// siblings. A non-SVS source has no Aperio document to mutate, so its
	// output description is synthesized below.
	var srcMPP, srcMag float64
	rawDesc, _ := source.ReadSourceImageDescription(input)
	desc, descErr := ParseImageDescription(rawDesc)
	svsSource := src.Format() == wsireader.FormatSVS && descErr == nil
	if svsSource {
		srcMPP = desc.MPP
		srcMag = desc.AppMag
	} else {
		md := src.Metadata()
		srcMPP = md.MPP.X
		srcMag = md.Magnification
	}

	// Resolve --target-mag if set.
	if targetMag > 0 {
		if srcMag <= 0 {
			return fmt.Errorf("--target-mag set but source AppMag is unknown/zero")
		}
		ratio := srcMag / float64(targetMag)
		f := int(ratio + 0.0001)
		if !isValidFactor(f) || float64(f) != ratio {
			return fmt.Errorf("source AppMag %g / target %d = %g is not a valid power-of-2 in {2,4,8,16}", srcMag, targetMag, ratio)
		}
		factor = f
	}
	if !isValidFactor(factor) {
		return fmt.Errorf("--factor must be one of {2,4,8,16}, got %d", factor)
	}

	// Compute output L0 dimensions.
	srcL0 := src.Levels()[0]
	srcW := srcL0.Size.W
	srcH := srcL0.Size.H
	outW := srcW / factor
	outH := srcH / factor
	if outW <= 0 || outH <= 0 {
		return fmt.Errorf("output L0 dimensions degenerate: %dx%d (factor %d too large)", outW, outH, factor)
	}

	// Scaled output metadata: MPP grows by factor, magnification shrinks by it.
	outMPP := srcMPP * float64(factor)
	outMag := srcMag / float64(factor)

	// Build the output Aperio ImageDescription. An SVS source's description is
	// mutated in place (preserving every scanner property); any other source
	// gets a synthetic Aperio-shaped document so the output still re-detects as
	// SVS — the same fallback convert --to svs uses for non-SVS sources.
	var imageDesc string
	if svsSource {
		desc.MutateForDownsample(factor, uint32(outW), uint32(outH))
		setAperioCodecDescriptor(desc, resolvedCodec)
		imageDesc = desc.Encode()
	} else {
		md := src.Metadata()
		srcSoft := strings.TrimSpace(md.ScannerManufacturer + " " + md.ScannerModel)
		outTile := resolveTileSize(srcL0.TileSize.W, cvTileSize)
		imageDesc = SyntheticAperioDescription(
			uint32(outW), uint32(outH),
			uint32(outTile), uint32(outTile),
			quality,
			outMPP, outMag,
			srcSoft,
			resolvedCodec,
		).Encode()
	}

	// Predict BigTIFF need.
	var bigtiffMode tiff.BigTIFFMode
	switch bigtiffFlag {
	case "on":
		bigtiffMode = tiff.BigTIFFOn
	case "off":
		bigtiffMode = tiff.BigTIFFOff
	default: // "auto" or ""
		if predictBigTIFFNeeded(srcL0, src.Levels(), factor) {
			bigtiffMode = tiff.BigTIFFOn
		} else {
			bigtiffMode = tiff.BigTIFFOff
		}
	}

	order, err := tileorder.ByName(tileOrderName)
	if err != nil {
		return fmt.Errorf("--tile-order: %w", err)
	}

	// Open writer.
	w, err := streamwriter.Create(output, streamwriter.Options{
		BigTIFF:          bigtiffMode,
		ImageDescription: imageDesc,
		ToolsVersion:     Version,
		SourceFormat:     string(src.Format()),
		FormatName:       "svs",
		AcceptedOrders:   acceptedOrdersForFormat("svs"),
		DefaultOrder:     order,
		MPPX:             outMPP,
		MPPY:             outMPP,
		Magnification:    outMag,
		ICCProfile:       src.ICCProfile(),
		YCbCrSubSampling: engineYCbCrSubSampling(fac, knobs, src),
	})
	if err != nil {
		return fmt.Errorf("create writer: %w", err)
	}

	closed := false
	defer func() {
		if !closed {
			w.Abort()
		}
	}()

	if ctx == nil {
		ctx = context.Background()
	}

	// Segregate associated images: thumbnail between L0 and L1; label then
	// macro/overview at the end — mirrors runDownsample exactly.
	var thumbnail, label, macro wsireader.AssociatedImage
	if !noAssociated {
		for _, a := range src.AssociatedImages() {
			switch a.Type() {
			case "thumbnail":
				thumbnail = a
			case "label":
				label = a
			case "macro", "overview":
				macro = a
			}
		}
	}

	postL0Hook := func() error {
		if thumbnail == nil {
			return nil
		}
		return writeOneAssociated(w, thumbnail)
	}

	if err := buildPyramid(ctx, src, w, factor, fac, knobs, workers, postL0Hook); err != nil {
		return fmt.Errorf("build pyramid: %w", err)
	}

	if label != nil {
		if err := writeOneAssociated(w, label); err != nil {
			return fmt.Errorf("write associated label: %w", err)
		}
	}
	if macro != nil {
		if err := writeOneAssociated(w, macro); err != nil {
			return fmt.Errorf("write associated macro/overview: %w", err)
		}
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("close writer: %w", err)
	}
	closed = true

	var outSizeStr string
	if fi, err := os.Stat(output); err == nil {
		outSizeStr = formatBytes(fi.Size())
	}
	infof("wrote %s (%s)\n", output, outSizeStr)
	return nil
}

// downsampleToTIFF is the reduce-then-rebuild body for convert --to tiff --factor N.
// It mirrors downsampleToSVS but uses FormatName="tiff" and emits scaled
// MPPX/MPPY/Magnification from the parsed Aperio ImageDescription (no Aperio
// ImageDescription mutation — plain TIFF output carries no Aperio metadata).
// codecName selects the tile encoder (empty ⇒ jpeg).
func downsampleToTIFF(
	ctx context.Context,
	input, output string,
	factor, targetMag int,
	quality, workers int,
	tileOrderName string,
	force bool,
	bigtiffFlag string,
	noAssociated bool,
	codecName string,
	qualityStr string,
) error {
	if quality < 1 || quality > 100 {
		return fmt.Errorf("--quality must be in [1, 100], got %d", quality)
	}
	if workers < 1 {
		workers = 1
	}
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	if !force {
		if _, err := os.Stat(output); err == nil {
			return fmt.Errorf("output exists (use --force to overwrite): %s", output)
		}
	}
	absIn, _ := filepath.Abs(input)
	absOut, _ := filepath.Abs(output)
	if absIn == absOut {
		return fmt.Errorf("input and output paths are the same")
	}

	src, err := wsireader.OpenFile(input)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer src.Close()

	// Resolve source MPP and magnification — prefer the Aperio ImageDescription
	// (SVS sources) so that AppMag/MPP are preserved verbatim; fall back to
	// opentile metadata for all other formats.
	var srcMPPX, srcMPPY, srcMag float64
	rawDesc, _ := source.ReadSourceImageDescription(input)
	desc, descErr := ParseImageDescription(rawDesc)
	if descErr == nil {
		srcMPPX = desc.MPP
		srcMPPY = desc.MPP
		srcMag = desc.AppMag
	} else {
		md := src.Metadata()
		srcMPPX = md.MPP.X
		srcMPPY = md.MPP.Y
		srcMag = md.Magnification
	}

	// Resolve --target-mag if set.
	if targetMag > 0 {
		if srcMag <= 0 {
			return fmt.Errorf("--target-mag set but source AppMag is unknown/zero")
		}
		ratio := srcMag / float64(targetMag)
		f := int(ratio + 0.0001)
		if !isValidFactor(f) || float64(f) != ratio {
			return fmt.Errorf("source AppMag %g / target %d = %g is not a valid power-of-2 in {2,4,8,16}", srcMag, targetMag, ratio)
		}
		factor = f
	}
	if !isValidFactor(factor) {
		return fmt.Errorf("--factor must be one of {2,4,8,16}, got %d", factor)
	}

	srcL0 := src.Levels()[0]
	srcW := srcL0.Size.W
	srcH := srcL0.Size.H
	outW := srcW / factor
	outH := srcH / factor
	if outW <= 0 || outH <= 0 {
		return fmt.Errorf("output L0 dimensions degenerate: %dx%d (factor %d too large)", outW, outH, factor)
	}

	// Scale metadata: MPP grows by factor, magnification shrinks by factor.
	mppX := srcMPPX * float64(factor)
	mppY := srcMPPY * float64(factor)
	mag := srcMag / float64(factor)

	var bigtiffMode tiff.BigTIFFMode
	switch bigtiffFlag {
	case "on":
		bigtiffMode = tiff.BigTIFFOn
	case "off":
		bigtiffMode = tiff.BigTIFFOff
	default: // "auto" or ""
		if predictBigTIFFNeeded(srcL0, src.Levels(), factor) {
			bigtiffMode = tiff.BigTIFFOn
		} else {
			bigtiffMode = tiff.BigTIFFOff
		}
	}

	order, err := tileorder.ByName(tileOrderName)
	if err != nil {
		return fmt.Errorf("--tile-order: %w", err)
	}

	// Resolve codec: empty codecName → jpeg. qualityStr carries the raw --quality
	// string (knobs); when empty, resolveTransformCodec seeds the per-codec default.
	fac, knobs, resolvedCodec, err := resolveTransformCodec(codecName, qualityStr)
	if err != nil {
		return fmt.Errorf("--codec: %w", err)
	}

	// Build a wsi-tools provenance ImageDescription so the generictiff reader
	// can recover Magnification and MPP on re-open (wsireader's generictiff
	// format reads both fields from the "wsi-tools/<v> … mag=…x mpp=…" string).
	imageDesc := fmt.Sprintf("wsi-tools/%s transcode source=%s codec=%s mpp=%v mag=%vx",
		Version, src.Format(), resolvedCodec, mppX, mag)

	w, err := streamwriter.Create(output, streamwriter.Options{
		BigTIFF:          bigtiffMode,
		ImageDescription: imageDesc,
		ToolsVersion:     Version,
		SourceFormat:     string(src.Format()),
		FormatName:       "tiff",
		AcceptedOrders:   acceptedOrdersForFormat("tiff"),
		DefaultOrder:     order,
		MPPX:             mppX,
		MPPY:             mppY,
		Magnification:    mag,
		ICCProfile:       src.ICCProfile(),
		YCbCrSubSampling: engineYCbCrSubSampling(fac, knobs, src),
	})
	if err != nil {
		return fmt.Errorf("create writer: %w", err)
	}

	closed := false
	defer func() {
		if !closed {
			w.Abort()
		}
	}()

	if ctx == nil {
		ctx = context.Background()
	}

	// For plain TIFF output there is no SVS-shaped IFD ordering requirement;
	// pass no postL0Hook and write associated images at the end.
	if err := buildPyramid(ctx, src, w, factor, fac, knobs, workers, nil); err != nil {
		return fmt.Errorf("build pyramid: %w", err)
	}

	if !noAssociated {
		for _, a := range src.AssociatedImages() {
			if err := writeOneAssociated(w, a); err != nil {
				return fmt.Errorf("write associated %s: %w", a.Type(), err)
			}
		}
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("close writer: %w", err)
	}
	closed = true

	var outSizeStr string
	if fi, err := os.Stat(output); err == nil {
		outSizeStr = formatBytes(fi.Size())
	}
	infof("wrote %s (%s)\n", output, outSizeStr)
	return nil
}

// downsampleToCOGWSI is the reduce-then-rebuild body for convert --to cog-wsi --factor N.
// It routes the reduced L0 + pyramid through the cogwsiwriter with scaled metadata.
// codecName selects the tile encoder (empty ⇒ jpeg).
func downsampleToCOGWSI(
	ctx context.Context,
	input, output string,
	factor, targetMag int,
	quality, workers int,
	tileOrderName string,
	force bool,
	bigtiffFlag string,
	noAssociated bool,
	codecName string,
	qualityStr string,
) error {
	if quality < 1 || quality > 100 {
		return fmt.Errorf("--quality must be in [1, 100], got %d", quality)
	}
	if workers < 1 {
		workers = 1
	}
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	if !force {
		if _, err := os.Stat(output); err == nil {
			return fmt.Errorf("output exists (use --force to overwrite): %s", output)
		}
	}
	absIn, _ := filepath.Abs(input)
	absOut, _ := filepath.Abs(output)
	if absIn == absOut {
		return fmt.Errorf("input and output paths are the same")
	}

	src, err := wsireader.OpenFile(input)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer src.Close()

	// Resolve source MPP and magnification — prefer the Aperio ImageDescription
	// (SVS sources) so that AppMag/MPP are preserved verbatim; fall back to
	// opentile metadata for all other formats.
	var srcMPPX, srcMPPY, srcMag float64
	rawDescCOG, _ := source.ReadSourceImageDescription(input)
	descCOG, descErrCOG := ParseImageDescription(rawDescCOG)
	if descErrCOG == nil {
		srcMPPX = descCOG.MPP
		srcMPPY = descCOG.MPP
		srcMag = descCOG.AppMag
	} else {
		md := src.Metadata()
		srcMPPX = md.MPP.X
		srcMPPY = md.MPP.Y
		srcMag = md.Magnification
	}

	if targetMag > 0 {
		if srcMag <= 0 {
			return fmt.Errorf("--target-mag set but source AppMag is unknown/zero")
		}
		ratio := srcMag / float64(targetMag)
		f := int(ratio + 0.0001)
		if !isValidFactor(f) || float64(f) != ratio {
			return fmt.Errorf("source AppMag %g / target %d = %g is not a valid power-of-2 in {2,4,8,16}", srcMag, targetMag, ratio)
		}
		factor = f
	}
	if !isValidFactor(factor) {
		return fmt.Errorf("--factor must be one of {2,4,8,16}, got %d", factor)
	}

	srcL0 := src.Levels()[0]
	srcW := srcL0.Size.W
	srcH := srcL0.Size.H
	outW := srcW / factor
	outH := srcH / factor
	if outW <= 0 || outH <= 0 {
		return fmt.Errorf("output L0 dimensions degenerate: %dx%d (factor %d too large)", outW, outH, factor)
	}

	mppX := srcMPPX * float64(factor)
	mppY := srcMPPY * float64(factor)
	mag := srcMag / float64(factor)

	// Resolve codec: empty codecName → jpeg. qualityStr carries the raw --quality
	// string (knobs); when empty, resolveTransformCodec seeds the per-codec default.
	cogFac, cogKnobs, _, err := resolveTransformCodec(codecName, qualityStr)
	if err != nil {
		return fmt.Errorf("--codec: %w", err)
	}

	bigTIFFMode, err := parseBigTIFFFlag(bigtiffFlag)
	if err != nil {
		// bigtiffFlag may be "auto" (from default) — parseBigTIFFFlag handles that.
		// If it's empty, treat as auto.
		if bigtiffFlag == "" {
			bigTIFFMode = cogwsiwriter.BigTIFFAuto
		} else {
			return err
		}
	}

	order, err := tileorder.ByName(tileOrderName)
	if err != nil {
		return fmt.Errorf("--tile-order: %w", err)
	}

	w, err := cogwsiwriter.Create(output, cogwsiwriter.Options{
		BigTIFF:      bigTIFFMode,
		ToolsVersion: Version,
		DefaultOrder: order,
		Metadata: cogwsiwriter.Metadata{
			MPPX:            mppX,
			MPPY:            mppY,
			Magnification:   mag,
			ICCProfile:      src.ICCProfile(),
			SourceFormat:    string(src.Format()),
			SourceImageDesc: fmt.Sprintf("wsitools/%s convert --factor %d source=%s", Version, factor, src.Format()),
		},
	})
	if err != nil {
		return fmt.Errorf("create writer: %w", err)
	}

	aborted := false
	defer func() {
		if !aborted {
			return
		}
		w.Abort()
	}()

	if ctx == nil {
		ctx = context.Background()
	}

	if err := buildPyramidCOGWSI(ctx, src, w, factor, cogFac, cogKnobs, workers); err != nil {
		aborted = true
		return fmt.Errorf("build pyramid: %w", err)
	}

	if !noAssociated {
		for _, a := range src.AssociatedImages() {
			spec, err := faithfulCOGWSISpecOT(a)
			if err != nil {
				if errors.Is(err, errSkipAssociated) {
					slog.Warn("skipping associated image", "type", a.Type(), "reason", err)
					continue
				}
				aborted = true
				return err
			}
			if err := addCOGWSIAssociatedOrSkip(w, spec, string(a.Type())); err != nil {
				aborted = true
				return err
			}
		}
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("close writer: %w", err)
	}

	var outSizeStr string
	if fi, err := os.Stat(output); err == nil {
		outSizeStr = formatBytes(fi.Size())
	}
	infof("wrote %s (%s)\n", output, outSizeStr)
	return nil
}

// downsampleToOMETIFF is the reduce-then-rebuild body for convert --to ome-tiff --factor N.
// It mirrors downsampleToTIFF but emits a conformant OME-XML ImageDescription on L0
// (PhysicalSizeX/Y = scaled MPP) and uses the OME-TIFF streamwriter options
// (SubResolutionPyramid=true, SampleFormat=1). Associated images are filtered to
// recognized OME types (label/macro/thumbnail) so the OME-XML Image list stays
// consistent with the written IFDs.
// codecName selects the tile encoder (empty ⇒ jpeg).
func downsampleToOMETIFF(
	ctx context.Context,
	input, output string,
	factor, targetMag int,
	quality, workers int,
	tileOrderName string,
	force bool,
	bigtiffFlag string,
	noAssociated bool,
	codecName string,
	qualityStr string,
) error {
	if quality < 1 || quality > 100 {
		return fmt.Errorf("--quality must be in [1, 100], got %d", quality)
	}
	if workers < 1 {
		workers = 1
	}
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	if !force {
		if _, err := os.Stat(output); err == nil {
			return fmt.Errorf("output exists (use --force to overwrite): %s", output)
		}
	}
	absIn, _ := filepath.Abs(input)
	absOut, _ := filepath.Abs(output)
	if absIn == absOut {
		return fmt.Errorf("input and output paths are the same")
	}

	src, err := wsireader.OpenFile(input)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer src.Close()

	// Resolve source MPP and magnification — prefer the Aperio ImageDescription
	// (SVS sources) so that AppMag/MPP are preserved verbatim; fall back to
	// opentile metadata for all other formats.
	var srcMPPX, srcMPPY, srcMag float64
	rawDescOME, _ := source.ReadSourceImageDescription(input)
	descOME, descErrOME := ParseImageDescription(rawDescOME)
	if descErrOME == nil {
		srcMPPX = descOME.MPP
		srcMPPY = descOME.MPP
		srcMag = descOME.AppMag
	} else {
		md := src.Metadata()
		srcMPPX = md.MPP.X
		srcMPPY = md.MPP.Y
		srcMag = md.Magnification
	}

	// Resolve --target-mag if set.
	if targetMag > 0 {
		if srcMag <= 0 {
			return fmt.Errorf("--target-mag set but source AppMag is unknown/zero")
		}
		ratio := srcMag / float64(targetMag)
		f := int(ratio + 0.0001)
		if !isValidFactor(f) || float64(f) != ratio {
			return fmt.Errorf("source AppMag %g / target %d = %g is not a valid power-of-2 in {2,4,8,16}", srcMag, targetMag, ratio)
		}
		factor = f
	}
	if !isValidFactor(factor) {
		return fmt.Errorf("--factor must be one of {2,4,8,16}, got %d", factor)
	}

	srcL0 := src.Levels()[0]
	srcW := srcL0.Size.W
	srcH := srcL0.Size.H
	outW := srcW / factor
	outH := srcH / factor
	if outW <= 0 || outH <= 0 {
		return fmt.Errorf("output L0 dimensions degenerate: %dx%d (factor %d too large)", outW, outH, factor)
	}

	// Scale metadata: MPP grows by factor, magnification shrinks by factor.
	mppX := srcMPPX * float64(factor)
	mppY := srcMPPY * float64(factor)
	mag := srcMag / float64(factor)

	var bigtiffMode tiff.BigTIFFMode
	switch bigtiffFlag {
	case "on":
		bigtiffMode = tiff.BigTIFFOn
	case "off":
		bigtiffMode = tiff.BigTIFFOff
	default: // "auto" or ""
		if predictBigTIFFNeeded(srcL0, src.Levels(), factor) {
			bigtiffMode = tiff.BigTIFFOn
		} else {
			bigtiffMode = tiff.BigTIFFOff
		}
	}

	order, err := tileorder.ByName(tileOrderName)
	if err != nil {
		return fmt.Errorf("--tile-order: %w", err)
	}

	// Build associated-image specs for OME-XML: only recognized types
	// (label/macro/thumbnail) are listed so IFD positions stay consistent.
	var omeAssocs []OMEAssoc
	if !noAssociated {
		for _, a := range src.AssociatedImages() {
			name := omeAssocName(string(a.Type()))
			if name == "" {
				continue
			}
			omeAssocs = append(omeAssocs, OMEAssoc{Name: name, W: uint32(a.Size().W), H: uint32(a.Size().H)})
		}
	}

	// Resolve codec: empty codecName → jpeg. qualityStr carries the raw --quality
	// string (knobs); when empty, resolveTransformCodec seeds the per-codec default.
	omeFac, omeKnobs, _, err := resolveTransformCodec(codecName, qualityStr)
	if err != nil {
		return fmt.Errorf("--codec: %w", err)
	}

	// Build OME-XML with reduced L0 dimensions, scaled MPP, and scaled
	// magnification so wsireader's OME reader populates md.Magnification.
	omeMD := src.Metadata() // wsireader.Metadata (Scanner* field names)
	omeXML := SyntheticOMEDescriptionWithMag(
		uint32(outW), uint32(outH),
		mppX, mppY, mag,
		"Image", string(src.Format()),
		OMEIdentity{Make: omeMD.ScannerManufacturer, Model: omeMD.ScannerModel, SerialNumber: omeMD.ScannerSerial, Acquired: omeMD.AcquisitionDateTime},
		omeAssocs,
	)

	w, err := streamwriter.Create(output, streamwriter.Options{
		BigTIFF:              bigtiffMode,
		ImageDescription:     omeXML,
		ToolsVersion:         Version,
		SourceFormat:         string(src.Format()),
		FormatName:           "ome-tiff",
		AcceptedOrders:       acceptedOrdersForFormat("ome-tiff"),
		DefaultOrder:         order,
		MPPX:                 mppX,
		MPPY:                 mppY,
		Magnification:        mag,
		ICCProfile:           src.ICCProfile(),
		YCbCrSubSampling:     engineYCbCrSubSampling(omeFac, omeKnobs, src),
		SubResolutionPyramid: true,
		SampleFormat:         1,
	})
	if err != nil {
		return fmt.Errorf("create writer: %w", err)
	}

	closed := false
	defer func() {
		if !closed {
			w.Abort()
		}
	}()

	if ctx == nil {
		ctx = context.Background()
	}

	// Build pyramid using the shared reduce-then-rebuild path (no postL0Hook
	// needed for OME-TIFF; associated images follow after all pyramid levels).
	if err := buildPyramid(ctx, src, w, factor, omeFac, omeKnobs, workers, nil); err != nil {
		return fmt.Errorf("build pyramid: %w", err)
	}

	// Write associated images filtered to recognized OME types (consistent
	// with omeAssocs above so IFD count matches OME-XML Image list).
	if !noAssociated {
		for _, a := range src.AssociatedImages() {
			if omeAssocName(string(a.Type())) == "" {
				continue
			}
			if err := writeOneAssociated(w, a); err != nil {
				return fmt.Errorf("write associated %s: %w", a.Type(), err)
			}
		}
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("close writer: %w", err)
	}
	closed = true

	var outSizeStr string
	if fi, err := os.Stat(output); err == nil {
		outSizeStr = formatBytes(fi.Size())
	}
	infof("wrote %s (%s)\n", output, outSizeStr)
	return nil
}

// downsampleToDICOM is the reduce-then-rebuild body for both
// `convert --to dicom --factor N` and `downsample --factor N <dicom>`. It
// materializes a reduced L0 raster, wraps it (plus box-halved lowers) as a
// derived source.Source, and emits a DICOM-WSM pyramid directory. tileOrderName
// and bigtiffFlag are accepted for dispatch-signature uniformity and ignored
// (DICOM has no TIFF tile order / BigTIFF).
func downsampleToDICOM(ctx context.Context, input, output string, factor, targetMag, quality, workers int, tileOrderName string, force bool, bigtiffFlag string, noAssociated bool, codecName string) error {
	_ = tileOrderName
	_ = bigtiffFlag
	if workers < 1 {
		workers = 1
	}
	if quality < 1 || quality > 100 {
		return fmt.Errorf("--quality must be in [1, 100], got %d", quality)
	}
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	if !force {
		if _, err := os.Stat(output); err == nil {
			return fmt.Errorf("output exists (use --force to overwrite): %s", output)
		}
	}

	absIn, _ := filepath.Abs(input)
	absOut, _ := filepath.Abs(output)
	if absIn == absOut {
		return fmt.Errorf("input and output paths are the same")
	}

	src, slide, err := source.OpenWithSlide(input)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer src.Close()
	md := src.Metadata()
	identity := dicomIdentity(md, input)

	// Resolve --target-mag against the source magnification, then validate.
	srcMag := md.Magnification
	if targetMag > 0 {
		if srcMag <= 0 {
			return fmt.Errorf("--target-mag set but source magnification is unknown/zero")
		}
		ratio := srcMag / float64(targetMag)
		f := int(ratio + 0.0001)
		if !isValidFactor(f) || float64(f) != ratio {
			return fmt.Errorf("source mag %g / target %d = %g is not a valid power-of-2 in {2,4,8,16}", srcMag, targetMag, ratio)
		}
		factor = f
	}
	if !isValidFactor(factor) {
		return fmt.Errorf("--factor must be one of {2,4,8,16}, got %d", factor)
	}

	srcL0 := slide.Levels()[0]
	outW := srcL0.Size.W / factor
	outH := srcL0.Size.H / factor
	if outW <= 0 || outH <= 0 {
		return fmt.Errorf("output L0 dimensions degenerate: %dx%d (factor %d too large)", outW, outH, factor)
	}

	// Scale metadata: MPP grows by factor, magnification shrinks by it.
	if md.MPPX != 0 {
		md.MPPX *= float64(factor)
	}
	if md.MPPY != 0 {
		md.MPPY *= float64(factor)
	}
	if md.MPP != 0 {
		md.MPP *= float64(factor)
	}
	if md.Magnification != 0 {
		md.Magnification /= float64(factor)
	}

	assoc := src.Associated()
	if noAssociated {
		assoc = nil
	}

	srcRegion := wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: srcL0.Size}
	if err := runDICOMEngine(ctx, slide, srcRegion, wsireader.Size{W: outW, H: outH}, codecName, quality, workers, src.Format(), md, assoc, dicomwriter.Options{
		Associated:  !noAssociated,
		L0ImageType: []string{"DERIVED", "PRIMARY", "VOLUME", "RESAMPLED"},
		Identity:    identity,
	}, output, force); err != nil {
		return err
	}
	infof("wrote %s\n", output)
	return nil
}

// buildPyramidCOGWSI streams the reduced-resolution pyramid into a
// cogwsiwriter.Writer via the retile engine. It mirrors buildPyramid (which
// targets streamwriter.Writer) but has no postL0Hook (COG-WSI layout has no
// SVS-style interleaved thumbnail IFD).
//
// fac+knobs select the tile encoder; pass jpegcodec.Factory{}+{"q":strconv.Itoa(quality)}
// for the default JPEG path.
func buildPyramidCOGWSI(ctx context.Context, src *wsireader.Slide, w *cogwsiwriter.Writer, factor int, fac codec.EncoderFactory, knobs map[string]string, workers int) error {
	srcL0 := src.Levels()[0]
	srcSize := wsireader.Size{W: srcL0.Size.W, H: srcL0.Size.H}
	outL0 := wsireader.Size{W: srcSize.W / factor, H: srcSize.H / factor}
	if outL0.W <= 0 || outL0.H <= 0 {
		return fmt.Errorf("output L0 dimensions degenerate: %dx%d (factor %d too large)", outL0.W, outL0.H, factor)
	}
	outTile := resolveTileSize(srcL0.TileSize.W, cvTileSize)
	// Preserve source ratios when the factor aligns with a source octave; else full octave.
	levels := octaveLevelSpecsFor(outL0, outTile)
	if dl, ok := downsampleSelectOctaveLevels(srcLevelDimsFromSlide(src), outL0.W, outL0.H, outTile, factor); ok {
		levels = dl
	}
	return buildEnginePyramidCOGWSI(ctx, src, w, wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: srcSize}, outL0, levels, outTile, fac, knobs, workers)
}

// buildEnginePyramidCOGWSI streams srcRegion through the retile engine into a
// cogwsiwriter.Writer at outL0 (octave-floored levels). The codec is selected
// by fac+knobs; Compression is derived from enc.TIFFCompressionTag(). It mirrors
// buildEnginePyramid but targets COG-WSI (no postL0Hook; no SVS thumbnail IFD).
// Shared by downsample (full-L0 region) and crop (rect region, identity).
// `levels` is the full engine chain (may contain Intermediate octaves for a
// select-octave pyramid); only non-intermediate levels become output IFDs.
func buildEnginePyramidCOGWSI(ctx context.Context, slide *wsireader.Slide, w *cogwsiwriter.Writer, srcRegion wsireader.Region, outL0 wsireader.Size, levels []retile.LevelSpec, outTile int, fac codec.EncoderFactory, knobs map[string]string, workers int) error {
	knobs = withSourceSubsampling(knobs, fac.Name(), slide) // honor source chroma subsampling
	enc, err := fac.NewEncoder(codec.LevelGeometry{
		TileWidth: outTile, TileHeight: outTile, PixelFormat: codec.PixelFormatRGB8,
	}, codec.Quality{Knobs: knobs})
	if err != nil {
		return fmt.Errorf("new encoder: %w", err)
	}
	defer enc.Close()

	var emitted []retile.LevelSpec
	for _, ls := range levels {
		if !ls.Intermediate {
			emitted = append(emitted, ls)
		}
	}

	handles := make([]*cogwsiwriter.LevelHandle, len(emitted))
	for e := range emitted {
		h, err := w.AddLevel(cogwsiwriter.LevelSpec{
			ImageWidth: uint32(emitted[e].Width), ImageHeight: uint32(emitted[e].Height),
			TileWidth: uint32(outTile), TileHeight: uint32(outTile),
			Compression: enc.TIFFCompressionTag(), Predictor: codec.TIFFPredictor(enc), Photometric: enc.TIFFPhotometric(),
			SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8},
			JPEGTables: enc.LevelHeader(),
			IsL0:       e == 0,
		})
		if err != nil {
			return fmt.Errorf("add level %d: %w", e, err)
		}
		handles[e] = h
	}

	sink := newCogwsiSink(handles, emitted)
	return runEngineRetile(ctx, slide, srcRegion, outL0, levels, &codecTileEncoder{enc: enc, tileW: outTile, tileH: outTile}, sink, workers)
}

// buildPyramidFromRasterCOGWSI encodes an in-memory RGB888 L0 raster into a
// cogwsiwriter pyramid, box-halving between levels via halveRaster. nLevels is
// the total level count (L0 included). Shared by buildPyramidCOGWSI (downsample)
// and cropToCOGWSI.
func buildPyramidFromRasterCOGWSI(ctx context.Context, w *cogwsiwriter.Writer, l0 []byte, l0W, l0H, nLevels, outTile int, fac codec.EncoderFactory, knobs map[string]string) error {
	currentRaster := l0
	currentW, currentH := l0W, l0H
	for outLvl := 0; outLvl < nLevels; outLvl++ {
		if err := encodeAndWriteLevelCOGWSI(ctx, w, currentRaster, currentW, currentH, outTile, outLvl == 0, fac, knobs); err != nil {
			return fmt.Errorf("level %d: %w", outLvl, err)
		}
		if outLvl < nLevels-1 {
			var herr error
			currentRaster, currentW, currentH, herr = halveRaster(currentRaster, currentW, currentH)
			if herr != nil {
				return fmt.Errorf("Box halving level %d→%d: %w", outLvl, outLvl+1, herr)
			}
			if currentW == 0 || currentH == 0 {
				break
			}
		}
	}
	return nil
}

// encodeAndWriteLevelCOGWSI encodes one pyramid level into 256×256 JPEG tiles
// and writes them row-major into a cogwsiwriter level handle.
// cogwsiwriter.WriteTile enforces strict row-major order, so we encode and
// write sequentially in (ty, tx) order.
func encodeAndWriteLevelCOGWSI(ctx context.Context, w *cogwsiwriter.Writer, raster []byte, levelW, levelH, outTile int, isL0 bool, fac codec.EncoderFactory, knobs map[string]string) error {
	// Codec-agnostic: encode with the requested factory (source codec on the
	// lossless-crop path) and take Compression/Photometric/header from the encoder
	// (see encodeAndWriteLevel). knobs carry q + jpeg subsampling.
	enc, err := fac.NewEncoder(codec.LevelGeometry{
		TileWidth:   outTile,
		TileHeight:  outTile,
		PixelFormat: codec.PixelFormatRGB8,
	}, codec.Quality{Knobs: knobs})
	if err != nil {
		return fmt.Errorf("new encoder: %w", err)
	}
	defer enc.Close()

	tables := enc.LevelHeader()
	spec := cogwsiwriter.LevelSpec{
		ImageWidth:      uint32(levelW),
		ImageHeight:     uint32(levelH),
		TileWidth:       uint32(outTile),
		TileHeight:      uint32(outTile),
		Compression:     enc.TIFFCompressionTag(),
		Predictor:       codec.TIFFPredictor(enc),
		Photometric:     enc.TIFFPhotometric(),
		SamplesPerPixel: 3,
		BitsPerSample:   []uint16{8, 8, 8},
		JPEGTables:      tables,
		IsL0:            isL0,
	}
	h, err := w.AddLevel(spec)
	if err != nil {
		return fmt.Errorf("AddLevel: %w", err)
	}

	tilesX := (levelW + outTile - 1) / outTile
	tilesY := (levelH + outTile - 1) / outTile

	for ty := 0; ty < tilesY; ty++ {
		for tx := 0; tx < tilesX; tx++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			raw, err := extractTileFromRaster(raster, levelW, levelH, tx, ty, outTile)
			if err != nil {
				return fmt.Errorf("extract tile (%d,%d): %w", tx, ty, err)
			}
			compressed, err := enc.EncodeTile(raw, outTile, outTile, nil)
			if err != nil {
				return fmt.Errorf("encode tile (%d,%d): %w", tx, ty, err)
			}
			if err := h.WriteTile(uint32(tx), uint32(ty), compressed); err != nil {
				return fmt.Errorf("write tile (%d,%d): %w", tx, ty, err)
			}
		}
	}
	return nil
}
