package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

var (
	cvOutput       string
	cvTo           string
	cvForce        bool
	cvBigTIFFFlag  string
	cvNoAssociated bool
	cvDropAssoc    []string
	cvDescription  string
	cvTileOrder    string
	cvCodec        string
	cvQuality      string
	cvWorkers      int

	cvTileSize   int
	cvDZIOverlap int
	cvDZIFormat  string

	cvLossless bool
	cvICC      string

	cvFactor    int
	cvPyramid   int
	cvZ         int
	cvTargetMag int

	cvRect  string
	cvRectX int
	cvRectY int
	cvRectW int
	cvRectH int

	cvAllowNonconformant bool
)

var convertCmd = &cobra.Command{
	Use:   "convert [--to <target>] -o <output> [flags] <input>",
	Short: "Convert a WSI: change container and/or transform (crop, downsample, re-encode)",
	Long: `Convert is the unified one-pass transform. It changes the container
(--to cog-wsi|svs|tiff|ome-tiff|dzi|szi|dicom|bif|ife) and/or transforms the
pixels — crop a region (--rect), downsample (--factor/--target-mag), and
re-encode tiles (--codec/--quality) — composing any subset in a single
decode-rebuild pass. --to is optional: omitted, the output container is
the source format (format-preserving transform).

With no transform flags and no codec change, convert is a lossless
tile-copy: compressed tile bytes are copied verbatim into the new
container, no decode or re-encode. For natively-tiled sources (SVS,
Philips, OME-tiled, BIF, IFE, generic-TIFF, COG-WSI, SZI, single-image
Leica-SCN) the source's tile bytes appear verbatim in the destination.
For stripped sources (NDPI, OME-OneFrame) the file has no tile bytes;
wsireader synthesizes JPEG tiles deterministically from MCU-aligned
sub-regions, so the output is reproducible byte-for-byte (the bytes are
wsireader's synthesized tiles, not source strip bytes).

--rect with --lossless crops without re-encoding level 0: the rect is
snapped out to the source's tile grid and that block of level-0 tiles is
copied verbatim into the target; the smaller levels are re-encoded from
it. The target must be able to carry the source's tiles (for example,
JPEG or JPEG 2000 into svs/dicom, JPEG into bif, 256px JPEG/AVIF into
ife); otherwise it is refused with the reason.

The focused single-axis verbs — crop, downsample, transcode — are the
same machinery surfaced one axis at a time.

Examples:

  wsitools convert --to cog-wsi -o slide.cog.tiff slide.svs
  wsitools convert --to dicom --rect 0,0,8192,8192 --factor 2 -o out slide.svs
  wsitools convert --to cog-wsi --rect 0,0,8192,8192 --lossless -o crop.tiff slide.svs
  wsitools convert --codec jpeg2000 -o slide.j2k.svs slide.svs`,
	Args: cobra.ExactArgs(1),
	RunE: runConvert,
}

