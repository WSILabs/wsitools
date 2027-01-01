package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/maskfile"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/sparsify"
)

// sparsify: keep only the tiles that hold tissue (WSILabs/wsitools#144; the
// design is docs/superpowers/specs/2026-12-22-sparsify-design.md). The tile
// decisions are internal/sparsify's; this file resolves the command's
// arguments, makes the plan and reports it, and sparsify_write.go writes it.

var (
	sparsifyOutput    string
	sparsifyForce     bool
	sparsifyTo        string
	sparsifyRect      string
	sparsifyMask      string
	sparsifyMaskClass string
	sparsifyMargin    int
	sparsifyThreshold float64
	sparsifyCheck     string
	sparsifyMinObject float64
	sparsifyBG        string
	sparsifyDryRun    bool
	sparsifyJSON      bool
	sparsifyWorkers   int
	sparsifyNoAssoc   bool
	sparsifyDropAssoc []string
	sparsifyDesc      string
	sparsifyICC       string
)

var sparsifyCmd = &cobra.Command{
	Use:   "sparsify [flags] <slide>",
	Short: "Keep only the tiles that hold tissue; background tiles become one shared blank tile",
	Long: `sparsify shrinks a slide by keeping only the tiles that hold tissue.
Tissue tiles are copied as stored, byte for byte. In SVS, generic TIFF and
OME-TIFF, every background tile of a level points at one shared blank tile.
In COG-WSI, DICOM and IFE, background tiles are left out: COG-WSI stores them
empty (offset and byte count 0, with GDAL_NODATA 255 so GDAL shows them
white), DICOM writes TILED_SPARSE instances, and IFE stores them absent,
which readers show as background.

A tissue detector picks the tiles to keep from a thumbnail of the whole
slide, or --mask FILE gives them: GeoJSON polygons in level-0 pixels, merged
(holes honored), keeping every level-0 tile they overlap. With --check all (the default), every other level-0 tile is decoded
and kept anyway if it holds a stained object of at least --min-object µm², or
more than 1% stained pixels. A lower level's tile is dropped only if every
level-0 tile under it was.

The output records how it was made (in the SVS ImageDescription, the OME-XML,
the TIFF and COG-WSI provenance string, the DICOM Derivation Description, or
an IFE attribute); info shows it. A DICOM output is a directory.

--rect X,Y,W,H (level-0 pixels) crops and sparsifies in one pass, as crop
--lossless crops: the rectangle is snapped outward to level 0's tile grid
(the report gives both), level 0's tiles are copied as stored, and the
smaller levels are rebuilt from them, each half the one above, in the
source's codec where the target holds it, else JPEG.

--dry-run reports what would be dropped and writes nothing. --json prints the
report as JSON, for a dry run or a real one.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		resetDrop, err := applyDropAssociated(sparsifyDropAssoc, sparsifyNoAssoc)
		if err != nil {
			return err
		}
		defer resetDrop()
		resetDesc, err := applyDescription(sparsifyDesc)
		if err != nil {
			return err
		}
		defer resetDesc()
		resetICC, err := applyICC(args[0], sparsifyICC)
		if err != nil {
			return err
		}
		defer resetICC()
		if err := refuseICCApply("sparsify"); err != nil {
			return err
		}
		o := sparsifyArgs{
			Input: args[0], Output: sparsifyOutput, Force: sparsifyForce, To: sparsifyTo, Rect: sparsifyRect,
			Mask: sparsifyMask, MaskClass: sparsifyMaskClass,
			Margin: sparsifyMargin, Threshold: sparsifyThreshold, Check: sparsifyCheck,
			MinObject: sparsifyMinObject, Background: sparsifyBG, Workers: sparsifyWorkers,
			NoAssociated: sparsifyNoAssoc,
		}
		return runSparsify(cmd.Context(), cmd.OutOrStdout(), o, sparsifyDryRun, sparsifyJSON)
	},
}

// runSparsify plans o and, unless dryRun, writes the output; then reports.
func runSparsify(ctx context.Context, w io.Writer, o sparsifyArgs, dryRun, asJSON bool) error {
	start := time.Now()
	r, err := planSparsify(ctx, o)
	if err != nil {
		return err
	}
	defer r.slide.Close()
	if !dryRun {
		if err := writeSparsified(ctx, r); err != nil {
			return err
		}
	}
	rep := newSparsifyReport(r, dryRun)
	if !dryRun {
		if st, err := os.Stat(o.Output); err == nil {
			rep.OutputBytes = slideSize(o.Output, r.target, st) // a DICOM output's files
		}
		rep.Provenance = sparsifyProvenance(r.plan)
		slog.Info("sparsify complete", "output", o.Output, "size", formatBytes(rep.OutputBytes),
			"elapsed", time.Since(start).Round(time.Millisecond))
	}
	return writeSparsifyReport(w, rep, asJSON)
}

func init() {
	f := sparsifyCmd.Flags()
	f.StringVarP(&sparsifyOutput, "output", "o", "", "output path (required; never the input)")
	f.BoolVarP(&sparsifyForce, "force", "f", false, "overwrite an existing output")
	f.StringVar(&sparsifyTo, "to", "", "output format: "+sparsifyTargetList+" (default: the input's)")
	f.StringVar(&sparsifyRect, "rect", "", "crop to X,Y,W,H (level-0 pixels), snapped outward to level 0's tile grid")
	f.StringVar(&sparsifyMask, "mask", "", "GeoJSON polygons, in level-0 pixels, of the tiles to keep (instead of the detector)")
	f.StringVar(&sparsifyMaskClass, "mask-class", "", "use only the --mask features of this class")
	f.IntVar(&sparsifyMargin, "margin", 0, "level-0 tiles kept around the mask")
	f.Float64Var(&sparsifyThreshold, "threshold", 0, "the detector's ΔE threshold (default: automatic, at least 8)")
	f.StringVar(&sparsifyCheck, "check", "all", "full-resolution check of the tiles to drop: all, near or off")
	f.Float64Var(&sparsifyMinObject, "min-object", sparsify.MinObject, "smallest stained object, in µm², that keeps a tile in the check")
	f.StringVar(&sparsifyBG, "background", "", "background color R,G,B (default: estimated from the slide)")
	f.BoolVar(&sparsifyDryRun, "dry-run", false, "report what would be dropped and write nothing")
	f.BoolVar(&sparsifyJSON, "json", false, "print the report as JSON")
	f.IntVar(&sparsifyWorkers, "workers", 0, "workers for the check, and for encoding a crop's rebuilt levels (default: NumCPU)")
	f.BoolVar(&sparsifyNoAssoc, "no-associated", false, "leave out the label, macro, thumbnail and overview")
	addDropAssociatedFlag(f, &sparsifyDropAssoc)
	addDescriptionFlag(f, &sparsifyDesc)
	addICCCopyFlag(sparsifyCmd, &sparsifyICC)
	rootCmd.AddCommand(sparsifyCmd)
}

// sparsifyArgs are the command's arguments, as given.
type sparsifyArgs struct {
	Input, Output string
	Force         bool
	To            string
	Rect          string // X,Y,W,H in level-0 pixels, or ""
	Mask          string // a GeoJSON file, or "" for the detector
	MaskClass     string
	Margin        int
	Threshold     float64
	Check         string
	MinObject     float64
	Background    string
	Workers       int
	NoAssociated  bool
}

// sparsifyTargets are the formats sparsify writes, with how a dropped tile is
// stored: "shared" (one blank tile per level, every background slot pointing
// at it) or "empty" (left out).
var sparsifyTargets = map[string]string{
	"svs": "shared", "tiff": "shared", "ome-tiff": "shared",
	// COG-WSI's empty tiles keep its tiles in ascending order, which a
	// shared tile would break (wsitools#178).
	"cog-wsi": "empty", "dicom": "empty", "ife": "empty",
}

// sparsifyTargetList names sparsifyTargets for messages.
const sparsifyTargetList = "svs, tiff, ome-tiff, cog-wsi, dicom or ife"

// sparsifyRun is a resolved, checked sparsify run and its plan.
type sparsifyRun struct {
	args      sparsifyArgs
	target    string
	storage   string // "shared" or "empty"
	overwrite bool
	slide     *wsireader.Slide
	plane     *wsireader.Plane
	plan      *sparsify.Plan
	// window is --rect's crop, or nil; cropped is false when it is the
	// whole slide, which is then written uncropped.
	window  *sparsify.Window
	cropped bool
	// rebuild is the codec a crop's smaller levels are encoded with.
	rebuild rebuildCodec
	// mask is --mask's, or nil for the detector.
	mask *maskfile.Mask
}

// planSparsify resolves and checks o and makes the plan: every check the real
// run makes before it writes. The caller owns r.slide (closed here on error).
func planSparsify(ctx context.Context, o sparsifyArgs) (r *sparsifyRun, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if o.Output == "" {
		return nil, withCode(codeUsage, "", errors.New("--output is required"))
	}
	check, err := sparsify.ParseCheck(o.Check)
	if err != nil {
		return nil, withCode(codeUsage, "", fmt.Errorf("--check: %w", err))
	}
	if o.Margin < 0 {
		return nil, withCode(codeUsage, "", fmt.Errorf("--margin %d: must be 0 or more", o.Margin))
	}
	if o.Threshold < 0 {
		return nil, withCode(codeUsage, "", fmt.Errorf("--threshold %v: must be more than 0", o.Threshold))
	}
	if o.MinObject <= 0 {
		return nil, withCode(codeUsage, "", fmt.Errorf("--min-object %v: must be more than 0", o.MinObject))
	}
	if o.MaskClass != "" && o.Mask == "" {
		return nil, withCode(codeUsage, "", errors.New("--mask-class needs --mask"))
	}
	if o.Mask != "" && o.Threshold != 0 {
		return nil, withCode(codeUsage, "", errors.New("--threshold is the detector's, which --mask replaces"))
	}
	var rect *wsireader.Region
	if o.Rect != "" {
		x, y, w, h, err := parseRect(o.Rect)
		if err != nil {
			return nil, withCode(codeUsage, "", err)
		}
		rect = &wsireader.Region{Origin: wsireader.Point{X: x, Y: y}, Size: wsireader.Size{W: w, H: h}}
	}
	var bg *[3]uint8
	if o.Background != "" {
		c, err := parseRGB(o.Background)
		if err != nil {
			return nil, withCode(codeUsage, "", fmt.Errorf("--background: %w", err))
		}
		bg = &c
	}
	if _, err := os.Stat(o.Input); err != nil {
		return nil, fmt.Errorf("input: %w", err)
	}
	absIn, _ := filepath.Abs(o.Input)
	absOut, _ := filepath.Abs(o.Output)
	if absIn == absOut {
		return nil, withCode(codeUsage, "", errors.New("the output can't be the input: sparsify always writes a new file"))
	}
	r = &sparsifyRun{args: o, overwrite: outputExistsNow(o.Output)}
	if r.overwrite && !o.Force {
		return nil, outputExists(o.Output)
	}

	s, err := wsireader.OpenFile(o.Input)
	if err != nil {
		return nil, source.OpenFailed(o.Input, err)
	}
	defer func() {
		if err != nil {
			s.Close()
		}
	}()
	if err := source.CheckBrightfield(s); err != nil {
		return nil, source.OpenFailed(o.Input, err)
	}
	// Its shared blank tile couldn't be restored (wsitools#216).
	if slideIsArchive(s) {
		return nil, errArchive("sparsify")
	}
	if n := len(s.Pyramids()); n != 1 {
		return nil, unsupportedOp(fmt.Errorf("sparsify: %s holds %d images (scanned regions); only a single image is supported", o.Input, n))
	}
	if n := len(s.Pyramids()[0].Planes); n != 1 {
		return nil, unsupportedOp(fmt.Errorf("sparsify: %s holds %d planes (focal planes or channels); only a single plane is supported", o.Input, n))
	}
	r.slide, r.plane = s, s.Default()
	// A Leica SCN of several regions, or a BIF of several scanned AOIs.
	if n := len(s.Pyramids()[0].Regions); n > 1 {
		return nil, unsupportedOp(fmt.Errorf("sparsify: %s holds %d scanned regions; only a single region is supported", o.Input, n))
	}

	r.target = o.To
	if r.target == "" {
		t, ok := downsampleTargetForFormat(string(s.Format()))
		switch {
		case !ok:
			return nil, unsupportedOp(fmt.Errorf("sparsify keeps the input's format, which it can't write for %s; pass --to %s", s.Format(), sparsifyTargetList))
		case sparsifyTargets[t] == "":
			return nil, unsupportedOp(fmt.Errorf("sparsify doesn't write %s yet; pass --to %s", t, sparsifyTargetList))
		}
		r.target = t
	}
	if err := checkDescriptionTarget(r.target); err != nil {
		return nil, err
	}
	r.storage = sparsifyTargets[r.target]
	if r.storage == "" {
		return nil, unsupportedOp(fmt.Errorf("sparsify doesn't write %s yet; use %s", r.target, sparsifyTargetList))
	}
	if err := checkSparsifyCopy(string(s.Format()), r.target, r.plane); err != nil {
		return nil, err
	}
	if r.storage == "shared" {
		if err := checkBlankable(r.plane); err != nil {
			return nil, err
		}
	}
	if rect != nil {
		w, err := sparsify.Snap(r.plane, *rect)
		if err != nil {
			return nil, withCode(codeUsage, "", fmt.Errorf("--rect: %w", err))
		}
		r.window, r.cropped = w, !w.Whole(r.plane)
		if r.cropped && len(w.Levels) > 1 {
			l0 := &r.plane.Levels[0]
			if r.target == "ife" && source.CompressionOf(l0.Compression) != source.CompressionJPEG {
				return nil, unsupportedOp(fmt.Errorf("--rect to ife rebuilds the smaller levels in JPEG, which can't sit beside %s level-0 tiles", source.CompressionOf(l0.Compression)))
			}
			if r.rebuild, err = sparsifyRebuildCodec(s, l0, r.target); err != nil {
				return nil, err
			}
		}
	}

	if o.Mask != "" {
		if r.mask, err = readSparsifyMask(r, o); err != nil {
			return nil, err
		}
	}

	opts := sparsify.Options{
		Margin: o.Margin, Check: check, Threshold: o.Threshold, Background: bg,
		MinObject: o.MinObject, Workers: o.Workers, SlideMPP: r.slide.Metadata().MPP,
	}
	if r.cropped {
		opts.Window = r.window
	}
	if r.mask != nil {
		opts.Keep = r.mask.Keep
	}
	var bar *progressBar
	opts.OnCheck = func(total int) func() {
		bar = newTileProgress("checking", int64(total))
		return bar.Increment
	}
	startPhase("detecting")
	r.plan, err = sparsify.Make(ctx, r.plane, opts)
	if bar != nil {
		bar.Wait()
	}
	switch {
	case errors.Is(err, sparsify.ErrUnsupported):
		return nil, unsupportedOp(err)
	case errors.Is(err, sparsify.ErrNoTissueInWindow):
		return nil, withCode(codeUsage, "", fmt.Errorf("--rect %s: %w", o.Rect, err))
	case errors.Is(err, context.Canceled):
		return nil, err
	case err != nil:
		return nil, fmt.Errorf("sparsify %s: %w", o.Input, err)
	}
	return r, nil
}

// readSparsifyMask reads --mask onto r's level 0, refusing a mask that would
// keep nothing (in --rect, too) and warning of what it leaves out.
func readSparsifyMask(r *sparsifyRun, o sparsifyArgs) (*maskfile.Mask, error) {
	l0 := &r.plane.Levels[0]
	m, err := maskfile.Read(o.Mask, maskfile.Options{Class: o.MaskClass, Slide: l0.Size, Tile: l0.TileSize})
	switch {
	case errors.Is(err, maskfile.ErrNotBuilt):
		return nil, unsupportedOp(err)
	case err != nil:
		return nil, withCode(codeUsage, "", fmt.Errorf("--mask %s: %w", o.Mask, err))
	}
	if r.cropped {
		in := r.window.Levels[0].Tiles
		keep, found := sparsify.Dilate(m.Keep, o.Margin), false
		for y := in.Min.Y; y < in.Max.Y && !found; y++ {
			for x := in.Min.X; x < in.Max.X && !found; x++ {
				found = keep.At(x, y)
			}
		}
		if !found {
			return nil, withCode(codeUsage, "", fmt.Errorf("--mask %s keeps nothing inside --rect %s", o.Mask, o.Rect))
		}
	}
	for _, is := range m.Issues {
		slog.Warn("--mask: "+is, "mask", o.Mask)
	}
	if m.Ignored > 0 {
		slog.Warn("--mask: points and lines left out; only polygons keep tiles", "mask", o.Mask, "left_out", m.Ignored)
	}
	if m.Outside > 0 {
		slog.Warn("--mask: polygons wholly outside the slide", "mask", o.Mask, "outside", m.Outside)
	}
	if m.Fragmented() {
		slog.Warn("--mask is many small pieces, as cell detections would be: tissue between them could be dropped; "+
			"pick an outline with --mask-class, or keep more with --margin", "mask", o.Mask, "pieces", m.Pieces, "small", m.Small)
	}
	return m, nil
}

// checkSparsifyCopy refuses a plane whose tiles target can't hold as
// stored: sparsify never re-encodes tissue.
func checkSparsifyCopy(format, target string, p *wsireader.Plane) error {
	return checkTileCopyable("sparsify", "sparsify never re-encodes tissue", format, target, p.Levels)
}

// checkTileCopyable refuses levels (level 0 first) whose tiles target can't
// hold as stored, for command cmd, which says why in never.
func checkTileCopyable(cmd, never, format, target string, levels []wsireader.Level) error {
	refuse := func(why string) error {
		return unsupportedOp(fmt.Errorf("%s: %s's %s; %s", cmd, format, why, never))
	}
	if !nativelyTiled(format) {
		return refuse(fmt.Sprintf("tiles can't be copied into %s as stored", target))
	}
	l0 := source.CompressionOf(levels[0].Compression)
	for i := range levels {
		l := &levels[i]
		comp := source.CompressionOf(l.Compression)
		switch target {
		case "dicom":
			switch comp {
			case source.CompressionJPEG, source.CompressionJPEG2000, source.CompressionHTJ2K, source.CompressionJPEGXL:
			default:
				return refuse(fmt.Sprintf("%s tiles can't be copied into DICOM as stored", comp))
			}
		case "ife":
			switch {
			case comp != source.CompressionJPEG && comp != source.CompressionAVIF:
				return refuse(fmt.Sprintf("%s tiles can't be copied into IFE as stored (JPEG or AVIF only)", comp))
			case comp != l0:
				return refuse(fmt.Sprintf("level %d's %s tiles differ from level 0's %s, and IFE holds one codec", i, comp, l0))
			case l.TileSize.W != 256 || l.TileSize.H != 256:
				return refuse(fmt.Sprintf("%dx%d tiles (level %d) can't be copied into IFE's 256-pixel tiles", l.TileSize.W, l.TileSize.H, i))
			}
		default:
			if !targetAcceptsCodec(target, comp) {
				return refuse(fmt.Sprintf("%s tiles can't be copied into %s as stored", comp, target))
			}
		}
	}
	return nil
}

// parseRGB parses "R,G,B" (each 0–255).
func parseRGB(s string) ([3]uint8, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 3 {
		return [3]uint8{}, fmt.Errorf("%q: want R,G,B", s)
	}
	var c [3]uint8
	for i, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || v < 0 || v > 255 {
			return [3]uint8{}, fmt.Errorf("%q: each of R, G and B must be 0–255", s)
		}
		c[i] = uint8(v)
	}
	return c, nil
}
