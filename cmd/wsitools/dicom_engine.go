package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strconv"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	resample "github.com/wsilabs/wsireader/resample"
	"github.com/wsilabs/wsitools/internal/codec"
	jpegcodec "github.com/wsilabs/wsitools/internal/codec/jpeg"
	dicomwriter "github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/source"
)

// runDICOMEngine streams srcRegion → outL0 through the engine into a spool, then
// hands a spoolSource to emitDICOM. md/assoc/format describe the OUTPUT (md
// scale-adjusted by the caller). codecName selects the frame codec (default jpeg).
//
// It writes the planes the selection chooses (source.WriteGroups): with
// --z all or --pyramid all, each plane runs through the engine into its own
// spool, and they are written as a Z-stack, or a series of pyramids. Each
// pyramid's metadata is md with that pyramid's extended-depth-of-field
// facts.
//
// x, when set, changes what is written (dicomEngineExtra).
func runDICOMEngine(ctx context.Context, slide *wsireader.Slide, srcRegion wsireader.Region, outL0 wsireader.Size, codecName string, quality, workers int, format string, md source.Metadata, assoc []source.AssociatedImage, opts dicomwriter.Options, output string, force bool, x *dicomEngineExtra) error {
	if x == nil {
		x = &dicomEngineExtra{}
	}
	storedL0 := x.storedL0
	groups, err := source.WriteGroups(slide, source.Selection())
	if err != nil {
		return err
	}
	g0 := groups[0]
	ts := g0.Planes[g0.Nominal].Levels[0].TileSize
	tileW, tileH := ts.W, ts.H
	if storedL0 != nil {
		if len(groups) != 1 || len(g0.Planes) != 1 {
			return errors.New("level 0 as stored, into DICOM, takes one plane")
		}
		// Level 0's tiles are copied as stored: the rebuilt levels take
		// their size.
		tileW = storedL0.TileSize().X
		tileH = tileW
	}
	levels := x.levels
	if levels == nil {
		levels = octaveLevelSpecsFor(outL0, resolveTileSize(tileW, tileH, cvTileSize))
	}
	if storedL0 != nil {
		levels[0].Intermediate = true
	}

	// Honor the source's JPEG chroma subsampling on the re-encode (no-op for a
	// non-JPEG source or a J2K-family output codec) so a 4:2:2/4:4:4 source isn't
	// silently downgraded to the encoder default 4:2:0 — matching the TIFF family.
	var enc retile.TileEncoder
	comp := x.comp
	if x.enc != nil {
		enc = x.enc
	} else {
		var fe *dicomFrameEncoder
		var c source.Compression
		var err error
		switch {
		case x.xyb:
			fe, c, err = newJXLFrameEncoder(quality, true)
		case x.reversible && codecName == "jpeg2000":
			fe, c, err = newJ2KFrameEncoderKnobs(codecName, map[string]string{"q": strconv.Itoa(quality), "reversible": "true"})
		default:
			fe, c, err = newDicomFrameEncoder(codecName, quality, sourceJPEGSubsampling(slide))
		}
		if err != nil {
			return err
		}
		// Pad partial edge frames up to the full frame size (DICOM TILED_FULL frames
		// are uniform Rows×Columns); all levels share one square tile size.
		fe.tileW, fe.tileH = levels[0].TileW, levels[0].TileH
		defer fe.Close()
		enc, comp = fe, c
		x.jxlMode = fe.jxlMode
	}

	spoolDir, err := os.MkdirTemp("", "wsitools-dcm-spool-*")
	if err != nil {
		return err
	}
	// The spools stay OPEN; spoolSource reads frames via ReadAt. Close() →
	// sink.remove() closes+removes them after the write finishes pulling, then
	// the spool dir goes (deferred first, so it runs last).
	defer func() { _ = os.RemoveAll(spoolDir) }()
	var spools []*spoolSource
	defer func() {
		for _, s := range spools {
			_ = s.Close()
		}
	}()

	kernel := resample.Box
	if outL0 == srcRegion.Size {
		kernel = resample.Nearest // identity (crop)
	}
	nPlanes := 0
	for _, g := range groups {
		nPlanes += len(g.Planes)
	}
	bar := newTileProgress("encoding", sumLevelTiles(levels)*int64(nPlanes))
	var pyrs []dicomwriter.Pyramid
	for gi, g := range groups {
		gmd := md
		gmd.ExtendedDepthOfField = g.Pyramid.ExtendedDepthOfField
		gmd.EDFFocalPlanes, gmd.EDFFocalPlaneSpacingMicrons = 0, 0
		if gmd.ExtendedDepthOfField {
			gmd.EDFFocalPlanes, gmd.EDFFocalPlaneSpacingMicrons = g.Pyramid.EDFFocalPlanes, g.Pyramid.EDFFocalPlaneSpacingMicrons
		}
		planes := make([]source.Source, 0, len(g.Planes))
		for pi, pl := range g.Planes {
			dir := filepath.Join(spoolDir, fmt.Sprintf("p%d-z%d", gi, pi))
			if err := os.Mkdir(dir, 0o755); err != nil {
				bar.Wait()
				return err
			}
			sink, err := newSpoolTileSink(dir, levels)
			if err != nil {
				bar.Wait()
				return err
			}
			runErr := retile.Run(ctx, retile.Spec{
				Slide: slide, Plane: pl, SrcRegion: srcRegion, OutL0: outL0, Levels: levels,
				Kernel: kernel, Encoder: enc, Sink: sink, Workers: workers,
				OnTileWritten: bar.Increment,
				Dropped:       x.dropped, PrepareStrip: x.prepare,
			})
			if runErr != nil {
				sink.remove()
				bar.Wait()
				return runErr
			}
			s := newSpoolSource(sink, format, comp, gmd, assoc)
			s.jxlMode = x.jxlMode
			spools = append(spools, s)
			if storedL0 != nil {
				// Level 0 as stored, then the levels written, without the
				// ones computed only to feed them.
				keep := []int{0}
				for i := 1; i < len(levels); i++ {
					if !levels[i].Intermediate {
						keep = append(keep, i)
					}
				}
				ks, err := source.KeepLevels(storedL0Source{s, storedL0}, keep)
				if err != nil {
					bar.Wait()
					return err
				}
				planes = append(planes, ks)
			} else {
				planes = append(planes, s)
			}
		}
		pyr := dicomwriter.Pyramid{Src: planes[g.Nominal]}
		if len(planes) > 1 {
			pyr.FocalPlanes, pyr.FocalPlaneSpacingMicrons = planes, g.SpacingMicrons
		}
		pyrs = append(pyrs, pyr)
	}
	bar.Wait()
	return emitDICOMPyramids(pyrs, opts, output, force)
}