func init() {
	convertCmd.Flags().StringVarP(&cvOutput, "output", "o", "", "output file path (required)")
	convertCmd.Flags().StringVar(&cvTo, "to", "", "conversion target ("+strings.Join(convertTargets, "|")+")")
	convertCmd.Flags().BoolVarP(&cvForce, "force", "f", false, "overwrite output if it exists")
	convertCmd.Flags().StringVar(&cvBigTIFFFlag, "bigtiff", "auto", "auto|on|off")
	convertCmd.Flags().BoolVar(&cvNoAssociated, "no-associated", false, "skip label/macro/thumbnail/overview")
	addDropAssociatedFlag(convertCmd.Flags(), &cvDropAssoc)
	addDescriptionFlag(convertCmd.Flags(), &cvDescription)
	addReversibleFlag(convertCmd.Flags(), &cvReversible)
	convertCmd.Flags().StringVar(&cvTileOrder, "tile-order", "row-major",
		"Tile emission order within each level (row-major|column-major|hilbert|morton). "+
			"COG-WSI / TIFF / OME-TIFF / IFE / DICOM accept all of them (DICOM writes "+
			"TILED_SPARSE for an order other than row-major); SVS, BIF, DZI and SZI "+
			"accept row-major only.")
	convertCmd.Flags().StringVar(&cvCodec, "codec", "", "output tile codec (jpeg|jpeg2000|jpegxl|avif|webp|htj2k, or lossless lzw|deflate|none; jpeg|png for dzi|szi); absent = tile-copy when eligible")
	convertCmd.Flags().StringVar(&cvQuality, "quality", "", "codec quality (codec-specific; comma-separated k=v knobs accepted)")
	addPlaneFlags(convertCmd, &cvPyramid, &cvZ)
	addICCFlag(convertCmd, &cvICC)
	convertCmd.Flags().IntVar(&cvWorkers, "workers", 0, "pipeline workers (0 = GOMAXPROCS)")
	convertCmd.Flags().BoolVar(&cvLossless, "lossless", false, "copy source level-0 tiles verbatim: with --to dzi|szi, the JPEG base tiles; with --rect and another target, the tile-snapped crop (smaller levels re-encoded)")
	convertCmd.Flags().IntVar(&cvFactor, "factor", 1, "downsample factor for any --to target (1 = no scaling; one of {2,4,8,16})")
	convertCmd.Flags().IntVar(&cvTargetMag, "target-mag", 0, "alternative to --factor: derive factor from source AppMag")
	convertCmd.Flags().IntVar(&cvTileSize, "tile-size", 0, "output tile size in pixels (0 = match source)")
	convertCmd.Flags().IntVar(&cvDZIOverlap, "dzi-overlap", 1, "DZI/SZI tile overlap pixels on each side")
	convertCmd.Flags().StringVar(&cvDZIFormat, "dzi-format", "jpeg", "DZI/SZI tile codec: jpeg or png")
	convertCmd.Flags().BoolVar(&cvAllowNonconformant, "allow-nonconformant", false, "write a valid-but-non-readable output (e.g. non-jpeg OME-TIFF) with a warning")
	registerRectFlags(convertCmd)
	_ = convertCmd.Flags().MarkDeprecated("dzi-format", "use --codec jpeg|png")
	_ = convertCmd.MarkFlagRequired("output")
	rootCmd.AddCommand(convertCmd)
}

