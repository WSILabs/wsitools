package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/formats/all"
	resample "github.com/wsilabs/wsireader/resample"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/codec"
	pngcodec "github.com/wsilabs/wsitools/internal/codec/png"
	"github.com/wsilabs/wsitools/internal/ife"
	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/source"
)

// ifeTileSize is IFE's only tile edge (internal/ife.tileSidePixels).
const ifeTileSize = 256

// ifeSink adapts ife.Writer to retile.TileSink. The engine emits (level,col,row)
// finest-first; ife.Writer.WriteTile uses the same native-first convention
// (apiLevel 0 = native), so the engine's level index maps straight through.
type ifeSink struct{ w *ife.Writer }

// WriteDropped leaves a dropped tile out of the file (retile.DroppedSink).
func (s ifeSink) WriteDropped(level, col, row int) error { return s.w.SkipTile(level, col, row) }

func (s ifeSink) WriteTile(level, col, row int, encoded []byte) error {
	// Copy: the engine may reuse encoded's backing array after WriteTile returns,
	// and ife.Writer.WriteTile may hold the blob until the tile's turn in the
	// file's fixed layout.
	blob := make([]byte, len(encoded))
	copy(blob, encoded)
	return s.w.WriteTile(level, col, row, blob)
}

// runConvertIFE writes an Iris File Extension (IFE) v1.0 file from any
// opentile-readable source: convert --to ife, with --rect/--factor/--target-mag
// composing crop and downsample in one pass (see writeIFE).
func runConvertIFE(cmd *cobra.Command, input string, start time.Time) error {
	j := ifeJob{
		input: input, output: cvOutput, force: cvForce, codec: cvCodec, quality: cvQuality,
		tileSize: cvTileSize, factor: cvFactor, targetMag: cvTargetMag, workers: cvWorkers,
		tileOrder: cvTileOrder, keep: cvKeep,
	}
	if rectFlagsSet(cmd) {
		rx, ry, rw, rh, err := resolveRectValues(cmd, cvRect, cvRectX, cvRectY, cvRectW, cvRectH)
		if err != nil {
			return err
		}
		j.rect = &[4]int{rx, ry, rw, rh}
	}
	n, verbatim, err := writeIFE(cmd.Context(), j)
	if err != nil {
		return err
	}
	if !flagQuiet {
		how := ""
		if verbatim {
			how = ", verbatim tile-copy"
		}
		fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (ife, %d levels%s) in %s\n",
			cvOutput, n, how, time.Since(start).Round(time.Millisecond))
	}
	return nil
}

// ifeJob is one IFE write. With no rect, factor, target magnification or codec
// override, a 256px-tiled JPEG/AVIF source is copied tile for tile.
type ifeJob struct {
	input, output string
	force         bool
	// codec is the tile codec, jpeg or avif. "" keeps the source's when it's
	// one of those (IFE holds one codec per file), else jpeg.
	codec     string
	quality   string // --quality knobs
	tileSize  int    // --tile-size; IFE allows only ifeTileSize
	factor    int    // downsample factor (1 = none)
	targetMag int
	rect      *[4]int // level-0 region x, y, w, h; nil = the whole slide
	// keep is --keep-levels (only [0] for IFE), or nil: a tile copy of the
	// kept levels.
	keep []int
	// lossless copies the source's level-0 tiles verbatim (rect must be
	// tile-aligned, as crop --lossless snaps it); smaller levels are
	// re-encoded in the source's codec.
	lossless bool
	workers  int
	// tileOrder is the --tile-order name ("" = row-major): where tile data
	// sits in the file within each level.
	tileOrder string
	// noAssociated leaves out the associated images; attrs are set over the
	// source's attributes (an empty value removes one).
	noAssociated bool
	attrs        map[string]string
	// sparse, when set, is a sparse level 0 whose dropped tiles the
	// smaller layers carry (pyramidize, wsitools#252); it needs the whole
	// slide at full resolution, lossless.
	sparse *pyrSparse
}

