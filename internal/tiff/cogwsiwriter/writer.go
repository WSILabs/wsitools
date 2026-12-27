package cogwsiwriter

import (
	"encoding/binary"
	"fmt"
	"os"
	"time"

	"github.com/wsilabs/wsireader/tileorder"
	"github.com/wsilabs/wsitools/internal/osutil"
	"github.com/wsilabs/wsitools/internal/tiff"
)

// Options configures a new Writer.
type Options struct {
	BigTIFF      BigTIFFMode
	ToolsVersion string
	Metadata     Metadata
	// DefaultOrder is the per-level tile emission order applied during
	// finalize. nil → tileorder.RowMajor (standard COG layout).
	// Any strategy registered in tileorder is accepted.
	DefaultOrder tileorder.OrderStrategy
	// EmptyTileNoData, when set and some level holds an empty tile
	// (WriteEmptyTile), is written as GDAL_NODATA (tag 42113) on every
	// pyramid IFD, so GDAL shows empty tiles in that value instead of 0
	// (black). It also makes pixels of that value no data in GDAL.
	EmptyTileNoData string
}

// Metadata is the cross-format scanner / acquisition info passed through to L0.
type Metadata struct {
	MPPX, MPPY          float64
	Magnification       float64
	Make, Model         string
	Software            string
	AcquisitionDateTime time.Time
	SourceFormat        string
	SourceImageDesc     string // optional provenance for ImageDescription
	ICCProfile          []byte // embedded color profile; emitted on L0 as tag 34675
}

// LevelSpec describes one pyramid level. Compression and PhotometricInterpretation
// MUST equal the source's; tile geometry MUST equal the source's. JPEGTables
// MUST be supplied when the source IFD used abbreviated-JPEG mode.
type LevelSpec struct {
	ImageWidth, ImageHeight uint32
	TileWidth, TileHeight   uint32
	Compression             uint16
	Photometric             uint16
	BitsPerSample           []uint16
	SamplesPerPixel         uint16
	JPEGTables              []byte
	IsL0                    bool
	// Predictor is TIFF tag 317, emitted only when > 1 (2 = horizontal
	// differencing in the tile bytes).
	Predictor uint16
	// ExtraTags are written on the level's IFD as given, after the tags
	// above: a reversible JPEG XL archive's private tags 65088–65090.
	ExtraTags []tiff.RawTag
}

// LevelHandle is the per-level tile sink.
type LevelHandle struct {
	w     *Writer
	idx   int
	spec  LevelSpec
	gridX uint32
	gridY uint32
	spool *spool
	// slot maps each tile's raster index (y*gridX + x) to its spool entry, or
	// noSlot before the tile is written. Tiles may arrive in any order. A
	// shared tile's slots name one entry; an empty tile's is emptySlot
	// (sparse.go).
	slot []uint32
	// hasShared: some entry is a shared tile (sparse.go).
	hasShared bool
}

// noSlot marks a tile not yet written.
const noSlot = ^uint32(0)

// AssociatedSpec describes one associated image.
type AssociatedSpec struct {
	Type            string // canonical WSIImageType value
	Width, Height   uint32
	Compression     uint16
	Photometric     uint16
	BitsPerSample   []uint16
	SamplesPerPixel uint16
	// Strips are the per-strip compressed payloads, in document order, written
	// verbatim. Faithful associated copy (WSILabs/wsitools#1) requires the
	// original multi-strip layout to be preserved alongside Predictor/JPEGTables.
	Strips [][]byte
	// Bytes is the deprecated single-payload form. When Strips is empty and
	// Bytes is non-nil, AddAssociated normalizes it into a single strip.
	Bytes []byte // Deprecated: use Strips.
	// Predictor is TIFF tag 317 (1 none / 2 horizontal differencing). Emitted
	// only when > 1 (required to faithfully reproduce LZW+Predictor labels).
	Predictor uint16
	// JPEGTables is TIFF tag 347 (abbreviated-JPEG DQT/DHT). Emitted when non-nil.
	JPEGTables []byte
	// RowsPerStrip is TIFF tag 278. 0 ⇒ Height (single strip semantics).
	RowsPerStrip uint32
	Tiled        bool // (informational; associated IFDs always use strips in v0.1)
}

