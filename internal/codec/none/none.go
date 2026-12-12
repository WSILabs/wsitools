// Package none is the uncompressed TIFF tile "encoder" (Compression=1): tiles
// are the raw interleaved RGB samples.
package none

import (
	"fmt"

	"github.com/wsilabs/wsitools/internal/codec"
)

func init() { codec.Register(Factory{}) }

// TIFFCompressionNone is the TIFF Compression (259) value for no compression.
const TIFFCompressionNone uint16 = 1

type Factory struct{}

func (Factory) Name() string { return "none" }

func (Factory) NewEncoder(_ codec.LevelGeometry, _ codec.Quality) (codec.Encoder, error) {
	return &Encoder{}, nil
}

type Encoder struct{}

func (e *Encoder) LevelHeader() []byte { return nil }

func (e *Encoder) EncodeTile(rgb []byte, w, h int, dst []byte) ([]byte, error) {
	n := w * h * 3
	if len(rgb) < n {
		return nil, fmt.Errorf("codec/none: rgb buffer too small (have %d, need %d)", len(rgb), n)
	}
	// Copy: the caller may reuse rgb after EncodeTile returns.
	return append(dst[:0], rgb[:n]...), nil
}

func (e *Encoder) TIFFCompressionTag() uint16 { return TIFFCompressionNone }
func (e *Encoder) TIFFPhotometric() uint16    { return codec.PhotometricRGB }
func (e *Encoder) Close() error               { return nil }
