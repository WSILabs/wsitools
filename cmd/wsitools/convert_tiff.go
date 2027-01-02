package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/tileorder"

	qualityjpeg "github.com/wsilabs/wsitools/cmd/wsitools/quality/jpeg"
	codec "github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/pipeline"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

// runConvertTIFF dispatches --to svs / tiff / ome-tiff. With --codec
// specified, it invokes the re-encode pipeline via runConvertTIFFReencode.
// Without --codec, tile-copy applies when the source is natively tiled and
// the target container accepts the source codec verbatim.
func runConvertTIFF(cmd *cobra.Command, input, target string, start time.Time) error {
	// --factor / --target-mag: reduce-then-rebuild via runConvertFactor.
	if cvFactor != 1 || cvTargetMag != 0 {
		return runConvertFactor(cmd, input, target, start)
	}
	// --z all / --pyramid all: every chosen plane, copied or re-encoded.
	if target == "ome-tiff" && source.Selection().IsMulti() {
		if convertPlanning != nil {
			return errNoConvertPlan("--z all or --pyramid all")
		}
		return runConvertOMEZ(cmd, input, start)
	}

	src, err := source.Open(input)
	if err != nil {
		return source.OpenFailed(input, err)
	}
	defer src.Close()

	if len(src.Levels()) == 0 {
		return fmt.Errorf("source has no pyramid levels")
	}
	if src, err = keepConvertLevels(src); err != nil {
		return err
	}

	l0 := src.Levels()[0]
	srcCodec := l0.Compression()
	tiled := nativelyTiled(src.Format())

	// Overlapping/stitched source (Ventana BIF) cannot be tile-copied; it must be
	// recomposited via the retile engine. Force the re-encode path (default codec
	// jpeg) and skip tile-copy eligibility.
	if sourceIsOverlapping(src) {
		if convertPlanning != nil {
			return errNoConvertPlan("a stitched source (a BIF, or a Leica SCN of several regions)")
		}
		codecName := cvCodec
		if codecName == "" {
			codecName = "jpeg"
		}
		return runConvertTIFFReencode(cmd, input, target, codecName, cvQuality, cvWorkers, start)
	}

	if cvArchive != nil {
		if err := cvArchive.checkSource(src); err != nil {
			return err
		}
		return runConvertTIFFTileCopy(cmd, src, input, target, start)
	}
	// --icc apply converts the pixels, so the tiles are re-encoded.
	if !source.WriteSRGB() && tileCopyEligible(target, cvCodec, srcCodec, tiled, cvTileSize, l0.TileSize().X) {
		return runConvertTIFFTileCopy(cmd, src, input, target, start)
	}
	if cvKeep != nil {
		return errKeepNeedsCopy(src.Format(), target)
	}
	codecName, cerr := reencodeCodecFor(srcCodec, cvCodec)
	if cerr != nil {
		return cerr
	}
	// Gate the DEFAULTED codec. reencodeCodecFor preserves the source codec when
	// --codec is absent (correct — don't silently switch to jpeg), but convert.go
	// only conformance-checks an *explicit* --codec. Without this, a non-jpeg
	// source (htj2k/avif/webp/jpegxl) into svs re-encoded into a nonconformant,
	// undecodable SVS with no flag. Gate the resolved codec here so a defaulted
	// non-conformant codec errors like an explicit one (or warns under
	// --allow-nonconformant). (#42)
	if cvCodec == "" {
		warn, verr := validateCodec(target, codecName, cvAllowNonconformant)
		if verr != nil {
			// The codec was defaulted from the source, not typed — phrase the error
			// accordingly (validateCodec's message assumes an explicit --codec).
			return fmt.Errorf("source codec %s is non-conformant for --to %s (%s); "+
				"pass --allow-nonconformant to write it anyway, or --codec jpeg to re-encode",
				codecName, target, nonconformantReason(target, codecName))
		}
		if warn != "" {
			fmt.Fprintln(os.Stderr, "warning:", warn)
		}
	}
	extra, err := iccApplyKnobs(input, srcCodec, target)
	if err != nil {
		return err
	}
	return runConvertTIFFReencode(cmd, input, target, codecName, qualityWithKnobs(cvQuality, extra), cvWorkers, start)
}

func runConvertTIFFTileCopy(_ *cobra.Command, src source.Source, input, target string, start time.Time) error {
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("input %s: %w", input, err)
	}
	if !cvForce {
		if _, err := os.Stat(cvOutput); err == nil {
			return outputExists(cvOutput)
		}
	}
	if err := tiffTileCopy(src, input, tiffCopyParams{
		Output: cvOutput, Target: target, BigTIFF: cvBigTIFFFlag, TileOrder: cvTileOrder,
		NoAssociated: cvNoAssociated, AllowNonconformant: cvAllowNonconformant,
		Reversible: cvArchive,
	}); err != nil {
		return err
	}
	stat, _ := os.Stat(cvOutput)
	if stat != nil {
		slog.Info("convert complete",
			"output", cvOutput,
			"size", formatBytes(stat.Size()),
			"elapsed", time.Since(start).Round(time.Millisecond),
		)
		infof("wrote %s (%s, %s)\n", cvOutput, formatBytes(stat.Size()), time.Since(start).Round(time.Millisecond))
	}
	return nil
}

// tiffCopyParams are a TIFF-family tile copy's settings.
type tiffCopyParams struct {
	Output, Target     string
	BigTIFF            string // auto|on|off
	TileOrder          string
	NoAssociated       bool
	AllowNonconformant bool
	// Drops, when set, replaces the tiles it names with its shared blank
	// tiles (sparsify).
	Drops *tileDrops
	// ExtraLevels, when set, writes more pyramid levels after the copied
	// ones (pyramidize).
	ExtraLevels func(*streamwriter.Writer) error
	// StripProvenance names a wsitools command whose provenance is left out
	// of the source's description (pyramidize: depyramidize's).
	StripProvenance string
	// Reversible, when set, recompresses the JPEG tiles as reversible
	// JPEG XL (--reversible).
	Reversible *reversibleArchive
	// KeepProvenance is a record of the source's kept beside Provenance in
	// a generic TIFF's description (tileCopyJob.keepProvenance).
	KeepProvenance string
	// Provenance, when set, is recorded in the output's description
	// (sparsify): an Aperio property, a CommentAnnotation in the OME-XML, or
	// appended to the provenance string.
	Provenance string
}