// Writer is the public handle for a COG-WSI file under construction.
type Writer struct {
	path     string // the finished file, renamed into place by Close
	tmpPath  string // where it is built (osutil.TempPath beside path)
	spoolDir string
	out      *os.File
	opts     Options
	levels   []*LevelHandle
	assoc    []assocSpooled
	closed   bool
	order    tileorder.OrderStrategy
}

type assocSpooled struct {
	spec AssociatedSpec
	off  uint64 // offset within the shared associated spool (post-Close)
}

// Create starts a new COG-WSI writer at path. The output file is created
// empty; the head block is written by Close. A sibling spool directory
// path+".spool" is created for scratch storage.
func Create(path string, opts Options) (*Writer, error) {
	ord := opts.DefaultOrder
	if ord == nil {
		ord = tileorder.RowMajor
	}
	if _, err := tileorder.ByName(ord.Name()); err != nil {
		return nil, fmt.Errorf("cogwsiwriter: tile order %q not supported (allowed: %v)", ord.Name(), tileorder.Known())
	}
	// Build in a temp file beside path and rename it into place on Close, so
	// an existing output survives a failed or interrupted run (wsitools#107).
	tmpPath := osutil.TempPath(path, ".tmp")
	spoolDir := osutil.TempPath(path, ".spool")
	if err := os.MkdirAll(spoolDir, 0o755); err != nil {
		return nil, fmt.Errorf("create spool dir: %w", err)
	}
	f, err := os.Create(tmpPath)
	if err != nil {
		os.RemoveAll(spoolDir)
		return nil, fmt.Errorf("create output: %w", err)
	}
	return &Writer{
		path:     path,
		tmpPath:  tmpPath,
		spoolDir: spoolDir,
		out:      f,
		opts:     opts,
		order:    ord,
	}, nil
}

// AddLevel registers a new pyramid level and returns its tile sink. Levels
// MUST be added in source order, full-resolution first.
func (w *Writer) AddLevel(spec LevelSpec) (*LevelHandle, error) {
	if w.closed {
		return nil, fmt.Errorf("writer closed")
	}
	idx := len(w.levels)
	sp, err := openSpool(fmt.Sprintf("%s/L%d", w.spoolDir, idx))
	if err != nil {
		return nil, fmt.Errorf("open spool L%d: %w", idx, err)
	}
	gridX := (spec.ImageWidth + spec.TileWidth - 1) / spec.TileWidth
	gridY := (spec.ImageHeight + spec.TileHeight - 1) / spec.TileHeight
	slot := make([]uint32, gridX*gridY)
	for i := range slot {
		slot[i] = noSlot
	}
	h := &LevelHandle{
		w: w, idx: idx, spec: spec,
		gridX: gridX, gridY: gridY,
		spool: sp,
		slot:  slot,
	}
	w.levels = append(w.levels, h)
	return h, nil
}

// rasterEntries lists the level's spool entries in raster order (y*gridX + x),
// whatever order the tiles arrived in. It fails if a tile was never written.
func (h *LevelHandle) rasterEntries() ([]spoolEntry, error) {
	entries := h.spool.Entries()
	out := make([]spoolEntry, len(h.slot))
	for r, e := range h.slot {
		switch e {
		case noSlot:
			return nil, fmt.Errorf("level %d: tile (%d,%d) was never written", h.idx, uint32(r)%h.gridX, uint32(r)/h.gridX)
		case emptySlot:
			// No data: offset and byte count 0.
		default:
			out[r] = entries[e]
		}
	}
	return out, nil
}

// mustRasterEntries is rasterEntries for a level Close has already checked.
func mustRasterEntries(h *LevelHandle) []spoolEntry {
	e, _ := h.rasterEntries()
	return e
}