// dicomEngineExtra changes what runDICOMEngine writes.
//   - storedL0, when set, is level 0 as stored (a lossless crop's or
//     pyramidize's, derivedsource.PassthroughLevel): the engine computes
//     level 0 only to feed the smaller levels, streaming, and the series is
//     written from storedL0 and the spooled smaller levels (wsitools#212).
//     It needs one plane.
//   - levels, when set, is the engine's level chain, numbered by position
//     (the spool's numbering); a level marked Intermediate is computed only
//     to feed the next and isn't written.
//   - enc and comp, when enc is set, encode the frames (a LevelTileEncoder
//     to encode each level its own way) and name their codec; enc pads
//     partial frames itself.
type dicomEngineExtra struct {
	storedL0 source.Level
	levels   []retile.LevelSpec
	enc      retile.TileEncoder
	comp     source.Compression
	// jxlMode is how JPEG XL frames are coded (set from the frame encoder).
	jxlMode dicomwriter.JPEGXLMode
	// xyb codes lossy JPEG XL frames in XYB (--quality xyb=true,
	// wsitools#230); the caller sets Options.AllowXYB with it.
	xyb bool
	// reversible codes JPEG 2000 frames losslessly: a lossless JPEG 2000
	// source kept lossless (wsitools#218).
	reversible bool
	// dropped and prepare are the engine's retile.Spec Dropped and
	// PrepareStrip: a dropped frame is left out, so the caller sets
	// Options.EmptyTiles (pyramidize over a sparse level 0, wsitools#252).
	dropped func(level, col, row int) bool
	prepare func(strip *retile.RGBImage, y int)
}