// tiffTileCopy copies src's tiles verbatim into an SVS, generic TIFF or
// OME-TIFF at p.Output (convert's tile copy; sparsify's write). The caller
// has checked the output path.
func tiffTileCopy(src source.Source, input string, p tiffCopyParams) error {
	target := p.Target
	if p.Reversible == nil {
		if err := checkArchiveCopy(src, target); err != nil {
			return err
		}
	}

	// Validate every level's compression is tile-copyable into the target
	// container, honoring the capability table for non-standard codecs
	// (htj2k/avif/webp/jpegxl now copy verbatim where the container supports them,
	// instead of a blanket "no standard TIFF Compression tag" rejection). (#33)
	var copyWarn string
	for _, lvl := range src.Levels() {
		if p.Reversible != nil {
			break // a JPEG level, archived or restored (checkSource)
		}
		warn, err := checkTileCopyCodec(target, lvl.Compression(), p.AllowNonconformant)
		if err != nil {
			return fmt.Errorf("level %d: %w", lvl.Index(), err)
		}
		copyWarn = warn
	}
	if copyWarn != "" {
		fmt.Fprintln(os.Stderr, "warning:", copyWarn)
	}

	// Resolve the container name: --to svs|tiff|ome-tiff is the user's
	// explicit target, but we pass it through resolveContainer to apply
	// the same SVS-shape override logic that runConvertTIFFReencode uses.
	container := resolveContainer(src.Format(), "", target)

	bigtiffMode := resolveBigTIFFMode(p.BigTIFF, src)

	order, err := tileorder.ByName(p.TileOrder)
	if err != nil {
		return fmt.Errorf("--tile-order: %w", err)
	}
	if convertPlanning != nil && p.Drops == nil && p.ExtraLevels == nil {
		return reportConvertPlan(context.Background(), nil, copiedLevels(src.Levels()), "", 1, nil, nil)
	}

	md := src.Metadata()

	opts := streamwriter.Options{
		BigTIFF:        bigtiffMode,
		ToolsVersion:   Version,
		SourceFormat:   src.Format(),
		FormatName:     container,
		AcceptedOrders: acceptedOrdersForFormat(container),
		DefaultOrder:   order,
		MPPX:           md.MPPX,
		MPPY:           md.MPPY,
		Magnification:  md.Magnification,
		ICCProfile:     md.ICCProfile,
	}
	if md.Make != "" {
		opts.Make = md.Make
	}
	if md.Model != "" {
		opts.Model = md.Model
	}
	if md.Software != "" {
		opts.Software = md.Software
	}
	if !md.AcquisitionDateTime.IsZero() {
		opts.DateTime = md.AcquisitionDateTime
	}
	if container == "ome-tiff" {
		opts.SubResolutionPyramid = true
		opts.SampleFormat = 1
	}

	// ImageDescription handling: each container has its own L0
	// detection signal — SVS needs "Aperio" prefix, OME needs "OME>"
	// suffix. For native source→native target we preserve the source's
	// description verbatim; for cross-format conversion we synthesize a
	// minimal but detection-passing document. Other containers emit a
	// plain wsitools provenance string.
	var srcImageDesc string
	omeSynthetic := false
	l0 := src.Levels()[0]
	srcSoft := strings.TrimSpace(md.Make + " " + md.Model)
	switch container {
	case "svs":
		if src.Format() == string(wsireader.FormatSVS) {
			srcImageDesc = src.SourceImageDescription()
		} else {
			srcImageDesc = SyntheticAperioDescription(
				uint32(l0.Size().X), uint32(l0.Size().Y),
				uint32(l0.TileSize().X), uint32(l0.TileSize().Y),
				0, // Q unknown on tile-copy
				md.MPP, md.Magnification,
				srcSoft,
				"jpeg",
			).Encode()
		}
	case "ome-tiff":
		// The source's own OME-XML only while it still describes the output.
		srcImageDesc, omeSynthetic = omeL0Description(src, p.NoAssociated)
	default:
		opts.ImageDescription = buildProvenanceDesc(src, "tile-copy", md)
		// A copy of an archive keeps its provenance (wsitools#216).
		if prov := reversibleProvenanceOf(src, input); prov != "" && p.Reversible == nil {
			opts.ImageDescription += " " + prov
		}
	}
	if p.StripProvenance != "" {
		srcImageDesc = withoutProvenance(srcImageDesc, p.StripProvenance)
	}
	if r := p.Reversible; r != nil {
		if r.restore {
			srcImageDesc = withoutReversibleProvenance(srcImageDesc)
		} else {
			p.Provenance = reversibleProvenance(r.effort)
		}
	}
	if p.Provenance != "" {
		switch container {
		case "svs":
			srcImageDesc = withAperioProvenance(srcImageDesc, p.Provenance)
		case "ome-tiff":
			srcImageDesc = withOMEProvenance(srcImageDesc, p.Provenance)
		default:
			opts.ImageDescription += " " + joinProvenance(p.KeepProvenance, p.Provenance)
		}
	}

	// SVS Aperio-conformance L0 tags. ImageDepth is always 1 (2D output).
	// YCbCrSubSampling is emitted only for JPEG output, parsed from the
	// actual source tile we copy verbatim ("match what we are writing");
	// with Photometric=2 (RGB) it is informational, so a parse miss simply
	// omits it rather than risking a wrong value.
	if container == "svs" {
		opts.ImageDepth = 1
	}
	// YCbCrSubSampling describes the verbatim JPEG bytes we copy. It is required
	// when the tiles are tagged Photometric=YCbCr (JFIF/Adobe-YCbCr sources); SVS
	// also carries it by Aperio convention even when the photometric is RGB. It
	// is omitted for a non-SVS RGB-tagged JPEG (the tag would be meaningless).
	// Sampled from tile (0,0), independent of the write loop below.
	// A restored slide's tiles are those its archive rebuilds; an archive's
	// are JPEG XL, with none.
	firstJPEG := func() ([]byte, bool) {
		buf := make([]byte, l0.TileMaxSize())
		n, err := l0.TileInto(0, 0, buf)
		return buf[:n], err == nil
	}
	isJPEG := compressionTagFor(l0.Compression()) == tiff.CompressionJPEG && p.Reversible == nil
	if r := p.Reversible; r != nil && r.restore {
		la, err := r.level(l0)
		if err != nil {
			return err
		}
		firstJPEG, isJPEG = la.jpegFirstTile, true
	}
	if isJPEG {
		if tile, ok := firstJPEG(); ok {
			if container == "svs" || jpegTilePhotometric(tile) == codec.PhotometricYCbCr {
				if h, v, ok := qualityjpeg.LumaSampling(tile); ok {
					opts.YCbCrSubSampling = []uint16{h, v}
				}
			}
		}
	}

	w, err := createStream(p.Output, opts)
	if err != nil {
		return fmt.Errorf("create output: %w", err)
	}

	// For SVS output, emitSVSThumbnailAtL0 synthesizes a thumbnail at IFD 1 when
	// the source carries none (ScaledStrips over L0); it needs the opentile slide.
	// Non-SVS containers don't classify IFD 1 positionally, so a nil slide there
	// is harmless (synthesis is gated on container=="svs").
	var slide *wsireader.Slide
	if container == "svs" {
		s, oerr := wsireader.OpenFile(input)
		if oerr != nil {
			w.Abort()
			return fmt.Errorf("open slide for thumbnail synthesis: %w", oerr)
		}
		defer s.Close()
		slide = s
	}
	if err := writeTIFFTileCopy(w, src, rawJP2KTileCopyTag(input, src), container, srcImageDesc, omeSynthetic, omeEditPlan{dropAll: p.NoAssociated}, slide, false, p.Drops, p.Reversible, p.ExtraLevels); err != nil {
		w.Abort()
		return err
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("close output: %w", err)
	}
	return nil
}