// arrivedInOrder reports whether the level's tiles were written in order's
// sequence, so the spool holds them in emission order.
func (h *LevelHandle) arrivedInOrder(order tileorder.OrderStrategy) bool {
	if h.slotEntries() != nil {
		return false // shared or empty slots: not one entry per slot in order
	}
	for i := range h.slot {
		x, y := order.IndexToXY(uint32(i), h.gridX, h.gridY)
		if h.slot[y*h.gridX+x] != uint32(i) {
			return false
		}
	}
	return true
}

// Order is the tile order the file is laid out in (Options.DefaultOrder). A
// caller free to choose its read order should write tiles in this order: the
// finalize then reads the spool back sequentially.
func (w *Writer) Order() tileorder.OrderStrategy { return w.order }

// WriteTile appends one compressed tile to the level spool. Tiles may come in
// any order, each exactly once; Close places them in the file's tile order.
func (h *LevelHandle) WriteTile(tx, ty uint32, compressed []byte) error {
	if tx >= h.gridX || ty >= h.gridY {
		return fmt.Errorf("level %d: tile (%d,%d) outside the %dx%d grid", h.idx, tx, ty, h.gridX, h.gridY)
	}
	r := ty*h.gridX + tx
	if h.slot[r] != noSlot {
		return fmt.Errorf("level %d: tile (%d,%d) written twice", h.idx, tx, ty)
	}
	h.slot[r] = uint32(len(h.spool.Entries()))
	return h.spool.Append(compressed)
}

// AddAssociated stages one associated image (label/macro/thumbnail/overview).
// Bytes are kept in memory; the writer copies them to a single associated
// spool during Close. (Associated images are typically <10 MiB each.)
func (w *Writer) AddAssociated(spec AssociatedSpec) error {
	if w.closed {
		return fmt.Errorf("writer closed")
	}
	if err := validateAssocType(spec.Type); err != nil {
		return err
	}
	// Transitional shim: callers that still set the deprecated single Bytes
	// payload are normalized into a one-strip spec.
	if len(spec.Strips) == 0 && len(spec.Bytes) > 0 {
		spec.Strips = [][]byte{spec.Bytes}
	}
	w.assoc = append(w.assoc, assocSpooled{spec: spec})
	return nil
}

// Abort removes the output file and spool directory. Safe to call any time;
// idempotent. Use as a deferred cleanup in callers that want to discard the
// in-progress write.
func (w *Writer) Abort() error {
	if w.closed {
		return nil // successful Close (or prior Abort) — leave the finished output alone
	}
	if w.out != nil {
		_ = w.out.Close()
		w.out = nil
	}
	for _, lv := range w.levels {
		if lv.spool != nil {
			_ = lv.spool.Remove()
			lv.spool = nil
		}
	}
	_ = os.RemoveAll(w.spoolDir)
	_ = os.Remove(w.tmpPath)
	w.closed = true
	return nil
}

