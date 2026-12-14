package bifwriter

import (
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
)

// TileSource is the subset of source.Level the writer needs (verbatim
// compressed tiles + geometry). source.Level satisfies it.
type TileSource interface {
	SizeW() int
	SizeH() int
	TileW() int
	TileH() int
	TileMaxSize() int
	TileInto(x, y int, dst []byte) (int, error)
}

// levelAdapter adapts a source.Level to TileSource.
type levelAdapter struct{ l source.Level }

func (a levelAdapter) SizeW() int       { return a.l.Size().X }
func (a levelAdapter) SizeH() int       { return a.l.Size().Y }
func (a levelAdapter) TileW() int       { return a.l.TileSize().X }
func (a levelAdapter) TileH() int       { return a.l.TileSize().Y }
func (a levelAdapter) TileMaxSize() int { return a.l.TileMaxSize() }
func (a levelAdapter) TileInto(x, y int, dst []byte) (int, error) {
	return a.l.TileInto(x, y, dst)
}

// FromLevel wraps a source.Level as a TileSource.
func FromLevel(l source.Level) TileSource { return levelAdapter{l} }

func ceilDiv(a, b int) int { return (a + b - 1) / b }

// buildOverviewIFD builds the IFD-0 overview: a wxh uncompressed RGB single
// strip at stripOff, ImageDescription "Label_Image", iScan XMP.
func buildOverviewIFD(w, h int, stripOff uint64, xmp []byte) (ifd, ext []byte, err error) {
	b := tiff.NewEntryBuilder(true)
	b.AddLong(tiff.TagImageWidth, []uint32{uint32(w)})
	b.AddLong(tiff.TagImageLength, []uint32{uint32(h)})
	b.AddShort(tiff.TagBitsPerSample, []uint16{8, 8, 8})
	b.AddShort(tiff.TagCompression, []uint16{tiff.CompressionNone})
	b.AddShort(tiff.TagPhotometricInterpretation, []uint16{2}) // RGB
	b.AddASCII(tiff.TagImageDescription, "Label_Image")
	b.AddLong8(tiff.TagStripOffsets, []uint64{stripOff})
	b.AddShort(tiff.TagSamplesPerPixel, []uint16{3})
	b.AddLong(tiff.TagRowsPerStrip, []uint32{uint32(h)})
	b.AddLong8(tiff.TagStripByteCounts, []uint64{uint64(w * h * 3)})
	b.AddShort(tiff.TagPlanarConfiguration, []uint16{1})
	// XMP as TIFF type BYTE (1) with a trailing NUL — matches real Roche files
	// exactly; bio-formats' VentanaReader fails to parse a type-7/UNDEFINED tag
	// 700 ("Content is not allowed in prolog"), opentile reads either.
	b.AddBytes(uint16(700), append(append([]byte(nil), xmp...), 0))
	return b.Encode(16) // ifd 0 starts right after the 16-byte header
}