// writeIFE writes j as an IFE and returns its level count and whether the
// pyramid was copied verbatim. The pyramid is re-encoded to 256px JPEG/AVIF
// tiles by the streaming retile engine, composing crop and downsample in one
// pass: rect selects the source region and factor/targetMag reduce it (outL0 =
// region/factor, octave-floored pyramid). MPP/mag scale with the factor; a pure
// crop preserves them. ICC, associated images (verbatim JPEG/AVIF or
// decoded→PNG) and free-text attributes go into the METADATA sub-blocks.
func writeIFE(ctx context.Context, j ifeJob) (int, bool, error) {
	if _, err := os.Stat(j.input); err != nil {
		return 0, false, fmt.Errorf("input %s: %w", j.input, err)
	}
	if !j.force {
		if _, err := os.Stat(j.output); err == nil {
			return 0, false, outputExists(j.output)
		}
	}
	if j.codec != "" {
		if _, ok := ife.EncodingFor(j.codec); !ok {
			return 0, false, fmt.Errorf("convert --to ife: --codec %q not supported; IFE tiles are jpeg or avif", j.codec)
		}
	}
	// IFE is a fixed-256px-tile format (internal/ife.tileSidePixels); the writer's
	// geometry assumes 256, so --tile-size cannot vary it.
	if j.tileSize > 0 && j.tileSize != ifeTileSize {
		return 0, false, fmt.Errorf("convert --to ife: --tile-size %d not supported; IFE uses fixed %dpx tiles (omit --tile-size or pass %d)", j.tileSize, ifeTileSize, ifeTileSize)
	}
	if j.factor == 0 {
		j.factor = 1
	}
	orderName := j.tileOrder
	if orderName == "" {
		orderName = "row-major"
	}
	order, err := tileorder.ByName(orderName)
	if err != nil {
		return 0, false, fmt.Errorf("--tile-order: %w", err)
	}

	slide, err := wsireader.OpenFile(j.input)
	if err != nil {
		return 0, false, source.OpenFailed(j.input, err)
	}
	defer slide.Close()
	// convert --to ife branches off before runConvert's own check, so refuse
	// a fluorescence slide here as every other target does.
	if err := source.CheckBrightfield(slide); err != nil {
		return 0, false, source.OpenFailed(j.input, err)
	}

	// internal/source view over the same opentile slide — supplies associated
	// images, ICC, and Raw metadata for the METADATA sub-blocks (engine reads
	// pyramid tiles straight off the *wsireader.Slide), and the verbatim
	// tile-copy paths read raw compressed tiles off it.
	var src source.Source = source.FromSlide(slide, j.input)
	if j.keep != nil {
		if j.lossless || !ifeVerbatimEligible(src, j.codec, j.factor, j.targetMag, j.rect != nil) {
			return 0, false, errKeepNeedsCopy(src.Format(), "ife")
		}
		k, err := source.KeepLevels(src, j.keep)
		if err != nil {
			return 0, false, withCode(codeUsage, "", fmt.Errorf("--keep-levels: %w", err))
		}
		src = k
	}
	srcL0 := src.Levels()[0]

	// Verbatim fast path: a 256px-tiled JPEG/AVIF source with no transform copies
	// tile-for-tile into the IFE (byte-identical, no decode/re-encode).
	if !j.lossless && ifeVerbatimEligible(src, j.codec, j.factor, j.targetMag, j.rect != nil) {
		n, err := writeIFEFromVerbatim(src, slide, j.output, order)
		return n, true, err
	}

	codecName := j.codec
	if codecName == "" {
		codecName = "jpeg"
		if srcL0.Compression() == source.CompressionAVIF {
			codecName = "avif" // keep the source codec: IFE holds one per file
		}
	}

	factor, ferr := resolveFactor(src, j.input, j.factor, j.targetMag)
	if ferr != nil {
		return 0, false, ferr
	}
	srcSize := source.WritePlane(slide).Levels[0].Size

	// Source region: the full L0, or the rect (in L0 coords).
	rx, ry, rw, rh := 0, 0, srcSize.W, srcSize.H
	if j.rect != nil {
		rx, ry, rw, rh = j.rect[0], j.rect[1], j.rect[2], j.rect[3]
		if err := validateCropBounds(rx, ry, rw, rh, srcSize.W, srcSize.H); err != nil {
			return 0, false, err
		}
	}
	if j.lossless {
		if err := ifeLosslessEligible(srcL0, codecName, factor, rx, ry); err != nil {
			return 0, false, err
		}
	}
	srcRegion := wsireader.Region{Origin: wsireader.Point{X: rx, Y: ry}, Size: wsireader.Size{W: rw, H: rh}}

	// Output L0 = the (cropped) region reduced by factor.
	outW, outH, derr := reducedDims(rw, rh, factor)
	if derr != nil {
		return 0, false, derr
	}
	outL0 := wsireader.Size{W: outW, H: outH}

	// IFE tiles are fixed at 256px (format constraint; guarded above).
	levels := octaveLevelSpecsFor(outL0, 256)

	// Build the tile encoder for the resolved codec.
	fac, knobs, resolvedName, rerr := resolveTransformCodec(codecName, j.quality)
	if rerr != nil {
		return 0, false, rerr
	}
	knobs = withSourceSubsampling(knobs, fac.Name(), slide) // keep the source's chroma subsampling, as the TIFF paths do
	enc, err := fac.NewEncoder(codec.LevelGeometry{
		TileWidth: 256, TileHeight: 256, PixelFormat: codec.PixelFormatRGB8,
	}, codec.Quality{Knobs: knobs})
	if err != nil {
		return 0, false, fmt.Errorf("new encoder: %w", err)
	}
	defer enc.Close()

	encByte, ok := ife.EncodingFor(resolvedName)
	if !ok {
		return 0, false, fmt.Errorf("convert --to ife: resolved codec %q not carriable by IFE", resolvedName)
	}

	// Crop preserves resolution; --factor scales it (MPP ×factor, mag ÷factor).
	md := slide.Metadata()
	mpp, _ := source.OneMPP(md.MPP.X, md.MPP.Y) // non-square pixels are refused up front
	outMPP := mpp * float64(factor)
	outMag := md.Magnification / float64(factor) // factor ≥ 1; 0 mag stays 0
	w, err := ife.Create(j.output, ife.Options{
		Encoding:      encByte,
		XExtent:       uint32(outL0.W),
		YExtent:       uint32(outL0.H),
		MPP:           outMPP,
		Magnification: outMag,
		Order:         order,
	})
	if err != nil {
		return 0, false, fmt.Errorf("create ife: %w", err)
	}

	// Register levels native-first (engine LevelSpec is finest-first; Index 0 =
	// native), matching ife.Writer's native-first AddLevel convention.
	for _, ls := range levels {
		w.AddLevel(uint32(ls.Cols), uint32(ls.Rows))
	}

	// Lossless: level 0 is the source's own tile block, copied verbatim; the
	// engine still computes it (to feed the smaller levels) but doesn't emit it.
	emitted := levels
	if j.lossless {
		if err := writeIFELevel0Verbatim(w, srcL0, rx/256, ry/256, levels[0].Cols, levels[0].Rows, order); err != nil {
			w.Abort()
			return 0, false, err
		}
		levels[0].Intermediate = true
		emitted = levels[1:]
	}

	kernel := resample.Box
	if outL0 == srcRegion.Size {
		kernel = resample.Nearest // identity (crop only, no downscale)
	}
	spec := retile.Spec{
		Slide: slide, SrcRegion: srcRegion, OutL0: outL0, Levels: levels,
		Kernel: kernel, Encoder: &codecTileEncoder{enc: enc, tileW: 256, tileH: 256, standalone: true}, Sink: ifeSink{w}, Workers: j.workers,
	}
	if j.sparse != nil {
		if !j.lossless || factor != 1 || rx != 0 || ry != 0 || outL0 != j.sparse.size {
			w.Abort()
			return 0, false, errors.New("ife: a sparse level 0 is carried only into a lossless copy of the whole slide")
		}
		drop, derr := j.sparse.dropped(levels)
		if derr != nil {
			w.Abort()
			return 0, false, derr
		}
		spec.Dropped, spec.PrepareStrip = drop, j.sparse.paint
	}
	bar := newTileProgress("encoding", sumLevelTiles(emitted))
	spec.OnTileWritten = bar.Increment
	runErr := retile.Run(ctx, spec)
	bar.Wait()
	if runErr != nil {
		w.Abort()
		return 0, false, fmt.Errorf("retile: %w", runErr)
	}

	// Metadata sub-blocks: ICC, associated images, free-text attributes.
	assembleIFEMetadataWith(w, src, ifeEditPlan{}, j.noAssociated, j.attrs)

	if err := w.Finalize(); err != nil {
		return 0, false, fmt.Errorf("finalize ife: %w", err)
	}
	return len(levels), false, nil
}

