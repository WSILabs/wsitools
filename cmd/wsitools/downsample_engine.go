package main

import (
	"context"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/resample"

	"github.com/wsilabs/wsitools/internal/retile"
)

// retileSink is a retile.TileSink that also knows how to drain/join itself.
// Both streamwriterSink and cogwsiSink satisfy it.
type retileSink interface {
	WriteTile(level, col, row int, encoded []byte) error
	finish() error
}

// sumLevelTiles sums Cols*Rows across all output levels (for the progress bar).
// Intermediate (non-emitting) levels carry Cols=Rows=0, so they contribute 0.
func sumLevelTiles(levels []retile.LevelSpec) int64 {
	var n int64
	for _, l := range levels {
		if l.Intermediate {
			continue // computed, not written
		}
		n += int64(l.Cols) * int64(l.Rows)
	}
	return n
}

// runEngineRetile runs one streaming retile pass over srcRegion → outL0. The
// kernel is Nearest at identity scale (crop / factor-1) and Box on a real
// downscale (downsample). It shows a progress bar (via the engine's per-tile
// hook) and ALWAYS finishes the sink (joining drains), preferring the Run error.
func runEngineRetile(ctx context.Context, slide *wsireader.Slide, srcRegion wsireader.Region, outL0 wsireader.Size, levels []retile.LevelSpec, enc retile.TileEncoder, sink retileSink, workers int) error {
	return runEngineRetileAt(ctx, slide, enginePlane{}, srcRegion, outL0, levels, enc, sink, workers)
}

// enginePlane says which plane an engine pass reads and where its levels
// go: plane nil reads the selected plane (source.WritePlane); series is
// the streamwriter series the levels belong to (one per focal plane of a
// multi-plane OME-TIFF); bar, when set, is a progress bar shared by several
// passes, which the caller waits for (otherwise each pass shows its own).
//
// dropped and prepare, when set, are the pass's retile.Spec Dropped and
// PrepareStrip (pyramidize over a sparse level 0, wsitools#252).
type enginePlane struct {
	plane   *wsireader.Plane
	series  int
	bar     *progressBar
	dropped func(level, col, row int) bool
	prepare func(strip *retile.RGBImage, y int)
}

// runEngineRetileAt is runEngineRetile reading ep's plane.
func runEngineRetileAt(ctx context.Context, slide *wsireader.Slide, ep enginePlane, srcRegion wsireader.Region, outL0 wsireader.Size, levels []retile.LevelSpec, enc retile.TileEncoder, sink retileSink, workers int) error {
	kernel := resample.Box
	if outL0 == srcRegion.Size {
		kernel = resample.Nearest // identity read (crop): no resampling
	}
	bar := ep.bar
	if bar == nil {
		bar = newTileProgress("encoding", sumLevelTiles(levels))
		defer bar.Wait()
	}
	runErr := retile.Run(ctx, retile.Spec{
		Slide:         slide,
		Plane:         ep.plane,
		SrcRegion:     srcRegion,
		OutL0:         outL0,
		Levels:        levels,
		Kernel:        kernel,
		Encoder:       enc,
		Sink:          sink,
		Workers:       workers,
		OnTileWritten: bar.Increment,
		Dropped:       ep.dropped,
		PrepareStrip:  ep.prepare,
	})
	if ferr := sink.finish(); ferr != nil && runErr == nil {
		runErr = ferr
	}
	return runErr
}
