package bifwriter

import (
	"encoding/binary"
	"fmt"
	"io"

	"github.com/wsilabs/wsitools/internal/codec/lzw"
	"github.com/wsilabs/wsitools/internal/tiff"
)

// PyramidLevel is one source pyramid level plus its magnification (for the
// "level=N mag=M" ImageDescription token). Src tiles are copied verbatim, so
// the color tags must describe those tiles (wsitools#14): libtiff-based readers
// reject a tile whose JPEG sampling factors disagree with YCbCrSubSampling, and
// OpenSlide picks the JPEG color space from PhotometricInterpretation.
type PyramidLevel struct {
	Src TileSource
	Mag float64
	// Photometric is the PhotometricInterpretation of the tiles: 2 (RGB) or 6
	// (YCbCr). 0 means YCbCr, the DP 200 default.
	Photometric uint16
	// YCbCrSubSampling is the tiles' luma sampling (horizontal, vertical),
	// e.g. {2, 2} for 4:2:0 or {1, 1} for 4:4:4. Real BIFs carry tag 530 on
	// every pyramid level (DP 200 {2, 2}, iScan {2, 1}); readers ignore it for
	// RGB tiles. A zero value means {2, 2}.
	YCbCrSubSampling [2]uint16
	// ICCProfile is emitted as tag 34675 when non-empty. A DP 200 stores the
	// scanner profile on the level-0 pyramid IFD only.
	ICCProfile []byte
}

// Overview is the IFD-0 whole-slide overview image (the "Label_Image"): packed
// W×H RGB888, stored uncompressed as a single strip. len(RGB) must be W*H*3.
type Overview struct {
	W, H int
	RGB  []byte
	// Probability, when set, is the W×H 8-bit tissue map aligned with the
	// overview (0 = no tissue, 255 = tissue), written as IFD 1
	// "Probability_Image" the way a DP 200 stores it: grayscale, LZW, 64-row
	// strips (wsitools#13). len must be W*H.
	Probability []byte
}

// probabilityRowsPerStrip matches Ventana-1.bif's Probability_Image.
const probabilityRowsPerStrip = 64