func runConvert(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	input := args[0]
	start := time.Now()

	if err := assertRGB8Source(input); err != nil {
		return err
	}
	if err := selectPlane(input, cvPyramid, cvZ); err != nil {
		return err
	}
	defer source.SelectPlane(source.DefaultSelection)
	resetDrop, err := applyDropAssociated(cvDropAssoc, cvNoAssociated)
	if err != nil {
		return err
	}
	defer resetDrop()
	resetDesc, err := applyDescription(cvDescription)
	if err != nil {
		return err
	}
	defer resetDesc()
	resetICC, err := applyICC(input, cvICC)
	if err != nil {
		return err
	}
	defer resetICC()

	if cvFactor != 1 || cvTargetMag != 0 {
		if cvFactor != 1 && !isValidFactor(cvFactor) {
			return fmt.Errorf("--factor must be one of {2,4,8,16}, got %d", cvFactor)
		}
	}

	// Infer --to from the source format when the flag is absent.
	if cvTo == "" {
		f, err := wsireader.OpenFile(input)
		if err != nil {
			return source.OpenFailed(input, err)
		}
		if err := source.CheckBrightfield(f); err != nil {
			_ = f.Close()
			return source.OpenFailed(input, err)
		}
		srcFormat := string(f.Format())
		_ = f.Close()
		resolved, err := resolveConvertTarget(cvTo, srcFormat)
		if err != nil {
			return err
		}
		cvTo = resolved
	}

	if err := checkTileOrderForTarget(cvTo, cvTileOrder); err != nil {
		return err
	}
	if err := checkTileSizeForTarget(cvTo, cvTileSize); err != nil {
		return err
	}
	if err := checkDescriptionTarget(cvTo); err != nil {
		return err
	}
	if err := checkSquarePixels(input, cvTo); err != nil {
		return err
	}
	if err := checkAllZ(cmd); err != nil {
		return err
	}
	if err := checkKeepLevels(cmd); err != nil {
		return err
	}
	if cvArchive, err = checkReversible(cmd, input, cvTo); err != nil {
		return err
	}
	defer func() { cvArchive = nil }()
	if err := checkICCApplyConvert(); err != nil {
		return err
	}

	codecSet := cmd.Flags().Changed("codec")
	if cvLossless && !isDeepZoom(cvTo) {
		// --rect --lossless copies the snapped level-0 tile block verbatim into
		// any target that can carry the source's tiles (wsitools#80). Without
		// --rect, a plain convert already copies tiles when it can.
		if !rectFlagsSet(cmd) {
			return fmt.Errorf("--lossless with --to %s needs --rect (a whole-slide convert already copies tiles verbatim when it can)", cvTo)
		}
		if codecSet {
			return fmt.Errorf("--lossless copies the source's level-0 tiles and re-encodes the smaller levels in the source's codec; drop --codec")
		}
	}
	if isDeepZoom(cvTo) {
		// DZI/SZI: --codec (or the deprecated --dzi-format) selects the tile
		// format; validated to jpeg|png by the resolver in runConvertDZI/SZI.
		if _, err := resolveDZIFormat(cvCodec, codecSet, cvDZIFormat); err != nil {
			return err
		}
	}

	if cvCodec != "" {
		warn, verr := validateCodec(cvTo, cvCodec, cvAllowNonconformant)
		if verr != nil {
			return verr
		}
		if warn != "" {
			fmt.Fprintln(os.Stderr, "warning:", warn)
		}
	}

	// --dry-run: each path's own report, told apart by "kind" (wsitools#215,
	// #133): --reversible's, a --rect crop's (crop's plan, through runCrop
	// below), or the general one, into the TIFF family or DICOM, which each
	// converter reports after its own checks (convertPlanning).
	if cvJSON && !cvDryRun {
		return withCode(codeUsage, "", errors.New("--json needs --dry-run"))
	}
	if cvDryRun {
		switch {
		case cvArchive != nil:
			return runReversibleDryRun(cmd.Context(), cmd.OutOrStdout(), input, cvTo, cvArchive)
		case !rectFlagsSet(cmd):
			if !convertPlanTarget(cvTo) {
				return errNoConvertPlan("--to " + cvTo + " (the dry run covers svs, tiff, ome-tiff, cog-wsi and dicom)")
			}
			convertPlanning = &convertPlanReq{kind: "convert", json: cvJSON, input: input, output: cvOutput, container: cvTo, stdout: cmd.OutOrStdout()}
			defer func() { convertPlanning = nil }()
		case isDeepZoom(cvTo) || (cvTo == "ife" && !cvLossless):
			return withCode(codeUsage, "", errors.New("--dry-run reports a --rect crop (not into dzi, szi, or ife without --lossless), a --reversible archive, "+
				"or a convert into svs, tiff, ome-tiff, cog-wsi or dicom (wsitools#133)"))
		default:
			cropDryRun, cropJSON = true, cvJSON
			defer func() { cropDryRun, cropJSON = false, false }()
		}
	}

	if rectFlagsSet(cmd) && !isDeepZoom(cvTo) {
		if cvTo == "ife" && !cvLossless {
			// IFE has its own driver (engine-backed); it resolves --rect itself.
			// A lossless crop goes through runCrop, which snaps the rect to the
			// tile grid first.
			return runConvertIFE(cmd, input, start)
		}
		if err := validateRectCombo(true, cvFactor, cvTargetMag, cvCodec, cvTo); err != nil {
			return err
		}
		f, err := wsireader.OpenFile(input)
		if err != nil {
			return source.OpenFailed(input, err)
		}
		if err := source.CheckBrightfield(f); err != nil {
			_ = f.Close()
			return source.OpenFailed(input, err)
		}
		factor, ferr := resolveFactor(source.FromSlide(f, input), input, cvFactor, cvTargetMag)
		_ = f.Close()
		if ferr != nil {
			return ferr
		}
		rx, ry, rw, rh, err := resolveRectValues(cmd, cvRect, cvRectX, cvRectY, cvRectW, cvRectH)
		if err != nil {
			return err
		}
		return runCrop(cmd.Context(), input, cvOutput, rx, ry, rw, rh,
			qualityIntForConvert(), cvWorkers, factor, cvTileOrder, cvBigTIFFFlag, cvForce, cvNoAssociated, cvLossless, cvTo, cvCodec, cvQuality, start)
	}

	// Refuse overlapping/stitched sources (BIF) → per-tile targets, which can't
	// composite them (dzi/szi exempt — they use the streaming descent). A reduce
	// to bif composites through its temporary TIFF (bif_reduce.go), so it's exempt.
	bifReduce := cvTo == "bif" && (cvFactor != 1 || cvTargetMag != 0)
	if !bifReduce {
		if err := guardStitchedSource(input, cvTo); err != nil {
			return err
		}
	}

	if cvTo == "" {
		return fmt.Errorf("internal: --to unresolved")
	}
	run := convertRunner(cvTo)
	if run == nil {
		return fmt.Errorf("--to %q: unknown target (%s)", cvTo, strings.Join(convertTargets, "|"))
	}
	return run(cmd, input, start)
}

