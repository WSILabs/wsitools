package main

import (
	"context"
	"fmt"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/resample"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

// sourceIsOverlapping reports whether any source level has stitched/overlapping
// tiles (a Ventana BIF). Such sources require the engine path (per-tile copy/
// re-encode cannot consume overlapping tiles).
func sourceIsOverlapping(src source.Source) bool {
	for _, lvl := range src.Levels() {
		if lvl.Overlapping() {
			return true
		}
	}
	return false
}

// convertStitchedCOGWSI re-tiles an overlapping source into a COG-WSI via the
// retile engine: decode L0 once (ScaledStrips composites the stitched tiles),
// box-2× derive a floored octave pyramid, re-encode, feed the cogwsiSink, then
// copy associated images via writeCOGWSIAssociated.
func convertStitchedCOGWSI(ctx context.Context, slide *wsireader.Slide, src source.Source, w *cogwsiwriter.Writer, plan assocEditPlan, workers int, knobs map[string]string, codecName string) error {
	l0 := source.WritePlane(slide).Levels[0]
	outL0 := wsireader.Size{W: l0.Size.W, H: l0.Size.H}
	tile := resolveTileSize(l0.TileSize.W, l0.TileSize.H, cvTileSize)
	levels := octaveLevelSpecsFor(outL0, tile)

	fac, err := codec.Lookup(codecName)
	if err != nil {
		return err
	}
	enc, err := fac.NewEncoder(codec.LevelGeometry{TileWidth: tile, TileHeight: tile, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs})
	if err != nil {
		return err
	}
	defer enc.Close()

	handles := make([]*cogwsiwriter.LevelHandle, len(levels))
	for i, ls := range levels {
		h, err := w.AddLevel(cogwsiwriter.LevelSpec{
			ImageWidth: uint32(ls.Width), ImageHeight: uint32(ls.Height),
			TileWidth: uint32(ls.TileW), TileHeight: uint32(ls.TileH),
			Compression: enc.TIFFCompressionTag(), Predictor: codec.TIFFPredictor(enc), Photometric: enc.TIFFPhotometric(),
			SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8},
			JPEGTables: enc.LevelHeader(),
			IsL0:       i == 0,
		})
		if err != nil {
			return fmt.Errorf("add level %d: %w", i, err)
		}
		handles[i] = h
	}

	sink := newCogwsiSink(handles, levels)
	bar := newTileProgress("encoding", sumLevelTiles(levels))
	runErr := retile.Run(ctx, retile.Spec{
		Slide:         slide,
		SrcRegion:     wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: l0.Size},
		OutL0:         outL0,
		Levels:        levels,
		Kernel:        resample.Nearest, // identity scale: ScaledStrips only stitches
		Encoder:       &codecTileEncoder{enc: enc, tileW: tile, tileH: tile},
		Sink:          sink,
		Workers:       workers,
		OnTileWritten: bar.Increment,
	})
	// finish() must run unconditionally to drain/join the sink even when Run
	// errored mid-stream; otherwise the streamwriter drain goroutines leak.
	// Prefer the Run error if both fail.
	if ferr := sink.finish(); ferr != nil && runErr == nil {
		runErr = ferr
	}
	bar.Wait()
	if runErr != nil {
		return runErr
	}
	return writeCOGWSIAssociated(w, src, plan)
}