// ifeLosslessEligible reports why a lossless IFE crop can't copy srcL0's tiles:
// they must be 256px JPEG/AVIF tiles in the output codec (IFE has one codec per
// file), not overlapping, at full resolution, from a tile-aligned origin.
func ifeLosslessEligible(srcL0 source.Level, codecName string, factor, rx, ry int) error {
	ts := srcL0.TileSize()
	switch {
	case factor != 1:
		return fmt.Errorf("--lossless cannot be combined with downsampling")
	case ts.X != 256 || ts.Y != 256:
		return fmt.Errorf("--lossless to ife: the source's %dx%d tiles can't be copied into IFE's 256px tiles; drop --lossless to re-encode", ts.X, ts.Y)
	case srcL0.Overlapping():
		return unsupportedOp(fmt.Errorf("--lossless to ife: the source's tiles overlap; drop --lossless to re-encode"))
	case rx%256 != 0 || ry%256 != 0:
		return fmt.Errorf("--lossless to ife: crop origin %d,%d is not tile-aligned", rx, ry)
	}
	var tileCodec string
	switch srcL0.Compression() {
	case source.CompressionJPEG:
		tileCodec = "jpeg"
	case source.CompressionAVIF:
		tileCodec = "avif"
	default:
		return fmt.Errorf("--lossless to ife: the source's %s tiles can't be carried by IFE (jpeg or avif only); drop --lossless to re-encode", srcL0.Compression())
	}
	if tileCodec != codecName {
		return fmt.Errorf("--lossless to ife copies the source's %s tiles, but --codec is %s (IFE holds one codec per file)", tileCodec, codecName)
	}
	return nil
}

