package retile

import (
	"context"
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
		builders[i] = &levelBuilder{spec: spec.Levels[i], jobs: encodeJobs, ctx: ctx}
		if i > 0 {
			builders[i-1].child = builders[i]
		}
	}
	top := builders[0]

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
		wsireader.WithStripKernel(spec.Kernel),
		wsireader.WithStripWorkers(workers),
	}
	plane := spec.Plane
	if plane == nil {
		plane = source.WritePlane(spec.Slide)
	}
	it := plane.ScaledStrips(spec.SrcRegion, spec.OutL0, spec.Levels[0].TileH, stripOpts...)
	defer it.Close()

	var srcErr error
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
		top.feed(decoderImageToRGB(img))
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
	return sinkErr
}

// decoderImageToRGB returns an *RGBImage view (zero-copy when src is already
// RGB) or an alpha-stripped copy. Safe to alias src.Pix: ScaledStrips allocates
// a fresh *decoder.Image per Next() and top.feed processes it synchronously
// before the next Next().
func decoderImageToRGB(img *decoder.Image) *RGBImage {
	if img.Format == decoder.RGB8 {
		return &RGBImage{Pix: img.Pix, Stride: img.Stride, W: img.Width, H: img.Height}
	}
	dst := newPooledRGB(img.Width, img.Height)
	for y := 0; y < img.Height; y++ {
		for x := 0; x < img.Width; x++ {
			si := y*img.Stride + x*4
			di := y*dst.Stride + x*3
			dst.Pix[di+0], dst.Pix[di+1], dst.Pix[di+2] = img.Pix[si+0], img.Pix[si+1], img.Pix[si+2]
		}
	}
	return dst
}