// convertTranscodeCOGWSI re-encodes a non-overlapping source into a COG-WSI with
// a new codec while preserving its pyramid structure (select-octave), mirroring
// convertTranscodeTIFF. `levels` is the full octave chain from
// transcodeOctaveLevels (finest-first); only non-Intermediate levels are emitted
// (their Index is the contiguous emit position the engine sinks by).
func convertTranscodeCOGWSI(ctx context.Context, slide *wsireader.Slide, src source.Source, w *cogwsiwriter.Writer, plan assocEditPlan, workers int, codecName string, knobs map[string]string, levels []retile.LevelSpec) error {
	l0 := source.WritePlane(slide).Levels[0]

	// Honor --tile-size on emitted levels (intermediate levels keep their internal
	// box-reduction geometry). No-op when cvTileSize == 0 (source tiling preserved).
	if cvTileSize > 0 {
		for i := range levels {
			if levels[i].Intermediate {
				continue
			}
			levels[i].TileW = cvTileSize
			levels[i].TileH = cvTileSize
			levels[i].Cols = (levels[i].Width + cvTileSize - 1) / cvTileSize
			levels[i].Rows = (levels[i].Height + cvTileSize - 1) / cvTileSize
		}
	}

	fac, err := codec.Lookup(codecName)
	if err != nil {
		return err
	}
	enc, err := fac.NewEncoder(codec.LevelGeometry{TileWidth: levels[0].TileW, TileHeight: levels[0].TileH, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs})
	if err != nil {
		return err
	}
	defer enc.Close()

	// Emitted levels (finest-first); their Index is the contiguous emit position.
	var emitted []retile.LevelSpec
	for _, ls := range levels {
		if !ls.Intermediate {
			emitted = append(emitted, ls)
		}
	}

	handles := make([]*cogwsiwriter.LevelHandle, len(emitted))
	for i, ls := range emitted {
		h, err := w.AddLevel(cogwsiwriter.LevelSpec{
			ImageWidth: uint32(ls.Width), ImageHeight: uint32(ls.Height),
			TileWidth: uint32(ls.TileW), TileHeight: uint32(ls.TileH),
			Compression: enc.TIFFCompressionTag(), Predictor: codec.TIFFPredictor(enc), Photometric: enc.TIFFPhotometric(),
			SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8},
			JPEGTables: enc.LevelHeader(),
			IsL0:       i == 0,
		})
		if err != nil {
			return fmt.Errorf("add level %d: %w", i, err)
		}
		handles[i] = h
	}

	sink := newCogwsiSink(handles, emitted)
	bar := newTileProgress("encoding", sumLevelTiles(levels))
	runErr := retile.Run(ctx, retile.Spec{
		Slide:         slide,
		SrcRegion:     wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: l0.Size},
		OutL0:         l0.Size, // identity: transcode is same geometry
		Levels:        levels,  // FULL octave chain (emit + intermediate)
		Kernel:        resample.Nearest,
		Encoder:       &codecTileEncoder{enc: enc, tileW: levels[0].TileW, tileH: levels[0].TileH},
		Sink:          sink,
		Workers:       workers,
		OnTileWritten: bar.Increment,
	})
	if ferr := sink.finish(); ferr != nil && runErr == nil {
		runErr = ferr
	}
	bar.Wait()
	if runErr != nil {
		return runErr
	}
	return writeCOGWSIAssociated(w, src, plan)
}

