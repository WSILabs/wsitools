package ife

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"

	"github.com/wsilabs/wsireader/tileorder"
	"github.com/wsilabs/wsitools/internal/osutil"
)

// Options configures a Writer at Create time.
type Options struct {
	Encoding      uint8   // encJPEG or encAVIF (pyramid-tile codec)
	XExtent       uint32  // native width in pixels (informational; reader derives dims from tiles)
	YExtent       uint32  // native height in pixels
	MPP           float64 // microns per pixel (0 = unknown)
	Magnification float64 // 0 = unknown
	CodecMajor    uint16
	CodecMinor    uint16
	CodecBuild    uint16
	// Order is the tile layout within each level (nil = row-major). It changes
	// only where tile data sits in the file, not TILE_OFFSETS' indexing.
	Order tileorder.OrderStrategy
	// HeldCap is how many early tiles wait in memory before spilling to disk
	// (0 = defaultHeldCap).
	HeldCap int
}

// defaultHeldCap bounds the early tiles held in memory: well above the retile
// engine's out-of-order window, so row-major never spills (≈60MB of typical
// JPEG tiles).
const defaultHeldCap = 1024

type tileRec struct {
	offset uint64
	size   uint32
}

type levelGrid struct {
	xTiles, yTiles uint32
	tiles          map[[2]int]tileRec // [col,row] -> rec; absent = sparse
	levelOrder
}

// Writer emits one IFE v1.0 file. Levels are added native-first; the file stores
// them coarsest-first. Tiles may be written in any order; the file layout is the
// same (see order.go). Not safe for concurrent use; the engine drains tiles serially.
// Callers MUST call either Finalize or Abort to release the file and remove the temp file; dropping a Writer without calling either leaks both.
type Writer struct {
	f       *os.File
	path    string
	tmpPath string
	opts    Options
	pos     int64
	levels  []levelGrid
	// frontier is the first level not yet all in the file (order.go).
	frontier int
	order    tileorder.OrderStrategy
	heldCap  int // early frontier tiles held in memory before spilling
	memHeld  int // early tiles currently held in memory
	icc      []byte
	assoc    []assocImage
	attrs    [][2]string
	closed   bool
}

type assocImage struct {
	title    string
	width    uint32
	height   uint32
	encoding uint8
	blob     []byte
}

const fileHeaderSize = 38

// Create opens path for writing (via a temp file beside it, atomic-renamed on Finalize) and
// reserves the 38-byte FILE_HEADER. Tile blobs are appended after it.
func Create(path string, opts Options) (*Writer, error) {
	tmp := osutil.TempPath(path, ".tmp")
	f, err := os.Create(tmp)
	if err != nil {
		return nil, fmt.Errorf("ife: create %s: %w", tmp, err)
	}
	if _, err := f.Write(make([]byte, fileHeaderSize)); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, fmt.Errorf("ife: reserve header: %w", err)
	}
	w := &Writer{f: f, path: path, tmpPath: tmp, opts: opts, pos: fileHeaderSize,
		order: opts.Order, heldCap: opts.HeldCap}
	if w.order == nil {
		w.order = tileorder.RowMajor
	}
	if w.heldCap <= 0 {
		w.heldCap = defaultHeldCap
	}
	return w, nil
}

// AddLevel registers a pyramid level's tile-grid dimensions. Call native-first.
func (w *Writer) AddLevel(xTiles, yTiles uint32) {
	w.levels = append(w.levels, levelGrid{xTiles: xTiles, yTiles: yTiles, tiles: map[[2]int]tileRec{},
		levelOrder: levelOrder{held: map[int]heldTile{}}})
}

// WriteTile records a compressed tile blob; its place in the file depends only on
// (apiLevel, col, row), not on call order. apiLevel is native-first (0 = native).
// The writer keeps blob (it may hold it until the tile's turn); don't reuse it.
func (w *Writer) WriteTile(apiLevel, col, row int, blob []byte) error {
	if apiLevel < 0 || apiLevel >= len(w.levels) {
		return fmt.Errorf("ife: WriteTile level %d out of range", apiLevel)
	}
	if len(blob) > 0xFFFFFF {
		return fmt.Errorf("ife: tile %d,%d,%d is %d bytes (>16MB 24-bit cap)", apiLevel, col, row, len(blob))
	}
	g := &w.levels[apiLevel]
	if col < 0 || row < 0 || col >= int(g.xTiles) || row >= int(g.yTiles) {
		return fmt.Errorf("ife: tile %d,%d,%d outside the %dx%d grid", apiLevel, col, row, g.xTiles, g.yTiles)
	}
	return w.placeTile(apiLevel, col, row, blob)
}

