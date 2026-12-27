package main

import (
	"fmt"

	"github.com/wsilabs/wsireader"
	codec "github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/source"
	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
	"github.com/wsilabs/wsitools/internal/tiff/streamwriter"
)

// levelJPEGTables returns the source level's raw JPEGTables (TIFF tag 347), the
// shared DQT/DHT prefix referenced by every abbreviated tile. The streamwriter
// writes LevelSpec.JPEGTables verbatim into tag 347, so a byte-identical copy
// must use the RAW tag-347 payload here. NOTE: Level.TilePrefix() is NOT this —
// it returns a derived splice prefix (tables reshaped for in-place JPEG
// splicing, e.g. with APP14), which would mismatch the source's tag 347.
func levelJPEGTables(l *wsireader.Level) []byte {
	if tags, ok := l.TIFFTags(); ok {
		if t, ok := tags.Tag(347); ok {
			return t.Raw
		}
	}
	return nil
}

// levelPhotometric returns the source level's PhotometricInterpretation (TIFF
// tag 262) so a verbatim tile copy declares the same colorspace the source did
// (e.g. 2=RGB or 6=YCbCr). A re-encode path can hardcode RGB, but a byte-copy
// must not relabel the data. Defaults to 2 (RGB, the Aperio convention) when the
// tag is unavailable.
func levelPhotometric(l *wsireader.Level) uint16 {
	if tags, ok := l.TIFFTags(); ok {
		if t, ok := tags.Tag(262); ok {
			if vals, ok := t.Uints(); ok && len(vals) > 0 {
				return uint16(vals[0])
			}
		}
	}
	return 2
}

// writeLosslessL0 emits pyramid level 0 by copying a contiguous block of source
// L0 tiles VERBATIM, reproducing the source's on-disk storage byte-for-byte: the
// abbreviated tile BODIES (TileBodyInto — the bytes as stored, WITHOUT the shared
// JPEG-tables prefix) plus the level's raw shared tables carried once in tag 347
// (JPEGTables=levelJPEGTables). This mirrors how encodeAndWriteLevel writes abbreviated
// tiles + a shared tables blob. (Do NOT use Level.Tile here: it splices the
// prefix+APP14 into each tile, which — combined with the tag-347 JPEGTables —
// would double the tables on read-back.) The crop origin must be tile-aligned
// (see snapRectToTiles) so output tile (ox,oy) maps 1:1 onto source tile
// (stx0+ox, sty0+oy). outW/outH are the snapped L0 dims.
//
// That is for a crop into the source's own format. Into another format
// (standalone), it copies standalone tiles with no tag 347 instead; see
// losslessL0Framing.
//
// It mirrors encodeAndWriteLevel's concurrent NextReady drain (so non-row-major
// --tile-order still works and the reorder buffer never deadlocks on large
// grids), but the per-tile work is a raw byte copy instead of an encode.
func writeLosslessL0(w *streamwriter.Writer, srcL0 *wsireader.Level, standalone bool, stx0, sty0, outTilesX, outTilesY, outW, outH int) error {
	fr := newLosslessL0Framing(srcL0, standalone)
	lh, err := w.AddLevel(streamwriter.LevelSpec{
		ImageWidth:      uint32(outW),
		ImageHeight:     uint32(outH),
		TileWidth:       uint32(srcL0.TileSize.W),
		TileHeight:      uint32(srcL0.TileSize.H),
		Compression:     wsireader.CompressionToTIFFTag(srcL0.Compression),
		Predictor:       uint16(max(srcL0.Predictor, 0)), // verbatim differenced rows keep tag 317
		Photometric:     fr.photometric,                  // the source's, or the standalone tiles' (see losslessL0Framing)
		SamplesPerPixel: 3,                               // SVS L0 is always 3×8-bit
		BitsPerSample:   []uint16{8, 8, 8},
		JPEGTables:      fr.tables, // the source's raw tag 347 (NOT TilePrefix; see above), or none
		NewSubfileType:  0,
		WSIImageType:    tiff.WSIImageTypePyramid,
	})
	if err != nil {
		return fmt.Errorf("AddLevel: %w", err)
	}

	drainErr := make(chan error, 1)
	go func() {
		for {
			idx, bytes, ok, err := lh.NextReady()
			if err != nil {
				drainErr <- err
				return
			}
			if !ok {
				drainErr <- nil
				return
			}
			if err := lh.WriteTileAtIndex(idx, bytes); err != nil {
				lh.Abort(err)
				drainErr <- err
				return
			}
		}
	}()

	// Scratch buffer reused across the sequential submit loop; each tile's bytes
	// are copied into a fresh slice before WriteTile, since the reorder buffer
	// holds the slice for the deferred (concurrent) write.
	bar := newTileProgress("copying", int64(outTilesX)*int64(outTilesY))
	defer bar.Wait()
	scratch := make([]byte, fr.maxSize)
	var submitErr error
	// Read in the level's output order, so the reorder buffer never holds or
	// spills a tile (wsitools#86).
	order := lh.Order()
	for i := 0; i < outTilesX*outTilesY; i++ {
		x, y := order.IndexToXY(uint32(i), uint32(outTilesX), uint32(outTilesY))
		ox, oy := int(x), int(y)
		n, err := fr.read(stx0+ox, sty0+oy, scratch)
		if err != nil {
			submitErr = fmt.Errorf("read source tile body (%d,%d): %w", stx0+ox, sty0+oy, err)
			break
		}
		body := make([]byte, n)
		copy(body, scratch[:n])
		if err := lh.WriteTile(uint32(ox), uint32(oy), body); err != nil {
			submitErr = err
			break
		}
		if err := bar.Tick(); err != nil {
			submitErr = err
			break
		}
	}
	lh.CloseInput()
	if submitErr != nil {
		lh.Abort(submitErr)
		<-drainErr
		return submitErr
	}
	return <-drainErr
}

