package retile

import "context"

// LevelSpec is one output pyramid level. The engine works finest-first; Index
// is engine-relative (0 = finest). Sinks translate Index to container numbering.
type LevelSpec struct {
	Index         int
	Width, Height int // level pixel dims (Height is set for sinks — e.g. TIFF IFDs; the engine derives content height from Rows/TileH and the strip)
	// SinkWidth and SinkHeight, when set, are the size sinks record, at most
	// Width × Height: the engine builds the level at Width × Height (its
	// strips are that wide) and emits Cols × Rows tiles, and a reader of the
	// smaller recorded size drops the extra edge pixels (pyramidize's levels
	// at the size a scanner recorded, rounded down, wsitools#213).
	SinkWidth, SinkHeight int
	Cols, Rows            int // tile grid
	TileW, TileH          int
	Overlap               int // 0 for TIFF-family/cog-wsi; 1 for DZI
	// Intermediate marks a level the descent computes ONLY to feed the box-
	// reduction chain (a non-source octave in a select-octave transcode). Its
	// strips are box-reduced to the child, but it never encodes/emits tiles.
	// Zero-value false = emit (all M1/M2/M3 callers).
	Intermediate bool
}

// edgeTileDims returns the content dimensions of tile (col,row) for a w×h image
// with the given tile size. Interior tiles return (tileSize,tileSize); right/
// bottom edge tiles return the truncated remainder. Overlap is added separately.
// Inlined from internal/dzi.EdgeTileDims to keep the engine dzi-free.
func edgeTileDims(w, h, tileSize, col, row int) (int, int) {
	tw := tileSize
	if (col+1)*tileSize > w {
		tw = w - col*tileSize
	}
	th := tileSize
	if (row+1)*tileSize > h {
		th = h - row*tileSize
	}
	return tw, th
}

// encodeJob hands a tile to the encoder pool: img, already rendered, or
// band, the strips it is cut from, which the encoder worker renders (so the
// cutting runs on every core, not the one goroutine that feeds the levels,
// wsitools#143). level is the engine-relative level index (LevelSpec.Index).
type encodeJob struct {
	level, col, row int
	img             *RGBImage
	band            *tileBand
	// dropped: the tile isn't rendered or encoded, and the sink stores it
	// as dropped (Spec.Dropped).
	dropped bool
}

// image is the job's tile, rendering it from band when it has none yet.
func (j encodeJob) image() *RGBImage {
	if j.img != nil {
		return j.img
	}
	return j.band.assemble(j.col, j.row)
}

// tileBand is what one row of a level's tiles is cut from: the level's spec
// and its strips above, at and below the row. Strips are never written once
// fed, so encoder workers can read them while the levels move on.
type tileBand struct {
	spec            LevelSpec
	prev, cur, next *RGBImage
}

// levelBuilder builds tiles for one pyramid level. The chain is linked via
// child; each level downsamples its strips into the next coarser level. The
// finest builder receives strips from the ScaledStrips iterator; the coarsest
// has child=nil.
type levelBuilder struct {
	spec LevelSpec

	// Rolling 3-strip overlap buffer.
	prev, cur, next *RGBImage

	// Accumulator for the strip currently being filled from downsampled parent
	// rows. nil for the finest builder (the iterator feeds full strips).
	accum     *RGBImage
	accumRows int

	rowIndex int // next tile row to emit

	child *levelBuilder
	jobs  chan<- encodeJob
	ctx   context.Context
	// dropped is Spec.Dropped, or nil.
	dropped func(level, col, row int) bool
}

// feed accepts one strip at this level's resolution: rotate the buffer, emit the
// now-complete row, and downsample 2× to the child.
func (lb *levelBuilder) feed(strip *RGBImage) {
	lb.prev = lb.cur
	lb.cur = lb.next
	lb.next = strip
	if lb.cur != nil && !lb.spec.Intermediate {
		lb.emitRow(lb.rowIndex)
		lb.rowIndex++
	}
	if lb.child != nil {
		lb.child.acceptDownsampled(boxDownsample2x(strip))
	}
}

// acceptDownsampled buffers half-height parent strips until it has accumulated
// a full strip at this level's resolution, then promotes it via feed. A parent
// strip's height need not divide this level's strip height (a 240-row level
// over a 256-row intermediate octave, wsitools#140): rows past a full strip
// start the next one, so none are dropped.
func (lb *levelBuilder) acceptDownsampled(half *RGBImage) {
	halfW := half.W
	for y := 0; y < half.H; y++ {
		if lb.accum == nil {
			lb.accum = &RGBImage{
				Pix:    make([]byte, lb.spec.Width*lb.spec.TileH*3),
				Stride: lb.spec.Width * 3,
				W:      lb.spec.Width,
				H:      lb.spec.TileH,
			}
		}
		srcRow := half.Pix[y*half.Stride : y*half.Stride+halfW*3]
		dstRow := lb.accum.Pix[lb.accumRows*lb.accum.Stride : lb.accumRows*lb.accum.Stride+halfW*3]
		copy(dstRow, srcRow)
		lb.accumRows++
		if lb.accumRows == lb.spec.TileH {
			completed := lb.accum
			lb.accum = nil
			lb.accumRows = 0
			lb.feed(completed)
		}
	}
}