// SkipTile records that tile (col, row) of apiLevel has no data: it stays
// absent from the file (a sparse tile, which readers report empty), and the
// tiles after it in tile order needn't wait for it. Each slot is written or
// skipped once at most; a slot neither written nor skipped is absent too.
func (w *Writer) SkipTile(apiLevel, col, row int) error {
	if apiLevel < 0 || apiLevel >= len(w.levels) {
		return fmt.Errorf("ife: SkipTile level %d out of range", apiLevel)
	}
	g := &w.levels[apiLevel]
	if col < 0 || row < 0 || col >= int(g.xTiles) || row >= int(g.yTiles) {
		return fmt.Errorf("ife: tile %d,%d,%d outside the %dx%d grid", apiLevel, col, row, g.xTiles, g.yTiles)
	}
	return w.skipTile(apiLevel, col, row)
}

// SetICCProfile records the ICC blob to emit (nil/empty => no ICC_PROFILE block).
func (w *Writer) SetICCProfile(icc []byte) { w.icc = icc }

// AddAssociated registers an associated image (label/macro/thumbnail/overview)
// to emit in the IMAGE_ARRAY. title is the lowercase type; encoding is one of
// imgEncPNG/imgEncJPEG/imgEncAVIF; blob is the self-contained encoded image.
func (w *Writer) AddAssociated(title string, width, height uint32, encoding uint8, blob []byte) {
	w.assoc = append(w.assoc, assocImage{title: title, width: width, height: height, encoding: encoding, blob: blob})
}

// SetAttributes records the free-text key/value attributes to emit in the
// ATTRIBUTES block (nil/empty => no ATTRIBUTES block).
func (w *Writer) SetAttributes(kvs [][2]string) { w.attrs = kvs }

