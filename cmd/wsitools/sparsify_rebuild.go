package main

import (
	"context"
	"fmt"
	"os"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/resample"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/sparsify"
)

// A sparsify --rect window's smaller levels, streamed (wsitools#212): the
// retile engine reads the window from the source, computing level 0 only
// to feed the box descent (LevelSpec.Intermediate), as crop --lossless
// does, and spools each smaller level's tiles to disk. Memory stays bounded
// by the engine's strips instead of the whole window.

// rebuildLevels builds w's smaller levels from plane p of slide, encoded
// with rb as standalone tiles a tile copy can store. release removes their
// spool once the write is done.
func rebuildLevels(ctx context.Context, slide *wsireader.Slide, p *wsireader.Plane, w *sparsify.Window, rb rebuildCodec, workers int) (levels []source.Level, release func(), err error) {
	tile := w.Levels[1].TileSize.W
	specs := retile.ComputeLevels(w.Rect.Size, tile, tile, 0, 2, len(w.Levels))
	if len(specs) != len(w.Levels) {
		return nil, nil, fmt.Errorf("sparsify: %d levels to rebuild, the window has %d", len(specs)-1, len(w.Levels)-1)
	}
	specs[0].Intermediate = true
	for i := 1; i < len(specs); i++ {
		if wl := w.Levels[i]; specs[i].Width != wl.Size.W || specs[i].Height != wl.Size.H {
			return nil, nil, fmt.Errorf("sparsify: rebuilt level %d is %dx%d, the window's %v", i, specs[i].Width, specs[i].Height, wl.Size)
		}
	}

	enc, err := rb.fac.NewEncoder(codec.LevelGeometry{TileWidth: tile, TileHeight: tile, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: rb.knobs})
	if err != nil {
		return nil, nil, fmt.Errorf("%s encoder: %w", rb.fac.Name(), err)
	}
	defer enc.Close()
	if _, ok := enc.(standaloneJPEG); !ok && enc.LevelHeader() != nil {
		return nil, nil, fmt.Errorf("sparsify: %s tiles need a shared header", rb.fac.Name())
	}

	dir, err := os.MkdirTemp("", "wsitools-sparsify-spool-*")
	if err != nil {
		return nil, nil, err
	}
	sink, err := newSpoolTileSink(dir, specs)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	release = func() {
		sink.remove()
		_ = os.RemoveAll(dir)
	}
	bar := newTileProgress("rebuilding", sumLevelTiles(specs))
	err = retile.Run(ctx, retile.Spec{
		Slide: slide, Plane: p, SrcRegion: w.Rect, OutL0: w.Rect.Size, Levels: specs,
		Kernel:  resample.Box,
		Encoder: &codecTileEncoder{enc: enc, tileW: tile, tileH: tile, standalone: true},
		Sink:    sink, Workers: workers, OnTileWritten: bar.Increment,
	})
	bar.Wait()
	if err != nil {
		release()
		return nil, nil, err
	}

	ss := newSpoolSource(sink, "", rb.comp, source.Metadata{}, nil)
	all := ss.Levels()
	predictor := int(codec.TIFFPredictor(enc))
	for i := 1; i < len(all); i++ {
		levels = append(levels, &spooledLevel{Level: all[i], index: i, predictor: predictor, comp: rb.comp})
	}
	return levels, release, nil
}

// spooledLevel is a rebuilt level served from its spool: standalone tiles,
// with the encoder's TIFF predictor and, for JPEG, the photometric its
// tiles' framing gives.
type spooledLevel struct {
	source.Level
	index     int
	predictor int
	comp      source.Compression
}

func (l *spooledLevel) Index() int                      { return l.index }
func (l *spooledLevel) Compression() source.Compression { return l.comp }

// TileMaxSize bounds a tile: LZW can grow past the raw pixels.
func (l *spooledLevel) TileMaxSize() int {
	ts := l.TileSize()
	return 2*ts.X*ts.Y*3 + 4096
}

// Predictor is the encoder's TIFF predictor (source.LevelPredictor).
func (l *spooledLevel) Predictor() int { return l.predictor }

// TilePhotometric is the photometric a copy of the level's tiles carries
// (levelJPEGPhotometric): for JPEG, the encoder's framing, as
// jpegTilePhotometric reads it from a tile.
func (l *spooledLevel) TilePhotometric() uint16 {
	if l.comp != source.CompressionJPEG {
		return codec.PhotometricRGB
	}
	buf := make([]byte, l.TileMaxSize())
	n, err := l.TileInto(0, 0, buf)
	if err != nil || n == 0 {
		return codec.PhotometricRGB
	}
	return jpegTilePhotometric(buf[:n])
}

func (l *spooledLevel) TileInto(x, y int, dst []byte) (int, error) {
	g := l.Grid()
	if x < 0 || y < 0 || x >= g.X || y >= g.Y {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	return l.Level.TileInto(x, y, dst)
}

// DecodedTile decodes a JPEG tile; the tile copy reads the others as
// stored.
func (l *spooledLevel) DecodedTile(x, y int) (*decoder.Image, error) {
	f, ok := decoder.Get("jpeg")
	if l.comp != source.CompressionJPEG || !ok {
		return nil, fmt.Errorf("sparsify: rebuilt level %d: decoding %s tiles isn't supported", l.index, l.comp)
	}
	buf := make([]byte, l.TileMaxSize())
	n, err := l.TileInto(x, y, buf)
	if err != nil {
		return nil, err
	}
	d := f.New()
	defer d.Close()
	return d.Decode(buf[:n], decoder.DecodeOptions{Format: decoder.RGB8})
}

var _ source.Level = (*spooledLevel)(nil)