// runConvertTIFFReencode is the convert-side entry into the transcode
// re-encode pipeline. It accepts the convert command's flag values
// directly (instead of reading the tc* globals) so convert can drive
// the same code path without flag-name collisions.
func runConvertTIFFReencode(cmd *cobra.Command, input, container, codecName, quality string, workers int, start time.Time) error {
	if _, err := os.Stat(input); err != nil {
		return fmt.Errorf("input %s: %w", input, err)
	}
	if !cvForce {
		if _, err := os.Stat(cvOutput); err == nil {
			return outputExists(cvOutput)
		}
	}

	// --quality is a bare integer (the q knob) or comma-separated k=v knobs
	// (e.g. "q=85,reversible=true"). Codec-specific knobs pass through.
	knobs, err := parseQualityKnobs(quality)
	if err != nil {
		return err
	}
	qualityInt, _ := strconv.Atoi(knobs["q"]) // validated 1..100 by parseQualityKnobs

	// Workers: 0 means GOMAXPROCS.
	if workers == 0 {
		workers = runtime.NumCPU()
	}

	fac, err := codec.Lookup(codecName)
	if err != nil {
		return fmt.Errorf("--codec %q: %w", codecName, err)
	}

	src, slide, err := source.OpenWithSlide(input)
	if err != nil {
		return source.OpenFailed(input, err)
	}
	defer src.Close()

	// Honor the source chroma subsampling on a JPEG re-encode (else forces 4:2:0).
	// Done before the YCbCrSubSampling tag is derived (below) so tag + data agree.
	knobs = withSourceSubsampling(knobs, fac.Name(), slide)
	// Quality floor: when no --quality was given, our default is a floor — honor a
	// source whose own quality is higher (cvQuality=="" ⇒ using the default).
	if cvQuality == "" {
		knobs = withSourceQualityFloor(knobs, slide)
	}

	// container arg from --to; resolveContainer maps it to the canonical name.
	resolvedContainer := resolveContainer(src.Format(), codecName, container)
	bigtiffMode := resolveBigTIFFMode(cvBigTIFFFlag, src)

	order, err := tileorder.ByName(cvTileOrder)
	if err != nil {
		return fmt.Errorf("--tile-order: %w", err)
	}

	md := src.Metadata()

	// Build writer options.
	opts := streamwriter.Options{
		BigTIFF:        bigtiffMode,
		ToolsVersion:   Version,
		SourceFormat:   src.Format(),
		FormatName:     resolvedContainer,
		AcceptedOrders: acceptedOrdersForFormat(resolvedContainer),
		DefaultOrder:   order,
		MPPX:           md.MPPX,
		MPPY:           md.MPPY,
		Magnification:  md.Magnification,
		ICCProfile:     md.ICCProfile,
	}
	if md.Make != "" {
		opts.Make = md.Make
	}
	if md.Model != "" {
		opts.Model = md.Model
	}
	if md.Software != "" {
		opts.Software = md.Software
	}
	if !md.AcquisitionDateTime.IsZero() {
		opts.DateTime = md.AcquisitionDateTime
	}
	if resolvedContainer == "ome-tiff" {
		opts.SubResolutionPyramid = true
		opts.SampleFormat = 1
	}

	// ImageDescription handling (same logic as runConvertTIFFTileCopy).
	var srcImageDesc string
	omeSynthetic := false
	l0 := src.Levels()[0]
	srcSoft := strings.TrimSpace(md.Make + " " + md.Model)
	switch resolvedContainer {
	case "svs":
		if src.Format() == string(wsireader.FormatSVS) {
			srcImageDesc = src.SourceImageDescription()
		} else {
			srcImageDesc = SyntheticAperioDescription(
				uint32(l0.Size().X), uint32(l0.Size().Y),
				uint32(l0.TileSize().X), uint32(l0.TileSize().Y),
				qualityInt,
				md.MPP, md.Magnification,
				srcSoft,
				"jpeg",
			).Encode()
		}
	case "ome-tiff":
		// The source's own OME-XML only while it still describes the output.
		srcImageDesc, omeSynthetic = omeL0Description(src, cvNoAssociated)
	default:
		opts.ImageDescription = buildProvenanceDesc(src, codecName, md)
	}

	// SVS Aperio-conformance L0 tags. ImageDepth is always 1 (2D output).
	// YCbCrSubSampling is probed from the encoder's actual output, so it
	// matches the JPEG bytes we write (and is omitted for non-JPEG codecs).
	if resolvedContainer == "svs" {
		opts.ImageDepth = 1
	}
	// Emit YCbCrSubSampling (530) whenever the codec stores YCbCr (JPEG), so the
	// tag matches the JPEG bytes — required for Photometric=YCbCr tiles to decode
	// correctly in spec-following readers (OpenSlide/ImageScope). The probe
	// returns false (no tag) for non-JPEG codecs, which store RGB.
	if sub, ok := encoderChromaSubsampling(fac, knobs); ok {
		opts.YCbCrSubSampling = sub
	}
	if convertPlanning != nil {
		return planTIFFReencode(cmd.Context(), slide, src, codecName, fac, knobs)
	}

	w, err := createStream(cvOutput, opts)
	if err != nil {
		return fmt.Errorf("create output: %w", err)
	}

	// Lossless transcode must preserve every source level byte-exactly, which the
	// engine's ScaledStrips read cannot guarantee — route it to the per-level
	// path. Probe the encoder for its lossless mode (codec-owned signal).
	losslessTranscode := false
	if probe, perr := fac.NewEncoder(codec.LevelGeometry{TileWidth: 256, TileHeight: 256, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs}); perr == nil {
		losslessTranscode = encoderIsLossless(probe)
		_ = probe.Close()
	}

	if sourceIsOverlapping(src) {
		// Overlapping/stitched source: the retile engine recomposites L0 and
		// derives the pyramid; convertStitchedTIFF emits associated images itself.
		if err := convertStitchedTIFF(cmd.Context(), slide, src, w, resolvedContainer, srcImageDesc, omeEditPlan{dropAll: cvNoAssociated}, omeSynthetic, workers, fac, knobs); err != nil {
			w.Abort()
			return err
		}
	} else if levels, ok := transcodeOctaveLevels(srcLevelDimsFromSlide(slide)); ok && !losslessTranscode {
		// Same-geometry transcode: route through the engine, preserving the
		// source pyramid structure (select-octave). Emits associated itself.
		if err := convertTranscodeTIFF(cmd.Context(), slide, src, w, resolvedContainer, srcImageDesc, omeEditPlan{dropAll: cvNoAssociated}, omeSynthetic, workers, fac, knobs, levels); err != nil {
			w.Abort()
			return err
		}
	} else {
		// Non-engine path (lossless transcode or non-octave-aligned source): a
		// strict 1:1 decode-source-tile→re-encode pipeline that cannot re-tile.
		// Reject a differing --tile-size rather than emit malformed output.
		if srcL0TileW := source.WritePlane(slide).Levels[0].TileSize.W; cvTileSize > 0 && cvTileSize != srcL0TileW {
			w.Abort()
			return fmt.Errorf("--tile-size %d differs from the source tiling (%d) and this path (lossless or non-octave-aligned source) cannot re-tile; omit --tile-size, or use a lossy octave-aligned conversion", cvTileSize, srcL0TileW)
		}
		if err := transcodePyramid(cmd.Context(), src, w, fac, knobs, workers, resolvedContainer, srcImageDesc, omeEditPlan{dropAll: cvNoAssociated}, omeSynthetic, slide); err != nil {
			w.Abort()
			return err
		}

		if !cvNoAssociated {
			if err := writeAssociatedImages(src, w, resolvedContainer, omeSynthetic, omeEditPlan{}); err != nil {
				w.Abort()
				return err
			}
		}
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("close output: %w", err)
	}

	stat, _ := os.Stat(cvOutput)
	if stat != nil {
		slog.Info("convert complete",
			"output", cvOutput,
			"size", formatBytes(stat.Size()),
			"elapsed", time.Since(start).Round(time.Millisecond),
		)
		infof("wrote %s (%s, %s)\n", cvOutput, formatBytes(stat.Size()), time.Since(start).Round(time.Millisecond))
	}
	return nil
}

func resolveContainer(srcFormat, codecName, override string) string {
	if override != "" {
		return override
	}
	if srcFormat == string(wsireader.FormatSVS) && codecName == "jpeg" {
		return "svs"
	}
	return "tiff"
}

// resolveBigTIFFMode maps the CLI --bigtiff flag to a tiff.BigTIFFMode.
// "auto" promotes to BigTIFFOn when the source pixel count exceeds the
// 2 GiB classic-TIFF safety threshold.
func resolveBigTIFFMode(mode string, src source.Source) tiff.BigTIFFMode {
	switch mode {
	case "on":
		return tiff.BigTIFFOn
	case "off":
		return tiff.BigTIFFOff
	}
	// auto: predict output size; promote when > 2 GiB.
	// Estimate ~1 byte per pixel for lossy codecs.
	var total int64
	for _, lvl := range src.Levels() {
		total += int64(lvl.Size().X) * int64(lvl.Size().Y)
	}
	if total > (2 << 30) {
		return tiff.BigTIFFOn
	}
	return tiff.BigTIFFOff
}

