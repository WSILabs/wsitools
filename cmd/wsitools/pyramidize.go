package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/bits"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/source"
)

// pyramidize: rebuild a slide's reduced levels, keeping level 0 and the
// associated images as stored (WSILabs/wsitools#213; the design is
// docs/superpowers/specs/2026-12-27-streaming-rebuild-pyramidize-design.md).
// The reverse of depyramidize: the levels are the ones its record names, at
// their recorded size, tile size, codec and quality, or the factors given.

var (
	pyrOutput    string
	pyrForce     bool
	pyrDryRun    bool
	pyrJSON      bool
	pyrNoAssoc   bool
	pyrDropAssoc []string
	pyrDesc      string
	pyrICC       string
	pyrRatio     int
	pyrFactors   string
	pyrQuality   int
	pyrWorkers   int
)

var pyramidizeCmd = &cobra.Command{
	Use:   "pyramidize [flags] <slide>",
	Short: "Rebuild a slide's reduced pyramid levels, keeping level 0 as stored",
	Long: `pyramidize writes a copy of a slide with its reduced-resolution levels
rebuilt from level 0, whose tiles, and the label, macro and thumbnail, are
copied as stored. It is the reverse of depyramidize, in the input's format
(SVS, generic TIFF, OME-TIFF, COG-WSI or DICOM). The levels are built by
streaming level 0 through the retile engine, so memory stays bounded.

Which levels:
  - A slide depyramidize wrote records its dropped levels; they are rebuilt
    at their recorded size, tile size, codec and quality.
  - Otherwise, give --level-ratio N (each level N times smaller than the one
    above, down to one tile) or --level-factors 4,8,16 (each level's
    reduction from level 0, for uneven pyramids). Factors are powers of 2.
    The levels use level 0's tile size and codec, at level 0's quality.
  - Either flag overrides a record. --quality sets every rebuilt level's.

The existing reduced levels are replaced. A slide whose smallest rebuilt level
is still large gets a warning. --dry-run reports the levels and writes nothing;
--json prints the report as JSON.

An IFE's layers are 2x apart down to one tile, so it takes --level-ratio 2 or a
record of 2x steps.

Refused: reversible JPEG XL archives (restore first), BIF, DZI, SZI, MRXS and
NDPI inputs; slides of several scanned regions, focal planes or channels.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		resetDrop, err := applyDropAssociated(pyrDropAssoc, pyrNoAssoc)
		if err != nil {
			return err
		}
		defer resetDrop()
		resetDesc, err := applyDescription(pyrDesc)
		if err != nil {
			return err
		}
		defer resetDesc()
		resetICC, err := applyICC(args[0], pyrICC)
		if err != nil {
			return err
		}
		defer resetICC()
		if err := refuseICCApply("pyramidize"); err != nil {
			return err
		}
		factors, err := parseLevelFactors(pyrFactors)
		if err != nil {
			return withCode(codeUsage, "", err)
		}
		a := pyrArgs{Input: args[0], Output: pyrOutput, Force: pyrForce, NoAssociated: pyrNoAssoc,
			DropAssociated: pyrDropAssoc, Ratio: pyrRatio, Factors: factors, Quality: pyrQuality, Workers: pyrWorkers}
		return runPyramidize(cmd.Context(), cmd.OutOrStdout(), a, pyrDryRun, pyrJSON)
	},
}

func init() {
	f := pyramidizeCmd.Flags()
	f.StringVarP(&pyrOutput, "output", "o", "", "output path (required; never the input)")
	f.BoolVarP(&pyrForce, "force", "f", false, "overwrite an existing output")
	f.BoolVar(&pyrDryRun, "dry-run", false, "report the levels it would write, and write nothing")
	f.BoolVar(&pyrJSON, "json", false, "print the report as JSON")
	f.IntVar(&pyrRatio, "level-ratio", 0, "each level N times smaller than the one above (a power of 2), down to one tile")
	f.StringVar(&pyrFactors, "level-factors", "", "each level's reduction from level 0, e.g. 4,8,16 (powers of 2, increasing)")
	f.IntVar(&pyrQuality, "quality", 0, "every rebuilt level's quality, 1-100 (default: as recorded, else level 0's)")
	f.IntVar(&pyrWorkers, "workers", 0, "encoder workers (0 = GOMAXPROCS)")
	f.BoolVar(&pyrNoAssoc, "no-associated", false, "leave out the label, macro, thumbnail and overview")
	addDropAssociatedFlag(f, &pyrDropAssoc)
	addDescriptionFlag(f, &pyrDesc)
	addICCCopyFlag(pyramidizeCmd, &pyrICC)
	rootCmd.AddCommand(pyramidizeCmd)
}

// parseLevelFactors parses --level-factors: "" or a comma-separated list.
func parseLevelFactors(s string) ([]int, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var out []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil {
			return nil, fmt.Errorf("--level-factors: %q is not a whole number", strings.TrimSpace(f))
		}
		out = append(out, n)
	}
	return out, nil
}

// pyrArgs are the command's arguments, as given.
type pyrArgs struct {
	Input, Output  string
	Force          bool
	NoAssociated   bool
	DropAssociated []string
	Ratio          int
	Factors        []int
	Quality        int
	Workers        int
}

// pyrLevel is a level pyramidize rebuilds.
type pyrLevel struct {
	factor        int // its reduction from level 0, a power of 2
	w, h          int // its size, as written
	tileW, tileH  int
	codec         string // as convert --codec spells it
	quality       string // "q<n>", "lossless", or "" (the codec's default)
	q             int    // the quality it's encoded at; 0 for the codec's default
	recordedLevel int    // its index in the record, or 0
	// enc is how a JPEG level is encoded: the record's tables and
	// colorspace, or level 0's; nil to encode at q in YCbCr.
	enc *jpegEncoding
}

// pyrRun is a resolved, checked pyramidize run.
type pyrRun struct {
	args      pyrArgs
	target    string
	overwrite bool
	slide     *wsireader.Slide
	from      string // "record" or "flags"
	record    string
	l0        pyrLevel
	levels    []pyrLevel
	replaced  int // the input's reduced levels, replaced
	warnings  []string
	// inputBytes is the input's size (a DICOM input's series files).
	inputBytes int64
	// sparse is level 0's dropped tiles, nil when it has none
	// (wsitools#252); sparsifyRecord is sparsify's provenance, when the
	// input has it.
	sparse         *pyrSparse
	sparsifyRecord string
}

// recordedLevelRE is one dropped level in depyramidize's record:
// "1:11500x8228/256/jpeg/q59" (or "/256x240/" for oblong tiles).
// It may end with the level's JPEG encoding: "/rgb/tq000/<DQT, base64url>"
// or "/same" for the level before's.
var recordedLevelRE = regexp.MustCompile(`^(\d+):(\d+)x(\d+)/(\d+)(?:x(\d+))?/([a-z0-9]+)(?:/(q\d+|lossless))?(?:/(same)|/(rgb|ycbcr)/tq([0-3]{3})/([A-Za-z0-9_-]+))?$`)

// parseDepyrRecord parses the dropped levels of depyramidize's provenance
// ("wsitools/<v> depyramidize kept=0 dropped=1:...,2:..."): nil for
// "dropped=none" or no record.
func parseDepyrRecord(prov string) ([]pyrLevel, error) {
	i := strings.Index(prov, " dropped=")
	if i < 0 {
		return nil, nil
	}
	list := strings.Fields(prov[i+len(" dropped="):])
	if len(list) == 0 || list[0] == "none" {
		return nil, nil
	}
	var out []pyrLevel
	for _, item := range strings.Split(list[0], ",") {
		m := recordedLevelRE.FindStringSubmatch(item)
		if m == nil {
			return nil, fmt.Errorf("depyramidize's record of a dropped level, %q, can't be read", item)
		}
		idx, _ := strconv.Atoi(m[1])
		w, _ := strconv.Atoi(m[2])
		h, _ := strconv.Atoi(m[3])
		tw, _ := strconv.Atoi(m[4])
		th := tw
		if m[5] != "" {
			th, _ = strconv.Atoi(m[5])
		}
		l := pyrLevel{w: w, h: h, tileW: tw, tileH: th, codec: m[6], quality: m[7], recordedLevel: idx}
		if strings.HasPrefix(l.quality, "q") {
			l.q, _ = strconv.Atoi(l.quality[1:])
		}
		switch {
		case m[8] == "same":
			if len(out) == 0 || out[len(out)-1].enc == nil {
				return nil, fmt.Errorf("depyramidize's record says level %d is encoded as the one before, which has no encoding recorded", idx)
			}
			l.enc = out[len(out)-1].enc
		case m[9] != "":
			dqt, err := base64.RawURLEncoding.DecodeString(m[11])
			if err != nil {
				return nil, fmt.Errorf("depyramidize's record of level %d's tables can't be read: %w", idx, err)
			}
			l.enc = &jpegEncoding{dqt: dqt, tq: m[10], rgb: m[9] == "rgb"}
		}
		out = append(out, l)
	}
	return out, nil
}

// isPow2 reports whether n is a power of 2 of at least 2.
func isPow2(n int) bool { return n >= 2 && n&(n-1) == 0 }

// planPyramidize resolves and checks a: every check the real run makes
// before it writes. The caller owns r.slide (closed here on error).
func planPyramidize(ctx context.Context, a pyrArgs) (r *pyrRun, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Output == "" {
		return nil, withCode(codeUsage, "", errors.New("--output is required"))
	}
	if a.Ratio != 0 && len(a.Factors) > 0 {
		return nil, withCode(codeUsage, "", errors.New("give --level-ratio or --level-factors, not both"))
	}
	if a.Ratio != 0 && !isPow2(a.Ratio) {
		return nil, withCode(codeUsage, "", fmt.Errorf("--level-ratio %d isn't a power of 2 (other ratios need engine work, wsitools#136)", a.Ratio))
	}
	if a.Quality < 0 || a.Quality > 100 {
		return nil, withCode(codeUsage, "", fmt.Errorf("--quality %d: want 1 to 100", a.Quality))
	}
	st, err := os.Stat(a.Input)
	if err != nil {
		return nil, fmt.Errorf("input: %w", err)
	}
	absIn, _ := filepath.Abs(a.Input)
	absOut, _ := filepath.Abs(a.Output)
	if absIn == absOut {
		return nil, withCode(codeUsage, "", errors.New("the output can't be the input: pyramidize always writes a new file"))
	}
	r = &pyrRun{args: a, overwrite: outputExistsNow(a.Output)}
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
		return nil, unsupportedOp(fmt.Errorf("pyramidize: %s holds %d images (scanned regions); only a single image is supported", a.Input, n))
	}
	if n := len(s.Pyramids()[0].Planes); n != 1 {
		return nil, unsupportedOp(fmt.Errorf("pyramidize: %s holds %d planes (focal planes or channels); only a single plane is supported", a.Input, n))
	}
	if n := len(s.Pyramids()[0].Regions); n > 1 {
		return nil, unsupportedOp(fmt.Errorf("pyramidize: %s holds %d scanned regions; only a single region is supported", a.Input, n))
	}
	if slideIsArchive(s) {
		return nil, errArchive("pyramidize")
	}
	t, ok := downsampleTargetForFormat(format)
	switch {
	case !ok:
		return nil, unsupportedOp(fmt.Errorf("pyramidize writes the input's format, and wsitools can't write %s", format))
	case t == "bif":
		return nil, unsupportedOp(errors.New("pyramidize: BIF levels are stitched from overlapping tiles; rebuilding them isn't supported"))
	}
	r.target = t
	if err := checkDescriptionTarget(r.target); err != nil {
		return nil, err
	}
	p := s.Default()
	l0 := &p.Levels[0]
	if l0.Overlapping {
		return nil, unsupportedOp(errors.New("pyramidize: this slide's level 0 is stitched from overlapping tiles, so it can't be copied as stored"))
	}
	if err := checkTileCopyable("pyramidize", "pyramidize copies level 0 as stored", format, t, p.Levels[:1]); err != nil {
		return nil, err
	}
	r.replaced = len(p.Levels) - 1
	r.inputBytes = slideSize(a.Input, format, st)
	srcLevels := source.FromSlide(s, a.Input).Levels()
	l0Codec := source.CompressionOf(l0.Compression).String()
	r.l0 = pyrLevel{factor: 1, w: l0.Size.W, h: l0.Size.H, tileW: l0.TileSize.W, tileH: l0.TileSize.H,
		codec: l0Codec, quality: levelQualityTag(srcLevels, 0)}
	if e, ok := jpegEncodingOf(srcLevels[0]); ok {
		r.l0.enc = &e
	}
	r.sparsifyRecord = provenanceOf(source.FromSlide(s, a.Input), a.Input, "sparsify")
	sp, serr := findSparseL0(ctx, l0, r.sparsifyRecord)
	if serr != nil {
		return nil, fmt.Errorf("pyramidize: reading level 0's tile table: %w", serr)
	}
	r.sparse = sp

	// The octave sizes the engine builds: level 0 halved, rounding up.
	octave := func(f int) (int, int) {
		chain := retile.ComputeLevels(l0.Size, l0.TileSize.W, l0.TileSize.H, 0, 2, bits.Len(uint(f)))
		last := chain[len(chain)-1]
		return last.Width, last.Height
	}

	r.record = provenanceOf(source.FromSlide(s, a.Input), a.Input, "depyramidize")
	recorded, rerr := parseDepyrRecord(r.record)
	if rerr != nil {
		return nil, unsupportedOp(rerr)
	}
	switch {
	case a.Ratio != 0 || len(a.Factors) > 0:
		r.from = "flags"
		factors := a.Factors
		if a.Ratio != 0 {
			// Down to one tile: the first level whose short side fits one.
			for f := a.Ratio; f <= min(l0.Size.W, l0.Size.H); f *= a.Ratio {
				factors = append(factors, f)
				if w, h := octave(f); min(w, h) <= l0.TileSize.W {
					break
				}
			}
		}
		codecName, keptKnobs, cerr := keptSourceCodecOf(a.Input, source.CompressionOf(l0.Compression), t)
		if cerr != nil {
			return nil, cerr
		}
		q := a.Quality
		if q == 0 {
			q = sourceQualityEstimate(s)
		}
		for i, f := range factors {
			if !isPow2(f) {
				return nil, withCode(codeUsage, "", fmt.Errorf("--level-factors: %d isn't a power of 2 (other factors need engine work, wsitools#136)", f))
			}
			if i > 0 && f <= factors[i-1] {
				return nil, withCode(codeUsage, "", errors.New("--level-factors: list each factor once, increasing"))
			}
			if f > min(l0.Size.W, l0.Size.H) {
				return nil, withCode(codeUsage, "", fmt.Errorf("--level-factors: %d leaves level 0 (%dx%d) smaller than a pixel", f, l0.Size.W, l0.Size.H))
			}
			w, h := octave(f)
			l := pyrLevel{factor: f, w: w, h: h, tileW: l0.TileSize.W, tileH: l0.TileSize.H, codec: codecName}
			if codecName == "jpeg" {
				// Encoded as level 0 is: its tables and colorspace.
				l.enc = r.l0.enc
			}
			if keptKnobs["reversible"] == "true" {
				l.quality = "lossless" // a lossless JPEG 2000 kept lossless (wsitools#218)
			} else if !isLosslessTIFFCodec(codecName) && q > 0 {
				l.q, l.quality = q, fmt.Sprintf("q%d", q)
			} else if isLosslessTIFFCodec(codecName) {
				l.quality = "lossless"
			}
			r.levels = append(r.levels, l)
		}
	case len(recorded) > 0:
		r.from = "record"
		for _, l := range recorded {
			f := int(float64(l0.Size.W)/float64(l.w) + 0.5)
			if !isPow2(f) {
				return nil, unsupportedOp(fmt.Errorf("pyramidize: recorded level %d (%dx%d) is about 1/%d of level 0; only powers of 2 can be rebuilt (wsitools#136); give --level-factors", l.recordedLevel, l.w, l.h, f))
			}
			ow, oh := octave(f)
			if l.w > ow || l.h > oh || ow-l.w > 1 || oh-l.h > 1 {
				return nil, unsupportedOp(fmt.Errorf("pyramidize: recorded level %d (%dx%d) isn't level 0 (%dx%d) reduced %d times; give --level-factors", l.recordedLevel, l.w, l.h, l0.Size.W, l0.Size.H, f))
			}
			l.factor = f
			if a.Quality != 0 && !isLosslessTIFFCodec(l.codec) {
				l.q, l.quality = a.Quality, fmt.Sprintf("q%d", a.Quality)
			}
			if t == "svs" && !svsTransformCodec(l.codec) {
				return nil, unsupportedOp(fmt.Errorf("pyramidize: recorded level %d is %s, which an SVS's levels can't be", l.recordedLevel, l.codec))
			}
			if n := len(r.levels); n > 0 && f <= r.levels[n-1].factor {
				return nil, unsupportedOp(errors.New("pyramidize: the record's levels aren't each smaller than the one before"))
			}
			r.levels = append(r.levels, l)
		}
	default:
		return nil, withCode(codeUsage, "", fmt.Errorf("%s has no depyramidize record of its dropped levels; give --level-ratio or --level-factors", a.Input))
	}
	if len(r.levels) == 0 {
		return nil, withCode(codeUsage, "", errors.New("no levels to build: level 0 is already within one tile"))
	}
	if t == "ife" {
		if err := planIFELayers(r, a, l0); err != nil {
			return nil, err
		}
	}
	if t == "dicom" {
		for _, l := range r.levels {
			switch l.codec {
			case "jpeg", "jpeg2000", "htj2k":
			default:
				return nil, unsupportedOp(fmt.Errorf("pyramidize: DICOM levels can't be %s", l.codec))
			}
			if l.codec != r.levels[0].codec {
				return nil, unsupportedOp(errors.New("pyramidize: a DICOM series' rebuilt levels must share one codec"))
			}
		}
	}
	last := r.levels[len(r.levels)-1]
	if long := max(last.w, last.h); long > 16*last.tileW {
		r.warnings = append(r.warnings, fmt.Sprintf("the smallest level is %dx%d, so viewers decode that much for every zoomed-out view; add factors (e.g. %d,%d) for smaller levels",
			last.w, last.h, last.factor*4, last.factor*16))
	}
	return r, nil
}

// pyramidizeProvenance is what the output records: where the levels came
// from and each rebuilt level's geometry, codec and quality, in
// depyramidize's form.
func pyramidizeProvenance(r *pyrRun) string {
	var parts []string
	for i, l := range r.levels {
		d := fmt.Sprintf("%d:%dx%d/%d/%s", i+1, l.w, l.h, l.tileW, l.codec)
		if l.tileH != l.tileW {
			d = fmt.Sprintf("%d:%dx%d/%dx%d/%s", i+1, l.w, l.h, l.tileW, l.tileH, l.codec)
		}
		if l.quality != "" {
			d += "/" + l.quality
		}
		parts = append(parts, d)
	}
	return fmt.Sprintf("wsitools/%s pyramidize from=%s levels=%s", Version, r.from, strings.Join(parts, ","))
}

// runPyramidize plans a and, unless dryRun, writes the output; then reports.
func runPyramidize(ctx context.Context, w io.Writer, a pyrArgs, dryRun, asJSON bool) error {
	start := time.Now()
	r, err := planPyramidize(ctx, a)
	if err != nil {
		return err
	}
	defer r.slide.Close()
	rep := newPyrReport(r, dryRun)
	if !dryRun {
		if err := writePyramidized(ctx, r, rep.Provenance); err != nil {
			return err
		}
		if st, err := os.Stat(a.Output); err == nil {
			rep.OutputBytes = slideSize(a.Output, r.target, st)
		}
		slog.Info("pyramidize complete", "output", a.Output, "size", formatBytes(rep.OutputBytes),
			"elapsed", time.Since(start).Round(time.Millisecond))
	} else {
		rep.Provenance = ""
	}
	return writePyrReport(w, rep, asJSON)
}

const pyrReportSchema = 1

// pyrReport is what pyramidize reports: with --dry-run, what it would
// write. docs/machine-interface.md describes it.
type pyrReport struct {
	Schema         int    `json:"schema"`
	Kind           string `json:"kind"`
	DryRun         bool   `json:"dry_run"`
	Input          string `json:"input"`
	Output         string `json:"output"`
	Target         string `json:"target"`
	WouldOverwrite bool   `json:"would_overwrite"`
	// From is where the levels come from: "record" (depyramidize's) or
	// "flags"; Record is the record, when the input has one.
	From   string `json:"from"`
	Record string `json:"record,omitempty"`
	// ReplacedLevels counts the input's own reduced levels, replaced.
	ReplacedLevels int              `json:"replaced_levels"`
	Levels         []pyrReportLevel `json:"levels"`
	InputBytes     int64            `json:"input_bytes"`
	// Sparse describes a sparse level 0, whose dropped tiles the rebuilt
	// levels carry (wsitools#252); nil when level 0 has none.
	Sparse      *pyrReportSparse `json:"sparse,omitempty"`
	Warnings    []string         `json:"warnings"`
	OutputBytes int64            `json:"output_bytes,omitempty"`
	Provenance  string           `json:"provenance,omitempty"`
}

type pyrReportLevel struct {
	Index    int      `json:"index"`
	Factor   int      `json:"factor"`
	Size     planSize `json:"size"`
	TileSize planSize `json:"tile_size"`
	Codec    string   `json:"codec"`
	Quality  string   `json:"quality,omitempty"`
	// Kept is true for level 0, copied as stored; the others are rebuilt.
	Kept bool `json:"kept"`
	// Tiles is the level's tile grid, in tiles; DroppedTiles the ones
	// stored as dropped (level 0's as the input stores them).
	Tiles        int `json:"tiles"`
	DroppedTiles int `json:"dropped_tiles"`
}

// pyrReportSparse is a sparse level 0: its dropped tiles (left out, and
// shared blank ones) and the background its dropped tiles read as under a
// kept rebuilt tile, with where that came from: "sparsify" (its record),
// "blank" (level 0's blank tile) or "white".
type pyrReportSparse struct {
	DroppedTiles   int      `json:"dropped_tiles"`
	AbsentTiles    int      `json:"absent_tiles"`
	BlankTiles     int      `json:"blank_tiles"`
	Background     [3]uint8 `json:"background"`
	BackgroundFrom string   `json:"background_from"`
}

func newPyrReport(r *pyrRun, dryRun bool) pyrReport {
	rep := pyrReport{
		Schema: pyrReportSchema, Kind: "pyramidize", DryRun: dryRun,
		Input: r.args.Input, Output: r.args.Output, Target: r.target, WouldOverwrite: r.overwrite,
		From: r.from, Record: r.record, ReplacedLevels: r.replaced, InputBytes: r.inputBytes,
		Warnings: append([]string{}, r.warnings...), Provenance: pyramidizeProvenance(r),
	}
	if s := r.sparse; s != nil {
		rep.Sparse = &pyrReportSparse{DroppedTiles: s.l0.Count(), AbsentTiles: s.absent, BlankTiles: s.flat,
			Background: s.bg, BackgroundFrom: s.bgFrom}
	}
	for i, l := range append([]pyrLevel{r.l0}, r.levels...) {
		rl := pyrReportLevel{
			Index: i, Factor: l.factor, Size: planSize{l.w, l.h}, TileSize: planSize{l.tileW, l.tileH},
			Codec: l.codec, Quality: l.quality, Kept: i == 0,
		}
		built := r.builtSize(l)
		rl.Tiles = ((built.W + l.tileW - 1) / l.tileW) * ((built.H + l.tileH - 1) / l.tileH)
		switch {
		case r.sparse == nil:
		case i == 0:
			rl.DroppedTiles = r.sparse.l0.Count()
		default:
			rl.DroppedTiles = r.sparse.grid(built, wsireader.Size{W: l.tileW, H: l.tileH}).Count()
		}
		rep.Levels = append(rep.Levels, rl)
	}
	return rep
}

// builtSize is the size rebuilt level l is built at, whose tile grid the
// written level has: its own, except in IFE, whose writer builds level 0's
// octaves, rounding up, and records each layer's size rounded.
func (r *pyrRun) builtSize(l pyrLevel) wsireader.Size {
	if r.target != "ife" || l.factor < 2 {
		return wsireader.Size{W: l.w, H: l.h}
	}
	chain := retile.ComputeLevels(wsireader.Size{W: r.l0.w, H: r.l0.h}, l.tileW, l.tileH, 0, 2, bits.Len(uint(l.factor)))
	last := chain[len(chain)-1]
	return wsireader.Size{W: last.Width, H: last.Height}
}

func writePyrReport(w io.Writer, rep pyrReport, asJSON bool) error {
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
	from := "from depyramidize's record"
	if rep.From == "flags" {
		from = "from the factors given"
	}
	fmt.Fprintf(w, "levels:  %s", from)
	if rep.ReplacedLevels > 0 {
		fmt.Fprintf(w, "; the input's %s replaced", plural(rep.ReplacedLevels, "reduced level"))
	}
	fmt.Fprintln(w)
	for _, l := range rep.Levels {
		q := l.Codec
		if l.Quality != "" {
			q += " " + l.Quality
		}
		what := "rebuilt"
		if l.Kept {
			what = "kept as stored"
		}
		if rep.Sparse != nil {
			what += fmt.Sprintf(", %d of %d tiles dropped", l.DroppedTiles, l.Tiles)
		}
		fmt.Fprintf(w, "  level %d: %dx%d (1/%d), tile %dx%d, %s: %s\n",
			l.Index, l.Size.W, l.Size.H, l.Factor, l.TileSize.W, l.TileSize.H, q, what)
	}
	if s := rep.Sparse; s != nil {
		fmt.Fprintf(w, "sparse:  a rebuilt tile over only dropped level-0 tiles is dropped too; dropped tiles under a kept one read as %d,%d,%d (%s)\n",
			s.Background[0], s.Background[1], s.Background[2], backgroundFromText(s.BackgroundFrom))
	}
	if rep.OutputBytes > 0 {
		fmt.Fprintf(w, "wrote:   %s (%s)\n", rep.Output, formatBytes(rep.OutputBytes))
	}
	for _, warn := range rep.Warnings {
		fmt.Fprintf(w, "note:    %s\n", warn)
	}
	return nil
}