// Close finalizes the file: serializes the ghost area, all IFDs, and
// external tag arrays at the file head with patched-up tile offsets;
// streams spool files into the output in reverse level order (smallest
// level first); appends associated-image data; removes spool files.
//
// On error, removes spool files and the partial output.
func (w *Writer) Close() error {
	if w.closed {
		return fmt.Errorf("writer already closed")
	}
	defer func() { w.closed = true }()

	// Build layoutInput.
	// GDAL_NODATA goes on every pyramid IFD, only if some level holds an
	// empty tile.
	levelOpts := w.opts
	levelOpts.EmptyTileNoData = ""
	for _, lv := range w.levels {
		if lv.hasEmpty() {
			levelOpts.EmptyTileNoData = w.opts.EmptyTileNoData
			break
		}
	}

	in := layoutInput{BigTIFFMode: w.opts.BigTIFF}
	for i, lv := range w.levels {
		// Tile sizes in raster order, whatever order the tiles arrived in.
		entries, err := lv.rasterEntries()
		if err != nil {
			w.abortInternal()
			return err
		}
		bytesLen := make([]uint32, len(entries))
		for r, e := range entries {
			bytesLen[r] = e.Length
		}
		l0MetaExternal := uint64(0)
		if i == 0 {
			l0MetaExternal = l0MetadataExternalBytes(w.opts)
		}
		in.Levels = append(in.Levels, levelLayoutInput{
			TileBytes:      bytesLen,
			Entry:          lv.slotEntries(),
			TileCount:      uint32(len(bytesLen)),
			GridX:          lv.gridX,
			TileGeometry:   tileGeom{TileW: lv.spec.TileWidth, TileH: lv.spec.TileHeight, ImgW: lv.spec.ImageWidth, ImgH: lv.spec.ImageHeight},
			Compression:    lv.spec.Compression,
			Predictor:      lv.spec.Predictor,
			JPEGTables:     lv.spec.JPEGTables,
			ExtraTags:      lv.spec.ExtraTags,
			IsL0:           i == 0,
			L0MetaExternal: l0MetaExternal,
			NoData:         levelOpts.EmptyTileNoData,
		})
	}
	for _, a := range w.assoc {
		stripBytes := make([]uint32, len(a.spec.Strips))
		for j, s := range a.spec.Strips {
			stripBytes[j] = uint32(len(s))
		}
		in.Associated = append(in.Associated, associatedLayoutInput{
			StripBytes:  stripBytes,
			JPEGTables:  uint32(len(a.spec.JPEGTables)),
			Predictor:   a.spec.Predictor,
			Width:       a.spec.Width,
			Height:      a.spec.Height,
			Compression: a.spec.Compression,
			Type:        a.spec.Type,
		})
	}

	plan, err := planLayout(w.order, in)
	if err != nil {
		w.abortInternal()
		return err
	}

	totalLevels := len(w.levels)

	// planLayout places tiles in emission order and returns raster-indexed
	// TileOffsets (offsets[rasterIdx] = where tile (x,y) is stored), so they drop
	// straight into the IFD — no post-hoc remap. (#41)

	// Build IFD bytes for each level and associated image.
	type ifdBlob struct {
		offset uint64
		ifd    []byte
		ext    []byte
	}
	var blobs []ifdBlob

	for i, lv := range w.levels {
		b := tiff.NewEntryBuilder(plan.BigTIFF)
		if err := populateLevelIFD(b, lv.spec, plan.Levels[i].TileOffsets, mustRasterEntries(lv), levelOpts, i, totalLevels); err != nil {
			w.abortInternal()
			return fmt.Errorf("populate IFD L%d: %w", i, err)
		}
		ifd, ext, err := b.Encode(plan.Levels[i].IFDOffset)
		if err != nil {
			w.abortInternal()
			return fmt.Errorf("encode IFD L%d: %w", i, err)
		}
		if got := uint64(len(ifd) + len(ext)); got > plan.Levels[i].Reserved {
			w.abortInternal()
			return fmt.Errorf("cogwsi: level %d IFD+external %d bytes exceeds reserved %d (layout sizing bug)", i, got, plan.Levels[i].Reserved)
		}
		blobs = append(blobs, ifdBlob{offset: plan.Levels[i].IFDOffset, ifd: ifd, ext: ext})
	}
	for i, a := range w.assoc {
		b := tiff.NewEntryBuilder(plan.BigTIFF)
		if err := populateAssocIFD(b, plan.BigTIFF, a.spec, plan.Associated[i].DataOffset); err != nil {
			w.abortInternal()
			return fmt.Errorf("populate assoc IFD %d: %w", i, err)
		}
		ifd, ext, err := b.Encode(plan.Associated[i].IFDOffset)
		if err != nil {
			w.abortInternal()
			return fmt.Errorf("encode IFD assoc%d: %w", i, err)
		}
		if got := uint64(len(ifd) + len(ext)); got > plan.Associated[i].Reserved {
			w.abortInternal()
			return fmt.Errorf("cogwsi: assoc %d IFD+external %d bytes exceeds reserved %d (layout sizing bug)", i, got, plan.Associated[i].Reserved)
		}
		blobs = append(blobs, ifdBlob{offset: plan.Associated[i].IFDOffset, ifd: ifd, ext: ext})
	}

	// Patch next_ifd_offset chain.
	for i := 0; i < len(blobs)-1; i++ {
		patchNextIFD(blobs[i].ifd, blobs[i+1].offset, plan.BigTIFF)
	}

	// Write head block.
	if err := writeHeader(w.out, plan); err != nil {
		w.abortInternal()
		return err
	}
	ghostBytes, _ := ghostFor(w.order).Marshal()
	if _, err := w.out.WriteAt(ghostBytes, int64(plan.GhostOffset)); err != nil {
		w.abortInternal()
		return fmt.Errorf("write ghost: %w", err)
	}
	for _, b := range blobs {
		if _, err := w.out.WriteAt(b.ifd, int64(b.offset)); err != nil {
			w.abortInternal()
			return fmt.Errorf("write IFD: %w", err)
		}
		if len(b.ext) > 0 {
			if _, err := w.out.WriteAt(b.ext, int64(b.offset)+int64(len(b.ifd))); err != nil {
				w.abortInternal()
				return fmt.Errorf("write IFD external: %w", err)
			}
		}
	}

	// Tile and associated data go out through a SeqWriter. planLayout places them
	// after the head block in exactly the order written below (levels smallest
	// first, tiles in emission order, then associated images), each at the next
	// tileAlign boundary, so the writes run forward with only alignment gaps and
	// coalesce into buffered sequential I/O. One WriteAt syscall per tile cost
	// ~9 s of a ~10 s CMU-2 tile-copy on Windows (wsitools#37). Byte-identical:
	// the alignment gaps are written as the zeros WriteAt left as holes.
	sw := tiff.NewSeqWriter(w.out, 1<<20, tileAlign)

	// Stream level spools in reverse order (smallest first), in strategy order.
	// When the tiles arrived in the emission order, spool entries are read in
	// append order, through a buffered sequential reader instead of a per-tile
	// ReadAt syscall (wsitools#37). Otherwise they are read by random access.
	for i := len(w.levels) - 1; i >= 0; i-- {
		lv := w.levels[i]
		tilesX := lv.gridX
		tilesY := lv.gridY
		total := tilesX * tilesY
		seqRead := lv.arrivedInOrder(w.order)
		// With shared or empty slots, each spool entry is written once, at
		// its first slot (as planLayout placed it), and empty slots not at all.
		entryOf := lv.slotEntries()
		written := map[uint32]bool{}
		if seqRead {
			if err := lv.spool.BeginSeqRead(); err != nil {
				w.abortInternal()
				return fmt.Errorf("L%d spool read-back: %w", i, err)
			}
		}
		for emitIdx := uint32(0); emitIdx < total; emitIdx++ {
			x, y := w.order.IndexToXY(emitIdx, tilesX, tilesY)
			rasterIdx := y*tilesX + x
			// planLayout placed tile (x,y) at plan.TileOffsets[rasterIdx] (a slot
			// sized for THIS tile, positioned in emission order). Write it there;
			// the IFD records the same offset at raster slot rasterIdx. (#41)
			off := int64(plan.Levels[i].TileOffsets[rasterIdx])
			if entryOf != nil {
				e := entryOf[rasterIdx]
				if e == emptySlot || written[e] {
					continue
				}
				written[e] = true
			}
			var (
				buf []byte
				err error
			)
			if seqRead {
				buf, err = lv.spool.NextEntry() // sequential: append index == emitIdx
			} else {
				buf, err = lv.spool.ReadEntryAt(int(lv.slot[rasterIdx]))
			}
			if err != nil {
				w.abortInternal()
				return fmt.Errorf("read L%d tile (%d,%d): %w", i, x, y, err)
			}
			if _, err := sw.WriteAt(buf, off); err != nil {
				w.abortInternal()
				return fmt.Errorf("write L%d tile (%d,%d): %w", i, x, y, err)
			}
		}
	}

	// Write associated images. Strips are concatenated contiguously starting at
	// the planned DataOffset, in document order.
	for i, a := range w.assoc {
		cur := int64(plan.Associated[i].DataOffset)
		for _, strip := range a.spec.Strips {
			if _, err := sw.WriteAt(strip, cur); err != nil {
				w.abortInternal()
				return fmt.Errorf("write assoc %d: %w", i, err)
			}
			cur += int64(len(strip))
		}
	}
	if err := sw.Flush(); err != nil {
		w.abortInternal()
		return fmt.Errorf("write tile data: %w", err)
	}

	// Sync, close, cleanup.
	if err := w.out.Sync(); err != nil {
		w.abortInternal()
		return fmt.Errorf("fsync: %w", err)
	}
	if err := w.out.Close(); err != nil {
		w.abortInternal()
		return fmt.Errorf("close output: %w", err)
	}
	w.out = nil
	for _, lv := range w.levels {
		_ = lv.spool.Remove()
		lv.spool = nil
	}
	_ = os.Remove(w.spoolDir)
	if err := osutil.Rename(w.tmpPath, w.path); err != nil {
		w.abortInternal()
		return fmt.Errorf("rename into place: %w", err)
	}
	return nil
}

