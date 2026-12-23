package main

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"

	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/sparsify"
)

// croppedSource is a source cut to a sparsify window (--rect): each level's
// tiles inside it, copied as stored. The thumbnail is rendered again from the
// crop; the label, macro and overview describe the whole glass slide and are
// kept. An SVS source's ImageDescription is rewritten as a crop's, as
// ImageScope does.
type croppedSource struct {
	source.Source
	levels []source.Level
	assoc  []source.AssociatedImage
	desc   string
}

// cropSource cuts src, opened from slide, to w. With svs, the target, a
// thumbnail is made even when the source has none: an SVS writer would
// otherwise render one from the whole slide.
func cropSource(src source.Source, slide *wsireader.Slide, w *sparsify.Window, svs bool) (*croppedSource, error) {
	ls := src.Levels()
	if len(ls) != len(w.Levels) {
		return nil, fmt.Errorf("sparsify: the window has %d levels, the slide %d", len(w.Levels), len(ls))
	}
	c := &croppedSource{Source: src, desc: src.SourceImageDescription()}
	for i, l := range ls {
		c.levels = append(c.levels, croppedLevel{Level: l, w: w.Levels[i]})
	}

	r, l0 := w.Rect, w.Levels[0].Size
	var thumb []byte
	var tw, th int
	render := func() error {
		var err error
		thumb, tw, th, err = streamCropThumbnail(slide, r, l0.W, l0.H, synthThumbnailQuality)
		if err != nil {
			return fmt.Errorf("crop thumbnail: %w", err)
		}
		return nil
	}
	hasThumb := false
	for _, a := range src.Associated() {
		if a.Type() == string(wsireader.AssociatedThumbnail) {
			hasThumb = true
		}
	}
	if hasThumb || svs {
		if err := render(); err != nil {
			return nil, err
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
			codec := "jpeg"
			if ls[0].Compression() == source.CompressionJPEG2000 {
				codec = "jpeg2000"
			}
			base := ls[0].Size()
			ts := ls[0].TileSize()
			c.desc = BuildCropImageDescription(c.desc, base.X, base.Y, r.Origin.X, r.Origin.Y, l0.W, l0.H, ts.X, ts.Y, q, codec)
		}
	}
	return c, nil
}

func (c *croppedSource) Levels() []source.Level               { return c.levels }
func (c *croppedSource) Associated() []source.AssociatedImage { return c.assoc }
func (c *croppedSource) SourceImageDescription() string       { return c.desc }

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

// croppedLevel is a level's tiles inside a window.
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