// Finalize writes the trailing blocks and backpatches the header, then atomically
// renames tmp -> path. After Finalize (or Abort) the Writer must not be reused.
func (w *Writer) Finalize() (err error) {
	if w.closed {
		return fmt.Errorf("ife: Finalize after close")
	}
	defer func() {
		w.closed = true
		cerr := w.f.Close()
		if err == nil && cerr != nil {
			err = cerr
		}
		w.removeSpools()
		if err != nil {
			os.Remove(w.tmpPath)
			return
		}
		if err = osutil.Rename(w.tmpPath, w.path); err != nil {
			os.Remove(w.tmpPath)
		}
	}()

	if err = w.flushAll(); err != nil {
		return err
	}

	n := len(w.levels)
	fileOrder := make([]int, n) // fileOrder[fileIdx] = apiLevel (coarsest-first)
	for i := range fileOrder {
		fileOrder[i] = n - 1 - i
	}

	put := binary.LittleEndian

	// METADATA sub-blocks first (so METADATA can point at them).
	iccOff := nullOffset
	if len(w.icc) > 0 {
		iccOff = uint64(w.pos)
		if err = w.writeICC(); err != nil {
			return err
		}
	}
	imagesOff := nullOffset
	if len(w.assoc) > 0 {
		if imagesOff, err = w.writeImageArray(); err != nil {
			return err
		}
	}
	attrsOff := nullOffset
	if len(w.attrs) > 0 {
		if attrsOff, err = w.writeAttributes(); err != nil {
			return err
		}
	}
	metadataOff := uint64(w.pos)
	meta := make([]byte, 56)
	put.PutUint64(meta[0:8], metadataOff)
	put.PutUint16(meta[8:10], recoverMetadata)
	put.PutUint16(meta[10:12], w.opts.CodecMajor)
	put.PutUint16(meta[12:14], w.opts.CodecMinor)
	put.PutUint16(meta[14:16], w.opts.CodecBuild)
	put.PutUint64(meta[16:24], attrsOff)
	put.PutUint64(meta[24:32], imagesOff)
	put.PutUint64(meta[32:40], iccOff)
	put.PutUint64(meta[40:48], nullOffset) // annotations
	put.PutUint32(meta[48:52], math.Float32bits(float32(w.opts.MPP)))
	put.PutUint32(meta[52:56], math.Float32bits(float32(w.opts.Magnification)))
	if err = w.appendBlock(meta); err != nil {
		return err
	}

	// LAYER_EXTENTS (coarsest-first).
	layerExtOff := uint64(w.pos)
	le := make([]byte, blockHeaderValidation+12*n)
	put.PutUint64(le[0:8], layerExtOff)
	put.PutUint16(le[8:10], recoverLayerExtents)
	put.PutUint16(le[10:12], 12)
	put.PutUint32(le[12:16], uint32(n))
	for fi, api := range fileOrder {
		base := blockHeaderValidation + 12*fi
		g := w.levels[api]
		put.PutUint32(le[base:base+4], g.xTiles)
		put.PutUint32(le[base+4:base+8], g.yTiles)
		scale := float32(1.0) / float32(uint64(1)<<uint(api)) // native(api 0)=1.0
		put.PutUint32(le[base+8:base+12], math.Float32bits(scale))
	}
	if err = w.appendBlock(le); err != nil {
		return err
	}

	// TILE_OFFSETS (coarsest-first, row-major).
	var totalTiles int
	for _, g := range w.levels {
		totalTiles += int(g.xTiles) * int(g.yTiles)
	}
	tileOffOff := uint64(w.pos)
	to := make([]byte, blockHeaderValidation+8*totalTiles)
	put.PutUint64(to[0:8], tileOffOff)
	put.PutUint16(to[8:10], recoverTileOffsets)
	put.PutUint16(to[10:12], 8)
	put.PutUint32(to[12:16], uint32(totalTiles))
	idx := 0
	for _, api := range fileOrder {
		g := w.levels[api]
		for row := 0; row < int(g.yTiles); row++ {
			for col := 0; col < int(g.xTiles); col++ {
				base := blockHeaderValidation + 8*idx
				rec, ok := g.tiles[[2]int{col, row}]
				if ok {
					putUint40(to[base:base+5], rec.offset)
					putUint24(to[base+5:base+8], rec.size)
				} else {
					putUint40(to[base:base+5], nullTile)
					putUint24(to[base+5:base+8], 0)
				}
				idx++
			}
		}
	}
	if err = w.appendBlock(to); err != nil {
		return err
	}

	// TILE_TABLE.
	ttOff := uint64(w.pos)
	tt := make([]byte, 44)
	put.PutUint64(tt[0:8], ttOff)
	put.PutUint16(tt[8:10], recoverTileTable)
	tt[10] = w.opts.Encoding
	tt[11] = formatR8G8B8
	put.PutUint64(tt[12:20], nullOffset)
	put.PutUint64(tt[20:28], tileOffOff)
	put.PutUint64(tt[28:36], layerExtOff)
	put.PutUint32(tt[36:40], w.opts.XExtent)
	put.PutUint32(tt[40:44], w.opts.YExtent)
	if err = w.appendBlock(tt); err != nil {
		return err
	}

	// FILE_HEADER backpatch.
	fileSize := uint64(w.pos)
	hdr := make([]byte, fileHeaderSize)
	put.PutUint32(hdr[0:4], magicBytes)
	put.PutUint16(hdr[4:6], recoverHeader)
	put.PutUint64(hdr[6:14], fileSize)
	put.PutUint16(hdr[14:16], extMajor)
	put.PutUint16(hdr[16:18], extMinor)
	put.PutUint32(hdr[18:22], 0)
	put.PutUint64(hdr[22:30], ttOff)
	put.PutUint64(hdr[30:38], metadataOff)
	if _, err = w.f.WriteAt(hdr, 0); err != nil {
		return fmt.Errorf("ife: backpatch header: %w", err)
	}
	return nil
}

// appendBlock writes b at the current append position and advances pos.
func (w *Writer) appendBlock(b []byte) error {
	if _, err := w.f.WriteAt(b, w.pos); err != nil {
		return fmt.Errorf("ife: append block: %w", err)
	}
	w.pos += int64(len(b))
	return nil
}

// Abort closes and removes the temp file without producing output.
func (w *Writer) Abort() {
	if w.closed {
		return
	}
	w.closed = true
	w.f.Close()
	os.Remove(w.tmpPath)
	w.removeSpools()
}

// blockHeaderValidation is the 16-byte "validation + recovery + entry_size +
// entry_count" prefix on LAYER_EXTENTS / TILE_OFFSETS.
const blockHeaderValidation = 16

// writeICC appends the ICC_PROFILE block at the current position (caller captured
// w.pos as the block offset before calling).
func (w *Writer) writeICC() error {
	put := binary.LittleEndian
	b := make([]byte, 14+len(w.icc))
	put.PutUint64(b[0:8], uint64(w.pos))
	put.PutUint16(b[8:10], recoverICCProfile)
	put.PutUint32(b[10:14], uint32(len(w.icc)))
	copy(b[14:], w.icc)
	return w.appendBlock(b)
}