// abortInternal is like Abort but does not set closed (the deferred set
// in Close handles that). Removes output + spool, best-effort.
func (w *Writer) abortInternal() {
	if w.out != nil {
		_ = w.out.Close()
		w.out = nil
	}
	for _, lv := range w.levels {
		if lv.spool != nil {
			_ = lv.spool.Remove()
			lv.spool = nil
		}
	}
	_ = os.RemoveAll(w.spoolDir)
	_ = os.Remove(w.tmpPath)
}

func writeHeader(f *os.File, plan layoutPlan) error {
	hdr := make([]byte, plan.HeaderSize)
	hdr[0], hdr[1] = 'I', 'I'
	if plan.BigTIFF {
		binary.LittleEndian.PutUint16(hdr[2:4], 0x002B)
		binary.LittleEndian.PutUint16(hdr[4:6], 8) // offset size
		binary.LittleEndian.PutUint16(hdr[6:8], 0) // constant zero
		binary.LittleEndian.PutUint64(hdr[8:16], plan.FirstIFDOffset)
	} else {
		binary.LittleEndian.PutUint16(hdr[2:4], 0x002A)
		binary.LittleEndian.PutUint32(hdr[4:8], uint32(plan.FirstIFDOffset))
	}
	_, err := f.WriteAt(hdr, 0)
	return err
}