// storedL0Source is a spooled pyramid with level 0 as stored in place of
// the engine's, which only fed the smaller levels (runDICOMEngine).
type storedL0Source struct {
	*spoolSource
	l0 source.Level
}

func (s storedL0Source) Levels() []source.Level {
	ls := s.spoolSource.Levels()
	ls[0] = s.l0
	return ls
}

// spoolTileSink implements retile.TileSink, spooling each level's frames to a
// per-level tileSpool indexed by row-major tile position.
type spoolTileSink struct {
	levels []retile.LevelSpec
	spools []*tileSpool
	// dropped are the frames WriteDropped left out, by level; nil for a
	// level with none. Written by the engine's one sink goroutine, read
	// after the run.
	dropped [][]bool
}

func newSpoolTileSink(dir string, levels []retile.LevelSpec) (*spoolTileSink, error) {
	spools := make([]*tileSpool, len(levels))
	for i, ls := range levels {
		sp, err := newTileSpool(filepath.Join(dir, fmt.Sprintf("L%d", i)), ls.Cols*ls.Rows)
		if err != nil {
			return nil, err
		}
		spools[i] = sp
	}
	return &spoolTileSink{levels: levels, spools: spools}, nil
}

func (s *spoolTileSink) WriteTile(level, col, row int, encoded []byte) error {
	if level < 0 || level >= len(s.spools) {
		return fmt.Errorf("spoolTileSink: level %d out of range", level)
	}
	ls := s.levels[level]
	frame := make([]byte, len(encoded)) // copy: engine may reuse encoded's backing array
	copy(frame, encoded)
	return s.spools[level].put(row*ls.Cols+col, frame)
}

// WriteDropped leaves the frame out: the spool level reads it as empty
// (wsireader.ErrSparseTile), and a writer with Options.EmptyTiles leaves it
// out of the series (retile.DroppedSink).
func (s *spoolTileSink) WriteDropped(level, col, row int) error {
	if level < 0 || level >= len(s.spools) {
		return fmt.Errorf("spoolTileSink: level %d out of range", level)
	}
	if s.dropped == nil {
		s.dropped = make([][]bool, len(s.levels))
	}
	ls := s.levels[level]
	if s.dropped[level] == nil {
		s.dropped[level] = make([]bool, ls.Cols*ls.Rows)
	}
	s.dropped[level][row*ls.Cols+col] = true
	return nil
}

// isDropped reports whether WriteDropped left out level's frame i.
func (s *spoolTileSink) isDropped(level, i int) bool {
	return s.dropped != nil && s.dropped[level] != nil && s.dropped[level][i]
}

func (s *spoolTileSink) remove() {
	for _, sp := range s.spools {
		if sp != nil {
			_ = sp.remove()
		}
	}
}

// spoolSource is a source.Source over a finished spoolTileSink, pulled by
// dicomwriter.WritePyramid. Frames are served verbatim; metadata/associated/
// compression are supplied by the driver.
type spoolSource struct {
	sink   *spoolTileSink
	format string
	comp   source.Compression
	md     source.Metadata
	assoc  []source.AssociatedImage
	// jxlMode is how its JPEG XL frames were coded (spoolLevel.JPEGXLMode).
	jxlMode dicomwriter.JPEGXLMode
}

func newSpoolSource(sink *spoolTileSink, format string, comp source.Compression, md source.Metadata, assoc []source.AssociatedImage) *spoolSource {
	return &spoolSource{sink: sink, format: format, comp: comp, md: md, assoc: assoc}
}

func (s *spoolSource) Format() string                       { return s.format }
func (s *spoolSource) Metadata() source.Metadata            { return s.md }
func (s *spoolSource) Associated() []source.AssociatedImage { return s.assoc }
func (s *spoolSource) SourceImageDescription() string       { return "" }
func (s *spoolSource) Close() error                         { s.sink.remove(); return nil }
func (s *spoolSource) Levels() []source.Level {
	out := make([]source.Level, len(s.sink.levels))
	for i := range s.sink.levels {
		out[i] = &spoolLevel{src: s, i: i}
	}
	return out
}

type spoolLevel struct {
	src *spoolSource
	i   int
}

func (l *spoolLevel) spec() retile.LevelSpec { return l.src.sink.levels[l.i] }