// convertStitchedTIFF re-tiles an overlapping source into an svs/tiff/ome-tiff
// via the retile engine: decode L0 once (ScaledStrips composites the stitched
// tiles), box-2× derive a floored octave pyramid, re-encode, feed the
// streamwriterSink. Per-container LevelSpec shaping (NewSubfileType, WSIImageType,
// L0 ImageDescription) + the SVS thumbnail at IFD 1 + associated images reuse the
// existing helpers. The thumbnail is emitted between L0 and L1 AddLevels so it
// lands at IFD 1 (streamwriter emits IFDs in call order), exactly as
// transcodePyramid does.
func convertStitchedTIFF(ctx context.Context, slide *wsireader.Slide, src source.Source, w *streamwriter.Writer, container, srcImageDesc string, plan omeEditPlan, omeSynthetic bool, workers int, fac codec.EncoderFactory, knobs map[string]string) error {
	l0 := source.WritePlane(slide).Levels[0]
	outL0 := wsireader.Size{W: l0.Size.W, H: l0.Size.H}
	tile := resolveTileSize(l0.TileSize.W, l0.TileSize.H, cvTileSize)
	levels := octaveLevelSpecsFor(outL0, tile)

	enc, err := fac.NewEncoder(codec.LevelGeometry{TileWidth: tile, TileHeight: tile, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs})
	if err != nil {
		return err
	}
	defer enc.Close()

	specFor := func(i int) streamwriter.LevelSpec {
		ls := levels[i]
		spec := streamwriter.LevelSpec{
			ImageWidth: uint32(ls.Width), ImageHeight: uint32(ls.Height),
			TileWidth: uint32(ls.TileW), TileHeight: uint32(ls.TileH),
			Compression: enc.TIFFCompressionTag(), Predictor: codec.TIFFPredictor(enc), Photometric: enc.TIFFPhotometric(),
			SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8},
			JPEGTables:     enc.LevelHeader(),
			NewSubfileType: newSubfileTypeForLevel(i, container),
			WSIImageType:   tiff.WSIImageTypePyramid,
		}
		if i == 0 && srcImageDesc != "" && (container == "svs" || container == "ome-tiff") {
			spec.ExtraTags = buildL0ImageDescriptionTag(srcImageDesc)
		}
		return spec
	}

	handles := make([]*streamwriter.LevelHandle, len(levels))

	// L0 first.
	h0, err := w.AddLevel(specFor(0))
	if err != nil {
		return fmt.Errorf("add level 0: %w", err)
	}
	handles[0] = h0

	// SVS thumbnail at IFD 1 (no-op unless container==svs) — must precede L1.
	if _, err := emitSVSThumbnailAtL0(src, w, 0, container, omeSynthetic, plan, slide); err != nil {
		return err
	}

	// Remaining levels.
	for i := 1; i < len(levels); i++ {
		h, err := w.AddLevel(specFor(i))
		if err != nil {
			return fmt.Errorf("add level %d: %w", i, err)
		}
		handles[i] = h
	}

	sink := newStreamwriterSink(handles)
	bar := newTileProgress("encoding", sumLevelTiles(levels))
	runErr := retile.Run(ctx, retile.Spec{
		Slide:         slide,
		SrcRegion:     wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: l0.Size},
		OutL0:         outL0,
		Levels:        levels,
		Kernel:        resample.Nearest,
		Encoder:       &codecTileEncoder{enc: enc, tileW: tile, tileH: tile},
		Sink:          sink,
		Workers:       workers,
		OnTileWritten: bar.Increment,
	})
	// finish() must run unconditionally to drain/join the per-level drain
	// goroutines even when Run errored mid-stream; otherwise they leak (each is
	// blocked in NextReady until CloseInput). Prefer the Run error if both fail.
	if ferr := sink.finish(); ferr != nil && runErr == nil {
		runErr = ferr
	}
	bar.Wait()
	if runErr != nil {
		return runErr
	}
	return writeAssociatedImages(src, w, container, omeSynthetic, plan)
}

// losslessReporter is the optional interface a codec.Encoder implements when it
// can produce byte-exact output. encoderIsLossless returns false for encoders
// that don't implement it (always-lossy codecs).
type losslessReporter interface{ IsLossless() bool }

func encoderIsLossless(enc codec.Encoder) bool {
	lr, ok := enc.(losslessReporter)
	return ok && lr.IsLossless()
}

