package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// depyramidize: keep a slide's level 0, copied as stored, and its associated
// images, and drop the reduced levels (WSILabs/wsitools#176; the design is
// docs/superpowers/specs/2026-12-25-depyramidize-design.md). It is
// convert --keep-levels 0 into the input's own format, with a report and
// the dropped levels' geometry recorded in the output.

var (
	depyrOutput    string
	depyrForce     bool
	depyrDryRun    bool
	depyrJSON      bool
	depyrNoAssoc   bool
	depyrDropAssoc []string
	depyrDesc      string
)

var depyramidizeCmd = &cobra.Command{
	Use:   "depyramidize [flags] <slide>",
	Short: "Keep only level 0, copied as stored, and drop the reduced pyramid levels",
	Long: `depyramidize writes a copy of a slide with only its full-resolution level
and its label, macro and thumbnail, for archiving. Level 0's tiles are copied
as stored, byte for byte, in the input's format (SVS, generic TIFF, OME-TIFF,
COG-WSI, DICOM or IFE); shared and missing tiles stay so. It is
convert --to <the input's format> --keep-levels 0, with a report.

The output is readable by wsireader, OpenSlide and tifffile, but it is not a
conforming pyramid: viewers decode level 0 for every zoomed-out view, so they
are slow there. The reduced levels can be rebuilt later, though not
identically. The output records the dropped levels' sizes, tile sizes, codec
and quality (info shows it as Depyramidized).

--dry-run reports what would be kept and dropped, with each level's stored
bytes, and writes nothing. --json prints the report as JSON, for a dry run or
a real one.

Refused: BIF, DZI, SZI, MRXS and NDPI inputs; slides of several scanned
regions, focal planes or channels.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		resetDrop, err := applyDropAssociated(depyrDropAssoc, depyrNoAssoc)
		if err != nil {
			return err
		}
		defer resetDrop()
		resetDesc, err := applyDescription(depyrDesc)
		if err != nil {
			return err
		}
		defer resetDesc()
		a := depyrArgs{Input: args[0], Output: depyrOutput, Force: depyrForce, NoAssociated: depyrNoAssoc, DropAssociated: depyrDropAssoc}
		return runDepyramidize(cmd.Context(), cmd.OutOrStdout(), a, depyrDryRun, depyrJSON)
	},
}

func init() {
	f := depyramidizeCmd.Flags()
	f.StringVarP(&depyrOutput, "output", "o", "", "output path (required; never the input)")
	f.BoolVarP(&depyrForce, "force", "f", false, "overwrite an existing output")
	f.BoolVar(&depyrDryRun, "dry-run", false, "report what would be kept and dropped, and write nothing")
	f.BoolVar(&depyrJSON, "json", false, "print the report as JSON")
	f.BoolVar(&depyrNoAssoc, "no-associated", false, "leave out the label, macro, thumbnail and overview")
	addDropAssociatedFlag(f, &depyrDropAssoc)
	addDescriptionFlag(f, &depyrDesc)
	rootCmd.AddCommand(depyramidizeCmd)
}

// depyrArgs are the command's arguments, as given.
type depyrArgs struct {
	Input, Output string
	Force         bool
	NoAssociated  bool
	// DropAssociated is --drop-associated: the kinds left out.
	DropAssociated []string
}

// depyrRun is a resolved, checked depyramidize run.
type depyrRun struct {
	args      depyrArgs
	target    string
	overwrite bool
	slide     *wsireader.Slide
	levels    []depyrLevel
	// inputBytes is the input's size (a DICOM input's series files).
	inputBytes int64
	// keptRecord is sparsify's provenance, which the output keeps beside
	// depyramidize's (tileCopyJob.keepProvenance), so a later pyramidize
	// knows its background (wsitools#252).
	keptRecord string
}

// depyrLevel is a source level as the report and the provenance describe
// it.
type depyrLevel struct {
	size, tile wsireader.Size
	codec      string // the codec name, as convert --codec spells it
	quality    string // "q<estimate>", "lossless", or "" when unknown
	storage    levelStorage
	// enc is a JPEG level's encoding (its tables and colorspace), for a
	// later pyramidize to encode it the same way; nil when not JPEG.
	enc *jpegEncoding
}

// planDepyramidize resolves and checks a: every check the real run makes
// before it writes. The caller owns r.slide (closed here on error).
func planDepyramidize(ctx context.Context, a depyrArgs) (r *depyrRun, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Output == "" {
		return nil, withCode(codeUsage, "", errors.New("--output is required"))
	}
	st, err := os.Stat(a.Input)
	if err != nil {
		return nil, fmt.Errorf("input: %w", err)
	}
	absIn, _ := filepath.Abs(a.Input)
	absOut, _ := filepath.Abs(a.Output)
	if absIn == absOut {
		return nil, withCode(codeUsage, "", errors.New("the output can't be the input: depyramidize always writes a new file"))
	}
	r = &depyrRun{args: a, overwrite: outputExistsNow(a.Output)}
	if r.overwrite && !a.Force {
		return nil, outputExists(a.Output)
	}

	s, err := wsireader.OpenFile(a.Input)
	if err != nil {
		return nil, source.OpenFailed(a.Input, err)
	}
	defer func() {
		if err != nil {
			s.Close()
		}
	}()
	r.slide = s
	format := string(s.Format())
	if n := len(s.Pyramids()); n != 1 {
		return nil, unsupportedOp(fmt.Errorf("depyramidize: %s holds %d images (scanned regions); only a single image is supported", a.Input, n))
	}
	if n := len(s.Pyramids()[0].Planes); n != 1 {
		return nil, unsupportedOp(fmt.Errorf("depyramidize: %s holds %d planes (focal planes or channels); only a single plane is supported", a.Input, n))
	}
	if n := len(s.Pyramids()[0].Regions); n > 1 {
		return nil, unsupportedOp(fmt.Errorf("depyramidize: %s holds %d scanned regions; only a single region is supported", a.Input, n))
	}
	t, ok := downsampleTargetForFormat(format)
	switch {
	case !ok:
		return nil, unsupportedOp(fmt.Errorf("depyramidize writes the input's format, and wsitools can't write %s", format))
	case t == "bif":
		return nil, unsupportedOp(errors.New("depyramidize: a BIF with fewer levels is untested with real readers"))
	}
	r.target = t
	if err := checkDescriptionTarget(r.target); err != nil {
		return nil, err
	}
	p := s.Default()
	for i := range p.Levels {
		if p.Levels[i].Overlapping {
			return nil, unsupportedOp(errors.New("depyramidize: this slide's levels are stitched from overlapping tiles, so they can't be copied as stored"))
		}
	}
	if err := checkTileCopyable("depyramidize", "depyramidize copies level 0 as stored", format, t, p.Levels[:1]); err != nil {
		return nil, err
	}

	r.inputBytes = slideSize(a.Input, format, st)
	// The source's levels, for their quality; it shares s, which the caller
	// closes, so it isn't closed here.
	fs := source.FromSlide(s, a.Input)
	srcLevels := fs.Levels()
	r.keptRecord = provenanceOf(fs, a.Input, "sparsify")
	for i := range p.Levels {
		l := &p.Levels[i]
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		dl := depyrLevel{
			size: l.Size, tile: l.TileSize,
			codec:   source.CompressionOf(l.Compression).String(),
			quality: levelQualityTag(srcLevels, i),
			storage: measureLevelStorage(ctx, l),
		}
		if i > 0 && i < len(srcLevels) {
			if e, ok := jpegEncodingOf(srcLevels[i]); ok {
				dl.enc = &e
			}
		}
		r.levels = append(r.levels, dl)
	}
	return r, nil
}

// levelQualityTag is level i's quality for the provenance: "q<estimate>",
// "lossless", or "" when info can't tell.
func levelQualityTag(ls []source.Level, i int) string {
	if i >= len(ls) {
		return ""
	}
	q := inspectLevel(ls[i])
	switch {
	case q == nil:
		return ""
	case q.Lossless:
		return "lossless"
	case q.QualityEstimate > 0:
		return fmt.Sprintf("q%d", q.QualityEstimate)
	}
	return ""
}

// depyrDICOMMax is the most a DICOM Derivation Description (ST) holds.
const depyrDICOMMax = 1024

// depyramidizeProvenanceFor is depyramidize's provenance for target: with
// each dropped level's encoding, unless that makes a DICOM's too long for
// its Derivation Description, which holds kept too (depyrRun.keptRecord).
func depyramidizeProvenanceFor(levels []depyrLevel, target, kept string) string {
	p := depyramidizeProvenance(levels, true)
	if target == "dicom" && len(joinProvenance(kept, p)) > depyrDICOMMax {
		p = depyramidizeProvenance(levels, false)
	}
	return p
}

// depyramidizeProvenance is what the output records: the levels kept and
// the dropped levels' geometry, codec and quality and, withEncoding, a JPEG
// level's tables and colorspace ("/rgb/tq000/<DQT>", "/same" for the level
// before's), so a later pyramidize can rebuild them alike.
func depyramidizeProvenance(levels []depyrLevel, withEncoding bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "wsitools/%s depyramidize kept=0", Version)
	var dropped []string
	for i, l := range levels[1:] {
		d := fmt.Sprintf("%d:%dx%d/%d/%s", i+1, l.size.W, l.size.H, l.tile.W, l.codec)
		if l.tile.H != l.tile.W {
			d = fmt.Sprintf("%d:%dx%d/%dx%d/%s", i+1, l.size.W, l.size.H, l.tile.W, l.tile.H, l.codec)
		}
		if l.quality != "" {
			d += "/" + l.quality
		}
		if withEncoding && l.enc != nil {
			var prev *jpegEncoding
			if i > 0 {
				prev = levels[i].enc // levels[1:][i-1]
			}
			d += l.enc.recordToken(prev)
		}
		dropped = append(dropped, d)
	}
	if len(dropped) == 0 {
		b.WriteString(" dropped=none")
	} else {
		b.WriteString(" dropped=" + strings.Join(dropped, ","))
	}
	return b.String()
}

// runDepyramidize plans a and, unless dryRun, writes the output; then
// reports.
func runDepyramidize(ctx context.Context, w io.Writer, a depyrArgs, dryRun, asJSON bool) error {
	start := time.Now()
	r, err := planDepyramidize(ctx, a)
	if err != nil {
		return err
	}
	defer r.slide.Close()
	rep := newDepyrReport(r, dryRun)
	if !dryRun {
		if err := writeDepyramidized(r, rep.Provenance); err != nil {
			return err
		}
		if st, err := os.Stat(a.Output); err == nil {
			rep.OutputBytes = slideSize(a.Output, r.target, st)
		}
		slog.Info("depyramidize complete", "output", a.Output, "size", formatBytes(rep.OutputBytes),
			"elapsed", time.Since(start).Round(time.Millisecond))
	} else {
		rep.Provenance = ""
	}
	return writeDepyrReport(w, rep, asJSON)
}

// writeDepyramidized writes r's output: level 0 copied as stored into the
// input's format, with prov recorded.
func writeDepyramidized(r *depyrRun, prov string) error {
	opened, err := source.Open(r.args.Input)
	if err != nil {
		return source.OpenFailed(r.args.Input, err)
	}
	defer opened.Close()
	src, err := source.KeepLevels(opened, []int{0})
	if err != nil {
		return err
	}
	return writeTileCopy(src, r.slide, tileCopyJob{
		input: r.args.Input, output: r.args.Output, target: r.target, force: r.args.Force,
		noAssociated: r.args.NoAssociated, rawJP2K: rawJP2KTileCopyTag(r.args.Input, opened),
		provenance: prov, ifeAttribute: "wsitools-depyramidize", keepProvenance: r.keptRecord,
	})
}

// depyrReportSchema is the version of the depyramidize --json document.
const depyrReportSchema = 1

// depyrReport is what depyramidize reports: with --dry-run, what it would
// write. docs/machine-interface.md describes it.
type depyrReport struct {
	Schema         int    `json:"schema"`
	DryRun         bool   `json:"dry_run"`
	Input          string `json:"input"`
	Output         string `json:"output"`
	Target         string `json:"target"`
	WouldOverwrite bool   `json:"would_overwrite"`
	// NothingToDrop is true when the input has level 0 only: the output is
	// a copy.
	NothingToDrop bool               `json:"nothing_to_drop"`
	Levels        []depyrReportLevel `json:"levels"`
	// InputBytes is the input's size. The byte counts below are from where
	// the source stores its tiles, and null when the reader can't say.
	InputBytes   int64  `json:"input_bytes"`
	KeptBytes    *int64 `json:"kept_bytes"`
	DroppedBytes *int64 `json:"dropped_bytes"`
	// OtherBytes is the rest of the input: associated images, metadata and
	// file structure.
	OtherBytes *int64 `json:"other_bytes"`
	// EstimatedOutputBytes is InputBytes less DroppedBytes, less the
	// associated images with --no-associated or --drop-associated (then not
	// estimated: null).
	EstimatedOutputBytes *int64   `json:"estimated_output_bytes"`
	Warnings             []string `json:"warnings"`
	// OutputBytes is the written output's size, and Provenance what it
	// records; both absent from a dry run.
	OutputBytes int64  `json:"output_bytes,omitempty"`
	Provenance  string `json:"provenance,omitempty"`
}

type depyrReportLevel struct {
	Index       int      `json:"index"`
	Size        planSize `json:"size"`
	TileSize    planSize `json:"tile_size"`
	Codec       string   `json:"codec"`
	Quality     string   `json:"quality,omitempty"`
	Kept        bool     `json:"kept"`
	Tiles       int      `json:"tiles"`
	StoredTiles *int     `json:"stored_tiles"`
	StoredBytes *int64   `json:"stored_bytes"`
	EmptyTiles  int      `json:"empty_tiles"`
}

// depyrSlowNote is the warning every depyramidized output gets.
const depyrSlowNote = "the output has no reduced levels: viewers decode level 0 for every zoomed-out view, so they are slow there"

// depyrSVSNote is the further warning for an SVS output.
const depyrSVSNote = "a one-level SVS opens in wsireader, OpenSlide and tifffile, but isn't a conforming Aperio pyramid; other SVS readers may expect the reduced levels"

// newDepyrReport builds the report of run r.
func newDepyrReport(r *depyrRun, dryRun bool) depyrReport {
	rep := depyrReport{
		Schema: depyrReportSchema, DryRun: dryRun,
		Input: r.args.Input, Output: r.args.Output, Target: r.target,
		WouldOverwrite: r.overwrite,
		NothingToDrop:  len(r.levels) == 1,
		InputBytes:     r.inputBytes,
		Warnings:       []string{},
		Provenance:     depyramidizeProvenanceFor(r.levels, r.target, r.keptRecord),
	}
	var kept, dropped, all int64
	known := true
	for i, l := range r.levels {
		rep.Levels = append(rep.Levels, depyrReportLevel{
			Index: i, Size: planSize{l.size.W, l.size.H}, TileSize: planSize{l.tile.W, l.tile.H},
			Codec: l.codec, Quality: l.quality, Kept: i == 0,
			Tiles: l.storage.tiles, StoredTiles: l.storage.stored, StoredBytes: l.storage.bytes,
			EmptyTiles: l.storage.empty,
		})
		if l.storage.bytes == nil {
			known = false
			continue
		}
		all += *l.storage.bytes
		if i == 0 {
			kept += *l.storage.bytes
		} else {
			dropped += *l.storage.bytes
		}
	}
	if known {
		other := r.inputBytes - all
		rep.KeptBytes, rep.DroppedBytes, rep.OtherBytes = &kept, &dropped, &other
		if !r.args.NoAssociated && len(r.args.DropAssociated) == 0 {
			est := r.inputBytes - dropped
			rep.EstimatedOutputBytes = &est
		}
	}
	if !rep.NothingToDrop {
		rep.Warnings = append(rep.Warnings, depyrSlowNote)
		if r.target == "svs" {
			rep.Warnings = append(rep.Warnings, depyrSVSNote)
		}
	}
	return rep
}

// writeDepyrReport prints rep: JSON with asJSON, else a summary.
func writeDepyrReport(w io.Writer, rep depyrReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if rep.DryRun {
		fmt.Fprintln(w, "dry run: nothing written")
	}
	fmt.Fprintf(w, "input:   %s (%s)\n", rep.Input, formatBytes(rep.InputBytes))
	fmt.Fprintf(w, "output:  %s (%s)", rep.Output, rep.Target)
	if rep.WouldOverwrite {
		fmt.Fprint(w, ", would be overwritten")
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "levels:")
	for _, l := range rep.Levels {
		what := "dropped"
		if l.Kept {
			what = "kept"
		}
		q := l.Codec
		if l.Quality != "" {
			q += " " + l.Quality
		}
		bytes := "stored bytes unknown"
		if l.StoredBytes != nil {
			bytes = fmt.Sprintf("%s in %s", formatBytes(*l.StoredBytes), plural(*l.StoredTiles, "tile"))
		}
		fmt.Fprintf(w, "  level %d: %dx%d, tile %dx%d, %s, %s: %s\n",
			l.Index, l.Size.W, l.Size.H, l.TileSize.W, l.TileSize.H, q, bytes, what)
	}
	switch {
	case rep.NothingToDrop:
		fmt.Fprintln(w, "nothing to drop: the slide has level 0 only, so the output is a copy")
	case rep.DroppedBytes != nil:
		fmt.Fprintf(w, "dropped: %s (%.1f%% of the input)\n", formatBytes(*rep.DroppedBytes),
			100*float64(*rep.DroppedBytes)/float64(max(1, rep.InputBytes)))
		if rep.EstimatedOutputBytes != nil && rep.OutputBytes == 0 {
			fmt.Fprintf(w, "output:  about %s\n", formatBytes(*rep.EstimatedOutputBytes))
		}
	default:
		fmt.Fprintln(w, "dropped: unknown (the reader can't say where this slide's tiles are stored)")
	}
	if rep.OutputBytes > 0 {
		fmt.Fprintf(w, "wrote:   %s (%s)\n", rep.Output, formatBytes(rep.OutputBytes))
	}
	for _, warn := range rep.Warnings {
		fmt.Fprintf(w, "note:    %s\n", warn)
	}
	return nil
}