// writeImageArray writes each IMAGE_BYTES block then the IMAGE_ARRAY header+entries,
// returning the IMAGE_ARRAY offset.
func (w *Writer) writeImageArray() (uint64, error) {
	put := binary.LittleEndian
	offs := make([]uint64, len(w.assoc))
	for i, a := range w.assoc {
		offs[i] = uint64(w.pos)
		ib := make([]byte, 16+len(a.title)+len(a.blob))
		put.PutUint64(ib[0:8], uint64(w.pos))
		put.PutUint16(ib[8:10], recoverImageBytes)
		put.PutUint16(ib[10:12], uint16(len(a.title)))
		put.PutUint32(ib[12:16], uint32(len(a.blob)))
		copy(ib[16:16+len(a.title)], a.title)
		copy(ib[16+len(a.title):], a.blob)
		if err := w.appendBlock(ib); err != nil {
			return 0, err
		}
	}
	arrOff := uint64(w.pos)
	ab := make([]byte, blockHeaderValidation+20*len(w.assoc))
	put.PutUint64(ab[0:8], arrOff)
	put.PutUint16(ab[8:10], recoverImageArray)
	put.PutUint16(ab[10:12], 20)
	put.PutUint32(ab[12:16], uint32(len(w.assoc)))
	for i, a := range w.assoc {
		base := blockHeaderValidation + 20*i
		put.PutUint64(ab[base:base+8], offs[i])
		put.PutUint32(ab[base+8:base+12], a.width)
		put.PutUint32(ab[base+12:base+16], a.height)
		ab[base+16] = a.encoding
		ab[base+17] = formatR8G8B8
		put.PutUint16(ab[base+18:base+20], 0) // orientation
	}
	if err := w.appendBlock(ab); err != nil {
		return 0, err
	}
	return arrOff, nil
}

// writeAttributes writes ATTRIBUTES_SIZES, ATTRIBUTES_BYTES, then the 29-byte
// ATTRIBUTES header pointing at them; returns the ATTRIBUTES offset.
func (w *Writer) writeAttributes() (uint64, error) {
	put := binary.LittleEndian
	sizesOff := uint64(w.pos)
	sb := make([]byte, blockHeaderValidation+6*len(w.attrs))
	put.PutUint64(sb[0:8], sizesOff)
	put.PutUint16(sb[8:10], recoverAttributesSizes)
	put.PutUint16(sb[10:12], 6)
	put.PutUint32(sb[12:16], uint32(len(w.attrs)))
	var total int
	for i, kv := range w.attrs {
		base := blockHeaderValidation + 6*i
		put.PutUint16(sb[base:base+2], uint16(len(kv[0])))
		put.PutUint32(sb[base+2:base+6], uint32(len(kv[1])))
		total += len(kv[0]) + len(kv[1])
	}
	if err := w.appendBlock(sb); err != nil {
		return 0, err
	}
	bytesOff := uint64(w.pos)
	bb := make([]byte, 14+total)
	put.PutUint64(bb[0:8], bytesOff)
	put.PutUint16(bb[8:10], recoverAttributesBytes)
	// @10 u32 = total concatenated key/value byte count (the body length),
	// matching the ICC_PROFILE block's @10 body-length convention. opentile's
	// reader names this field "entry_n" but treats it as informational and ignores
	// it — the per-pair sizes array (ATTRIBUTES_SIZES) drives the decode, so the
	// round-trip is unaffected either way.
	put.PutUint32(bb[10:14], uint32(total))
	p := 14
	for _, kv := range w.attrs {
		p += copy(bb[p:], kv[0])
		p += copy(bb[p:], kv[1])
	}
	if err := w.appendBlock(bb); err != nil {
		return 0, err
	}
	attrOff := uint64(w.pos)
	hb := make([]byte, 29)
	put.PutUint64(hb[0:8], attrOff)
	put.PutUint16(hb[8:10], recoverAttributes)
	hb[10] = attrFormatFreeText
	put.PutUint16(hb[11:13], 0) // version
	put.PutUint64(hb[13:21], sizesOff)
	put.PutUint64(hb[21:29], bytesOff)
	if err := w.appendBlock(hb); err != nil {
		return 0, err
	}
	return attrOff, nil
}
