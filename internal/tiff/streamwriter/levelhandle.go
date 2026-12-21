package streamwriter

import (
	"fmt"
	"path/filepath"
	"sync"

	"github.com/wsilabs/wsireader/tileorder"
	"github.com/wsilabs/wsitools/internal/tiff"
)

// LevelSpec describes one pyramid level. Compressed tiles are streamed
// in via LevelHandle.WriteTile after AddLevel.
type LevelSpec struct {
	ImageWidth, ImageHeight uint32
	TileWidth, TileHeight   uint32
	BitsPerSample           []uint16
	SamplesPerPixel         uint16
	Photometric             uint16
	Compression             uint16
	// Predictor is TIFF tag 317, emitted only when > 1: 2 = horizontal
	// differencing (the tile bytes are differenced rows, e.g. an LZW+Predictor
	// source copied verbatim, or an encoder that applies it).
	Predictor      uint16
	JPEGTables     []byte
	NewSubfileType uint32
	WSIImageType   string
	ExtraTags      []tiff.RawTag

	// Order is the per-level tile emission strategy. If nil, the
	// writer's DefaultOrder (from Options) is used; if that's also
	// nil, RowMajor is used.
	Order tileorder.OrderStrategy

	// Series is the top-level image a pyramid level belongs to, from 0,
	// for a file of several pyramids (an OME-TIFF Z-stack: one per focal
	// plane). With SubResolutionPyramid, each series' first level is a
	// top-level IFD holding the rest as its SubIFDs, series in order;
	// WSILevelIndex/WSILevelCount count within the series. Add a series'
	// levels after the previous series'. 0 for a single pyramid.
	Series int
}

// LevelHandle accepts tile bytes for one pyramid level.
type LevelHandle struct {
	w     *Writer
	entry *imageEntry
	buf   *reorderBuffer
	order tileorder.OrderStrategy

	// Shared tiles (sparse.go), indexed by id-1.
	sharedMu sync.Mutex
	shared   []*SharedTile
}

// AddLevel registers a tiled IFD with the writer. Tile bytes are written
// by subsequent LevelHandle.WriteTile calls; the IFD itself is emitted
// during Close.
func (w *Writer) AddLevel(s LevelSpec) (*LevelHandle, error) {
	if w.closed {
		return nil, fmt.Errorf("streamwriter: writer is closed")
	}
	if s.TileWidth == 0 || s.TileHeight == 0 {
		return nil, fmt.Errorf("streamwriter: tile dimensions must be non-zero")
	}
	if s.WSIImageType != "" {
		if err := tiff.ValidateWSIImageType(s.WSIImageType); err != nil {
			return nil, err
		}
	}
	if s.SamplesPerPixel == 0 {
		s.SamplesPerPixel = 3
	}

	// Resolve effective tile-emission order.
	order := s.Order
	if order == nil {
		order = w.defaultOrder
	}
	if order == nil {
		order = tileorder.RowMajor
	}
	if !w.AcceptsOrder(order) {
		allowed := w.AcceptedOrderNames()
		if allowed == nil {
			allowed = []string{"<permissive>"}
		}
		return nil, fmt.Errorf("streamwriter: tile order %q not supported by format %q (allowed: %v)",
			order.Name(), w.formatName, allowed)
	}
	capacity := w.defaultReorderCapacity
	if capacity == 0 {
		// Tiles held in memory before the reorder buffer spills to disk.
		// It should exceed pipeline.Run's in-flight depth (~5W tiles) so a
		// row-major level, whose out-of-order window is that depth, never
		// spills; hilbert/morton levels spill the tiles that arrive far
		// ahead of their turn. Memory ≈ capacity × avg tile size ≈ 60MB
		// for typical JPEG WSI tiles.
		capacity = 1024
	}

	tilesX := (s.ImageWidth + s.TileWidth - 1) / s.TileWidth
	tilesY := (s.ImageHeight + s.TileHeight - 1) / s.TileHeight
	buf := newReorderBuffer(order, tilesX, tilesY, capacity,
		filepath.Dir(w.tmpPath), filepath.Base(w.path)+".*.reorder")

	entry := &imageEntry{
		levelSpec:   &s,
		tileOffsets: make([]uint64, tilesX*tilesY),
		tileCounts:  make([]uint64, tilesX*tilesY),
		tilesX:      tilesX,
		tilesY:      tilesY,
	}
	w.imgs = append(w.imgs, entry)
	w.appendMu.Lock()
	err := w.registerTiledLocked(entry)
	w.appendMu.Unlock()
	if err != nil {
		return nil, err
	}
	h := &LevelHandle{w: w, entry: entry, buf: buf, order: order}
	if w.handles == nil {
		w.handles = make(map[*imageEntry]*LevelHandle)
	}
	w.handles[entry] = h
	return h, nil
}