// parseQualityKnobs parses the --quality value into codec knobs. It accepts a
// bare integer (the "q" knob) or comma-separated key=value pairs (e.g.
// "q=85,reversible=true" for jpeg2000 lossless). The "q" knob defaults to 85
// (codec standard default) and is range-checked 1..100; codec-specific knobs
// pass through to the encoder.
func parseQualityKnobs(quality string) (map[string]string, error) {
	knobs := map[string]string{"q": "85"}
	if quality != "" {
		if strings.Contains(quality, "=") {
			for _, kv := range strings.Split(quality, ",") {
				k, v, ok := strings.Cut(kv, "=")
				k, v = strings.TrimSpace(k), strings.TrimSpace(v)
				if !ok || k == "" {
					return nil, fmt.Errorf("--quality knob %q: want key=value", kv)
				}
				knobs[k] = v
			}
		} else {
			if _, err := strconv.Atoi(strings.TrimSpace(quality)); err != nil {
				return nil, fmt.Errorf("--quality %q: must be an integer 1..100 or comma-separated k=v knobs", quality)
			}
			knobs["q"] = strings.TrimSpace(quality)
		}
	}
	if n, err := strconv.Atoi(knobs["q"]); err != nil || n < 1 || n > 100 {
		return nil, fmt.Errorf("--quality q must be an integer 1..100, got %q", knobs["q"])
	}
	return knobs, nil
}

func transcodePyramid(ctx context.Context, src source.Source, w *streamwriter.Writer, fac codec.EncoderFactory, knobs map[string]string, workers int, container, srcImageDesc string, plan omeEditPlan, omeSynthetic bool, slide *wsireader.Slide) error {
	var totalTiles int64
	for _, lvl := range src.Levels() {
		g := lvl.Grid()
		totalTiles += int64(g.X) * int64(g.Y)
	}
	bar := newTileProgress("encoding", totalTiles)
	defer bar.Wait()

	for _, lvl := range src.Levels() {
		if err := transcodeLevel(ctx, lvl, w, fac, knobs, workers, container, srcImageDesc, 0, bar); err != nil {
			return fmt.Errorf("level %d: %w", lvl.Index(), err)
		}
		if _, err := emitSVSThumbnailAtL0(src, w, lvl.Index(), container, omeSynthetic, plan, slide); err != nil {
			return err
		}
	}
	return nil
}

// transcodeLevel decodes every tile of lvl and re-encodes it with fac into
// w, keeping the level's size and tiling. series is the streamwriter series
// the level belongs to (a focal plane of a multi-plane OME-TIFF; 0
// otherwise).
func transcodeLevel(ctx context.Context, lvl source.Level, w *streamwriter.Writer, fac codec.EncoderFactory, knobs map[string]string, workers int, container, srcImageDesc string, series int, bar *progressBar) error {
	enc, err := fac.NewEncoder(codec.LevelGeometry{
		TileWidth: lvl.TileSize().X, TileHeight: lvl.TileSize().Y,
		PixelFormat: codec.PixelFormatRGB8,
	}, codec.Quality{Knobs: knobs})
	if err != nil {
		return err
	}
	defer enc.Close()

	spec := streamwriter.LevelSpec{
		ImageWidth:      uint32(lvl.Size().X),
		ImageHeight:     uint32(lvl.Size().Y),
		TileWidth:       uint32(lvl.TileSize().X),
		TileHeight:      uint32(lvl.TileSize().Y),
		Compression:     enc.TIFFCompressionTag(),
		Predictor:       codec.TIFFPredictor(enc),
		Photometric:     enc.TIFFPhotometric(), // YCbCr for JPEG tiles, RGB otherwise
		SamplesPerPixel: 3,
		BitsPerSample:   []uint16{8, 8, 8},
		JPEGTables:      enc.LevelHeader(),
		NewSubfileType:  newSubfileTypeForLevel(lvl.Index(), container),
		WSIImageType:    tiff.WSIImageTypePyramid,
		Series:          series,
	}
	// SVS / OME-TIFF: emit container-shaped ImageDescription on L0.
	if lvl.Index() == 0 && srcImageDesc != "" && (container == "svs" || container == "ome-tiff") {
		spec.ExtraTags = buildL0ImageDescriptionTag(srcImageDesc)
	}
	// NOTE: codec ExtraTIFFTags() currently returns nil for every
	// registered codec and still uses the legacy TIFFTag type from the
	// old writer package. Wiring the codec interface to tiff.RawTag is a
	// future task; the loop is dropped here so this file has zero
	// references to the legacy writer package.

	lh, err := w.AddLevel(spec)
	if err != nil {
		return err
	}

	grid := lvl.Grid()
	tileW := lvl.TileSize().X
	tileH := lvl.TileSize().Y

	sink := func(t pipeline.Tile) error {
		return lh.WriteTile(t.X, t.Y, t.Bytes)
	}

	// Run the ordered drain concurrently with pipeline.Run.
	drainErr := make(chan error, 1)
	go func() {
		for {
			idx, bytes, ok, err := lh.NextReady()
			if err != nil {
				drainErr <- err
				return
			}
			if !ok {
				drainErr <- nil
				return
			}
			if err := lh.WriteTileAtIndex(idx, bytes); err != nil {
				lh.Abort(err)
				drainErr <- err
				return
			}
			bar.Increment()
		}
	}()

	pipeErr := pipeline.Run(ctx, pipeline.Config{
		Workers: workers,
		// Coordinate-only producer: the Process stage decodes each tile by
		// (x,y) via lvl.DecodedTile, which routes through wsireader's
		// level-decode — handling every source compression (LZW / uncompressed
		// / Deflate / JPEG / JP2K / …), not just the JPEG/JP2K a standalone
		// codec-of-bytes decode covers. DecodedTile is safe for concurrent use
		// (ReadAt-based tile reads + a mutex/channel decoder pool), so decode
		// stays parallel across the worker pool.
		Source: func(ctx context.Context, emit func(pipeline.Tile) error) error {
			for ty := 0; ty < grid.Y; ty++ {
				for tx := 0; tx < grid.X; tx++ {
					if err := emit(pipeline.Tile{
						Level: lvl.Index(),
						X:     uint32(tx),
						Y:     uint32(ty),
					}); err != nil {
						return err
					}
				}
			}
			return nil
		},
		Process: func(t pipeline.Tile) (pipeline.Tile, error) {
			img, err := lvl.DecodedTile(int(t.X), int(t.Y))
			if err != nil {
				return pipeline.Tile{}, err
			}
			tileRGB := tightRGB(img)
			encoded, err := enc.EncodeTile(tileRGB, tileW, tileH, nil)
			if err != nil {
				return pipeline.Tile{}, err
			}
			t.Bytes = encoded
			return t, nil
		},
		Sink: sink,
	})

	// Tell the buffer no more tiles will arrive.
	lh.CloseInput()

	// Propagate pipeline error (or wait for drain to finish).
	if pipeErr != nil {
		lh.Abort(pipeErr)
		<-drainErr
		return pipeErr
	}
	return <-drainErr
}