// convertTranscodeTIFF re-encodes a non-overlapping source to a new codec while
// preserving its pyramid structure (select-octave): the engine decodes L0 once,
// box-derives the octave chain, and encodes ONLY the octaves matching a source
// level (the Intermediate ones feed reduction). `levels` is the full octave chain
// from transcodeOctaveLevels (finest-first); emitted levels carry contiguous
// Index 0..M-1 + their source tile size.
func convertTranscodeTIFF(ctx context.Context, slide *wsireader.Slide, src source.Source, w *streamwriter.Writer, container, srcImageDesc string, plan omeEditPlan, omeSynthetic bool, workers int, fac codec.EncoderFactory, knobs map[string]string, levels []retile.LevelSpec) error {
	l0 := source.WritePlane(slide).Levels[0]

	// Honor --tile-size: the engine (retile.Run) reads the source via ScaledStrips
	// and re-tiles to whatever the level specs declare, so overriding the per-level
	// tile sizes here produces correct output at the requested tile size. Cols/Rows
	// must be recomputed from the new tile size so the engine's grid stays consistent
	// (emitted levels only; intermediate levels carry the internal box-reduction
	// strip height and never emit tiles). When unset (cvTileSize == 0) this is a
	// no-op → source tiling preserved.
	if cvTileSize > 0 {
		for i := range levels {
			if levels[i].Intermediate {
				continue
			}
			levels[i].TileW = cvTileSize
			levels[i].TileH = cvTileSize
			levels[i].Cols = (levels[i].Width + cvTileSize - 1) / cvTileSize
			levels[i].Rows = (levels[i].Height + cvTileSize - 1) / cvTileSize
		}
	}

	enc, err := fac.NewEncoder(codec.LevelGeometry{TileWidth: levels[0].TileW, TileHeight: levels[0].TileH, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs})
	if err != nil {
		return err
	}
	defer enc.Close()

	// Emitted levels (finest-first); their Index is the contiguous emit position.
	var emitted []retile.LevelSpec
	for _, ls := range levels {
		if !ls.Intermediate {
			emitted = append(emitted, ls)
		}
	}

	swSpec := func(ls retile.LevelSpec) streamwriter.LevelSpec {
		spec := streamwriter.LevelSpec{
			ImageWidth: uint32(ls.Width), ImageHeight: uint32(ls.Height),
			TileWidth: uint32(ls.TileW), TileHeight: uint32(ls.TileH),
			Compression: enc.TIFFCompressionTag(), Predictor: codec.TIFFPredictor(enc), Photometric: enc.TIFFPhotometric(),
			SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8},
			JPEGTables:     enc.LevelHeader(),
			NewSubfileType: newSubfileTypeForLevel(ls.Index, container),
			WSIImageType:   tiff.WSIImageTypePyramid,
		}
		if ls.Index == 0 && srcImageDesc != "" && (container == "svs" || container == "ome-tiff") {
			spec.ExtraTags = buildL0ImageDescriptionTag(srcImageDesc)
		}
		return spec
	}

	handles := make([]*streamwriter.LevelHandle, len(emitted))
	h0, err := w.AddLevel(swSpec(emitted[0]))
	if err != nil {
		return fmt.Errorf("add level 0: %w", err)
	}
	handles[0] = h0
	if _, err := emitSVSThumbnailAtL0(src, w, 0, container, omeSynthetic, plan, slide); err != nil {
		return err
	}
	for e := 1; e < len(emitted); e++ {
		h, err := w.AddLevel(swSpec(emitted[e]))
		if err != nil {
			return fmt.Errorf("add level %d: %w", e, err)
		}
		handles[e] = h
	}

	sink := newStreamwriterSink(handles)
	bar := newTileProgress("encoding", sumLevelTiles(levels))
	runErr := retile.Run(ctx, retile.Spec{
		Slide:         slide,
		SrcRegion:     wsireader.Region{Origin: wsireader.Point{X: 0, Y: 0}, Size: l0.Size},
		OutL0:         l0.Size, // identity: transcode is same geometry
		Levels:        levels,  // FULL octave chain (emit + intermediate)
		Kernel:        resample.Nearest,
		Encoder:       &codecTileEncoder{enc: enc, tileW: levels[0].TileW, tileH: levels[0].TileH},
		Sink:          sink,
		Workers:       workers,
		OnTileWritten: bar.Increment,
	})
	if ferr := sink.finish(); ferr != nil && runErr == nil {
		runErr = ferr
	}
	bar.Wait()
	if runErr != nil {
		return runErr
	}
	return writeAssociatedImages(src, w, container, omeSynthetic, plan)
}

// srcLevelDimsFromSlide extracts srcLevelDims from the opentile slide levels.
func srcLevelDimsFromSlide(slide *wsireader.Slide) []srcLevelDims {
	return planeLevelDims(source.WritePlane(slide))
}

// planeLevelDims is srcLevelDimsFromSlide for one plane.
func planeLevelDims(pl *wsireader.Plane) []srcLevelDims {
	lv := pl.Levels
	out := make([]srcLevelDims, len(lv))
	for i, l := range lv {
		out[i] = srcLevelDims{W: l.Size.W, H: l.Size.H, TileW: l.TileSize.W, TileH: l.TileSize.H}
	}
	return out
}
