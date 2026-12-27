package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"sync"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/downscale"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/sparsify"
)

// croppedSource is a source cut to a sparsify window (--rect), as crop
// --lossless cuts one: level 0's tiles inside it, copied as stored, and the
// smaller levels rebuilt from them (rebuiltLevel). The thumbnail is rendered
// again from the crop; the label, macro and overview describe the whole glass
// slide and are kept. An SVS source's ImageDescription is rewritten as a
// crop's, as ImageScope does.
type croppedSource struct {
	source.Source
	levels []source.Level
	assoc  []source.AssociatedImage
	desc   string
}

// cropSource cuts src, opened from slide, to w; l0 is the plane's level 0.
// The rebuilt levels are encoded with rb. With svs, the target, a thumbnail
// is made even when the source has none: an SVS writer would otherwise
// render one from the whole slide.
func cropSource(ctx context.Context, src source.Source, slide *wsireader.Slide, l0 *wsireader.Level, w *sparsify.Window, rb rebuildCodec, svs bool, workers int) (*croppedSource, error) {
	ls := src.Levels()
	c := &croppedSource{Source: src, desc: src.SourceImageDescription()}
	c.levels = append(c.levels, croppedLevel{Level: ls[0], w: w.Levels[0]})
	if len(w.Levels) > 1 {
		lower, err := rebuildLevels(ctx, l0, w, rb, workers)
		if err != nil {
			return nil, err
		}
		c.levels = append(c.levels, lower...)
	}

	r, s0 := w.Rect, w.Levels[0].Size
	hasThumb := false
	for _, a := range src.Associated() {
		if a.Type() == string(wsireader.AssociatedThumbnail) {
			hasThumb = true
		}
	}
	if hasThumb || (svs && !source.AssociatedDropped("thumbnail")) {
		thumb, tw, th, err := streamCropThumbnail(slide, r, s0.W, s0.H, synthThumbnailQuality)
		if err != nil {
			return nil, fmt.Errorf("crop thumbnail: %w", err)
		}
		t := &cropThumbnail{croppedThumbnail{jpegBytes: thumb, w: tw, h: th}}
		for _, a := range src.Associated() {
			if a.Type() == string(wsireader.AssociatedThumbnail) {
				c.assoc = append(c.assoc, t)
			} else {
				c.assoc = append(c.assoc, a)
			}
		}
		if !hasThumb {
			c.assoc = append(c.assoc, t)
		}
	} else {
		c.assoc = src.Associated()
	}

	if src.Format() == string(wsireader.FormatSVS) {
		if d, err := ParseImageDescription(c.desc); err == nil {
			q, _ := d.Quality()
			// Level 0's tiles are copied as stored: name their codec.
			name := "jpeg"
			switch c := ls[0].Compression(); c {
			case source.CompressionJPEG2000, source.CompressionLZW, source.CompressionNone:
				name = c.String()
			}
			base := ls[0].Size()
			ts := ls[0].TileSize()
			c.desc = BuildCropImageDescription(c.desc, base.X, base.Y, r.Origin.X, r.Origin.Y, s0.W, s0.H, ts.X, ts.Y, q, name)
		}
	}
	return c, nil
}

func (c *croppedSource) Levels() []source.Level               { return c.levels }
func (c *croppedSource) Associated() []source.AssociatedImage { return c.assoc }
func (c *croppedSource) SourceImageDescription() string       { return c.desc }

// rebuildCodec is the codec a crop's smaller levels are encoded with.
type rebuildCodec struct {
	fac   codec.EncoderFactory
	knobs map[string]string
	comp  source.Compression
}

// sparsifyRebuildCodec picks the codec for a crop's rebuilt levels, by crop
// --lossless's rule: the source's codec where wsitools encodes it, a
// lossless one kept lossless (keptSourceCodec, wsitools#218). A codec the
// rebuild can't write is refused rather than made JPEG. The quality is
// crop's default, raised to the source's own; a JPEG keeps the source's
// chroma subsampling.
func sparsifyRebuildCodec(slide *wsireader.Slide, l0 *wsireader.Level, target string) (rebuildCodec, error) {
	name, err := keptSourceCodec(source.CompressionOf(l0.Compression), target)
	if err != nil {
		return rebuildCodec{}, err
	}
	fac, knobs, name, err := resolveTransformCodec(name, "")
	if err != nil {
		return rebuildCodec{}, err
	}
	knobs = withSourceQualityFloor(knobs, slide)
	if name == "jpeg" {
		if ss := sourceJPEGSubsampling(slide); ss != "" {
			knobs = mergeKnobs(knobs, map[string]string{"subsampling": ss})
		}
	}
	comp, ok := map[string]source.Compression{
		"jpeg": source.CompressionJPEG, "lzw": source.CompressionLZW,
		"deflate": source.CompressionDeflate, "none": source.CompressionNone,
	}[name]
	if !ok {
		return rebuildCodec{}, unsupportedOp(fmt.Errorf("--rect: sparsify can't rebuild the smaller levels in %s yet", name))
	}
	return rebuildCodec{fac: fac, knobs: knobs, comp: comp}, nil
}

