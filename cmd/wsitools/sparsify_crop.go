package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/codec"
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
	// release removes the rebuilt levels' spool.
	release func()
	// thumb is the crop's thumbnail, rendered from its region. An SVS
	// writer takes it (svsThumbnail) in place of one rendered from the
	// whole slide, even when the source's thumbnail is left out.
	thumb *cropThumbnail
}

// svsThumbnail is the crop's thumbnail, for the SVS writer
// (emitSVSThumbnailAtL0); nil when none was rendered.
func (c *croppedSource) svsThumbnail() *croppedThumbnail {
	if c.thumb == nil {
		return nil
	}
	return &c.thumb.croppedThumbnail
}

// Release removes the rebuilt levels' spool, once the write is done.
func (c *croppedSource) Release() {
	if c.release != nil {
		c.release()
	}
}

// cropSource cuts src, opened from slide, to w; p is the plane. The
// rebuilt levels are encoded with rb, streamed from the source
// (rebuildLevels); the caller releases them after the write. With svs, the target, a thumbnail
// is made even when the source has none or it's left out: an SVS always
// has one (noteSVSThumbnailKept), and the writer would otherwise render it
// from the whole slide.
func cropSource(ctx context.Context, src source.Source, slide *wsireader.Slide, p *wsireader.Plane, w *sparsify.Window, rb rebuildCodec, svs bool, workers int) (*croppedSource, error) {
	ls := src.Levels()
	c := &croppedSource{Source: src, desc: src.SourceImageDescription()}
	c.levels = append(c.levels, croppedLevel{Level: ls[0], w: w.Levels[0]})
	if len(w.Levels) > 1 {
		lower, release, err := rebuildLevels(ctx, slide, p, w, rb, workers)
		if err != nil {
			return nil, err
		}
		c.levels, c.release = append(c.levels, lower...), release
	}

	r, s0 := w.Rect, w.Levels[0].Size
	hasThumb := false
	for _, a := range src.Associated() {
		if a.Type() == string(wsireader.AssociatedThumbnail) {
			hasThumb = true
		}
	}
	if hasThumb || svs {
		thumb, tw, th, err := streamCropThumbnail(slide, r, s0.W, s0.H, synthThumbnailQuality)
		if err != nil {
			return nil, fmt.Errorf("crop thumbnail: %w", err)
		}
		t := &cropThumbnail{croppedThumbnail{jpegBytes: thumb, w: tw, h: th}}
		c.thumb = t
		for _, a := range src.Associated() {
			if a.Type() == string(wsireader.AssociatedThumbnail) {
				c.assoc = append(c.assoc, t)
			} else {
				c.assoc = append(c.assoc, a)
			}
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
