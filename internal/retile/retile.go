package retile

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"sync"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/resample"

	"github.com/wsilabs/wsitools/internal/source"
)

// Spec configures one streaming retile pass.
type Spec struct {
	Slide *wsireader.Slide
	// Plane is the plane of Slide to read; nil reads the write commands'
	// selected plane (source.WritePlane).
	Plane     *wsireader.Plane
	SrcRegion wsireader.Region // L0-coord source rect (full slide, or a crop)
	OutL0     wsireader.Size   // output L0 dims (= Levels[0] dims)
	Levels    []LevelSpec      // output pyramid, finest first (Levels[0] = OutL0 resolution)
	Kernel    resample.Kernel  // strip resample kernel (caller picks Nearest at identity, Box on downscale)
	Encoder   TileEncoder
	Sink      TileSink
	Workers   int
	// OnTileWritten, if non-nil, is called once after each tile is written to the
	// sink (from the single sink-drain goroutine, so calls are serialized). The
	// CLI uses it to advance a progress bar without coupling the engine to a UI.
	OnTileWritten func()
	// Dropped, if non-nil, names the emitted tiles to store as dropped
	// rather than encode (level is LevelSpec.Index): the engine neither
	// renders nor encodes them, and hands them to the sink's WriteDropped,
	// so Sink must be a DroppedSink. pyramidize drops a rebuilt tile whose
	// level-0 tiles were all dropped (wsitools#252).
	Dropped func(level, col, row int) bool
	// PrepareStrip, if non-nil, is called with each level-0 strip before it
	// feeds the levels, with y its top row in OutL0; it may change the
	// strip's pixels. pyramidize paints a sparse level 0's dropped tiles
	// with the background color (wsitools#252).
	PrepareStrip func(strip *RGBImage, y int)
}

