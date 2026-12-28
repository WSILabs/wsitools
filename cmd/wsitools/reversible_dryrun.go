package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/codec/jpegxl"
	"github.com/wsilabs/wsitools/internal/source"
)

// The --reversible dry run (the design's "Dry run"): every check the
// archive makes, a scan of every stored tile's JPEG header for what libjxl
// can't recompress, and a sample of tiles recompressed per level to
// estimate the archive's size. It writes nothing.

var (
	cvDryRun bool
	cvJSON   bool
)

// reversibleSamples is how many tiles of each level the dry run recompresses.
const reversibleSamples = 24

// reversibleRefusalsListed is how many refused tiles a level lists.
const reversibleRefusalsListed = 10

const reversibleReportSchema = 1

// reversibleReport is what --reversible --dry-run reports.
// docs/machine-interface.md describes it.
type reversibleReport struct {
	Schema int `json:"schema"`
	// Kind is "reversible": convert's dry runs print one document per
	// path, told apart by kind (wsitools#215).
	Kind           string `json:"kind"`
	DryRun         bool   `json:"dry_run"`
	Input          string `json:"input"`
	Output         string `json:"output"`
	Target         string `json:"target"`
	WouldOverwrite bool   `json:"would_overwrite"`
	LibJXL         string `json:"libjxl"`
	Effort         int    `json:"effort"`
	// Levels are the levels the archive would hold, level 0 first.
	Levels     []reversibleReportLevel `json:"levels"`
	InputBytes int64                   `json:"input_bytes"`
	// StoredBytes is the levels' stored tiles' bytes; EstimatedBytes their
	// estimated bytes in the archive.
	StoredBytes    int64 `json:"stored_bytes"`
	EstimatedBytes int64 `json:"estimated_bytes"`
	// EstimatedOutputBytes is InputBytes less StoredBytes plus
	// EstimatedBytes; null with --no-associated, --drop-associated or
	// --keep-levels, which leave out more than the estimate covers.
	EstimatedOutputBytes *int64 `json:"estimated_output_bytes"`
	// RefusedTiles counts the tiles that would refuse the slide; when it
	// isn't 0, the real run refuses and writes nothing.
	RefusedTiles int `json:"refused_tiles"`
}

type reversibleReportLevel struct {
	Index    int      `json:"index"`
	Size     planSize `json:"size"`
	TileSize planSize `json:"tile_size"`
	Tiles    int      `json:"tiles"`
	// StoredTiles are the distinct tiles stored (a tile several cells share
	// counts once) and StoredBytes their bytes; EmptyTiles the cells with
	// none.
	StoredTiles int   `json:"stored_tiles"`
	StoredBytes int64 `json:"stored_bytes"`
	EmptyTiles  int   `json:"empty_tiles"`
	// SampledTiles were recompressed: SampledBytes stored, SampledArchiveBytes
	// as JPEG XL. EstimatedBytes is StoredBytes scaled by their ratio.
	SampledTiles        int   `json:"sampled_tiles"`
	SampledBytes        int64 `json:"sampled_bytes"`
	SampledArchiveBytes int64 `json:"sampled_archive_bytes"`
	EstimatedBytes      int64 `json:"estimated_bytes"`
	RefusedTiles        int   `json:"refused_tiles"`
	// Refused lists the first refused tiles.
	Refused []reversibleRefusal `json:"refused,omitempty"`
}

type reversibleRefusal struct {
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Reason string `json:"reason"`
}

