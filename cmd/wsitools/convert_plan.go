package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/source"
)

// The general dry run (wsitools#133): convert --dry-run without --rect, and
// downsample --dry-run, into the TIFF family or DICOM. Each converter runs
// its own checks and plans its levels as the real run does, then reports
// them (reportConvertPlan) instead of writing anything. convert --rect is a
// crop and reports crop's plan; --reversible reports its own.

// convertPlanning, when set, makes the converters report their plan
// instead of writing.
var convertPlanning *convertPlanReq

// convertPlanReq is what the command asked for: the document's kind
// ("convert" or "downsample"), JSON or a summary, and the paths.
type convertPlanReq struct {
	kind          string
	json          bool
	input, output string
	container     string
	stdout        io.Writer
}

// convertPlan is the general dry run's document (docs/machine-interface.md,
// "Convert dry run").
type convertPlan struct {
	Schema    int    `json:"schema"`
	Kind      string `json:"kind"` // "convert" or "downsample"
	Input     string `json:"input"`
	Output    string `json:"output"`
	Container string `json:"container"`
	// Codec is the re-encoded levels' codec; "" when every level is copied.
	Codec  string `json:"codec"`
	Factor int    `json:"factor"`
	// ICC is the --icc choice that applies: "embed", "ignore" or "apply";
	// "embed" for --icc apply on a source with no profile, with a note.
	ICC   string   `json:"icc"`
	Notes []string `json:"notes,omitempty"`
	// Levels is the output pyramid, level 0 first: each level's size, tile
	// size, and whether its tiles are copied as stored or re-encoded.
	Levels               []convertPlanLevel `json:"levels"`
	WouldOverwrite       bool               `json:"would_overwrite"`
	EstimatedBytes       int64              `json:"estimated_bytes"`
	UncompressedBytes    int64              `json:"uncompressed_bytes"`
	EstimateSampledTiles int                `json:"estimate_sampled_tiles"`
}

// convertPlanLevel is one output level.
type convertPlanLevel struct {
	W        int      `json:"w"`
	H        int      `json:"h"`
	TileSize planSize `json:"tile_size"`
	Tiles    string   `json:"tiles"` // "copy" or "encode"

	src source.Level // a copied level's source, for its stored bytes
}

// copiedLevels is the plan for levels copied as stored.
func copiedLevels(levels []source.Level) []convertPlanLevel {
	out := make([]convertPlanLevel, len(levels))
	for i, l := range levels {
		s, t := l.Size(), l.TileSize()
		out[i] = convertPlanLevel{W: s.X, H: s.Y, TileSize: planSize{t.X, t.Y}, Tiles: "copy", src: l}
	}
	return out
}

// encodedSourceLevels is the plan for levels re-encoded at the source's own
// geometry (a 1:1 transcode).
func encodedSourceLevels(levels []source.Level) []convertPlanLevel {
	out := copiedLevels(levels)
	for i := range out {
		out[i].Tiles, out[i].src = "encode", nil
	}
	return out
}

// encodedSpecLevels is the plan for the retile engine's levels: the ones it
// writes, at the size it writes them (SinkWidth/Height where set).
func encodedSpecLevels(specs []retile.LevelSpec) []convertPlanLevel {
	var out []convertPlanLevel
	for _, s := range specs {
		if s.Intermediate {
			continue
		}
		w, h := s.Width, s.Height
		if s.SinkWidth > 0 && s.SinkHeight > 0 {
			w, h = s.SinkWidth, s.SinkHeight
		}
		out = append(out, convertPlanLevel{W: w, H: h, TileSize: planSize{s.TileW, s.TileH}, Tiles: "encode"})
	}
	return out
}

// convertPlanTarget reports whether the general dry run covers target.
func convertPlanTarget(target string) bool {
	switch target {
	case "svs", "tiff", "ome-tiff", "cog-wsi", "dicom":
		return true
	}
	return false
}

// errNoConvertPlan refuses a dry run for a convert this version can't plan
// yet: an unsupported operation, not a usage mistake (wsitools#279).
func errNoConvertPlan(what string) error {
	return unsupportedOp(fmt.Errorf("--dry-run: no dry run yet for %s (wsitools#133)", what))
}