// encoderChromaSubsampling probes the codec by encoding a tiny throwaway
// tile and parsing the chroma subsampling actually present in the bytes it
// produces. Returns ok=false for codecs whose output is not a JPEG (no SOF
// marker) — so YCbCrSubSampling (530) is emitted only for JPEG output, with
// a value that matches what we write rather than an assumed constant.
func encoderChromaSubsampling(fac codec.EncoderFactory, knobs map[string]string) ([]uint16, bool) {
	const probe = 16
	enc, err := fac.NewEncoder(codec.LevelGeometry{
		TileWidth: probe, TileHeight: probe, PixelFormat: codec.PixelFormatRGB8,
	}, codec.Quality{Knobs: knobs})
	if err != nil {
		return nil, false
	}
	defer enc.Close()
	// Pixel content is irrelevant; chroma subsampling is fixed at encoder
	// construction, so an all-zero probe tile reveals the real value.
	out, err := enc.EncodeTile(make([]byte, probe*probe*3), probe, probe, nil)
	if err != nil {
		return nil, false
	}
	if h, v, ok := qualityjpeg.LumaSampling(out); ok {
		return []uint16{h, v}, true
	}
	return nil, false
}

// tightRGB returns the decoded tile's pixels as a tightly packed RGB buffer
// (tileW*tileH*3, no per-row stride padding) — the form the codec EncodeTile
// expects. When the decoder already produced a tight buffer (Stride ==
// Width*3) the backing slice is returned directly; otherwise rows are
// compacted into a fresh buffer.
func tightRGB(img *decoder.Image) []byte {
	rowBytes := img.Width * 3
	if img.Stride == rowBytes {
		return img.Pix[:img.Height*rowBytes]
	}
	out := make([]byte, img.Height*rowBytes)
	for y := 0; y < img.Height; y++ {
		copy(out[y*rowBytes:(y+1)*rowBytes], img.Pix[y*img.Stride:y*img.Stride+rowBytes])
	}
	return out
}

// writeTIFFTileCopy copies src's pyramid into w (verbatim tiles, async drain)
// and writes its associated images per plan. l0Desc is the L0 ImageDescription
// (OME-XML / Aperio header) emitted as an L0-only ExtraTag for svs/ome-tiff.
// Caller owns Create/Close/Abort. Does NOT call w.Abort() on error — returns it.
// jpegTilePhotometric returns the TIFF PhotometricInterpretation that makes a
// verbatim-copied JPEG tile render correctly in libtiff/Aperio readers
// (OpenSlide, ImageScope): YCbCr(6) for a JPEG that holds YCbCr samples (so the
// reader applies YCbCr→RGB), RGB(2) for one that holds RGB samples.
//
// Colorspace is inferred from the JPEG's own markers, mirroring libjpeg, with one
// deliberate deviation: a JFIF APP0 marker MANDATES YCbCr per the JFIF spec, so it
// takes precedence over an Adobe APP14 marker. This matters because opentile's
// abbreviated-tile reconstruction prepends a spurious Adobe transform=0 (RGB)
// marker to tiles that are plainly YCbCr (they also carry JFIF + Y,Cb,Cr SOF IDs
// 1,2,3 and decode as YCbCr) — trusting that Adobe marker would mislabel them RGB.
//
// Precedence: JFIF → YCbCr; else Adobe APP14 transform (0→RGB, 1/2→YCbCr); else
// SOF component IDs 1,2,3 → YCbCr; else RGB. Non-JPEG input falls back to RGB.
func jpegTilePhotometric(tile []byte) uint16 {
	hasJFIF := false
	adobeTransform := -1 // -1 = no Adobe APP14 marker
	sofYCbCr := false    // SOF carries the standard Y,Cb,Cr component IDs 1,2,3
	for i := 0; i+1 < len(tile); {
		if tile[i] != 0xFF {
			i++
			continue
		}
		m := tile[i+1]
		switch {
		case m == 0xFF: // fill byte
			i++
			continue
		case m == 0xD8 || m == 0x01 || (m >= 0xD0 && m <= 0xD7): // SOI/TEM/RSTn: no payload
			i += 2
			continue
		case m == 0xDA || m == 0xD9: // SOS/EOI: header scan done
			i = len(tile)
			continue
		}
		if i+4 > len(tile) {
			break
		}
		ln := int(tile[i+2])<<8 | int(tile[i+3])
		if ln < 2 || i+2+ln > len(tile) {
			break
		}
		seg := tile[i+4 : i+2+ln]
		switch {
		case m == 0xEE && len(seg) >= 12 && string(seg[:5]) == "Adobe":
			adobeTransform = int(seg[11])
		case m == 0xE0 && len(seg) >= 5 && string(seg[:5]) == "JFIF\x00":
			hasJFIF = true
		case (m >= 0xC0 && m <= 0xC3): // SOFn: precision,h,w,ncomp, then ncomp×(id,samp,qt)
			if len(seg) >= 15 && seg[5] == 3 && seg[6] == 1 && seg[9] == 2 && seg[12] == 3 {
				sofYCbCr = true
			}
		}
		i += 2 + ln
	}
	switch {
	case hasJFIF: // JFIF mandates YCbCr (authoritative over a stray Adobe marker)
		return codec.PhotometricYCbCr
	case adobeTransform == 0:
		return codec.PhotometricRGB
	case adobeTransform == 1 || adobeTransform == 2:
		return codec.PhotometricYCbCr
	case sofYCbCr:
		return codec.PhotometricYCbCr
	default:
		return codec.PhotometricRGB
	}
}

// rawJP2KTileCopyTag returns the source L0's raw TIFF Compression (tag 259) when
// it is a JPEG 2000 variant — 33003 (Aperio YCbCr), 33005 (Aperio RGB), or 34712
// (registered) — else 0. A verbatim tile-copy must preserve this exact code so it
// doesn't relabel the colorspace; compressionTagFor collapses every J2K to 33003,
// which would mislabel an RGB (33005) source as YCbCr. (#44)
func rawJP2KTileCopyTag(input string, src source.Source) uint16 {
	levels := src.Levels()
	if len(levels) == 0 || levels[0].Compression() != source.CompressionJPEG2000 {
		return 0
	}
	recs, err := source.WalkIFDs(input)
	if err != nil || len(recs) == 0 {
		return 0
	}
	switch uint16(recs[0].Compression) {
	case tiff.CompressionJPEG2000, tiff.CompressionJPEG2000RGB, 34712:
		return uint16(recs[0].Compression)
	}
	return 0
}

// tileCopyLevelCompression is compressionTagFor, but for a JPEG 2000 level it
// preserves the source's raw J2K tag (srcRawJP2K, 0 if not applicable) so a
// verbatim copy keeps the exact 33003/33005/34712 colorspace signal. (#44)
func tileCopyLevelCompression(c source.Compression, srcRawJP2K uint16) uint16 {
	if c == source.CompressionJPEG2000 && srcRawJP2K != 0 {
		return srcRawJP2K
	}
	return compressionTagFor(c)
}

// writeTIFFTileCopy copies src's pyramid tiles verbatim into w. keepOrder lays
// each level out in the order the source stores it (an associated-image edit
// rebuild, wsitools#86) where the source's order is a known one the container
// accepts; otherwise levels use w's default order (--tile-order).
//
// extra, when set, writes more pyramid levels after the copied ones, before
// the associated images (pyramidize's rebuilt levels).
func writeTIFFTileCopy(w *streamwriter.Writer, src source.Source, srcRawJP2K uint16, container, l0Desc string, omeSynthetic bool, plan omeEditPlan, slide *wsireader.Slide, keepOrder bool, drops *tileDrops, arch *reversibleArchive, extra func(*streamwriter.Writer) error) error {
	bar := newTileProgress("copying", tileCount(src))
	defer bar.Wait()
	if err := copyTIFFLevels(w, src, srcRawJP2K, container, l0Desc, 0, keepOrder, bar, drops, arch, func(level int) error {
		_, err := emitSVSThumbnailAtL0(src, w, level, container, omeSynthetic, plan, slide)
		return err
	}); err != nil {
		return err
	}
	if extra != nil {
		if err := extra(w); err != nil {
			return err
		}
	}
	return writeAssociatedImages(src, w, container, omeSynthetic, plan)
}