// runReversibleDryRun reports what archiving input with arch would write.
func runReversibleDryRun(ctx context.Context, w io.Writer, input, target string, arch *reversibleArchive) error {
	if arch.restore {
		return withCode(codeUsage, "", errors.New("--dry-run with --reversible reports an archive; it doesn't report a restore"))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := os.Stat(input)
	if err != nil {
		return fmt.Errorf("input %s: %w", input, err)
	}
	rep := reversibleReport{
		Schema: reversibleReportSchema, Kind: "reversible", DryRun: true,
		Input: input, Output: cvOutput, Target: target,
		WouldOverwrite: outputExistsNow(cvOutput),
		LibJXL:         jpegxl.EncoderVersion(), Effort: arch.effort,
	}
	if rep.WouldOverwrite && !cvForce {
		return outputExists(cvOutput)
	}
	src, err := source.Open(input)
	if err != nil {
		return source.OpenFailed(input, err)
	}
	defer src.Close()
	rep.InputBytes = slideSize(input, src.Format(), st)
	if src, err = keepConvertLevels(src); err != nil {
		return err
	}
	if err := arch.checkSource(src); err != nil {
		return err
	}
	var firstRefusal error
	dicom := src.Format() == string(wsireader.FormatDICOM)
	for _, orig := range src.Levels() {
		var la *levelArchive
		if dicom {
			la = arch.dicomLevel(orig)
		} else if la, err = arch.level(orig); err != nil {
			return err
		}
		l, err := dryRunLevel(ctx, la, orig)
		if err != nil {
			return err
		}
		rep.Levels = append(rep.Levels, l)
		rep.StoredBytes += l.StoredBytes
		rep.EstimatedBytes += l.EstimatedBytes
		rep.RefusedTiles += l.RefusedTiles
		if firstRefusal == nil && len(l.Refused) > 0 {
			r := l.Refused[0]
			firstRefusal = reversibleError(l.Index, fmt.Errorf("tile (%d,%d): %s: %w", r.X, r.Y, r.Reason, jpegxl.ErrNotReversible))
		}
	}
	// Not for DICOM: the writer writes every instance's attributes anew
	// (each with the source's ICC profile), so the input's size says little
	// of the output's.
	if !cvNoAssociated && len(cvDropAssoc) == 0 && cvKeep == nil && !dicom {
		est := rep.InputBytes - rep.StoredBytes + rep.EstimatedBytes
		rep.EstimatedOutputBytes = &est
	}
	if err := writeReversibleReport(w, rep, cvJSON); err != nil {
		return err
	}
	// Refused as the real run refuses, after the report.
	return firstRefusal
}

// dryRunLevel scans every stored tile of la's level and recompresses a
// sample of them.
func dryRunLevel(ctx context.Context, la *levelArchive, orig source.Level) (reversibleReportLevel, error) {
	g := orig.Grid()
	ts := orig.TileSize()
	out := reversibleReportLevel{
		Index: orig.Index(), Size: planSize{orig.Size().X, orig.Size().Y},
		TileSize: planSize{ts.X, ts.Y}, Tiles: g.X * g.Y,
	}
	// The distinct stored tiles, in raster order.
	type cell struct{ x, y int }
	var cells []cell
	seen := map[wsireader.TileLocation]bool{}
	buf := make([]byte, la.lvl.TileMaxSize())
	for y := range g.Y {
		for x := range g.X {
			if loc, ok := source.TileLocationOf(orig, x, y); ok {
				if loc.Length == 0 {
					out.EmptyTiles++
					continue
				}
				if seen[loc] {
					continue
				}
				seen[loc] = true
			}
			cells = append(cells, cell{x, y})
		}
	}
	stride := max(1, len(cells)/reversibleSamples)
	for i, c := range cells {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		n, err := la.lvl.TileInto(c.x, c.y, buf)
		if errors.Is(err, wsireader.ErrSparseTile) {
			out.EmptyTiles++
			continue
		}
		if err != nil {
			return out, fmt.Errorf("read tile L%d(%d,%d): %w", orig.Index(), c.x, c.y, err)
		}
		out.StoredTiles++
		out.StoredBytes += int64(n)
		refuse := func(err error) {
			out.RefusedTiles++
			if len(out.Refused) < reversibleRefusalsListed {
				out.Refused = append(out.Refused, reversibleRefusal{X: c.x, Y: c.y, Reason: refusalReason(err)})
			}
		}
		jpg, err := la.spliced(buf[:n])
		if err == nil {
			err = jpegxl.CheckRecompressible(jpg)
		}
		if err != nil {
			refuse(err)
			continue
		}
		if i%stride != 0 || out.SampledTiles >= reversibleSamples {
			continue
		}
		jxl, err := la.recompress(buf[:n])
		if err != nil {
			refuse(err)
			continue
		}
		out.SampledTiles++
		out.SampledBytes += int64(n)
		out.SampledArchiveBytes += int64(len(jxl))
	}
	if out.SampledBytes > 0 {
		out.EstimatedBytes = int64(float64(out.StoredBytes) * float64(out.SampledArchiveBytes) / float64(out.SampledBytes))
	}
	return out, nil
}

// refusalReason is err's message without the codec's prefix.
func refusalReason(err error) string {
	msg := err.Error()
	for _, p := range []string{"codec/jpegxl: "} {
		if len(msg) > len(p) && msg[:len(p)] == p {
			msg = msg[len(p):]
		}
	}
	return msg
}

// writeReversibleReport prints rep: JSON with asJSON, else a summary.
func writeReversibleReport(w io.Writer, rep reversibleReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	fmt.Fprintln(w, "dry run: nothing written")
	fmt.Fprintf(w, "input:   %s (%s)\n", rep.Input, formatBytes(rep.InputBytes))
	fmt.Fprintf(w, "output:  %s (%s, reversible JPEG XL, libjxl %s, effort %d)", rep.Output, rep.Target, rep.LibJXL, rep.Effort)
	if rep.WouldOverwrite {
		fmt.Fprint(w, ", would be overwritten")
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "levels:")
	for _, l := range rep.Levels {
		fmt.Fprintf(w, "  level %d: %dx%d, %s, %s → about %s (from %s)",
			l.Index, l.Size.W, l.Size.H, plural(l.StoredTiles, "tile"), formatBytes(l.StoredBytes),
			formatBytes(l.EstimatedBytes), plural(l.SampledTiles, "sampled tile"))
		if l.RefusedTiles > 0 {
			fmt.Fprintf(w, ", %s refused", plural(l.RefusedTiles, "tile"))
		}
		fmt.Fprintln(w)
		for _, r := range l.Refused {
			fmt.Fprintf(w, "    tile (%d,%d): %s\n", r.X, r.Y, r.Reason)
		}
	}
	fmt.Fprintf(w, "tiles:   %s → about %s", formatBytes(rep.StoredBytes), formatBytes(rep.EstimatedBytes))
	if rep.StoredBytes > 0 {
		fmt.Fprintf(w, " (%.0f%% smaller)", 100*(1-float64(rep.EstimatedBytes)/float64(rep.StoredBytes)))
	}
	fmt.Fprintln(w)
	if rep.EstimatedOutputBytes != nil {
		fmt.Fprintf(w, "output:  about %s\n", formatBytes(*rep.EstimatedOutputBytes))
	}
	if rep.RefusedTiles > 0 {
		fmt.Fprintf(w, "refused: %s can't be recompressed reversibly, so the slide can't be archived\n", plural(rep.RefusedTiles, "tile"))
	}
	return nil
}
