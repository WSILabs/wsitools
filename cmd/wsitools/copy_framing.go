package main

import (
	"bytes"
	"io"

	"github.com/wsilabs/wsitools/internal/blanktile"
	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/source"
)

// storedFraming is how a tile copy into the TIFF family or COG-WSI stores a
// JPEG level whose source tiles rely on the level's JPEGTables (tag 347): as
// the source stores them, abbreviated, with the source's tables in the
// output level's tag 347 (WSILabs/wsitools#192). It returns lvl reading its
// tiles in that form, and the tables to write. For any other level it
// returns lvl itself and nil tables: the copy stores the tiles as TileInto
// returns them, standalone, with no tag 347.
//
// What a reader splices into each body decides the form:
//
//   - Into SVS (svsTarget): wsireader's SVS reader splices the tables, and
//     for a level tagged Photometric RGB an Adobe APP14 marker that makes
//     the tile decode as RGB (none for YCbCr, since wsireader v0.96.1,
//     WSILabs/wsireader#164). The bodies are copied as stored, so an SVS
//     copy keeps the source's tile bytes; the caller tags the level with
//     svsPhotometric, so it decodes as the source's tiles do.
//   - Into TIFF, OME-TIFF or COG-WSI: the reader splices the tables alone.
//     Whatever else the source's reader adds (SVS's APP14 marker) goes into
//     each body, before its SOS marker, so the tile decodes as it did; a
//     source whose reader adds nothing has its bodies copied as stored.
func storedFraming(lvl source.Level, svsTarget bool) (source.Level, []byte) {
	sj, ok := source.StoredJPEGOf(lvl)
	if !ok || sj.Tables[0] != 0xFF || sj.Tables[1] != 0xD8 {
		return lvl, nil
	}
	mid := sj.Tables[2 : len(sj.Tables)-2]
	if !bytes.HasPrefix(sj.Prefix, mid) {
		return lvl, nil
	}
	extra := sj.Prefix[len(mid):]
	if svsTarget {
		extra = nil
	}
	if len(extra) == 0 {
		return source.WithTileReader(lvl, sj.BodyInto, sj.BodyMaxSize), sj.Tables
	}
	read := func(x, y int, dst []byte) (int, error) {
		n, err := sj.BodyInto(x, y, dst)
		if err != nil {
			return 0, err
		}
		i := bytes.Index(dst[:n], []byte{0xFF, 0xDA})
		if i < 0 {
			return n, nil // not a JPEG body; as stored
		}
		if len(dst) < n+len(extra) {
			return 0, io.ErrShortBuffer
		}
		copy(dst[i+len(extra):n+len(extra)], dst[i:n])
		copy(dst[i:], extra)
		return n + len(extra), nil
	}
	return source.WithTileReader(lvl, read, sj.BodyMaxSize+len(extra)), sj.Tables
}

// svsPhotometric is the Photometric an SVS copy of lvl's abbreviated JPEG
// tiles (storedFraming) is tagged with: RGB when the source's tiles decode
// as RGB, so the SVS reader adds its RGB marker, YCbCr otherwise. fallback
// is used when no tile can be read.
func svsPhotometric(lvl source.Level, fallback uint16) uint16 {
	buf := make([]byte, lvl.TileMaxSize())
	g := lvl.Grid()
	sample, err := firstStoredTile(g.X, g.Y, func(x, y int) ([]byte, error) {
		n, err := lvl.TileInto(x, y, buf)
		return buf[:n], err
	})
	switch {
	case err != nil:
		return fallback
	case jpegDecodesRGB(sample):
		return codec.PhotometricRGB
	default:
		return codec.PhotometricYCbCr
	}
}

// copyBlank is a tile of color bg framed like the tiles a copy of orig stores
// beside it: framed and tables as storedFraming returned them. Standalone
// (tables nil), it is blankTileFor's. Abbreviated, it is built on one of the
// stored tiles with the tables, in the component space a reader decodes the
// source's tiles in.
func copyBlank(orig, framed source.Level, tables []byte, srcRawJP2K uint16, bg [3]uint8) ([]byte, error) {
	if tables == nil {
		return blankTileFor(orig, srcRawJP2K, bg)
	}
	g := orig.Grid()
	read := func(l source.Level) ([]byte, error) {
		buf := make([]byte, l.TileMaxSize())
		return firstStoredTile(g.X, g.Y, func(x, y int) ([]byte, error) {
			n, err := l.TileInto(x, y, buf)
			return buf[:n], err
		})
	}
	spliced, err := read(orig)
	if err != nil {
		return nil, err
	}
	rgb := jpegDecodesRGB(spliced)
	stored, err := read(framed)
	if err != nil {
		return nil, err
	}
	return blanktile.JPEG(stored, tables, rgb, blanktile.RGB(bg))
}