// writeIFELevel0Verbatim copies the cols×rows block of srcL0's compressed tiles
// starting at tile (tx0, ty0) into IFE level 0, byte for byte, reading them in
// the writer's tile order so none has to wait.
func writeIFELevel0Verbatim(w *ife.Writer, srcL0 source.Level, tx0, ty0, cols, rows int, order tileorder.OrderStrategy) error {
	buf := make([]byte, srcL0.TileMaxSize())
	for i := 0; i < cols*rows; i++ {
		c, r := order.IndexToXY(uint32(i), uint32(cols), uint32(rows))
		col, row := int(c), int(r)
		n, err := srcL0.TileInto(tx0+col, ty0+row, buf)
		if errors.Is(err, wsireader.ErrSparseTile) {
			// A tile a sparse source leaves out stays out.
			if err := w.SkipTile(0, col, row); err != nil {
				return fmt.Errorf("ife lossless: level 0 tile %d,%d: %w", col, row, err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("ife lossless: level 0 tile %d,%d: %w", tx0+col, ty0+row, err)
		}
		blob := make([]byte, n)
		copy(blob, buf[:n]) // buf is reused across tiles
		if err := w.WriteTile(0, col, row, blob); err != nil {
			return fmt.Errorf("ife lossless: level 0 tile %d,%d: %w", col, row, err)
		}
	}
	return nil
}

// ifeVerbatimEligible reports whether src's pyramid can be copied tile-for-tile
// into IFE without re-encoding: no transform, no codec override, and every level
// is 256px-tiled, non-overlapping, JPEG or AVIF.
func ifeVerbatimEligible(src source.Source, codecOverride string, factor, targetMag int, rectSet bool) bool {
	// --icc apply converts the pixels, so the tiles are re-encoded.
	if factor != 1 || targetMag != 0 || rectSet || codecOverride != "" || source.WriteSRGB() {
		return false
	}
	levels := src.Levels()
	if len(levels) == 0 {
		return false
	}
	// IFE's TILE_TABLE.encoding is per-FILE, so the whole pyramid must share one
	// codec; the encoding byte is derived from L0. Reject a (hypothetical)
	// mixed-codec pyramid, which would write JPEG/AVIF tiles under a single header.
	l0Codec := levels[0].Compression()
	for _, lvl := range levels {
		ts := lvl.TileSize()
		if ts.X != 256 || ts.Y != 256 || lvl.Overlapping() {
			return false
		}
		if lvl.Compression() != l0Codec {
			return false
		}
		if lvl.Compression() != source.CompressionJPEG && lvl.Compression() != source.CompressionAVIF {
			return false
		}
	}
	return true
}

// writeIFEFromVerbatim writes the IFE at output by copying the source's
// compressed pyramid tiles byte-for-byte (the lossless fast path) and returns
// its level count. The Encoding byte comes from the source L0 codec; L0 extents
// are the source L0 size (no downsample/padding). Metadata assembly
// (ICC/associated/attributes) is shared with the engine path.
func writeIFEFromVerbatim(src source.Source, slide *wsireader.Slide, output string, order tileorder.OrderStrategy) (int, error) {
	md := slide.Metadata()
	return copyIFE(src, output, ifeCopyOpts{order: order, mpp: oneMPP(md.MPP.X, md.MPP.Y), mag: md.Magnification, noAssociated: cvNoAssociated})
}

// ifeCopyOpts are a verbatim IFE copy's settings.
type ifeCopyOpts struct {
	order    tileorder.OrderStrategy
	mpp, mag float64
	// emptyTiles leaves out a tile whose read reports wsireader.ErrSparseTile
	// (IFE stores it absent) instead of failing.
	emptyTiles   bool
	noAssociated bool
	// attrs are free-text attributes set over the source's.
	attrs map[string]string
}

// copyIFE writes the IFE at output from src's compressed pyramid tiles, byte
// for byte, and returns its level count.
func copyIFE(src source.Source, output string, o ifeCopyOpts) (int, error) {
	order := o.order
	srcLevels := src.Levels()
	// Encoding byte from the source L0 codec → wsitools codec name → IFE encoding.
	var srcCodecName string
	switch srcLevels[0].Compression() {
	case source.CompressionAVIF:
		srcCodecName = "avif"
	default:
		srcCodecName = "jpeg"
	}
	encByte, ok := ife.EncodingFor(srcCodecName)
	if !ok {
		return 0, fmt.Errorf("convert --to ife: source codec %q not carriable by IFE", srcCodecName)
	}

	l0 := srcLevels[0].Size()
	w, err := ife.Create(output, ife.Options{
		Encoding:      encByte,
		XExtent:       uint32(l0.X),
		YExtent:       uint32(l0.Y),
		MPP:           o.mpp,
		Magnification: o.mag,
		Order:         order,
	})
	if err != nil {
		return 0, fmt.Errorf("create ife: %w", err)
	}

	if err := writeIFEVerbatim(w, src, order, o.emptyTiles); err != nil {
		w.Abort()
		return 0, err
	}

	// Metadata sub-blocks: ICC, associated images, free-text attributes.
	assembleIFEMetadataWith(w, src, ifeEditPlan{}, o.noAssociated, o.attrs)

	if err := w.Finalize(); err != nil {
		return 0, fmt.Errorf("finalize ife: %w", err)
	}
	return len(srcLevels), nil
}

// writeIFEVerbatim copies every source level's compressed tiles verbatim into the
// IFE writer. Levels are registered native-first (matching ife.Writer's and the
// engine's convention).
//
// Tiles are read in order (the writer's tile order, as passed to ife.Create), so
// none has to wait in the writer. With emptyTiles, a tile whose read reports
// wsireader.ErrSparseTile is skipped (left absent) instead of failing.
func writeIFEVerbatim(w *ife.Writer, src source.Source, order tileorder.OrderStrategy, emptyTiles bool) error {
	for _, lvl := range src.Levels() {
		grid := lvl.Grid()
		w.AddLevel(uint32(grid.X), uint32(grid.Y)) // native-first; matches engine ordering
		buf := make([]byte, lvl.TileMaxSize())
		for i := 0; i < grid.X*grid.Y; i++ {
			c, r := order.IndexToXY(uint32(i), uint32(grid.X), uint32(grid.Y))
			col, row := int(c), int(r)
			n, err := lvl.TileInto(col, row, buf)
			if err != nil && emptyTiles && errors.Is(err, wsireader.ErrSparseTile) {
				if err := w.SkipTile(lvl.Index(), col, row); err != nil {
					return fmt.Errorf("ife verbatim: level %d tile %d,%d: %w", lvl.Index(), col, row, err)
				}
				continue
			}
			if err != nil {
				return fmt.Errorf("ife verbatim: level %d tile %d,%d: %w", lvl.Index(), col, row, err)
			}
			blob := make([]byte, n)
			copy(blob, buf[:n]) // buf is reused across tiles
			if err := w.WriteTile(lvl.Index(), col, row, blob); err != nil {
				return fmt.Errorf("ife verbatim: level %d tile %d,%d: %w", lvl.Index(), col, row, err)
			}
		}
	}
	return nil
}

// ifeEditPlan optionally alters the associated set during an IFE rebuild:
// skip a type (remove) or substitute a decoded replacement (replace/rotate).
type ifeEditPlan struct {
	skip    string         // associated type to drop ("" = none)
	replace string         // associated type to replace ("" = none)
	repImg  *decoder.Image // RGB replacement for `replace`
}

// encodeAssocPNG encodes an RGB decoder.Image to a lossless PNG blob for an IFE
// associated image.
func encodeAssocPNG(di *decoder.Image) (blob []byte, w, h uint32, err error) {
	enc, err := pngcodec.Factory{}.NewEncoder(
		codec.LevelGeometry{TileWidth: di.Width, TileHeight: di.Height, PixelFormat: codec.PixelFormatRGB8},
		codec.Quality{})
	if err != nil {
		return nil, 0, 0, err
	}
	defer enc.Close()
	b, err := enc.EncodeTile(tightIFERGB(di), di.Width, di.Height, nil)
	if err != nil {
		return nil, 0, 0, err
	}
	return b, uint32(di.Width), uint32(di.Height), nil
}

// assembleIFEMetadata writes the shared METADATA sub-blocks (ICC, associated
// images, free-text attributes) into w from src. Used by both the engine and
// verbatim pyramid paths. plan optionally removes or replaces one associated
// image type; pass ifeEditPlan{} for a no-op.
func assembleIFEMetadata(w *ife.Writer, src source.Source, plan ifeEditPlan) {
	assembleIFEMetadataWith(w, src, plan, cvNoAssociated, nil)
}

// assembleIFEMetadataWith is assembleIFEMetadata with the associated images
// left out by noAssociated, and attrs set over the source's attributes.
func assembleIFEMetadataWith(w *ife.Writer, src source.Source, plan ifeEditPlan, noAssociated bool, attrs map[string]string) {
	smd := src.Metadata()
	w.SetICCProfile(smd.ICCProfile) // nil-safe; Writer skips empty
	if !noAssociated {
		addIFEAssociated(w, src, plan)
	}
	w.SetAttributes(buildIFEAttributes(smd, src.Format(), attrs))
}

// addIFEAssociated copies the source's associated images into the IFE writer's
// IMAGE_ARRAY. JPEG/AVIF blobs are copied verbatim; any other codec (LZW label,
// JPEG2000, etc.) is decoded and re-encoded to lossless PNG (encoding=1) so the
// label stays lossless (crisp barcodes). A decode/encode failure logs a warning
// and skips that one image (mirroring the DICOM writer), rather than failing the
// whole conversion. PNG associated images round-trip through wsireader ≥ v0.49.0
// (#74); JPEG/AVIF associated images round-trip on any version.
// plan optionally drops or replaces a single type; pass ifeEditPlan{} for
// identical behavior to the original (no-op edit).
func addIFEAssociated(w *ife.Writer, src source.Source, plan ifeEditPlan) {
	replaced := false
	for _, a := range src.Associated() {
		lower := strings.ToLower(a.Type())

		// Edit-plan: drop this type entirely.
		if plan.skip != "" && lower == plan.skip {
			continue
		}

		// Edit-plan: substitute replacement image for this type.
		if plan.replace != "" && lower == plan.replace {
			blob, pw, ph, err := encodeAssocPNG(plan.repImg)
			if err != nil {
				slog.Warn("skipping associated image replacement (png encode failed)", "type", lower, "err", err)
				continue
			}
			w.AddAssociated(lower, pw, ph, ife.ImgEncPNG, blob)
			replaced = true
			continue
		}

		size := a.Size()
		var (
			blob []byte
			enc  uint8
		)
		// A JPEG or AVIF held as one stream is copied; any other codec, or one
		// stored as several tiles (Bio-Formats' tiled OME-TIFF associated
		// images, which have no one stream to copy), is decoded below.
		switch c := a.Compression(); c {
		case source.CompressionJPEG, source.CompressionAVIF:
			if b, err := a.Bytes(); err == nil {
				blob, enc = b, ife.ImgEncJPEG
				if c == source.CompressionAVIF {
					enc = ife.ImgEncAVIF
				}
				break
			}
			fallthrough
		default:
			// Decode (opentile owns codec/predictor) → re-encode lossless PNG.
			di, err := a.Decode(decoder.DecodeOptions{Format: decoder.RGB8})
			if err != nil {
				slog.Warn("skipping associated image (decode failed)", "type", a.Type(), "err", err)
				continue
			}
			b, pw, ph, err := encodeAssocPNG(di)
			if err != nil {
				slog.Warn("skipping associated image (png encode failed)", "type", a.Type(), "err", err)
				continue
			}
			blob, enc = b, ife.ImgEncPNG
			// Decoded dims are authoritative (returned by encodeAssocPNG).
			size.X, size.Y = int(pw), int(ph)
		}
		// Title MUST be the lowercase type so the reader round-trips it back to the
		// AssociatedLabel/Macro/... taxonomy.
		w.AddAssociated(lower, uint32(size.X), uint32(size.Y), enc, blob)
	}
	// Add-when-absent: if the replace target was not found in the source, append it
	// now. This matches the DICOM and SVS replace paths, which add the image even
	// when the type is not already present.
	if plan.replace != "" && !replaced && plan.repImg != nil {
		blob, pw, ph, err := encodeAssocPNG(plan.repImg)
		if err != nil {
			slog.Warn("skipping added associated image (png encode failed)", "type", plan.replace, "err", err)
			return
		}
		w.AddAssociated(plan.replace, pw, ph, ife.ImgEncPNG, blob)
	}
}

// tightIFERGB packs a decoder.Image to a tight Height*Width*3 RGB buffer,
// stripping any SIMD row-stride padding.
func tightIFERGB(di *decoder.Image) []byte {
	rowBytes := di.Width * 3
	if di.Stride == rowBytes {
		return di.Pix[:di.Height*rowBytes]
	}
	out := make([]byte, di.Height*rowBytes)
	for y := 0; y < di.Height; y++ {
		copy(out[y*rowBytes:(y+1)*rowBytes], di.Pix[y*di.Stride:y*di.Stride+rowBytes])
	}
	return out
}

// buildIFEAttributes assembles the free-text attribute key/value pairs (sorted by
// key for deterministic output) from the source Raw map plus synthesized
// provenance keys (wsitools version, source format, scanner make/model/etc.).
func buildIFEAttributes(md source.Metadata, srcFormat string, extra map[string]string) [][2]string {
	kvs := map[string]string{}
	for k, v := range md.Raw {
		kvs[k] = v
	}
	kvs["wsitools-version"] = Version
	kvs["source-format"] = srcFormat
	if md.Make != "" {
		kvs["scanner-make"] = md.Make
	}
	if md.Model != "" {
		kvs["scanner-model"] = md.Model
	}
	if md.Software != "" {
		kvs["scanner-software"] = md.Software
	}
	if md.SerialNumber != "" {
		kvs["scanner-serial-number"] = md.SerialNumber
	}
	for k, v := range extra {
		if v == "" {
			delete(kvs, k) // an empty value removes the attribute
			continue
		}
		kvs[k] = v
	}
	keys := make([]string, 0, len(kvs))
	for k := range kvs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([][2]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, [2]string{k, kvs[k]})
	}
	return out
}

// Compile-time interface assertion.
var _ retile.TileSink = ifeSink{}