// reportConvertPlan reports the plan of levels, written from slide's
// default plane (encoded levels sampled with fac at knobs, codecName their
// codec) at factor, and writes nothing.
func reportConvertPlan(ctx context.Context, slide *wsireader.Slide, levels []convertPlanLevel, codecName string, factor int,
	fac codec.EncoderFactory, knobs map[string]string) error {
	req := convertPlanning
	if req == nil {
		return errors.New("internal: no convert plan requested")
	}
	setEventOutput("") // nothing is written
	p := convertPlan{
		Schema: cropPlanSchema, Kind: req.kind, Input: req.input, Output: req.output, Container: req.container,
		Factor: max(factor, 1), Levels: levels, WouldOverwrite: outputExistsNow(req.output),
		ICC: source.WriteColor().String(),
	}
	if iccNote != "" {
		p.Notes = append(p.Notes, iccNote)
	}
	encoders := map[int]*codecTileEncoder{}
	defer func() {
		for _, te := range encoders {
			_ = te.enc.Close()
		}
	}()
	var plane *wsireader.Plane
	var region wsireader.Region
	if slide != nil {
		plane = source.WritePlane(slide)
		region = wsireader.Region{Size: plane.Levels[0].Size}
	}
	for i, l := range levels {
		p.UncompressedBytes += int64(l.W) * int64(l.H) * 3
		if l.Tiles == "copy" {
			p.EstimatedBytes += storedLevelBytes(l.src)
			continue
		}
		p.Codec = codecName
		if fac == nil || plane == nil {
			return fmt.Errorf("internal: no encoder to estimate level %d", i)
		}
		tile := l.TileSize.W
		te := encoders[tile]
		if te == nil {
			enc, err := fac.NewEncoder(codec.LevelGeometry{TileWidth: tile, TileHeight: tile, PixelFormat: codec.PixelFormatRGB8},
				codec.Quality{Knobs: withSourceSubsampling(knobs, fac.Name(), slide)})
			if err != nil {
				return fmt.Errorf("estimate: %w", err)
			}
			te = &codecTileEncoder{enc: enc, tileW: tile, tileH: tile}
			encoders[tile] = te
		}
		b, n, err := sampleLevelBytes(ctx, plane, region, planSize{l.W, l.H}, tile, te, i)
		if err != nil {
			return err
		}
		p.EstimatedBytes += b
		p.EstimateSampledTiles += n
	}
	return printConvertPlan(req, p)
}

// storedLevelBytes is a copied level's stored tile bytes, from its source's
// tile tables (a shared tile counted once per tile that uses it, as a copy
// writes it).
func storedLevelBytes(l source.Level) int64 {
	if l == nil {
		return 0
	}
	g := l.Grid()
	var n int64
	for y := range g.Y {
		for x := range g.X {
			if loc, ok := source.TileLocationOf(l, x, y); ok {
				n += loc.Length
			}
		}
	}
	return n
}

func printConvertPlan(req *convertPlanReq, p convertPlan) error {
	w := req.stdout
	if w == nil {
		w = os.Stdout
	}
	if req.json {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(p)
	}
	fmt.Fprintf(w, "dry run: nothing written\n")
	fmt.Fprintf(w, "input:     %s\n", p.Input)
	fmt.Fprintf(w, "output:    %s (%s)", p.Output, p.Container)
	if p.WouldOverwrite {
		fmt.Fprint(w, ", would be overwritten")
	}
	fmt.Fprintln(w)
	if p.Factor > 1 {
		fmt.Fprintf(w, "factor:    %d\n", p.Factor)
	}
	if p.ICC != "" && p.ICC != "embed" {
		fmt.Fprintf(w, "icc:       %s\n", p.ICC)
	}
	var lv []string
	for _, l := range p.Levels {
		how := "copied"
		if l.Tiles == "encode" {
			how = "re-encoded as " + p.Codec
		}
		lv = append(lv, fmt.Sprintf("%dx%d (%dx%d tiles, %s)", l.W, l.H, l.TileSize.W, l.TileSize.H, how))
	}
	fmt.Fprintf(w, "levels:    %s\n", strings.Join(lv, "\n           "))
	fmt.Fprintf(w, "size:      about %s (%s uncompressed; estimated from %s, without the associated images)\n",
		formatBytes(p.EstimatedBytes), formatBytes(p.UncompressedBytes), plural(p.EstimateSampledTiles, "sampled tile"))
	return nil
}

// withTileSizeOverride is levels with --tile-size applied to the ones the
// engine writes, as convertTranscodeTIFF and convertTranscodeCOGWSI apply it.
func withTileSizeOverride(levels []retile.LevelSpec) []retile.LevelSpec {
	if cvTileSize <= 0 {
		return levels
	}
	for i := range levels {
		if levels[i].Intermediate {
			continue
		}
		levels[i].TileW, levels[i].TileH = cvTileSize, cvTileSize
		levels[i].Cols = (levels[i].Width + cvTileSize - 1) / cvTileSize
		levels[i].Rows = (levels[i].Height + cvTileSize - 1) / cvTileSize
	}
	return levels
}