// WriteTile submits a compressed tile for the given grid position.
// The actual file append happens in writeTileAtIndex, called from the
// Sink's ordered-drain goroutine (or from the synchronous drain in
// buildLevelEntries for direct-use callers and tests).
// Multiple worker goroutines may call WriteTile concurrently.
func (h *LevelHandle) WriteTile(x, y uint32, compressed []byte) error {
	if x >= h.entry.tilesX || y >= h.entry.tilesY {
		return fmt.Errorf("streamwriter: tile (%d,%d) out of grid (%d,%d)",
			x, y, h.entry.tilesX, h.entry.tilesY)
	}
	return h.buf.Submit(x, y, compressed)
}

// writeTileAtIndex appends compressed to the file (so tiles land in
// strategy order) and records its offset at the tile's grid position:
// idx is the strategy-emission index from NextReady, mapped back to the
// raster index TileOffsets uses. Called only from the Sink-side
// ordered-drain loop or the synchronous drain fallback; never from worker
// goroutines.
func (h *LevelHandle) writeTileAtIndex(idx uint32, compressed []byte) error {
	if idx >= h.entry.totalTiles() {
		return fmt.Errorf("streamwriter: tile index %d out of range (%d tiles)", idx, h.entry.totalTiles())
	}
	x, y := h.order.IndexToXY(idx, h.entry.tilesX, h.entry.tilesY)
	if err := h.w.appendTile(h, y*h.entry.tilesX+x, h.buf.kindAt(idx), compressed); err != nil {
		return fmt.Errorf("streamwriter: write tile at index %d: %w", idx, err)
	}
	return nil
}

// CloseInput signals to the buffer that no more WriteTile calls will
// arrive for this level. The Sink-side drain continues until all
// pending tiles are emitted.
func (h *LevelHandle) CloseInput() {
	h.buf.CloseInput()
}

// Abort propagates a sticky error to the buffer. Pending WriteTile
// and Sink-side NextReady calls return this error.
func (h *LevelHandle) Abort(err error) {
	h.buf.Abort(err)
}

// Order is the tile order the level is written in. A caller that can read
// its tiles in any order (a verbatim tile-copy) should submit them in this
// order: the reorder buffer then never holds or spills a tile.
func (h *LevelHandle) Order() tileorder.OrderStrategy { return h.order }

// NextReady returns the next-in-strategy-order tile from the buffer.
// Used by the Sink's ordered-drain loop. Returns ok=false when the
// level is drained.
func (h *LevelHandle) NextReady() (idx uint32, compressed []byte, ok bool, err error) {
	return h.buf.NextReady()
}

// WriteTileAtIndex is the public Sink-side write entry. After
// NextReady returns a tile, the Sink calls this to append the bytes
// to the file and record the offset.
func (h *LevelHandle) WriteTileAtIndex(idx uint32, compressed []byte) error {
	return h.writeTileAtIndex(idx, compressed)
}

