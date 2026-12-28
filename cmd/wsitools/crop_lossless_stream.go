package main

import (
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

// A lossless crop's smaller levels, streamed (wsitools#212): level 0 is
// written as stored, and the retile engine reads the region from the source
// to build the smaller levels, computing level 0 only to feed the box
// descent (LevelSpec.Intermediate), as convert --to ife --lossless does.
// Memory stays bounded by the engine's strips instead of the whole region.

// losslessRegion is a lossless crop's region, snapped to the tile grid.
func (p cropEmitParams) losslessRegion() wsireader.Region {
	return wsireader.Region{Origin: wsireader.Point{X: p.ex, Y: p.ey}, Size: wsireader.Size{W: p.l0W, H: p.l0H}}
}

// losslessLevels is the engine's level chain for a lossless crop: 2× steps
// from the region, p.nLevels in all, level 0 intermediate. Sizes round up,
// as the engine's do (the dry run's cropOutputLevels predicts them).
func losslessLevels(p cropEmitParams) []retile.LevelSpec {
	levels := octaveLevelSpecsFor(wsireader.Size{W: p.l0W, H: p.l0H}, p.outTile)
	if len(levels) > p.nLevels {
		levels = levels[:p.nLevels]
	}
	// Numbered as the sinks count written levels: the intermediate level 0
	// is -1, as selectOctaveLevelsFor numbers its intermediates.
	levels[0].Intermediate = true
	for i := range levels {
		levels[i].Index = i - 1
	}
	return levels
}

// buildLosslessLevels writes a lossless crop's smaller levels into w, after
// its level 0.
func buildLosslessLevels(p cropEmitParams, w *streamwriter.Writer) error {
	if p.nLevels <= 1 {
		return nil
	}
	return buildEnginePyramid(p.ctx, p.src, w, p.losslessRegion(), p.losslessRegion().Size, losslessLevels(p),
		p.outTile, p.fac, rasterEncodeKnobs(p), p.workers, nil)
}

// buildLosslessLevelsCOGWSI is buildLosslessLevels for COG-WSI.
func buildLosslessLevelsCOGWSI(p cropEmitParams, w *cogwsiwriter.Writer) error {
	if p.nLevels <= 1 {
		return nil
	}
	return buildEnginePyramidCOGWSI(p.ctx, p.src, w, p.losslessRegion(), p.losslessRegion().Size, losslessLevels(p),
		p.outTile, p.fac, rasterEncodeKnobs(p), p.workers)
}

// addStreamedCropThumbnail writes the crop's thumbnail into w, rendered
// from the region read from the source, not from a raster in memory.
func addStreamedCropThumbnail(p cropEmitParams, w *streamwriter.Writer) error {
	jpegBytes, tw, th, err := streamCropThumbnail(p.src, p.losslessRegion(), p.l0W, p.l0H, p.quality)
	if err != nil {
		return err
	}
	return addCropThumbnailStripped(w, jpegBytes, tw, th)
}