func patchNextIFD(ifd []byte, next uint64, big bool) {
	if big {
		binary.LittleEndian.PutUint64(ifd[len(ifd)-8:], next)
	} else {
		binary.LittleEndian.PutUint32(ifd[len(ifd)-4:], uint32(next))
	}
}

// populateLevelIFD fills an ifdBuilder with the tags for a pyramid level.
// levelIdx is the 0-based index of this level; totalLevels is the total
// pyramid depth. These are used for WSILevelIndex and WSILevelCount tags.
func populateLevelIFD(b *tiff.EntryBuilder, spec LevelSpec, tileOffsets []uint64, entries []spoolEntry, opts Options, levelIdx, totalLevels int) error {
	subfile := uint32(1) // reduced-resolution
	if levelIdx == 0 {
		subfile = 0
	}
	b.AddLong(254 /*NewSubfileType*/, []uint32{subfile})
	b.AddLong(256 /*ImageWidth*/, []uint32{spec.ImageWidth})
	b.AddLong(257 /*ImageLength*/, []uint32{spec.ImageHeight})
	b.AddShort(258 /*BitsPerSample*/, spec.BitsPerSample)
	b.AddShort(259 /*Compression*/, []uint16{spec.Compression})
	b.AddShort(262 /*PhotometricInterpretation*/, []uint16{spec.Photometric})
	b.AddShort(277 /*SamplesPerPixel*/, []uint16{spec.SamplesPerPixel})
	b.AddShort(284 /*PlanarConfiguration*/, []uint16{1})
	b.AddLong(322 /*TileWidth*/, []uint32{spec.TileWidth})
	b.AddLong(323 /*TileLength*/, []uint32{spec.TileHeight})
	if err := b.AddTileOffsets(324 /*TileOffsets*/, tileOffsets); err != nil {
		return err
	}
	byteCounts := make([]uint32, len(entries))
	for i, e := range entries {
		byteCounts[i] = e.Length
	}
	b.AddLong(325 /*TileByteCounts*/, byteCounts)
	if spec.Predictor > 1 {
		b.AddShort(tiff.TagPredictor, []uint16{spec.Predictor})
	}
	if spec.JPEGTables != nil {
		b.AddBytes(347 /*JPEGTables*/, spec.JPEGTables)
	}
	if opts.EmptyTileNoData != "" {
		b.AddASCII(tiff.TagGDALNoData, opts.EmptyTileNoData)
	}
	b.AddASCII(tiff.TagWSIImageType, tiff.WSIImageTypePyramid)
	b.AddLong(tiff.TagWSILevelIndex, []uint32{uint32(levelIdx)})
	b.AddLong(tiff.TagWSILevelCount, []uint32{uint32(totalLevels)})
	for _, t := range spec.ExtraTags {
		if err := b.AddRaw(t); err != nil {
			return fmt.Errorf("cogwsi: extra tag %d: %w", t.Tag, err)
		}
	}
	if levelIdx == 0 {
		if opts.Metadata.SourceImageDesc != "" {
			b.AddASCII(270 /*ImageDescription*/, opts.Metadata.SourceImageDesc)
		}
		if opts.Metadata.Make != "" {
			b.AddASCII(271 /*Make*/, opts.Metadata.Make)
		}
		if opts.Metadata.Model != "" {
			b.AddASCII(272 /*Model*/, opts.Metadata.Model)
		}
		if opts.Metadata.Software != "" {
			b.AddASCII(305 /*Software*/, opts.Metadata.Software)
		}
		if !opts.Metadata.AcquisitionDateTime.IsZero() {
			b.AddASCII(306 /*DateTime*/, opts.Metadata.AcquisitionDateTime.Format("2006:01:02 15:04:05"))
		}
		if opts.Metadata.SourceFormat != "" {
			b.AddASCII(tiff.TagWSISourceFormat, opts.Metadata.SourceFormat)
		}
		if opts.ToolsVersion != "" {
			b.AddASCII(tiff.TagWSIToolsVersion, opts.ToolsVersion)
		}
		if opts.Metadata.MPPX > 0 {
			b.AddDouble(tiff.TagWSIMPPX, []float64{opts.Metadata.MPPX})
			n, d := tiff.MPPToResolution(opts.Metadata.MPPX)
			b.AddRational(tiff.TagXResolution, []uint32{n}, []uint32{d})
		}
		if opts.Metadata.MPPY > 0 {
			b.AddDouble(tiff.TagWSIMPPY, []float64{opts.Metadata.MPPY})
			n, d := tiff.MPPToResolution(opts.Metadata.MPPY)
			b.AddRational(tiff.TagYResolution, []uint32{n}, []uint32{d})
		}
		if opts.Metadata.MPPX > 0 || opts.Metadata.MPPY > 0 {
			b.AddShort(tiff.TagResolutionUnit, []uint16{tiff.ResolutionUnitCentimeter})
		}
		if opts.Metadata.Magnification > 0 {
			b.AddDouble(tiff.TagWSIMagnification, []float64{opts.Metadata.Magnification})
		}
		if len(opts.Metadata.ICCProfile) > 0 {
			b.AddUndefined(tiff.TagICCProfile, opts.Metadata.ICCProfile)
		}
	}
	return nil
}