// Run executes the pass: ScaledStrips → level-builder chain (2× box descent) →
// encoder pool → sink. One L0 decode; memory bounded by the rolling strip
// buffers. Returns the first error from any stage. Requires an octave pyramid
// (each Levels[k+1] ≈ Levels[k]/2); ComputeLevels with levelRatio=2 produces one.
func Run(ctx context.Context, spec Spec) error {
	workers := spec.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	if len(spec.Levels) == 0 {
		return nil
	}
	if _, ok := spec.Sink.(DroppedSink); spec.Dropped != nil && !ok {
		return fmt.Errorf("retile: Spec.Dropped needs a sink that stores dropped tiles (%T doesn't)", spec.Sink)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var encMu sync.Mutex
	var encErr error
	onEncErr := func(e error) {
		encMu.Lock()
		if encErr == nil {
			encErr = e
		}
		encMu.Unlock()
		cancel()
	}

	encodeJobs := make(chan encodeJob, 2*workers)
	writeJobs := make(chan writeJob, 2*workers)

	// Build the level chain finest→coarsest. Levels[0] is the finest (fed by the
	// iterator); each subsequent is the box-downsampled child.
	builders := make([]*levelBuilder, len(spec.Levels))
	for i := range spec.Levels {
		builders[i] = &levelBuilder{spec: spec.Levels[i], jobs: encodeJobs, ctx: ctx, dropped: spec.Dropped}
		if i > 0 {
			builders[i-1].child = builders[i]
		}
	}
	plane := spec.Plane
	if plane == nil {
		plane = source.WritePlane(spec.Slide)
	}
	// The strips read: level 0 (or OutL0) as a rule; with leading
	// intermediate levels, the first level needed, straight from level 0
	// through the decoder's own reduction (skipIntermediate).
	region, out, kernel := exactReduction(spec.SrcRegion, spec.OutL0), spec.OutL0, spec.Kernel
	first := skipIntermediate(spec, plane)
	if first > 0 {
		f := 1 << first
		out = wsireader.Size{W: spec.Levels[first].Width, H: spec.Levels[first].Height}
		region = wsireader.Region{Size: wsireader.Size{W: f * out.W, H: f * out.H}}
		// A codec the decoder reduces (JPEG, JPEG 2000, HTJ2K) is reduced
		// exactly by f in the decode, so what's left is 1:1: Nearest copies
		// it, where Box would run its filter over every pixel for nothing.
		// Any other codec is decoded in full, and Box block-averages it.
		kernel = resample.Box
		switch plane.Levels[0].Compression {
		case wsireader.CompressionJPEG, wsireader.CompressionJP2K, wsireader.CompressionHTJ2K:
			kernel = resample.Nearest
		}
	}
	top := builders[first]

	var encWG sync.WaitGroup
	for i := 0; i < workers; i++ {
		encWG.Add(1)
		go func() {
			defer encWG.Done()
			encoderWorker(ctx, encodeJobs, writeJobs, spec.Encoder, onEncErr)
		}()
	}

	var sinkWG sync.WaitGroup
	var sinkErr error
	sinkWG.Add(1)
	go func() {
		defer sinkWG.Done()
		sinkDrainer(writeJobs, spec.Sink, &sinkErr, spec.OnTileWritten)
	}()

	// workers is always > 0 here (normalized to NumCPU above).
	stripOpts := []wsireader.StripOption{
		wsireader.WithStripContext(ctx),
		wsireader.WithStripKernel(kernel),
		wsireader.WithStripWorkers(workers),
	}
	it := plane.ScaledStrips(region, out, spec.Levels[first].TileH, stripOpts...)
	defer it.Close()
	// --icc apply: strips are converted to sRGB as read. ScaledStrips takes
	// no decode options, so the slide converts each strip.
	srgb := source.WriteSRGB()

	var srcErr error
	stripY := 0
	for {
		// Honor cancellation per strip: without this the loop drains the entire
		// source read to EOF on cancel (ScaledStrips keeps producing; feed's
		// job-sends just early-return), so SIGINT on a large slide isn't noticed
		// until L0 is fully read (wsitools#25). Checking ctx here bounds the
		// cancel latency to one strip.
		select {
		case <-ctx.Done():
			srcErr = ctx.Err()
		default:
		}
		if srcErr != nil {
			break
		}
		img, err := it.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			srcErr = err
			cancel()
			break
		}
		if srgb {
			spec.Slide.ToSRGB(img)
		}
		rgb, err := decoderImageToRGB(img)
		if err != nil {
			srcErr = err
			cancel()
			break
		}
		if spec.PrepareStrip != nil {
			spec.PrepareStrip(rgb, stripY)
		}
		stripY += rgb.H
		top.feed(rgb)
	}
	// A cancel during the last strips can end the read as if the region were
	// done (ScaledStrips stops at its context and reports EOF): count it as
	// the cancel it is, or the run finishes with tiles missing and reports
	// success (wsitools#222).
	if srcErr == nil {
		srcErr = ctx.Err()
	}
	if srcErr == nil {
		top.flush()
	}

	close(encodeJobs)
	encWG.Wait()
	close(writeJobs)
	sinkWG.Wait()

	// Prefer encErr: it is only ever set by a genuine encode failure (never by
	// cancellation), so when set it is the root cause — and any srcErr in that
	// case is the downstream context.Canceled that onEncErr triggered itself.
	encMu.Lock()
	ee := encErr
	encMu.Unlock()
	if ee != nil {
		return ee
	}
	if srcErr != nil {
		return srcErr
	}
	if sinkErr != nil {
		return sinkErr
	}
	// A cancel after the source was read stops the encoders, which drop the
	// jobs still queued: the run is incomplete, not done (wsitools#222).
	return ctx.Err()
}

// decoderImageToRGB returns an *RGBImage view (zero-copy when src is already
// RGB) or a converted copy (alpha stripped, gray replicated). Safe to alias
// src.Pix: ScaledStrips allocates a fresh *decoder.Image per Next() and
// top.feed processes it synchronously before the next Next(). A format
// decoder.ConvertInto can't turn into RGB8 is an error.
func decoderImageToRGB(img *decoder.Image) (*RGBImage, error) {
	if img.Format == decoder.RGB8 {
		return &RGBImage{Pix: img.Pix, Stride: img.Stride, W: img.Width, H: img.Height}, nil
	}
	dst := newPooledRGB(img.Width, img.Height)
	view := &decoder.Image{Width: img.Width, Height: img.Height, Stride: dst.Stride, Format: decoder.RGB8, Pix: dst.Pix}
	if err := ConvertToRGB8(img, view); err != nil {
		return nil, err
	}
	return dst, nil
}