// JPEGXLMode is how the spooled JPEG XL frames were coded
// (dicomwriter.JPEGXLModer).
func (l *spoolLevel) JPEGXLMode() dicomwriter.JPEGXLMode { return l.src.jxlMode }

func (l *spoolLevel) Index() int { return l.i }
func (l *spoolLevel) Size() image.Point {
	s := l.spec()
	if s.SinkWidth > 0 && s.SinkHeight > 0 {
		return image.Point{X: s.SinkWidth, Y: s.SinkHeight}
	}
	return image.Point{X: s.Width, Y: s.Height}
}
func (l *spoolLevel) TileSize() image.Point           { return image.Point{X: l.spec().TileW, Y: l.spec().TileH} }
func (l *spoolLevel) Grid() image.Point               { return image.Point{X: l.spec().Cols, Y: l.spec().Rows} }
func (l *spoolLevel) Overlapping() bool               { return false }
func (l *spoolLevel) Compression() source.Compression { return l.src.comp }
func (l *spoolLevel) TileMaxSize() int                { return l.spec().TileW*l.spec().TileH*3 + 1024 }

func (l *spoolLevel) TileInto(x, y int, dst []byte) (int, error) {
	ls := l.spec()
	if l.src.sink.isDropped(l.i, y*ls.Cols+x) {
		return 0, &wsireader.TileError{Level: l.i, X: x, Y: y, Err: wsireader.ErrSparseTile}
	}
	frame, err := l.src.sink.spools[l.i].get(y*ls.Cols + x)
	if err != nil {
		return 0, err
	}
	if len(dst) < len(frame) {
		return 0, fmt.Errorf("spoolLevel: dst too small (%d < %d)", len(dst), len(frame))
	}
	return copy(dst, frame), nil
}

func (l *spoolLevel) DecodedTile(x, y int) (*decoder.Image, error) {
	// dicomwriter pulls verbatim frames via TileInto and does not decode.
	return nil, fmt.Errorf("spoolLevel.DecodedTile: not supported (verbatim-frame source)")
}

// dicomFrameEncoder implements retile.TileEncoder, producing SELF-CONTAINED
// frames (DICOM has no TIFF tag-347 shared-tables mechanism). JPEG uses
// EncodeStandalone; J2K-family codecs (jpeg2000/htj2k) already return a complete
// codestream from EncodeTile.
type dicomFrameEncoder struct {
	jpeg         *jpegcodec.Encoder // non-nil for jpeg
	codec        codec.Encoder      // non-nil for j2k-family and JPEG XL
	tileW, tileH int                // full frame size; partial edge tiles are padded up to it
	// jxlMode is how a JPEG XL encoder codes its frames, for their transfer
	// syntax and color (dicomwriter.JPEGXLModer).
	jxlMode dicomwriter.JPEGXLMode
}

// newDicomFrameEncoder builds the frame encoder + reports the source.Compression
// the spoolSource should advertise (so dicomwriter picks the transfer syntax).
// newDicomJPEGFrameEncoder is a JPEG frame encoder with knobs as given
// (pyramidize's: a level's tables and colorspace).
func newDicomJPEGFrameEncoder(knobs map[string]string) (*dicomFrameEncoder, source.Compression, error) {
	je, err := jpegcodec.New(codec.LevelGeometry{}, codec.Quality{Knobs: knobs})
	if err != nil {
		return nil, 0, fmt.Errorf("jpeg.New: %w", err)
	}
	return &dicomFrameEncoder{jpeg: je}, source.CompressionJPEG, nil
}

func newDicomFrameEncoder(codecName string, quality int, subsampling string) (*dicomFrameEncoder, source.Compression, error) {
	switch codecName {
	case "", "jpeg":
		knobs := map[string]string{"q": strconv.Itoa(quality)}
		if subsampling != "" {
			knobs["subsampling"] = subsampling
		}
		je, err := jpegcodec.New(codec.LevelGeometry{}, codec.Quality{Knobs: knobs})
		if err != nil {
			return nil, 0, fmt.Errorf("jpeg.New: %w", err)
		}
		return &dicomFrameEncoder{jpeg: je}, source.CompressionJPEG, nil
	case "jpeg2000":
		return newJ2KFrameEncoder("jpeg2000", quality)
	case "htj2k":
		return newJ2KFrameEncoder("htj2k", quality)
	case "jpegxl":
		return newJXLFrameEncoder(quality, false)
	default:
		return nil, 0, fmt.Errorf("--codec %q not supported for DICOM (jpeg, jpeg2000, htj2k, jpegxl)", codecName)
	}
}