// convertTargets is every convert --to target: the flag's help, the
// unknown-target error and `capabilities` all list these, and
// TestConvertTargetsHaveRunners keeps it equal to convertRunner's cases.
var convertTargets = []string{"cog-wsi", "svs", "tiff", "ome-tiff", "dzi", "szi", "dicom", "bif", "ife"}

// isDeepZoom reports a Deep Zoom target (dzi, szi). They cut their own
// tiles: --rect and --lossless are handled by their writers rather than by
// runCrop, and --lossless there copies JPEG base tiles of the whole slide.
func isDeepZoom(target string) bool { return target == "dzi" || target == "szi" }

// convertRunner returns the writer for a convert --to target, or nil for an
// unknown one.
func convertRunner(target string) func(cmd *cobra.Command, input string, start time.Time) error {
	switch target {
	case "cog-wsi":
		return runConvertCOGWSI
	case "svs", "tiff", "ome-tiff":
		return func(cmd *cobra.Command, input string, start time.Time) error {
			return runConvertTIFF(cmd, input, target, start)
		}
	case "dzi":
		return runConvertDZI
	case "szi":
		return runConvertSZI
	case "dicom":
		return func(cmd *cobra.Command, input string, start time.Time) error {
			if cvFactor != 1 || cvTargetMag != 0 {
				if cmd.Flags().Changed("level") {
					return fmt.Errorf("--factor/--target-mag and --level are mutually exclusive (--factor emits the full reduced pyramid)")
				}
				return runConvertFactor(cmd, input, "dicom", start)
			}
			return runConvertDICOM(cmd, input, start)
		}
	case "bif":
		return func(cmd *cobra.Command, input string, start time.Time) error {
			if cvTileSize > 0 {
				return fmt.Errorf("--tile-size is not supported for --to bif (verbatim DP-200 tiling)")
			}
			return runConvertBIF(cmd, input, start)
		}
	case "ife":
		return runConvertIFE
	}
	return nil
}

func parseBigTIFFFlag(v string) (cogwsiwriter.BigTIFFMode, error) {
	switch v {
	case "auto":
		return cogwsiwriter.BigTIFFAuto, nil
	case "on":
		return cogwsiwriter.BigTIFFOn, nil
	case "off":
		return cogwsiwriter.BigTIFFOff, nil
	}
	return 0, fmt.Errorf("--bigtiff %q: want auto|on|off", v)
}

// registerRectFlags binds --rect/--x/--y/--w/--h on cmd to the cv* rect globals.
func registerRectFlags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&cvRect, "rect", "", "crop rectangle X,Y,W,H (level-0 coords); crops before container change")
	cmd.Flags().IntVar(&cvRectX, "x", 0, "crop X (level-0 coords; with --y/--w/--h)")
	cmd.Flags().IntVar(&cvRectY, "y", 0, "crop Y (level-0 coords)")
	cmd.Flags().IntVar(&cvRectW, "w", 0, "crop width (level-0 pixels)")
	cmd.Flags().IntVar(&cvRectH, "h", 0, "crop height (level-0 pixels)")
}