// l0MetadataExternalBytes is a safe upper bound on the external bytes the
// L0 metadata tags consume. It sums each value's full byte length as if
// external (inline values only make this an over-estimate, never under),
// so the layout never under-reserves. Mirror populateLevelIFD's L0 block:
// when you add/remove an L0 metadata tag, update this too. The Close-time
// bounds-check is the backstop if they ever drift.
func l0MetadataExternalBytes(opts Options) uint64 {
	asciiLen := func(s string) uint64 {
		if s == "" {
			return 0
		}
		return uint64(len(s)) + 1 // NUL terminator
	}
	var n uint64
	n += asciiLen(opts.Metadata.SourceImageDesc)
	n += asciiLen(opts.Metadata.Make)
	n += asciiLen(opts.Metadata.Model)
	n += asciiLen(opts.Metadata.Software)
	if !opts.Metadata.AcquisitionDateTime.IsZero() {
		n += 20 // "YYYY:MM:DD HH:MM:SS\0"
	}
	n += asciiLen(opts.Metadata.SourceFormat)
	n += asciiLen(opts.ToolsVersion)
	n += 3 * 8 // WSIMPPX, WSIMPPY, WSIMagnification (DOUBLE, 8 bytes each)
	n += 2 * 8 // XResolution, YResolution (RATIONAL, 8 bytes each)
	n += uint64(len(opts.Metadata.ICCProfile))
	return n
}