// buildLevelEntries builds the IFD tag list for a tiled pyramid level.
func (w *Writer) buildLevelEntries(entry *imageEntry, isL0 bool) (*tiff.EntryBuilder, error) {
	// If any LevelHandle for this entry has a pending reorder buffer, drain it
	// synchronously now. This keeps direct-use callers (including all existing
	// tests) working without requiring a separate Sink drain goroutine.
	// Production pipelines that set up a Sink drain loop call CloseInput before
	// reaching this point; the drain here is idempotent in that case.
	if h, ok := w.handles[entry]; ok && h.buf != nil {
		h.CloseInput()
		for {
			idx, b, more, err := h.NextReady()
			if err != nil {
				return nil, err
			}
			if !more {
				break
			}
			if err := h.writeTileAtIndex(idx, b); err != nil {
				return nil, err
			}
		}
	}
	// Every tile of this level is now recorded: put any spooled ones in the
	// file before its offsets are serialized.
	if err := w.finalizeLevel(entry); err != nil {
		return nil, err
	}
	entry.resolveShared()

	s := entry.levelSpec
	b := tiff.NewEntryBuilder(w.bigtiff)

	b.AddLong(tiff.TagImageWidth, []uint32{s.ImageWidth})
	b.AddLong(tiff.TagImageLength, []uint32{s.ImageHeight})

	bps := s.BitsPerSample
	if len(bps) == 0 {
		bps = []uint16{8, 8, 8}
	}
	b.AddShort(tiff.TagBitsPerSample, bps)
	b.AddShort(tiff.TagCompression, []uint16{s.Compression})
	b.AddShort(tiff.TagPhotometricInterpretation, []uint16{s.Photometric})
	b.AddShort(tiff.TagSamplesPerPixel, []uint16{s.SamplesPerPixel})
	if s.Predictor > 1 {
		b.AddShort(tiff.TagPredictor, []uint16{s.Predictor})
	}
	// YCbCrSubSampling(530) on EVERY pyramid level — matching genuine Aperio — so
	// no level's tag mismatches its tile SOF (which makes libtiff/OpenSlide log an
	// auto-correction warning). Only set for JPEG output (SVS also carries it by
	// Aperio convention when a tile is RGB-tagged), so no photometric gate here.
	if len(w.ycbcrSubSampling) == 2 {
		b.AddShort(tiff.TagYCbCrSubSampling, w.ycbcrSubSampling)
	}
	if w.sampleFormat != 0 {
		b.AddShort(tiff.TagSampleFormat, []uint16{w.sampleFormat})
	}
	b.AddLong(tiff.TagTileWidth, []uint32{s.TileWidth})
	b.AddLong(tiff.TagTileLength, []uint32{s.TileHeight})
	if err := b.AddTileOffsets(tiff.TagTileOffsets, entry.tileOffsets); err != nil {
		return nil, err
	}
	if err := b.AddTileOffsets(tiff.TagTileByteCounts, entry.tileCounts); err != nil {
		return nil, err
	}
	b.AddShort(tiff.TagPlanarConfiguration, []uint16{1}) // chunky

	if s.NewSubfileType != 0 {
		b.AddLong(tiff.TagNewSubfileType, []uint32{s.NewSubfileType})
	}

	if s.WSIImageType != "" {
		b.AddASCII(tiff.TagWSIImageType, s.WSIImageType)
		if s.WSIImageType == tiff.WSIImageTypePyramid {
			b.AddLong(tiff.TagWSILevelIndex, []uint32{uint32(entry.pyramidLevelIndex)})
			b.AddLong(tiff.TagWSILevelCount, []uint32{uint32(entry.pyramidLevelCount)})
		}
	}

	if len(s.JPEGTables) > 0 {
		// JPEGTables is opaque bytes; TIFF spec requires type UNDEFINED (7).
		b.AddUndefined(tiff.TagJPEGTables, s.JPEGTables)
	}

	if isL0 {
		w.addL0Metadata(b)
	}

	for _, et := range s.ExtraTags {
		if err := b.AddRaw(et); err != nil {
			return nil, fmt.Errorf("extra tag %d: %w", et.Tag, err)
		}
	}

	return b, nil
}