// validateRectCombo gates --rect combinations for the crop-emitter targets
// (svs/tiff/ome-tiff/cog-wsi/dicom). --rect composes with --factor/--target-mag
// AND --codec for the crop-emitter targets: one decode/rebuild handles crop +
// downsample + transcode + container change. SVS restricts codec to jpeg
// (guarded in runCrop); dzi/szi handle --rect directly in runConvertDZI/SZI
// and are not routed through here.
func validateRectCombo(rectSet bool, factor, targetMag int, codec, to string) error {
	if !rectSet {
		return nil
	}
	return nil
}

// qualityIntForConvert maps convert's string --quality to runCrop's int quality.
// Empty/unparseable → 0 (runCrop applies the per-codec default, 85 for jpeg).
// A bare integer (e.g. "85") is honored.
func qualityIntForConvert() int {
	if cvQuality == "" {
		return 0
	}
	if q, err := strconv.Atoi(strings.TrimSpace(cvQuality)); err == nil {
		return q
	}
	return 0
}

// compressionTagFor maps source.Compression to a TIFF Compression tag value.
func compressionTagFor(c source.Compression) uint16 {
	switch c {
	case source.CompressionJPEG:
		return 7
	case source.CompressionJPEG2000:
		return 33003 // Aperio / OpenJPEG codestream
	case source.CompressionLZW:
		return 5
	case source.CompressionDeflate:
		return 8
	case source.CompressionNone:
		return 1
	case source.CompressionWebP:
		return 50001 // tiff.CompressionWebP (Adobe-allocated)
	case source.CompressionJPEGXL:
		return 50002 // tiff.CompressionJPEGXL (Adobe draft)
	case source.CompressionAVIF:
		return 60001 // tiff.CompressionAVIF (wsitools private)
	case source.CompressionHTJ2K:
		return 60003 // tiff.CompressionHTJ2K (wsitools private)
	}
	// Iris-proprietary / unknown: no TIFF representation.
	return 0
}

// checkTileCopyCodec decides whether a verbatim tile-copy of a source whose tiles
// use compression c can be written into `container`, mirroring validateCodec (the
// re-encode gate) for tile-copy. Standard TIFF compressions (jpeg / jpeg2000 /
// lzw / deflate / uncompressed) are always copyable. The non-standard codecs
// (htj2k / avif / webp / jpegxl) are gated by the capability table: conformant →
// allowed; nonconformant → allowed only with --allow-nonconformant (returns a
// warning); otherwise a clear error pointing at --codec / --allow-nonconformant.
// A compression with no TIFF tag at all (Iris) is rejected with a re-encode hint.
func checkTileCopyCodec(container string, c source.Compression, allowNonconformant bool) (string, error) {
	if compressionTagFor(c) == 0 {
		return "", fmt.Errorf("source compression %s has no TIFF representation; re-encode with --codec (e.g. --codec jpeg)", c)
	}
	// Standard TIFF compressions aren't enumerated in the (encode-oriented)
	// capability lists but are always tile-copyable into any TIFF-family container.
	switch c {
	case source.CompressionJPEG, source.CompressionJPEG2000,
		source.CompressionLZW, source.CompressionDeflate, source.CompressionNone:
		return "", nil
	}
	name := c.String()
	caps := containerCapabilities(container)
	if codecInSet(caps.conformant, name) {
		return "", nil
	}
	if codecInSet(caps.nonconformant, name) {
		if allowNonconformant {
			return fmt.Sprintf("tile-copying %s into %s is non-conformant: the bytes are valid but this tool's reader cannot open them as %s", name, container, container), nil
		}
		return "", fmt.Errorf("tile-copying a %s source into %s is non-conformant (not readable as %s); pass --allow-nonconformant to write it anyway, or --codec jpeg to re-encode", name, container, container)
	}
	return "", fmt.Errorf("tile-copying %s into %s is not supported; re-encode with --codec", name, container)
}