// newJXLFrameEncoder is a JPEG XL frame encoder at quality (100 lossless).
// Lossy frames are coded in RGB rather than XYB, since the WSM image lists
// no XYB Photometric Interpretation until DICOM CP 2693 is final
// (wsitools#214), unless xyb: then they are coded in XYB and labeled XYB
// (wsitools#230). Lossless frames can't be XYB.
func newJXLFrameEncoder(quality int, xyb bool) (*dicomFrameEncoder, source.Compression, error) {
	fac, err := codec.Lookup("jpegxl")
	if err != nil {
		return nil, 0, err
	}
	ce, err := fac.NewEncoder(codec.LevelGeometry{PixelFormat: codec.PixelFormatRGB8},
		codec.Quality{Knobs: map[string]string{"q": strconv.Itoa(quality), "xyb": strconv.FormatBool(xyb)}})
	if err != nil {
		return nil, 0, err
	}
	mode := dicomwriter.JPEGXLLossyRGB
	switch {
	case encoderIsLossless(ce) && xyb:
		_ = ce.Close()
		return nil, 0, unsupportedOp(errors.New("--quality xyb=true: lossless JPEG XL can't be coded in XYB; leave out xyb, or use a quality below 100"))
	case encoderIsLossless(ce):
		mode = dicomwriter.JPEGXLLossless
	case xyb:
		mode = dicomwriter.JPEGXLLossyXYB
	}
	return &dicomFrameEncoder{codec: ce, jxlMode: mode}, source.CompressionJPEGXL, nil
}

func newJ2KFrameEncoder(codecName string, quality int) (*dicomFrameEncoder, source.Compression, error) {
	return newJ2KFrameEncoderKnobs(codecName, map[string]string{"q": strconv.Itoa(quality)})
}

// newJ2KFrameEncoderKnobs is newJ2KFrameEncoder at knobs (reversible=true
// for lossless JPEG 2000, wsitools#218).
func newJ2KFrameEncoderKnobs(codecName string, knobs map[string]string) (*dicomFrameEncoder, source.Compression, error) {
	fac, err := codec.Lookup(codecName)
	if err != nil {
		return nil, 0, err
	}
	ce, err := fac.NewEncoder(codec.LevelGeometry{PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: knobs})
	if err != nil {
		return nil, 0, err
	}
	comp := source.CompressionJPEG2000
	if codecName == "htj2k" {
		comp = source.CompressionHTJ2K
	}
	return &dicomFrameEncoder{codec: ce}, comp, nil
}

func (e *dicomFrameEncoder) EncodeTile(rgb []byte, w, h int) ([]byte, error) {
	// DICOM TILED_FULL requires every frame to be exactly Rows×Columns; the engine
	// hands partial right/bottom edge frames (and whole levels smaller than one
	// frame) at truncated content size. Pad up to the full frame (edge-replicated)
	// so strict readers (OpenSlide's DICOM reader, pydicom consumers) don't hit a
	// frame/dimension mismatch — mirrors codecTileEncoder for the TIFF family.
	if e.tileW > 0 && e.tileH > 0 && (w < e.tileW || h < e.tileH) {
		rgb = padRGBTileReplicate(rgb, w, h, e.tileW, e.tileH)
		w, h = e.tileW, e.tileH
	}
	if e.jpeg != nil {
		return e.jpeg.EncodeStandalone(rgb, w, h)
	}
	return e.codec.EncodeTile(rgb, w, h, nil) // J2K-family: already a complete codestream
}

func (e *dicomFrameEncoder) Close() error {
	if e.jpeg != nil {
		return e.jpeg.Close()
	}
	if e.codec != nil {
		return e.codec.Close()
	}
	return nil
}

// Compile-time interface assertions: a missing or mismatched method fails the build.
var _ source.Source = (*spoolSource)(nil)
var _ source.Level = (*spoolLevel)(nil)
var _ retile.TileEncoder = (*dicomFrameEncoder)(nil)