func mergeKnobs(a, b map[string]string) map[string]string {
	out := make(map[string]string, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// rebuildLevels decodes level 0's part inside w and halves it into w's
// smaller levels, as crop --lossless does.
func rebuildLevels(ctx context.Context, l0 *wsireader.Level, w *sparsify.Window, rb rebuildCodec, workers int) ([]source.Level, error) {
	r := w.Rect
	n := int64(r.Size.W) * int64(r.Size.H) * 3
	raster := make([]byte, n)
	startPhase("decoding") // the crop at full resolution, for the smaller levels
	if err := downscale.MaterializeCroppedL0(ctx, l0, raster, r.Origin.X, r.Origin.Y, r.Size.W, r.Size.H); err != nil {
		return nil, fmt.Errorf("decode the crop: %w", err)
	}
	rw, rh := r.Size.W, r.Size.H
	var out []source.Level
	for i := 1; i < len(w.Levels); i++ {
		var err error
		if raster, rw, rh, err = halveRaster(raster, rw, rh); err != nil {
			return nil, fmt.Errorf("halve level %d: %w", i-1, err)
		}
		wl := w.Levels[i]
		if rw != wl.Size.W || rh != wl.Size.H {
			return nil, fmt.Errorf("sparsify: rebuilt level %d is %dx%d, the window's %v", i, rw, rh, wl.Size)
		}
		out = append(out, &rebuiltLevel{index: i, raster: raster, w: rw, h: rh, tile: wl.TileSize.W, rb: rb, workers: workers})
	}
	return out, nil
}

// rebuiltLevel is a crop's smaller level, encoded from its raster: every tile
// on the first read, in parallel, as standalone tiles a tile copy can store.
type rebuiltLevel struct {
	index   int
	raster  []byte
	w, h    int
	tile    int
	rb      rebuildCodec
	workers int

	once      sync.Once
	frames    [][]byte
	predictor int
	err       error
}

func (l *rebuiltLevel) Index() int                      { return l.index }
func (l *rebuiltLevel) Size() image.Point               { return image.Point{X: l.w, Y: l.h} }
func (l *rebuiltLevel) TileSize() image.Point           { return image.Point{X: l.tile, Y: l.tile} }
func (l *rebuiltLevel) Overlapping() bool               { return false }
func (l *rebuiltLevel) Compression() source.Compression { return l.rb.comp }
func (l *rebuiltLevel) Grid() image.Point {
	return image.Point{X: (l.w + l.tile - 1) / l.tile, Y: (l.h + l.tile - 1) / l.tile}
}

// TileMaxSize bounds a tile: LZW can grow past the raw pixels.
func (l *rebuiltLevel) TileMaxSize() int {
	l.once.Do(l.encode)
	m := 0
	for _, f := range l.frames {
		m = max(m, len(f))
	}
	return max(m, 1)
}

// TilePhotometric is the photometric a copy of the level's tiles carries
// (levelJPEGPhotometric): the encoder's framing, as jpegTilePhotometric reads
// it.
func (l *rebuiltLevel) TilePhotometric() uint16 {
	l.once.Do(l.encode)
	if l.rb.comp == source.CompressionJPEG && len(l.frames) > 0 && len(l.frames[0]) > 0 {
		return jpegTilePhotometric(l.frames[0])
	}
	return codec.PhotometricRGB
}

// Predictor is the encoder's TIFF predictor (source.LevelPredictor).
func (l *rebuiltLevel) Predictor() int {
	l.once.Do(l.encode)
	return l.predictor
}

func (l *rebuiltLevel) TileInto(x, y int, dst []byte) (int, error) {
	l.once.Do(l.encode)
	if l.err != nil {
		return 0, l.err
	}
	g := l.Grid()
	if x < 0 || y < 0 || x >= g.X || y >= g.Y {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	f := l.frames[y*g.X+x]
	if len(f) > len(dst) {
		return 0, io.ErrShortBuffer
	}
	return copy(dst, f), nil
}

func (l *rebuiltLevel) DecodedTile(x, y int) (*decoder.Image, error) {
	g := l.Grid()
	if x < 0 || y < 0 || x >= g.X || y >= g.Y {
		return nil, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	rgb := downscale.ExtractTile(l.raster, l.w, l.h, x, y, l.tile)
	return &decoder.Image{Width: l.tile, Height: l.tile, Stride: 3 * l.tile, Format: decoder.RGB8, Pix: rgb}, nil
}

// standaloneEncoder is an encoder whose tiles can carry their own tables
// (JPEG); other codecs' tiles always stand alone.
type standaloneEncoder interface {
	EncodeStandalone(rgb []byte, w, h int) ([]byte, error)
}

func (l *rebuiltLevel) encode() {
	g := l.Grid()
	l.frames = make([][]byte, g.X*g.Y)
	workers := max(l.workers, 1)
	geom := codec.LevelGeometry{TileWidth: l.tile, TileHeight: l.tile, PixelFormat: codec.PixelFormatRGB8}
	jobs := make(chan int)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	var pmu sync.Mutex
	for k := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			enc, err := l.rb.fac.NewEncoder(geom, codec.Quality{Knobs: l.rb.knobs})
			if err != nil {
				errs[k] = fmt.Errorf("level %d: %s encoder: %w", l.index, l.rb.fac.Name(), err)
			} else {
				defer enc.Close()
				pmu.Lock()
				l.predictor = int(codec.TIFFPredictor(enc))
				pmu.Unlock()
			}
			for i := range jobs {
				if errs[k] != nil {
					continue
				}
				rgb := downscale.ExtractTile(l.raster, l.w, l.h, i%g.X, i/g.X, l.tile)
				var f []byte
				if s, ok := enc.(standaloneEncoder); ok {
					f, err = s.EncodeStandalone(rgb, l.tile, l.tile)
				} else if enc.LevelHeader() != nil {
					err = errors.New("the encoder's tiles need a shared header")
				} else {
					f, err = enc.EncodeTile(rgb, l.tile, l.tile, nil)
				}
				if err != nil {
					errs[k] = fmt.Errorf("level %d tile %d,%d: %w", l.index, i%g.X, i/g.X, err)
					continue
				}
				l.frames[i] = append([]byte(nil), f...)
			}
		}()
	}
	for i := range l.frames {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	l.err = errors.Join(errs...)
}

// cropThumbnail is the crop's thumbnail, a baseline JPEG every writer can
// take: as one stored strip, or decoded.
type cropThumbnail struct{ croppedThumbnail }

func (c *cropThumbnail) Source() (wsireader.AssociatedEncoding, bool) {
	return wsireader.AssociatedEncoding{
		Strips: [][]byte{c.jpegBytes}, Compression: wsireader.CompressionJPEG,
		RowsPerStrip: c.h, Samples: 3, Photometric: 6, // YCbCr, as encodeThumbnailJPEG writes it
	}, true
}

func (c *cropThumbnail) Decode(decoder.DecodeOptions) (*decoder.Image, error) {
	img, err := jpeg.Decode(bytes.NewReader(c.jpegBytes))
	if err != nil {
		return nil, fmt.Errorf("crop thumbnail: %w", err)
	}
	out := decoder.NewImage(c.w, c.h)
	for y := range c.h {
		for x := range c.w {
			r, g, b, _ := img.At(x, y).RGBA()
			i := y*out.Stride + 3*x
			out.Pix[i], out.Pix[i+1], out.Pix[i+2] = uint8(r>>8), uint8(g>>8), uint8(b>>8)
		}
	}
	return out, nil
}

// croppedLevel is level 0's tiles inside a window.
type croppedLevel struct {
	source.Level
	w sparsify.WindowLevel
}

func (l croppedLevel) Size() image.Point { return image.Point{X: l.w.Size.W, Y: l.w.Size.H} }
func (l croppedLevel) Grid() image.Point { return l.w.Tiles.Size() }

func (l croppedLevel) TileInto(x, y int, dst []byte) (int, error) {
	if err := l.in(x, y); err != nil {
		return 0, err
	}
	return l.Level.TileInto(l.w.Tiles.Min.X+x, l.w.Tiles.Min.Y+y, dst)
}

func (l croppedLevel) DecodedTile(x, y int) (*decoder.Image, error) {
	if err := l.in(x, y); err != nil {
		return nil, err
	}
	return l.Level.DecodedTile(l.w.Tiles.Min.X+x, l.w.Tiles.Min.Y+y)
}

// Predictor passes the source level's TIFF predictor through
// (source.LevelPredictor).
func (l croppedLevel) Predictor() int { return int(source.LevelPredictor(l.Level)) }

func (l croppedLevel) in(x, y int) error {
	if x < 0 || y < 0 || x >= l.w.Tiles.Dx() || y >= l.w.Tiles.Dy() {
		return &wsireader.TileError{Level: l.Index(), X: x, Y: y, Err: wsireader.ErrTileOutOfBounds}
	}
	return nil
}
