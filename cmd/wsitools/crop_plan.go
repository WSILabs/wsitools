package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/retile"
)

// crop --dry-run: everything runCrop resolves and checks, reported instead
// of written. runCrop builds the plan at the point where it would start
// reading pixels, so the rectangle, the checks and the errors are the real
// run's; cropOutputLevels picks the level chain with the same helpers the
// emitters use (TestCropDryRunMatchesCrop compares the two).

var (
	cropDryRun bool
	cropJSON   bool
)

// cropPlanSchema is the version of the crop --dry-run --json document.
const cropPlanSchema = 1

type planRect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

type planSize struct {
	W int `json:"w"`
	H int `json:"h"`
}

// cropPlan is the crop --dry-run report.
type cropPlan struct {
	Schema int `json:"schema"`
	// Kind is "crop": convert's dry runs print one document per path, told
	// apart by kind (wsitools#215).
	Kind           string     `json:"kind"`
	Input          string     `json:"input"`
	Output         string     `json:"output"`
	Container      string     `json:"container"`
	Requested      planRect   `json:"requested"`
	Resolved       planRect   `json:"resolved"`
	Lossless       bool       `json:"lossless"`
	Level0         string     `json:"level0"` // "copy" (lossless) or "encode"
	Codec          string     `json:"codec"`  // the codec of the re-encoded levels
	TileSize       planSize   `json:"tile_size"`
	Levels         []planSize `json:"levels"`
	WouldOverwrite bool       `json:"would_overwrite"`
	// EstimatedBytes is the pyramid's tiles' estimated size (estimateCrop):
	// a lossless level 0's stored bytes, and each re-encoded level from
	// EstimateSampledTiles tiles encoded at the output codec and quality.
	// The associated images aren't counted. UncompressedBytes is the
	// pyramid as RGB (wsitools#133).
	EstimatedBytes       int64 `json:"estimated_bytes"`
	UncompressedBytes    int64 `json:"uncompressed_bytes"`
	EstimateSampledTiles int   `json:"estimate_sampled_tiles"`
}

// cropOutputLevels is the output pyramid a crop writes: the level sizes of
// the chain each emitter builds.
//   - ife: the IFE writer's own 256px octave pyramid (writeIFE);
//   - a lossless crop (other targets): level 0 as copied, then the levels
//     buildPyramidFromRaster / derivedsource halve from it, nLevels in all;
//   - a lossy DICOM crop: the DICOM engine's octave pyramid (runDICOMEngine);
//   - the other lossy targets (svs, tiff, ome-tiff, cog-wsi, and bif, which
//     is written from a temporary TIFF): engineLevelsForCrop.
func cropOutputLevels(src *wsireader.Slide, target string, lossless bool, outW, outH, outTile, nLevels int) []planSize {
	var specs []retile.LevelSpec
	switch {
	case target == "ife":
		specs = octaveLevelSpecsFor(wsireader.Size{W: outW, H: outH}, 256)
	case lossless:
		// 2× steps from level 0, rounded up, as the engine builds them
		// (losslessLevels, wsitools#212).
		specs = octaveLevelSpecsFor(wsireader.Size{W: outW, H: outH}, outTile)
		if len(specs) > nLevels {
			specs = specs[:nLevels]
		}
	case target == "dicom":
		specs = octaveLevelSpecsFor(wsireader.Size{W: outW, H: outH}, outTile)
	default:
		specs = engineLevelsForCrop(src, outW, outH, outTile)
	}
	var out []planSize
	for _, s := range specs {
		if !s.Intermediate {
			out = append(out, planSize{s.Width, s.Height})
		}
	}
	return out
}

// reportCropPlan prints the plan: JSON on stdout with --json, else a
// summary.
func reportCropPlan(w io.Writer, p cropPlan) error {
	if cropJSON {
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
	fmt.Fprintf(w, "requested: %d,%d %dx%d\n", p.Requested.X, p.Requested.Y, p.Requested.W, p.Requested.H)
	fmt.Fprintf(w, "resolved:  %d,%d %dx%d", p.Resolved.X, p.Resolved.Y, p.Resolved.W, p.Resolved.H)
	if p.Lossless && p.Resolved != p.Requested {
		fmt.Fprint(w, " (snapped to the tile grid)")
	}
	fmt.Fprintln(w)
	l0 := "re-encoded as " + p.Codec
	if p.Lossless {
		l0 = "copied verbatim; smaller levels re-encoded as " + p.Codec
	}
	fmt.Fprintf(w, "level 0:   %s\n", l0)
	var lv []string
	for _, l := range p.Levels {
		lv = append(lv, fmt.Sprintf("%dx%d", l.W, l.H))
	}
	fmt.Fprintf(w, "levels:    %s (%dx%d tiles)\n", strings.Join(lv, ", "), p.TileSize.W, p.TileSize.H)
	fmt.Fprintf(w, "size:      about %s (%s uncompressed; estimated from %s, without the associated images)\n",
		formatBytes(p.EstimatedBytes), formatBytes(p.UncompressedBytes), plural(p.EstimateSampledTiles, "sampled tile"))
	return nil
}

// outputExistsNow reports whether path exists (a --force run would replace it).
func outputExistsNow(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