// planTIFFReencode is runConvertTIFFReencode's plan: the engine's levels for
// an octave-aligned lossy transcode, else the source's levels re-encoded 1:1.
func planTIFFReencode(ctx context.Context, slide *wsireader.Slide, src source.Source, codecName string, fac codec.EncoderFactory, knobs map[string]string) error {
	lossless := false
	if probe, err := fac.NewEncoder(codec.LevelGeometry{TileWidth: 256, TileHeight: 256, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs}); err == nil {
		lossless = encoderIsLossless(probe)
		_ = probe.Close()
	}
	if levels, ok := transcodeOctaveLevels(srcLevelDimsFromSlide(slide)); ok && !lossless {
		return reportConvertPlan(ctx, slide, encodedSpecLevels(withTileSizeOverride(levels)), codecName, 1, fac, knobs)
	}
	if srcL0TileW := source.WritePlane(slide).Levels[0].TileSize.W; cvTileSize > 0 && cvTileSize != srcL0TileW {
		return fmt.Errorf("--tile-size %d differs from the source tiling (%d) and this path (lossless or non-octave-aligned source) cannot re-tile; omit --tile-size, or use a lossy octave-aligned conversion", cvTileSize, srcL0TileW)
	}
	return reportConvertPlan(ctx, slide, encodedSourceLevels(src.Levels()), codecName, 1, fac, knobs)
}

// planCOGWSIReencode is reencodeCOGWSI's plan.
func planCOGWSIReencode(ctx context.Context, slide *wsireader.Slide, srcCodec source.Compression) error {
	codecName, err := reencodeCodecFor(srcCodec, cvCodec)
	if err != nil {
		return err
	}
	knobs, err := parseQualityKnobs(cvQuality)
	if err != nil {
		return fmt.Errorf("--quality: %w", err)
	}
	knobs = withSourceSubsampling(knobs, codecName, slide)
	if cvQuality == "" {
		knobs = withSourceQualityFloor(knobs, slide)
	}
	fac, err := codec.Lookup(codecName)
	if err != nil {
		return fmt.Errorf("--codec %q: %w", codecName, err)
	}
	levels, ok := transcodeOctaveLevels(srcLevelDimsFromSlide(slide))
	if ok {
		levels = withTileSizeOverride(levels)
	} else {
		l0 := source.WritePlane(slide).Levels[0]
		levels = octaveLevelSpecsFor(l0.Size, resolveTileSize(l0.TileSize.W, l0.TileSize.H, cvTileSize))
	}
	return reportConvertPlan(ctx, slide, encodedSpecLevels(levels), codecName, 1, fac, knobs)
}

// planReduce is the plan of a reduce (convert --factor or --target-mag, and
// downsample) into target, by dispatchDownsampleByTarget's checks and the
// level chain each target's writer builds.
func planReduce(ctx context.Context, target, input, output string, factor, targetMag, quality, workers int, tileOrderName string, force bool, codecName, qualityStr string) error {
	if !convertPlanTarget(target) {
		return errNoConvertPlan("--to " + target)
	}
	if _, err := checkReducePaths(input, output, force, quality, workers); err != nil {
		return err
	}
	fac, knobs, resolvedCodec, err := resolveTransformCodec(codecName, qualityStr)
	if err != nil {
		return err
	}
	r, err := openReduceSource(input, factor, targetMag, tileOrderName, target == "svs")
	if err != nil {
		return err
	}
	defer r.src.Close()
	l0 := source.WritePlane(r.src).Levels[0]
	outL0 := wsireader.Size{W: l0.Size.W / r.factor, H: l0.Size.H / r.factor}
	if target == "dicom" {
		outL0 = wsireader.Size{W: r.outW, H: r.outH}
	}
	if outL0.W <= 0 || outL0.H <= 0 {
		return fmt.Errorf("output L0 dimensions degenerate: %dx%d (factor %d too large)", outL0.W, outL0.H, r.factor)
	}
	outTile := resolveTileSize(l0.TileSize.W, l0.TileSize.H, cvTileSize)
	levels := octaveLevelSpecsFor(outL0, outTile)
	switch target {
	case "svs", "tiff", "ome-tiff":
		// buildPyramid keeps the source's level ratios where the factor lines
		// up with a source level.
		if dl, ok := downsampleSelectOctaveLevels(srcLevelDimsFromSlide(r.src), outL0.W, outL0.H, outTile, r.factor); ok {
			levels = dl
		}
	}
	return reportConvertPlan(ctx, r.src, encodedSpecLevels(levels), resolvedCodec, r.factor, fac, knobs)
}

// planDICOM reports a DICOM plan whose re-encoded levels are codecName at
// quality (xyb: lossy JPEG XL coded in XYB, wsitools#230).
func planDICOM(ctx context.Context, slide *wsireader.Slide, levels []convertPlanLevel, codecName string, quality int, xyb bool) error {
	fac, err := codec.Lookup(codecName)
	if err != nil {
		return fmt.Errorf("--codec %q: %w", codecName, err)
	}
	knobs := map[string]string{"q": fmt.Sprint(quality)}
	if codecName == "jpegxl" {
		knobs["xyb"] = fmt.Sprint(xyb)
	}
	return reportConvertPlan(ctx, slide, levels, codecName, 1, fac, knobs)
}