// tileCount is the number of tiles in src's levels.
func tileCount(src source.Source) int64 {
	var n int64
	for _, lvl := range src.Levels() {
		g := lvl.Grid()
		n += int64(g.X) * int64(g.Y)
	}
	return n
}

// levelJPEGPhotometric is the photometric for a verbatim copy of lvl's JPEG
// tiles: a level encoded by wsitools (a crop's rebuilt level) knows its own;
// a source's levels share their framing, sampled from level 0 as fallback.
func levelJPEGPhotometric(lvl source.Level, fallback uint16) uint16 {
	if p, ok := lvl.(interface{ TilePhotometric() uint16 }); ok {
		return p.TilePhotometric()
	}
	return fallback
}

// copyTIFFLevels copies src's levels verbatim into w as pyramid series
// series (streamwriter.LevelSpec.Series), ticking bar per tile and calling
// afterLevel after each level. l0Desc, when set, is the ImageDescription of
// the level-0 IFD (SVS / OME-TIFF). drops, when set, names tiles to store as
// the level's shared blank tile instead of copying (sparsify). arch, when
// set, recompresses the JPEG tiles as reversible JPEG XL (--reversible).
func copyTIFFLevels(w *streamwriter.Writer, src source.Source, srcRawJP2K uint16, container, l0Desc string, series int, keepOrder bool, bar *progressBar, drops *tileDrops, arch *reversibleArchive, afterLevel func(level int) error) error {
	levels := src.Levels()
	// A verbatim-copied JPEG tile must be tagged with the photometric matching
	// its own framing (JFIF/Adobe-YCbCr → YCbCr(6); bare/Aperio → RGB(2)).
	// Sampled once from L0's first tile — all levels share the source's framing.
	jpegPhoto := uint16(codec.PhotometricRGB)
	if len(levels) > 0 && compressionTagFor(levels[0].Compression()) == tiff.CompressionJPEG {
		probe := make([]byte, levels[0].TileMaxSize())
		if n, err := levels[0].TileInto(0, 0, probe); err == nil {
			jpegPhoto = jpegTilePhotometric(probe[:n])
		}
	}
	// Tile-copy: emit levels in source order (L0 first).
	for _, orig := range levels {
		photometric := uint16(codec.PhotometricRGB)
		if compressionTagFor(orig.Compression()) == tiff.CompressionJPEG {
			photometric = levelJPEGPhotometric(orig, jpegPhoto)
		}
		// A JPEG level keeps its tiles abbreviated, as stored, with the
		// source's JPEGTables, where the output's reader decodes them so.
		var (
			lvl    source.Level
			tables []byte
			la     *levelArchive
			// kept are an archived level's restore tags, kept by a
			// verbatim copy (wsitools#216).
			kept []tiff.RawTag
		)
		if arch == nil {
			if kept = archivedLevelTags(orig); kept != nil && drops != nil {
				return errArchive("sparsify")
			}
		}
		if arch != nil {
			var err error
			if la, err = arch.level(orig); err != nil {
				return err
			}
			lvl, tables = la.lvl, la.tables
		} else {
			lvl, tables = storedFraming(orig, container == "svs")
			if container == "svs" && tables != nil {
				photometric = svsPhotometric(orig, photometric)
			}
		}
		spec := streamwriter.LevelSpec{
			ImageWidth:      uint32(lvl.Size().X),
			ImageHeight:     uint32(lvl.Size().Y),
			TileWidth:       uint32(lvl.TileSize().X),
			TileHeight:      uint32(lvl.TileSize().Y),
			Compression:     tileCopyLevelCompression(lvl.Compression(), srcRawJP2K),
			Predictor:       source.LevelPredictor(lvl), // verbatim differenced rows keep tag 317
			Photometric:     photometric,
			SamplesPerPixel: 3,
			BitsPerSample:   []uint16{8, 8, 8},
			JPEGTables:      tables,
			NewSubfileType:  newSubfileTypeForLevel(lvl.Index(), container),
			WSIImageType:    tiff.WSIImageTypePyramid,
			Series:          series,
		}
		// SVS / OME-TIFF: emit the container-shaped ImageDescription on L0.
		// SVS needs the "Aperio" prefix; OME needs the "OME>" suffix; both
		// are emitted as L0-only ExtraTags so other IFDs aren't tagged.
		if lvl.Index() == 0 && l0Desc != "" && (container == "svs" || container == "ome-tiff") {
			spec.ExtraTags = buildL0ImageDescriptionTag(l0Desc)
		}
		// An archived level is JPEG XL, keeping what restoring it needs in
		// its private tags; the stored tiles' tables are spliced into each.
		// A restored level is JPEG again, with the source's tables and
		// Photometric those tags kept.
		spec.ExtraTags = append(spec.ExtraTags, kept...)
		switch {
		case la != nil && la.restore:
			spec.Compression = tiff.CompressionJPEG
			spec.Photometric = la.photometric
			spec.JPEGTables = la.tables
		case la != nil:
			spec.Compression = tiff.CompressionJPEGXL
			spec.Photometric = codec.PhotometricRGB
			spec.JPEGTables = nil
			spec.ExtraTags = append(spec.ExtraTags, la.tags...)
		}

		if keepOrder {
			if o := source.StoredOrder(context.Background(), lvl); o != nil && w.AcceptsOrder(o) {
				spec.Order = o
			}
		}

		lh, err := w.AddLevel(spec)
		if err != nil {
			return fmt.Errorf("add level %d: %w", lvl.Index(), err)
		}
		// newShared makes a shared tile from a tile as stored.
		newShared := lh.NewSharedTile
		if la != nil {
			newShared = func(b []byte) (*streamwriter.SharedTile, error) {
				out, err := la.convert(b)
				if err != nil {
					return nil, reversibleError(lvl.Index(), fmt.Errorf("shared tile: %w", err))
				}
				return lh.NewSharedTile(out)
			}
		}
		var blank *streamwriter.SharedTile
		if b := drops.blankFor(lvl.Index()); b != nil {
			if tables != nil {
				// Framed like the stored tiles beside it.
				if b, err = copyBlank(orig, lvl, tables, srcRawJP2K, drops.bg); err != nil {
					return fmt.Errorf("level %d: %w", lvl.Index(), err)
				}
			}
			if blank, err = newShared(b); err != nil {
				return fmt.Errorf("level %d: %w", lvl.Index(), err)
			}
		}

		// Drain the reorder buffer concurrently with the submit loop. The
		// buffer is bounded (capacity ~1024); without a concurrent drainer,
		// WriteTile blocks forever once a level has more tiles than the
		// capacity (deferring the drain to Close deadlocks the submit loop).
		// Mirrors the re-encode path's drain in transcodePyramid.
		drainErr := make(chan error, 1)
		go func() {
			for {
				idx, bytes, ok, err := lh.NextReady()
				if err != nil {
					drainErr <- err
					return
				}
				if !ok {
					drainErr <- nil
					return
				}
				if err := lh.WriteTileAtIndex(idx, bytes); err != nil {
					lh.Abort(err)
					drainErr <- err
					return
				}
			}
		}()

		// The source's shared tiles stay shared, and its missing tiles become
		// the level's white blank (tileSharing).
		share := newTileSharing(context.Background(), lvl, func() ([]byte, error) {
			if (la != nil && la.restore) || kept != nil {
				// An archive stores every tile, as the copy that made it did;
				// a blank made here couldn't be restored.
				return nil, fmt.Errorf("level %d of the reversible JPEG XL archive is missing a tile", lvl.Index())
			}
			return copyBlank(orig, lvl, tables, srcRawJP2K, [3]uint8{255, 255, 255})
		}, newShared)
		// fail aborts the level and waits for its drain to stop.
		fail := func(err error) error {
			lh.Abort(err)
			<-drainErr
			return err
		}
		buf := make([]byte, lvl.TileMaxSize())
		grid := lvl.Grid()
		// An archive reads a batch of tiles, recompresses them together,
		// then writes them in order.
		var batch []archiveTile
		flush := func() error {
			if len(batch) == 0 {
				return nil
			}
			if err := la.archiveBatch(batch, arch.workers); err != nil {
				return reversibleError(lvl.Index(), err)
			}
			for _, t := range batch {
				if err := lh.WriteTile(t.x, t.y, t.data); err != nil {
					return fmt.Errorf("write tile L%d(%d,%d): %w", lvl.Index(), t.x, t.y, err)
				}
				if err := bar.Tick(); err != nil {
					return err
				}
			}
			batch = batch[:0]
			return nil
		}
		// Read in the level's output order, so the reorder buffer never holds
		// or spills a tile (wsitools#86). For a source already stored in that
		// order this is also its file order.
		order := lh.Order()
		for i := 0; i < grid.X*grid.Y; i++ {
			x, y := order.IndexToXY(uint32(i), uint32(grid.X), uint32(grid.Y))
			tx, ty := int(x), int(y)
			var shared *streamwriter.SharedTile
			if blank != nil && drops.dropped(lvl.Index(), tx, ty) {
				shared = blank
			} else if st, ok, err := share.sharedAt(tx, ty, buf); err != nil {
				return fail(fmt.Errorf("read tile L%d(%d,%d): %w", lvl.Index(), tx, ty, err))
			} else if ok {
				shared = st
			}
			n := 0
			if shared == nil {
				var rerr error
				n, rerr = lvl.TileInto(tx, ty, buf)
				switch {
				case errors.Is(rerr, wsireader.ErrSparseTile):
					if shared, rerr = share.missing(); rerr != nil {
						return fail(rerr)
					}
				case rerr != nil:
					return fail(fmt.Errorf("read tile L%d(%d,%d): %w", lvl.Index(), tx, ty, rerr))
				}
			}
			if la != nil && shared == nil {
				batch = append(batch, archiveTile{x: x, y: y, data: append([]byte(nil), buf[:n]...)})
				if len(batch) >= arch.batchSize() {
					if err := flush(); err != nil {
						return fail(err)
					}
				}
				continue
			}
			if la != nil {
				// Written after the tiles read before it.
				if err := flush(); err != nil {
					return fail(err)
				}
			}
			if shared != nil {
				if err := lh.WriteSharedTile(x, y, shared); err != nil {
					return fail(fmt.Errorf("write tile L%d(%d,%d): %w", lvl.Index(), tx, ty, err))
				}
			} else {
				// WriteTile submits asynchronously into a reorder buffer
				// and may reference the slice past return; copy out of the
				// reused tile-read buffer before handing off.
				tile := append([]byte(nil), buf[:n]...)
				if err := lh.WriteTile(uint32(tx), uint32(ty), tile); err != nil {
					return fail(fmt.Errorf("write tile L%d(%d,%d): %w", lvl.Index(), tx, ty, err))
				}
			}
			if err := bar.Tick(); err != nil {
				return fail(err)
			}
		}
		if err := flush(); err != nil {
			return fail(err)
		}
		// Signal end of input; wait for the concurrent drain to finish
		// writing all tiles for this level.
		lh.CloseInput()
		if err := <-drainErr; err != nil {
			return fmt.Errorf("drain level %d: %w", lvl.Index(), err)
		}
		if err := afterLevel(lvl.Index()); err != nil {
			return err
		}
	}
	return nil
}

