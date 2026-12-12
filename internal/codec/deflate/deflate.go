// Package deflate is a lossless TIFF Deflate tile encoder (Compression=8,
// Adobe Deflate: a zlib stream), pure Go. No Predictor is applied (tiled
// levels carry no Predictor tag).
package deflate

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strconv"

	"github.com/wsilabs/wsitools/internal/codec"
)

func init() { codec.Register(Factory{}) }

// TIFFCompressionDeflate is the TIFF Compression (259) value for Adobe Deflate.
const TIFFCompressionDeflate uint16 = 8

type Factory struct{}

func (Factory) Name() string { return "deflate" }

// NewEncoder accepts an optional "level" knob, 1 (fastest) to 9 (smallest);
// the default is zlib's default level (6).
func (Factory) NewEncoder(_ codec.LevelGeometry, q codec.Quality) (codec.Encoder, error) {
	level := zlib.DefaultCompression
	if v, ok := q.Knobs["level"]; ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 9 {
			return nil, fmt.Errorf("codec/deflate: level must be 1..9, got %q", v)
		}
		level = n
	}
	return &Encoder{level: level}, nil
}

type Encoder struct{ level int }

func (e *Encoder) LevelHeader() []byte { return nil }

func (e *Encoder) EncodeTile(rgb []byte, w, h int, dst []byte) ([]byte, error) {
	n := w * h * 3
	if len(rgb) < n {
		return nil, fmt.Errorf("codec/deflate: rgb buffer too small (have %d, need %d)", len(rgb), n)
	}
	b := bytes.NewBuffer(dst[:0])
	zw, err := zlib.NewWriterLevel(b, e.level)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(rgb[:n]); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (e *Encoder) TIFFCompressionTag() uint16 { return TIFFCompressionDeflate }
func (e *Encoder) TIFFPhotometric() uint16    { return codec.PhotometricRGB }
func (e *Encoder) Close() error               { return nil }