// populateAssocIFD fills a tiff.EntryBuilder for an associated image. Associated
// images use strip-based encoding, preserving the source's multi-strip layout
// (StripOffsets/StripByteCounts arrays) plus Predictor (317) and JPEGTables
// (347) when present, so LZW+Predictor labels round-trip faithfully (#1).
// In classic-TIFF mode it returns an error if any strip offset or the total
// data length would overflow a uint32; in BigTIFF mode it uses LONG8 offsets.
func populateAssocIFD(b *tiff.EntryBuilder, bigtiff bool, spec AssociatedSpec, dataOffset uint64) error {
	// Compute per-strip absolute offsets and byte counts from the running data
	// cursor, then validate classic-TIFF range against the final cursor.
	offs := make([]uint64, len(spec.Strips))
	cnts := make([]uint64, len(spec.Strips))
	cur := dataOffset
	for i, s := range spec.Strips {
		offs[i] = cur
		cnts[i] = uint64(len(s))
		cur += uint64(len(s))
	}
	if !bigtiff && cur > 0xFFFFFFFF {
		return fmt.Errorf("cogwsi: associated image data offset/length %d overflows classic TIFF", cur)
	}
	b.AddLong(254 /*NewSubfileType*/, []uint32{1})
	b.AddLong(256, []uint32{spec.Width})
	b.AddLong(257, []uint32{spec.Height})
	if len(spec.BitsPerSample) == 0 {
		spec.BitsPerSample = []uint16{8, 8, 8}
	}
	b.AddShort(258, spec.BitsPerSample)
	b.AddShort(259, []uint16{spec.Compression})
	b.AddShort(262, []uint16{spec.Photometric})
	if spec.SamplesPerPixel == 0 {
		spec.SamplesPerPixel = 3
	}
	b.AddShort(277, []uint16{spec.SamplesPerPixel})
	b.AddShort(284, []uint16{1})
	if err := b.AddTileOffsets(273 /*StripOffsets*/, offs); err != nil {
		return err
	}
	if err := b.AddTileOffsets(279 /*StripByteCounts*/, cnts); err != nil {
		return err
	}
	rps := spec.RowsPerStrip
	if rps == 0 {
		rps = spec.Height
	}
	b.AddLong(278 /*RowsPerStrip*/, []uint32{rps})
	if spec.Predictor > 1 {
		b.AddShort(tiff.TagPredictor, []uint16{spec.Predictor})
	}
	if len(spec.JPEGTables) > 0 {
		b.AddUndefined(tiff.TagJPEGTables, spec.JPEGTables)
	}
	b.AddASCII(tiff.TagWSIImageType, spec.Type)
	return nil
}