// WritePyramid writes a full DP 200-shaped BIF: IFD 0 = overview, IFD 1..N =
// pyramid levels 0..N-1 (tiled JPEG, ROW-MAJOR storage, level=k mag=M
// ImageDescription). The level-0 pyramid IFD carries the <EncodeInfo> stitch
// XMP; the overview carries the <iScan> XMP; higher levels carry no XMP (per the
// Roche tag-by-IFD layout). Tiles are copied verbatim from each level's
// TileSource (BIF is a JPEG container; callers must ensure JPEG tiles).
//
// With ov.Probability set, IFD 1 is the "Probability_Image" tissue map and the
// pyramid follows it (as on a DP 200).
//
// Layout: header | IFD0 | ext0 | [tissue map IFD | ext] | level IFDs … |
// overview | [tissue map strips] | L0 tiles | L1 tiles | … . Tile data is read once and streamed to its computed
// offset (no whole-pyramid buffering).
// onTile, if non-nil, is called once per tile written (used to drive a progress
// bar). It is called from the single writing goroutine, so it need not be
// concurrency-safe.
func WritePyramid(out io.WriterAt, levels []PyramidLevel, ov Overview, meta IScanMeta, onTile func() error) error {
	if len(levels) == 0 {
		return fmt.Errorf("bifwriter: no pyramid levels")
	}
	if len(ov.RGB) != ov.W*ov.H*3 {
		return fmt.Errorf("bifwriter: overview RGB len %d != %d×%d×3", len(ov.RGB), ov.W, ov.H)
	}
	if len(ov.Probability) != 0 && len(ov.Probability) != ov.W*ov.H {
		return fmt.Errorf("bifwriter: probability map len %d != %d×%d", len(ov.Probability), ov.W, ov.H)
	}
	// The tissue map's LZW strips (sizes are needed before layout).
	var probStrips [][]byte
	for y := 0; len(ov.Probability) > 0 && y < ov.H; y += probabilityRowsPerStrip {
		rows := min(probabilityRowsPerStrip, ov.H-y)
		probStrips = append(probStrips, lzw.Encode(nil, ov.Probability[y*ov.W:(y+rows)*ov.W]))
	}
	probCounts := make([]uint64, len(probStrips))
	var probBytes uint64
	for i, st := range probStrips {
		probCounts[i] = uint64(len(st))
		probBytes += uint64(len(st))
	}

	// Per-level grid geometry.
	type geom struct{ cols, rows, n int }
	g := make([]geom, len(levels))
	for i, l := range levels {
		c := ceilDiv(l.Src.SizeW(), l.Src.TileW())
		r := ceilDiv(l.Src.SizeH(), l.Src.TileH())
		g[i] = geom{c, r, c * r}
	}

	iscan := iScanXMP(meta)
	encinfo := encodeInfoXMP(g[0].cols, g[0].rows, levels[0].Src.TileW(), levels[0].Src.TileH())

	// XMP per pyramid IFD: level 0 → EncodeInfo, higher levels → none.
	pyramidXMP := func(level int) []byte {
		if level == 0 {
			return encinfo
		}
		return nil
	}

	// Pass A — size every IFD with placeholder (zero) offset/count arrays of the
	// correct length, to learn record+external byte sizes and thus each IFD's
	// offset and the data region start. Sizes are value-independent, so this
	// matches the real-offset pass exactly.
	const hdr = uint64(16)
	ifdOff := make([]uint64, 1+len(levels))
	var ifdLen, extLen []int
	cursor := hdr

	ovIFDa, ovExtA, err := buildOverviewIFD(ov.W, ov.H, 0, iscan)
	if err != nil {
		return err
	}
	ifdOff[0] = cursor
	ifdLen = append(ifdLen, len(ovIFDa))
	extLen = append(extLen, len(ovExtA))
	cursor += uint64(len(ovIFDa) + len(ovExtA))

	var probOff uint64
	var probIFDLen, probExtLen int
	if len(probStrips) > 0 {
		ifd, ext, err := buildProbabilityIFD(cursor, ov.W, ov.H, make([]uint64, len(probStrips)), probCounts)
		if err != nil {
			return err
		}
		probOff, probIFDLen, probExtLen = cursor, len(ifd), len(ext)
		cursor += uint64(len(ifd) + len(ext))
	}

	for i, l := range levels {
		zero := make([]uint64, g[i].n)
		ifd, ext, err := buildPyramidIFD(cursor, l, g[i].cols, g[i].rows, i, zero, zero, pyramidXMP(i))
		if err != nil {
			return err
		}
		ifdOff[i+1] = cursor
		ifdLen = append(ifdLen, len(ifd))
		extLen = append(extLen, len(ext))
		cursor += uint64(len(ifd) + len(ext))
	}

	ovOff := cursor
	probDataOff := ovOff + uint64(len(ov.RGB))
	tilesStart := probDataOff + probBytes

	// Stream tile data to disk (single read per tile), recording offsets/counts.
	offsets := make([][]uint64, len(levels))
	counts := make([][]uint64, len(levels))
	cur := tilesStart
	for i, l := range levels {
		offsets[i] = make([]uint64, g[i].n)
		counts[i] = make([]uint64, g[i].n)
		buf := make([]byte, l.Src.TileMaxSize())
		for row := 0; row < g[i].rows; row++ {
			for col := 0; col < g[i].cols; col++ {
				nb, err := l.Src.TileInto(col, row, buf)
				if err != nil {
					return fmt.Errorf("bifwriter: read level %d tile (%d,%d): %w", i, col, row, err)
				}
				idx := row*g[i].cols + col // ROW-MAJOR storage
				offsets[i][idx] = cur
				counts[i][idx] = uint64(nb)
				if _, err := out.WriteAt(buf[:nb], int64(cur)); err != nil {
					return fmt.Errorf("bifwriter: write level %d tile (%d,%d): %w", i, col, row, err)
				}
				cur += uint64(nb)
				if onTile != nil {
					if err := onTile(); err != nil {
						return err
					}
				}
			}
		}
	}

	// Pass B — rebuild IFDs with real offsets, patch the chain, write the head.
	ovIFD, ovExt, err := buildOverviewIFD(ov.W, ov.H, ovOff, iscan)
	if err != nil {
		return err
	}
	if len(ovIFD) != ifdLen[0] || len(ovExt) != extLen[0] {
		return fmt.Errorf("bifwriter: overview IFD size unstable between passes")
	}
	afterOverview := ifdOff[1] // → level 0, or the tissue map when present
	if len(probStrips) > 0 {
		afterOverview = probOff
	}
	binary.LittleEndian.PutUint64(ovIFD[len(ovIFD)-8:], afterOverview)

	if err := tiff.WriteHeader(out, true, hdr); err != nil {
		return err
	}
	if _, err := out.WriteAt(ovIFD, int64(ifdOff[0])); err != nil {
		return err
	}
	if _, err := out.WriteAt(ovExt, int64(ifdOff[0])+int64(len(ovIFD))); err != nil {
		return err
	}
	if len(probStrips) > 0 {
		offs := make([]uint64, len(probStrips))
		cur := probDataOff
		for i, st := range probStrips {
			offs[i] = cur
			if _, err := out.WriteAt(st, int64(cur)); err != nil {
				return err
			}
			cur += uint64(len(st))
		}
		ifd, ext, err := buildProbabilityIFD(probOff, ov.W, ov.H, offs, probCounts)
		if err != nil {
			return err
		}
		if len(ifd) != probIFDLen || len(ext) != probExtLen {
			return fmt.Errorf("bifwriter: probability IFD size unstable between passes")
		}
		binary.LittleEndian.PutUint64(ifd[len(ifd)-8:], ifdOff[1]) // → level 0
		if _, err := out.WriteAt(ifd, int64(probOff)); err != nil {
			return err
		}
		if _, err := out.WriteAt(ext, int64(probOff)+int64(len(ifd))); err != nil {
			return err
		}
	}
	for i, l := range levels {
		ifd, ext, err := buildPyramidIFD(ifdOff[i+1], l, g[i].cols, g[i].rows, i, offsets[i], counts[i], pyramidXMP(i))
		if err != nil {
			return err
		}
		if len(ifd) != ifdLen[i+1] || len(ext) != extLen[i+1] {
			return fmt.Errorf("bifwriter: level %d IFD size unstable between passes", i)
		}
		next := uint64(0)
		if i+1 < len(levels) {
			next = ifdOff[i+2] // → next pyramid level
		}
		binary.LittleEndian.PutUint64(ifd[len(ifd)-8:], next)
		if _, err := out.WriteAt(ifd, int64(ifdOff[i+1])); err != nil {
			return err
		}
		if _, err := out.WriteAt(ext, int64(ifdOff[i+1])+int64(len(ifd))); err != nil {
			return err
		}
	}
	if _, err := out.WriteAt(ov.RGB, int64(ovOff)); err != nil {
		return err
	}
	return nil
}