// omeAssocName maps a wsitools associated-image type to the OME-XML Image Name
// the reader recognizes ("label"/"macro"/"thumbnail"), or "" if the type has
// no OME equivalent and must be omitted from OME output (otherwise the reader
// would mis-classify it as a second pyramid).
func omeAssocName(typ string) string {
	switch typ {
	case "label":
		return "label"
	case "macro", "overview":
		return "macro"
	case "thumbnail":
		return "thumbnail"
	}
	return ""
}

// omeAssociatedSpecs returns the recognized associated images for OME output,
// in src.Associated() order — the SAME order writeAssociatedImages writes them,
// so OME-XML <Image> positions line up with top-level IFD positions. The plan
// applies the same edit as writeAssociatedImages: skip plan.remove, substitute
// (or upsert) plan.replace, or emit nothing when plan.dropAll.
func omeAssociatedSpecs(src source.Source, plan omeEditPlan) []OMEAssoc {
	if plan.dropAll {
		return nil
	}
	var out []OMEAssoc
	replaced := false
	for _, a := range src.Associated() {
		if plan.remove != "" && a.Type() == plan.remove {
			continue
		}
		if plan.replace != "" && a.Type() == plan.replace {
			name := omeAssocName(plan.replace)
			if name == "" {
				slog.Debug("ome: dropping associated image with no OME mapping", "type", plan.replace)
				continue
			}
			out = append(out, OMEAssoc{Name: name, W: plan.spec.Width, H: plan.spec.Height})
			replaced = true
			continue
		}
		name := omeAssocName(a.Type())
		if name == "" {
			slog.Debug("ome: dropping associated image with no OME mapping", "type", a.Type())
			continue
		}
		out = append(out, OMEAssoc{Name: name, W: uint32(a.Size().X), H: uint32(a.Size().Y)})
	}
	// Upsert: plan.replace was not present in the source set.
	if plan.replace != "" && !replaced {
		if name := omeAssocName(plan.replace); name != "" {
			out = append(out, OMEAssoc{Name: name, W: plan.spec.Width, H: plan.spec.Height})
		} else {
			slog.Debug("ome: dropping associated image with no OME mapping", "type", plan.replace)
		}
	}
	return out
}

// emitOneAssociated emits associated image `a` as a single stripped IFD, applying
// the edit plan and the container's classification tags. Returns whether an IFD
// was written (false when the plan removes it, an OME-unmapped type is filtered
// under synthetic OME output, or the codec can't be faithfully copied). The
// caller owns plan.replace bookkeeping (the `replaced` flag) — this helper does
// not track it.
func emitOneAssociated(src source.Source, w *streamwriter.Writer, a source.AssociatedImage, container string, omeSynthetic bool, plan omeEditPlan) (bool, error) {
	if plan.remove != "" && a.Type() == plan.remove {
		return false, nil
	}
	if plan.replace != "" && a.Type() == plan.replace {
		// Under synthetic OME output, an OME-unmapped type emits no <Image>, so
		// it must emit no IFD either (else OME-XML and IFDs desync).
		if container == "ome-tiff" && omeSynthetic && omeAssocName(plan.replace) == "" {
			return false, nil
		}
		if err := w.AddStripped(*plan.spec); err != nil {
			return false, fmt.Errorf("write associated %s: %w", a.Type(), err)
		}
		return true, nil
	}
	if container == "ome-tiff" && omeSynthetic && omeAssocName(a.Type()) == "" {
		return false, nil
	}
	spec, err := faithfulStrippedSpec(a)
	if err != nil {
		if errors.Is(err, errSkipAssociated) {
			slog.Warn("skipping associated", "type", a.Type(), "reason", err)
			return false, nil
		}
		return false, fmt.Errorf("associated %s: %w", a.Type(), err)
	}
	spec.BitsPerSample = []uint16{8, 8, 8}
	spec.NewSubfileType = newSubfileTypeForAssoc(container, a.Type())
	spec.WSIImageType = a.Type()
	// SVS-shaped output: emit Aperio-flavored NewSubfileType via ExtraTags
	// (macro=9, label=1). Clear spec.NewSubfileType so the writer doesn't also
	// emit a default value — EntryBuilder doesn't dedup, so a duplicate tag
	// would corrupt the IFD.
	if container == "svs" {
		switch a.Type() {
		case "macro", "overview":
			spec.NewSubfileType = 0
			spec.ExtraTags = buildSVSMacroExtraTags()
		case "label":
			spec.NewSubfileType = 0
			spec.ExtraTags = buildSVSLabelExtraTags()
		}
	}
	if err := w.AddStripped(spec); err != nil {
		return false, fmt.Errorf("write associated %s: %w", a.Type(), err)
	}
	return true, nil
}