// writeLosslessL0COGWSI emits pyramid level 0 into a cogwsiwriter by copying a
// contiguous block of source L0 tiles VERBATIM (abbreviated bodies via
// TileBodyInto + raw tag-347 tables + source photometric — same recipe as
// writeLosslessL0). The cogwsiwriter spools every tile, so there is no
// concurrent drain (mirrors encodeAndWriteLevelCOGWSI).
func writeLosslessL0COGWSI(w *cogwsiwriter.Writer, srcL0 *wsireader.Level, standalone bool, stx0, sty0, outTilesX, outTilesY, outW, outH int) error {
	fr := newLosslessL0Framing(srcL0, standalone)
	h, err := w.AddLevel(cogwsiwriter.LevelSpec{
		ImageWidth:      uint32(outW),
		ImageHeight:     uint32(outH),
		TileWidth:       uint32(srcL0.TileSize.W),
		TileHeight:      uint32(srcL0.TileSize.H),
		Compression:     wsireader.CompressionToTIFFTag(srcL0.Compression),
		Predictor:       uint16(max(srcL0.Predictor, 0)), // verbatim differenced rows keep tag 317
		Photometric:     fr.photometric,
		SamplesPerPixel: 3,
		BitsPerSample:   []uint16{8, 8, 8},
		JPEGTables:      fr.tables,
		IsL0:            true,
	})
	if err != nil {
		return fmt.Errorf("AddLevel: %w", err)
	}
	bar := newTileProgress("copying", int64(outTilesX)*int64(outTilesY))
	defer bar.Wait()
	scratch := make([]byte, fr.maxSize)
	// Read in the file's tile order, so the finalize reads the spool back
	// sequentially (wsitools#86).
	order := w.Order()
	for i := 0; i < outTilesX*outTilesY; i++ {
		x, y := order.IndexToXY(uint32(i), uint32(outTilesX), uint32(outTilesY))
		ox, oy := int(x), int(y)
		n, err := fr.read(stx0+ox, sty0+oy, scratch)
		if err != nil {
			return fmt.Errorf("read source tile body (%d,%d): %w", stx0+ox, sty0+oy, err)
		}
		body := make([]byte, n)
		copy(body, scratch[:n])
		if err := h.WriteTile(uint32(ox), uint32(oy), body); err != nil {
			return fmt.Errorf("write tile (%d,%d): %w", ox, oy, err)
		}
		if err := bar.Tick(); err != nil {
			return err
		}
	}
	return nil
}