// flush emits remaining rows after the source iterator finishes, then cascades.
func (lb *levelBuilder) flush() {
	if lb.accum != nil && lb.accumRows > 0 {
		short := &RGBImage{
			Pix:    make([]byte, lb.spec.Width*lb.accumRows*3),
			Stride: lb.spec.Width * 3,
			W:      lb.spec.Width,
			H:      lb.accumRows,
		}
		for y := 0; y < lb.accumRows; y++ {
			copy(short.Pix[y*short.Stride:], lb.accum.Pix[y*lb.accum.Stride:y*lb.accum.Stride+lb.spec.Width*3])
		}
		lb.feed(short)
		lb.accum = nil
		lb.accumRows = 0
	}
	lb.prev = lb.cur
	lb.cur = lb.next
	lb.next = nil
	if lb.cur != nil && lb.rowIndex < lb.spec.Rows && !lb.spec.Intermediate {
		lb.emitRow(lb.rowIndex)
		lb.rowIndex++
	}
	if lb.child != nil {
		lb.child.flush()
	}
}

// emitRow enqueues the row's tiles, each to be cut from the current strips
// by an encoder worker.
func (lb *levelBuilder) emitRow(row int) {
	band := &tileBand{spec: lb.spec, prev: lb.prev, cur: lb.cur, next: lb.next}
	for col := 0; col < lb.spec.Cols; col++ {
		job := encodeJob{level: lb.spec.Index, col: col, row: row, band: band}
		if lb.dropped != nil && lb.dropped(lb.spec.Index, col, row) {
			job = encodeJob{level: lb.spec.Index, col: col, row: row, dropped: true}
		}
		select {
		case lb.jobs <- job:
		case <-lb.ctx.Done():
			return
		}
	}
}

// assembleTile builds the RGB tile for (col,row) from the rolling buffer with
// overlap rules.
func (lb *levelBuilder) assembleTile(col, row int) *RGBImage {
	return (&tileBand{spec: lb.spec, prev: lb.prev, cur: lb.cur, next: lb.next}).assemble(col, row)
}

// assemble builds the RGB tile for (col,row) from the band's strips with
// overlap rules.
func (b *tileBand) assemble(col, row int) *RGBImage {
	lw := b.spec.Width
	cw, ch := edgeTileDims(lw, b.spec.Rows*b.spec.TileH, b.spec.TileH, col, row)
	if b.cur != nil && b.cur.H < b.spec.TileH {
		ch = b.cur.H
	}
	leftOv := b.spec.Overlap
	if col == 0 {
		leftOv = 0
	}
	topOv := b.spec.Overlap
	if row == 0 || b.prev == nil {
		topOv = 0
	}
	rightOv := b.spec.Overlap
	if col*b.spec.TileW+cw >= lw {
		rightOv = 0
	}
	bottomOv := b.spec.Overlap
	if b.next == nil {
		bottomOv = 0
	}
	outW := cw + leftOv + rightOv
	outH := ch + topOv + bottomOv

	dst := newPooledRGB(outW, outH)
	srcX0 := col*b.spec.TileW - leftOv
	if topOv > 0 && b.prev != nil {
		copyRGBBand(dst, 0, b.prev, b.prev.H-topOv, srcX0, outW, topOv)
	}
	if b.cur != nil {
		copyRGBBand(dst, topOv, b.cur, 0, srcX0, outW, ch)
	}
	if bottomOv > 0 && b.next != nil {
		copyRGBBand(dst, topOv+ch, b.next, 0, srcX0, outW, bottomOv)
	}
	return dst
}

// copyRGBBand copies a horizontal band between two RGBImages, a row at a
// time. Out-of-range source columns are white-filled (defensive against
// overlap-rule errors).
func copyRGBBand(dst *RGBImage, dstY int, src *RGBImage, srcY, srcX, w, h int) {
	// The columns [lo, hi) of the band lie inside src; the rest is white.
	lo, hi := 0, w
	if srcX < 0 {
		lo = min(-srcX, w)
	}
	if srcX+w > src.W {
		hi = max(src.W-srcX, lo)
	}
	for r := 0; r < h; r++ {
		d := dst.Pix[(dstY+r)*dst.Stride : (dstY+r)*dst.Stride+w*3]
		for i := range d[:lo*3] {
			d[i] = 0xFF
		}
		if hi > lo {
			s := (srcY+r)*src.Stride + (srcX+lo)*3
			copy(d[lo*3:hi*3], src.Pix[s:s+(hi-lo)*3])
		}
		for i := hi * 3; i < len(d); i++ {
			d[i] = 0xFF
		}
	}
}