// emitSVSThumbnailAtL0 emits the SVS thumbnail as IFD 1, called right after L0 in
// each level loop. opentile classifies the SVS thumbnail positionally (page 1,
// non-tiled), so on a multi-level slide it must precede L1. No-op unless
// container=="svs" && lvlIndex==0. Honors the plan via emitOneAssociated
// (replace emits plan.spec). Handles the upsert (replace a thumbnail the
// source lacks). An SVS always carries a thumbnail (wsitools#197): when the
// source has none, or it's left out (--no-associated, --drop-associated
// thumbnail), one is rendered from the pyramid. Returns whether an IFD was
// emitted.
func emitSVSThumbnailAtL0(src source.Source, w *streamwriter.Writer, lvlIndex int, container string, omeSynthetic bool, plan omeEditPlan, slide *wsireader.Slide) (bool, error) {
	if container != "svs" || lvlIndex != 0 {
		return false, nil
	}
	if !plan.dropAll {
		for _, a := range src.Associated() {
			if a.Type() == "thumbnail" {
				return emitOneAssociated(src, w, a, container, omeSynthetic, plan)
			}
		}
	}
	// Upsert: source has no thumbnail but the plan replaces (adds) one.
	if plan.replace == "thumbnail" {
		if err := w.AddStripped(*plan.spec); err != nil {
			return false, fmt.Errorf("write thumbnail: %w", err)
		}
		return true, nil
	}
	// Synthesize: SVS classifies the SECOND IFD positionally as the thumbnail
	// (opentile by page index; ImageScope/Aperio strictly so). A source without a
	// thumbnail (IFE, BIF, …), or one left out, would otherwise leave the first reduced pyramid
	// level at IFD 1, where ImageScope mis-reads it as the thumbnail and DROPS it
	// from the pyramid. Genuine Aperio SVS always carries a thumbnail at IFD 1, so
	// render one from L0 to match (longest edge thumbLongSide, baseline JPEG).
	// A crop renders its own, from its region (croppedSource).
	if c, ok := src.(interface{ svsThumbnail() *croppedThumbnail }); ok {
		if t := c.svsThumbnail(); t != nil {
			if err := addCropThumbnailStripped(w, t.jpegBytes, t.w, t.h); err != nil {
				return false, fmt.Errorf("write crop SVS thumbnail: %w", err)
			}
			return true, nil
		}
	}
	if slide != nil {
		l0 := source.WritePlane(slide).Levels[0]
		rect := wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: l0.Size}
		jpegBytes, tw, th, terr := streamCropThumbnail(slide, rect, l0.Size.W, l0.Size.H, synthThumbnailQuality)
		if terr != nil {
			return false, fmt.Errorf("synthesize SVS thumbnail: %w", terr)
		}
		if err := addCropThumbnailStripped(w, jpegBytes, tw, th); err != nil {
			return false, fmt.Errorf("write synthesized SVS thumbnail: %w", err)
		}
		return true, nil
	}
	return false, nil
}

// synthThumbnailQuality is the baseline-JPEG quality for a thumbnail synthesized
// for an SVS whose source carries none. The thumbnail is a small navigation
// preview, so a moderate quality keeps it tiny without visible artifacts.
const synthThumbnailQuality = 80

func writeAssociatedImages(src source.Source, w *streamwriter.Writer, container string, omeSynthetic bool, plan omeEditPlan) error {
	if plan.dropAll {
		return nil
	}
	replaced := false
	for _, a := range src.Associated() {
		if container == "svs" && a.Type() == "thumbnail" {
			if plan.replace == "thumbnail" {
				replaced = true // handled at IFD 1 by emitSVSThumbnailAtL0
			}
			continue
		}
		if plan.replace != "" && a.Type() == plan.replace {
			replaced = true
		}
		if _, err := emitOneAssociated(src, w, a, container, omeSynthetic, plan); err != nil {
			return err
		}
	}
	// Upsert: plan.replace absent from source. Skip OME-unmapped synthetic types
	// and the SVS thumbnail (the latter is upserted at IFD 1 by emitSVSThumbnailAtL0).
	if plan.replace != "" && !replaced &&
		!(container == "ome-tiff" && omeSynthetic && omeAssocName(plan.replace) == "") &&
		!(container == "svs" && plan.replace == "thumbnail") {
		if err := w.AddStripped(*plan.spec); err != nil {
			return fmt.Errorf("write associated %s: %w", plan.replace, err)
		}
	}
	return nil
}

func mapCompressionForOutput(c source.Compression) uint16 {
	switch c {
	case source.CompressionJPEG:
		return tiff.CompressionJPEG
	case source.CompressionLZW:
		return tiff.CompressionLZW
	case source.CompressionJPEG2000:
		return tiff.CompressionJPEG2000
	case source.CompressionDeflate:
		return tiff.CompressionDeflate
	}
	return tiff.CompressionNone
}

// newSubfileTypeForLevel returns the NewSubfileType for a pyramid IFD.
// L0 is non-reduced (0); all other levels are reduced-resolution (1).
// The Aperio convention is the same for SVS-shaped output.
func newSubfileTypeForLevel(idx int, container string) uint32 {
	// Aperio SVS convention: all pyramid IFDs use NewSubfileType=0.
	// Setting the reduced-res bit on L1+ would make wsireader's SVS
	// reader (which follows tifffile's _series_svs algorithm) terminate
	// the baseline walk at L1 and misclassify subsequent pyramid pages
	// as Label/Macro.
	if container == "svs" {
		return 0
	}
	if idx == 0 {
		return 0
	}
	return 1
}

// newSubfileTypeForAssoc returns the default NewSubfileType for an
// associated image. Any associated image is reduced-resolution (1).
// SVS-shaped output adds the Aperio-private macro=9 marker via
// ExtraTags in writeAssociatedImages — that path doesn't need special
// handling here.
func newSubfileTypeForAssoc(container, typ string) uint32 {
	_ = container
	_ = typ
	return 1
}

func buildProvenanceDesc(src source.Source, codecName string, md source.Metadata) string {
	var b strings.Builder
	fmt.Fprintf(&b, "wsi-tools/%s transcode source=%s codec=%s", Version, src.Format(), codecName)
	// mpp= only for square pixels: readers take it for both axes, over the
	// XResolution/YResolution that carry each (wsitools#203).
	if md.MPP > 0 && md.MPPX == md.MPPY {
		fmt.Fprintf(&b, " mpp=%v", md.MPP)
	}
	if md.Magnification > 0 {
		fmt.Fprintf(&b, " mag=%vx", md.Magnification)
	}
	if md.Make != "" || md.Model != "" {
		fmt.Fprintf(&b, " scanner=%q", strings.TrimSpace(md.Make+" "+md.Model))
	}
	if !md.AcquisitionDateTime.IsZero() {
		// Full RFC3339 timestamp (not date-only) so the acquisition TIME survives
		// the round-trip. The standard 306 DateTime tag already carries the full
		// "YYYY:MM:DD HH:MM:SS"; emitting a date-only provenance date here made
		// wsireader override it with a midnight time (wsitools#31).
		fmt.Fprintf(&b, " date=%s", md.AcquisitionDateTime.UTC().Format(time.RFC3339))
	}
	return b.String()
}