// ConvertToRGB8 copies src into dst, an RGB8 image of the same size: RGBA8
// loses its alpha, and the rest goes through decoder.ConvertInto (Gray8 is
// replicated; Gray16 and RGB16 are refused with an error wrapping
// decoder.ErrUnsupportedPixelFormat). ConvertInto only widens, so the alpha
// strip is done here.
func ConvertToRGB8(src, dst *decoder.Image) error {
	if src.Format != decoder.RGBA8 {
		return decoder.ConvertInto(src, dst)
	}
	if src.Width != dst.Width || src.Height != dst.Height || dst.Format != decoder.RGB8 {
		return fmt.Errorf("retile: ConvertToRGB8: %dx%d RGBA8 into %dx%d %v", src.Width, src.Height, dst.Width, dst.Height, dst.Format)
	}
	for y := 0; y < src.Height; y++ {
		s := src.Pix[y*src.Stride : y*src.Stride+src.Width*4]
		d := dst.Pix[y*dst.Stride : y*dst.Stride+src.Width*3]
		for x := 0; x < src.Width; x++ {
			d[x*3], d[x*3+1], d[x*3+2] = s[x*4], s[x*4+1], s[x*4+2]
		}
	}
	return nil
}

// exactReduction is src trimmed to exactly f times out, when src is an
// integer reduction of out by f: f·out plus under f pixels on each axis (a
// size rounded down, as `downsample --factor` rounds). Read as it is, the
// reduction is a shade more than f (34281 / 8570 = 4.0001): the reader
// reduces by f in the JPEG decode, then resamples the rest, a scale of
// about 1.0001 whose box filter blends neighbors wherever its phase falls
// between them and drifts up to a pixel across the slide (wsitools#265).
// Trimmed, the read is exactly f: each output pixel is the f × f block
// under it, and the trimmed pixels are the partial block past the last
// one, which rounding the size down left out. Any other src is returned as
// it is.
func exactReduction(src wsireader.Region, out wsireader.Size) wsireader.Region {
	if out.W <= 0 || out.H <= 0 {
		return src
	}
	f := src.Size.W / out.W
	if f < 2 || src.Size.H/out.H != f || src.Size.W-f*out.W >= f || src.Size.H-f*out.H >= f {
		return src
	}
	src.Size = wsireader.Size{W: f * out.W, H: f * out.H}
	return src
}

// maxSkip is how many leading intermediate levels skipIntermediate skips
// at most: libjpeg reduces by 8 at most while decoding.
const maxSkip = 3

// skipIntermediate is how many of spec's leading intermediate levels the
// read skips (wsitools#266): a pass that reads all of level 0 as it is,
// only to box-reduce it down to the first level it writes (pyramidize),
// can read that level straight from level 0 instead, through the decoder's
// own reduction by 2, 4 or 8. A JPEG decode at 1/4 skips most of the
// inverse DCT and color conversion and yields a 16th of the pixels; other
// codecs are decoded in full and block-averaged, as the box steps would.
//
// The read is exactly 2^k × the level's size. The level's size is level
// 0's rounded up k times, so where level 0 isn't a multiple of 2^k the
// read reaches a partial block past its edge, which reads as background:
// the level's last column or row averages it in, where the box steps
// repeat the edge pixel. Nothing is skipped when the pass paints level 0's
// strips (PrepareStrip), reads a crop or rescales level 0, or the levels
// aren't 2x octaves.
func skipIntermediate(spec Spec, plane *wsireader.Plane) int {
	if spec.PrepareStrip != nil || len(plane.Levels) == 0 {
		return 0
	}
	l0 := plane.Levels[0].Size
	if spec.SrcRegion != (wsireader.Region{Size: l0}) || spec.OutL0 != l0 ||
		spec.Levels[0].Width != l0.W || spec.Levels[0].Height != l0.H {
		return 0
	}
	k := 0
	for k < maxSkip && k+1 < len(spec.Levels) && spec.Levels[k].Intermediate {
		p, c := spec.Levels[k], spec.Levels[k+1]
		if c.Width != ceilDiv(p.Width, 2) || c.Height != ceilDiv(p.Height, 2) {
			return 0
		}
		k++
	}
	return k
}