// checkLosslessTarget refuses, before any pixel is read, a lossless crop whose
// target can't carry the source's level-0 tiles verbatim (wsitools#80):
//   - svs/tiff/ome-tiff/cog-wsi: the source codec must be one the target
//     tile-copies (targetAcceptsCodec);
//   - dicom: JPEG frames, since its smaller levels are rebuilt as JPEG
//     (wsitools#218);
//   - bif: JPEG tiles;
//   - ife: 256px JPEG or AVIF tiles (writeIFE checks the rest).
//
// A --tile-size other than the source's is refused too: level 0 keeps the
// source's tiles.
func checkLosslessTarget(target string, srcL0 *wsireader.Level) error {
	return unsupportedOp(checkLosslessTargetRefusal(target, srcL0))
}

func checkLosslessTargetRefusal(target string, srcL0 *wsireader.Level) error {
	if cvTileSize > 0 && cvTileSize != srcL0.TileSize.W {
		return fmt.Errorf("--lossless keeps the source's %dx%d level-0 tiles; drop --tile-size %d",
			srcL0.TileSize.W, srcL0.TileSize.H, cvTileSize)
	}
	comp := source.CompressionOf(srcL0.Compression)
	refuse := func(want string) error {
		return fmt.Errorf("--lossless to %s copies the source's level-0 tiles, but %s can't carry %s tiles (%s); drop --lossless to re-encode",
			target, target, comp, want)
	}
	switch target {
	case "svs", "tiff", "ome-tiff", "cog-wsi":
		if !targetAcceptsCodec(target, comp) {
			if target == "svs" {
				return refuse("svs holds JPEG, JPEG 2000 or LZW")
			}
			return refuse("not a TIFF tile codec")
		}
	case "dicom":
		// The rebuilt levels are JPEG (derivedsource), so another level-0
		// codec would get JPEG levels under it (wsitools#218).
		if comp != source.CompressionJPEG {
			return fmt.Errorf("--lossless to dicom copies the source's level-0 tiles and rebuilds the smaller levels as JPEG only, "+
				"so %s level-0 tiles would get JPEG levels; drop --lossless to re-encode in %s", comp, comp)
		}
	case "bif":
		if comp != source.CompressionJPEG {
			return refuse("BIF is a JPEG container")
		}
	case "ife":
		if comp != source.CompressionJPEG && comp != source.CompressionAVIF {
			return refuse("IFE holds JPEG or AVIF tiles")
		}
		if srcL0.TileSize.W != 256 || srcL0.TileSize.H != 256 {
			return fmt.Errorf("--lossless to ife: the source's %dx%d tiles can't be copied into IFE's 256px tiles; drop --lossless to re-encode",
				srcL0.TileSize.W, srcL0.TileSize.H)
		}
	}
	return nil
}

// losslessL0Framing is how a lossless crop stores the level-0 tiles it copies.
//
//   - Into the source's own format: the stored tile bodies plus the source's
//     JPEGTables and photometric, so the tiles are byte-identical to the
//     source file's.
//   - Into another format (wsitools#80): standalone tiles as wsireader
//     assembles them (tables, and any APP14 marker, spliced in), tagged with
//     the photometric their framing implies: the recipe of convert's
//     tile-copy (writeTIFFTileCopy). The source's tables and photometric only
//     mean what they say in its own format: an Aperio JPEG is RGB, not YCbCr,
//     because the SVS reader adds an APP14 marker that the stored bodies lack.
type losslessL0Framing struct {
	photometric uint16
	tables      []byte
	maxSize     int
	read        func(tx, ty int, dst []byte) (int, error)
}

func newLosslessL0Framing(srcL0 *wsireader.Level, standalone bool) losslessL0Framing {
	if !standalone {
		return losslessL0Framing{
			photometric: levelPhotometric(srcL0),
			tables:      levelJPEGTables(srcL0),
			maxSize:     srcL0.TileBodyMaxSize(),
			read:        srcL0.TileBodyInto,
		}
	}
	f := losslessL0Framing{
		photometric: levelPhotometric(srcL0),
		maxSize:     srcL0.TileMaxSize(),
		read:        srcL0.TileInto,
	}
	if srcL0.Compression == wsireader.CompressionJPEG {
		f.photometric = uint16(codec.PhotometricRGB)
		probe := make([]byte, f.maxSize)
		if n, err := srcL0.TileInto(0, 0, probe); err == nil {
			f.photometric = jpegTilePhotometric(probe[:n])
		}
	}
	return f
}

// keepsSourceFormat reports whether a crop into target writes the source's
// own format, as crop does by default.
func keepsSourceFormat(src *wsireader.Slide, target string) bool {
	t, ok := downsampleTargetForFormat(string(src.Format()))
	return ok && t == target
}
