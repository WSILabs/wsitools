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
	sparsifyMargin    int
	sparsifyThreshold float64
	sparsifyCheck     string
	sparsifyMinObject float64
	sparsifyBG        string
	sparsifyDryRun    bool
	sparsifyJSON      bool
	sparsifyWorkers   int
	sparsifyNoAssoc   bool
)

var sparsifyCmd = &cobra.Command{
	Use:   "sparsify [flags] <slide>",
	Short: "Keep only the tiles that hold tissue; background tiles become one shared blank tile",
	Long: `sparsify shrinks a slide by keeping only the tiles that hold tissue.
Tissue tiles are copied as stored, byte for byte. In the TIFF family (SVS,
generic TIFF, OME-TIFF, COG-WSI), every background tile of a level points at
one shared blank tile.

A tissue detector picks the tiles to keep from a thumbnail of the whole
slide. With --check all (the default), every other level-0 tile is decoded
and kept anyway if it holds a stained object of at least --min-object µm², or
more than 1% stained pixels. A lower level's tile is dropped only if every
level-0 tile under it was.

The output records how it was made (in the SVS ImageDescription, the OME-XML,
or the TIFF and COG-WSI provenance string); info shows it.

--dry-run reports what would be dropped and writes nothing. --json prints the
report as JSON, for a dry run or a real one.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		o := sparsifyArgs{
			Input: args[0], Output: sparsifyOutput, Force: sparsifyForce, To: sparsifyTo,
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
		if err := writeSparsified(r); err != nil {
			return err
		}
	}
	rep := newSparsifyReport(r, dryRun)
	if !dryRun {
		if st, err := os.Stat(o.Output); err == nil {
			rep.OutputBytes = st.Size()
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
	f.StringVar(&sparsifyTo, "to", "", "output format: svs, tiff, ome-tiff or cog-wsi (default: the input's)")
	f.IntVar(&sparsifyMargin, "margin", 0, "level-0 tiles kept around the tissue mask")
	f.Float64Var(&sparsifyThreshold, "threshold", 0, "the detector's ΔE threshold (default: automatic, at least 8)")
	f.StringVar(&sparsifyCheck, "check", "all", "full-resolution check of the tiles to drop: all, near or off")
	f.Float64Var(&sparsifyMinObject, "min-object", sparsify.MinObject, "smallest stained object, in µm², that keeps a tile in the check")
	f.StringVar(&sparsifyBG, "background", "", "background color R,G,B (default: estimated from the slide)")
	f.BoolVar(&sparsifyDryRun, "dry-run", false, "report what would be dropped and write nothing")
	f.BoolVar(&sparsifyJSON, "json", false, "print the report as JSON")
	f.IntVar(&sparsifyWorkers, "workers", 0, "decode workers for the check (default: NumCPU)")
	f.BoolVar(&sparsifyNoAssoc, "no-associated", false, "leave out the label, macro, thumbnail and overview")
	rootCmd.AddCommand(sparsifyCmd)
}

// sparsifyArgs are the command's arguments, as given.
type sparsifyArgs struct {
	Input, Output string
	Force         bool
	To            string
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
	"svs": "shared", "tiff": "shared", "ome-tiff": "shared", "cog-wsi": "shared",
}

// sparsifyRun is a resolved, checked sparsify run and its plan.
type sparsifyRun struct {
	args      sparsifyArgs
	target    string
	storage   string // "shared" or "empty"
	overwrite bool
	slide     *wsireader.Slide
	plane     *wsireader.Plane
	plan      *sparsify.Plan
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
	if n := len(s.Pyramids()); n != 1 {
		return nil, unsupportedOp(fmt.Errorf("sparsify: %s holds %d images (scanned regions); only a single image is supported", o.Input, n))
	}
	if n := len(s.Pyramids()[0].Planes); n != 1 {
		return nil, unsupportedOp(fmt.Errorf("sparsify: %s holds %d planes (focal planes or channels); only a single plane is supported", o.Input, n))
	}
	r.slide, r.plane = s, s.Default()
	if multiRegionSCN(s) {
		return nil, unsupportedOp(fmt.Errorf("sparsify: %s holds several scanned regions; only a single region is supported", o.Input))
	}

	r.target = o.To
	if r.target == "" {
		t, ok := downsampleTargetForFormat(string(s.Format()))
		switch {
		case !ok:
			return nil, unsupportedOp(fmt.Errorf("sparsify keeps the input's format, which it can't write for %s; pass --to svs, tiff, ome-tiff or cog-wsi", s.Format()))
		case sparsifyTargets[t] == "":
			return nil, unsupportedOp(fmt.Errorf("sparsify doesn't write %s yet; pass --to svs, tiff, ome-tiff or cog-wsi", t))
		}
		r.target = t
	}
	r.storage = sparsifyTargets[r.target]
	if r.storage == "" {
		return nil, unsupportedOp(fmt.Errorf("sparsify doesn't write %s yet; use svs, tiff, ome-tiff or cog-wsi", r.target))
	}
	for i := range r.plane.Levels {
		comp := source.CompressionOf(r.plane.Levels[i].Compression)
		if !nativelyTiled(string(s.Format())) || !targetAcceptsCodec(r.target, comp) {
			return nil, unsupportedOp(fmt.Errorf("sparsify: %s's %s tiles can't be copied into %s as stored; sparsify never re-encodes tissue", s.Format(), comp, r.target))
		}
	}
	if err := checkBlankable(r.plane); err != nil {
		return nil, err
	}

	opts := sparsify.Options{
		Margin: o.Margin, Check: check, Threshold: o.Threshold, Background: bg,
		MinObject: o.MinObject, Workers: o.Workers,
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
	case errors.Is(err, context.Canceled):
		return nil, err
	case err != nil:
		return nil, fmt.Errorf("sparsify %s: %w", o.Input, err)
	}
	return r, nil
}

// multiRegionSCN reports whether s is a Leica SCN of several scanned
// regions. wsireader composes them into one pyramid and fills the gaps with
// synthesized tiles, which are the SCN reader's only tiles not stored as a
// byte range of the file (WSILabs/wsireader#145 asks for a public signal).
func multiRegionSCN(s *wsireader.Slide) bool {
	if s.Format() != wsireader.FormatLeicaSCN {
		return false
	}
	l := &s.Default().Levels[0]
	for y := range l.Grid.H {
		for x := range l.Grid.W {
			if _, err := l.TileLocation(x, y); errors.Is(err, wsireader.ErrTileNotStored) {
				return true
			}
		}
	}
	return false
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
