// Package lzw is a lossless TIFF LZW tile encoder (Compression=5), pure Go.
//
// The standard library's compress/lzw implements the GIF/PDF variant, which
// TIFF readers cannot decode: TIFF LZW is MSB-first and widens its code one
// code early ("early change"). This encoder emits the libtiff dialect: Clear
// first, codes 9..12 bits wide, a Clear before the table reaches 4094, and EOI.
// Rows are horizontally differenced first (TIFF Predictor 2, the default, as
// ImageScope and libtiff tooling write; ~13-35% smaller on H&E fixtures);
// --quality predictor=1 turns that off. wsitools#67.
package lzw

import (
	"fmt"

	"github.com/wsilabs/wsitools/internal/codec"
)

func init() { codec.Register(Factory{}) }

// TIFFCompressionLZW is the TIFF Compression (259) value for LZW.
const TIFFCompressionLZW uint16 = 5

type Factory struct{}

func (Factory) Name() string { return "lzw" }

// NewEncoder accepts an optional "predictor" knob: 2 (default) or 1.
func (Factory) NewEncoder(_ codec.LevelGeometry, q codec.Quality) (codec.Encoder, error) {
	pred, err := codec.ParsePredictorKnob(q, "lzw")
	if err != nil {
		return nil, err
	}
	return &Encoder{predictor: pred}, nil
}

type Encoder struct{ predictor uint16 }

func (e *Encoder) LevelHeader() []byte { return nil }

func (e *Encoder) EncodeTile(rgb []byte, w, h int, dst []byte) ([]byte, error) {
	n := w * h * 3
	if len(rgb) < n {
		return nil, fmt.Errorf("codec/lzw: rgb buffer too small (have %d, need %d)", len(rgb), n)
	}
	if e.predictor == codec.PredictorHorizontal {
		return Encode(dst[:0], codec.HorizontalDifference(nil, rgb, w, h, 3)), nil
	}
	return Encode(dst[:0], rgb[:n]), nil
}

// TIFFPredictor is the Predictor (tag 317) the level must carry.
func (e *Encoder) TIFFPredictor() uint16 { return e.predictor }

func (e *Encoder) TIFFCompressionTag() uint16 { return TIFFCompressionLZW }
func (e *Encoder) TIFFPhotometric() uint16    { return codec.PhotometricRGB }
func (e *Encoder) Close() error               { return nil }

const (
	codeClear = 256
	codeEOI   = 257
	firstCode = 258
	maxWidth  = 12
	// Clear before the table fills, as libtiff does: the decoder's next slot
	// must stay below 4096.
	clearAt = 4094

	tableBits = 14 // open-addressed hash table, 4x the 4096 codes
	tableSize = 1 << tableBits
	tableMask = tableSize - 1
)

// bitWriter packs codes MSB-first.
type bitWriter struct {
	out  []byte
	acc  uint64
	nacc uint
}

func (b *bitWriter) write(code uint32, width uint) {
	b.acc = b.acc<<width | uint64(code)
	b.nacc += width
	for b.nacc >= 8 {
		b.nacc -= 8
		b.out = append(b.out, byte(b.acc>>b.nacc))
	}
	b.acc &= 1<<b.nacc - 1
}

func (b *bitWriter) flush() []byte {
	if b.nacc > 0 {
		b.out = append(b.out, byte(b.acc<<(8-b.nacc)))
		b.acc, b.nacc = 0, 0
	}
	return b.out
}

// Encode appends the TIFF-LZW encoding of src to dst.
//
// Code width: the decoder widens after reading a code when its next free slot
// plus one reaches 1<<width. Seen from the encoder, after emitting a code and
// adding a table entry, that is nextCode >= 1<<width. The final code adds no
// entry, so before EOI the test is nextCode+1 >= 1<<width.
func Encode(dst, src []byte) []byte {
	bw := bitWriter{out: dst}
	width := uint(9)
	bw.write(codeClear, width)
	if len(src) == 0 {
		bw.write(codeEOI, width)
		return bw.flush()
	}

	// table entries are key<<12 | code, key = prefix<<8 | byte (20 bits);
	// 0 is empty (no valid entry has code 0).
	var table [tableSize]uint32
	next := uint32(firstCode)
	prefix := uint32(src[0])
	for _, c := range src[1:] {
		key := prefix<<8 | uint32(c)
		h := (key>>12 ^ key) & tableMask
		found := false
		for t := table[h]; t != 0; t = table[h] {
			if t>>12 == key {
				prefix = t & 0xfff
				found = true
				break
			}
			h = (h + 1) & tableMask
		}
		if found {
			continue
		}
		bw.write(prefix, width)
		prefix = uint32(c)
		table[h] = key<<12 | next
		next++
		if next >= clearAt {
			bw.write(codeClear, width)
			table = [tableSize]uint32{}
			next = firstCode
			width = 9
		} else if next >= 1<<width && width < maxWidth {
			width++
		}
	}
	bw.write(prefix, width)
	if next+1 >= 1<<width && width < maxWidth {
		width++
	}
	bw.write(codeEOI, width)
	return bw.flush()
}