// buildPyramidIFD builds one pyramid-level IFD (tiled JPEG, ROW-MAJOR tiles)
// with ImageDescription "level=<level> mag=<mag> quality=90" and the level's
// color tags. xmp is emitted as tag 700 (BYTE+NUL) when non-nil; pass nil for
// levels above 0, which carry no XMP.
func buildPyramidIFD(off uint64, l PyramidLevel, cols, rows, level int, offsets, counts []uint64, xmp []byte) (ifd, ext []byte, err error) {
	src, mag := l.Src, l.Mag
	photometric := l.Photometric
	if photometric == 0 {
		photometric = 6 // YCbCr
	}
	sub := l.YCbCrSubSampling
	if sub == [2]uint16{} {
		sub = [2]uint16{2, 2}
	}
	b := tiff.NewEntryBuilder(true)
	b.AddLong(tiff.TagImageWidth, []uint32{uint32(cols * src.TileW())})
	b.AddLong(tiff.TagImageLength, []uint32{uint32(rows * src.TileH())})
	b.AddShort(tiff.TagBitsPerSample, []uint16{8, 8, 8})
	b.AddShort(tiff.TagCompression, []uint16{tiff.CompressionJPEG})
	b.AddShort(tiff.TagPhotometricInterpretation, []uint16{photometric})
	b.AddASCII(tiff.TagImageDescription, fmt.Sprintf("level=%d mag=%g quality=90", level, mag))
	b.AddShort(tiff.TagSamplesPerPixel, []uint16{3})
	b.AddShort(tiff.TagPlanarConfiguration, []uint16{1})
	b.AddShort(tiff.TagTileWidth, []uint16{uint16(src.TileW())})
	b.AddShort(tiff.TagTileLength, []uint16{uint16(src.TileH())})
	if err := b.AddTileOffsets(tiff.TagTileOffsets, offsets); err != nil {
		return nil, nil, err
	}
	if err := b.AddTileOffsets(tiff.TagTileByteCounts, counts); err != nil {
		return nil, nil, err
	}
	b.AddShort(tiff.TagYCbCrSubSampling, sub[:])
	if len(l.ICCProfile) > 0 {
		b.AddUndefined(tiff.TagICCProfile, l.ICCProfile)
	}
	if xmp != nil {
		b.AddBytes(uint16(700), append(append([]byte(nil), xmp...), 0))
	}
	return b.Encode(off)
}

// buildProbabilityIFD builds the "Probability_Image" tissue-map IFD: w×h 8-bit
// BlackIsZero grayscale in LZW strips of probabilityRowsPerStrip rows, the
// layout of Ventana-1.bif's IFD 1.
func buildProbabilityIFD(off uint64, w, h int, offsets, counts []uint64) (ifd, ext []byte, err error) {
	b := tiff.NewEntryBuilder(true)
	b.AddLong(tiff.TagImageWidth, []uint32{uint32(w)})
	b.AddLong(tiff.TagImageLength, []uint32{uint32(h)})
	b.AddShort(tiff.TagBitsPerSample, []uint16{8})
	b.AddShort(tiff.TagCompression, []uint16{lzw.TIFFCompressionLZW})
	b.AddShort(tiff.TagPhotometricInterpretation, []uint16{1}) // BlackIsZero
	b.AddASCII(tiff.TagImageDescription, "Probability_Image")
	if err := b.AddTileOffsets(tiff.TagStripOffsets, offsets); err != nil {
		return nil, nil, err
	}
	b.AddShort(tiff.TagSamplesPerPixel, []uint16{1})
	b.AddLong(tiff.TagRowsPerStrip, []uint32{probabilityRowsPerStrip})
	if err := b.AddTileOffsets(tiff.TagStripByteCounts, counts); err != nil {
		return nil, nil, err
	}
	b.AddShort(tiff.TagPlanarConfiguration, []uint16{1})
	return b.Encode(off)
}
