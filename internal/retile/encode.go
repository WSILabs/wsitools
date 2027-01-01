package retile

import "context"

// TileEncoder encodes one RGB tile (w×h, 3 bytes/px, stride w*3) to a
// self-contained compressed body. Implementations MUST be safe for concurrent
// EncodeTile calls (the engine shares one encoder across worker goroutines).
type TileEncoder interface {
	EncodeTile(rgb []byte, w, h int) ([]byte, error)
}

// LevelTileEncoder is a TileEncoder that encodes each level its own way
// (pyramidize's levels each keep their recorded quality, wsitools#213). The
// engine calls EncodeLevelTile, with the tile's LevelSpec.Index, when the
// encoder has it.
type LevelTileEncoder interface {
	TileEncoder
	EncodeLevelTile(level int, rgb []byte, w, h int) ([]byte, error)
}

// TileSink receives encoded output tiles. level is the engine-relative level
// index (LevelSpec.Index); the sink translates it to its container numbering.
// The engine emits tiles for multiple levels INTERLEAVED and, within a level,
// out of grid order (the encoder pool finishes tiles out of order); a sink whose
// writer requires ordering must buffer/reorder internally.
type TileSink interface {
	WriteTile(level, col, row int, encoded []byte) error
}

// DroppedSink is a TileSink that stores a dropped tile (Spec.Dropped) its
// own way: a level's shared blank tile, an empty slot, an absent frame. It
// is called in place of WriteTile, from the same goroutine.
type DroppedSink interface {
	TileSink
	WriteDropped(level, col, row int) error
}

// writeJob hands encoded bytes, or a dropped tile, to the sink-drain
// goroutine.
type writeJob struct {
	level, col, row int
	body            []byte
	dropped         bool
}

// encoderWorker pulls encodeJobs, encodes via enc, and pushes writeJobs. The
// tile's RGB buffer is released back to the pool after encoding. On an encode
// error it reports via onErr (which records the first error and cancels the run)
// and exits. Exits cleanly when jobs is closed or ctx is canceled.
func encoderWorker(ctx context.Context, jobs <-chan encodeJob, out chan<- writeJob, enc TileEncoder, onErr func(error)) {
	for {
		select {
		case <-ctx.Done():
			return
		case job, ok := <-jobs:
			if !ok {
				return
			}
			if job.dropped {
				select {
				case out <- writeJob{level: job.level, col: job.col, row: job.row, dropped: true}:
				case <-ctx.Done():
					return
				}
				continue
			}
			img := job.image()
			var body []byte
			var err error
			if le, ok := enc.(LevelTileEncoder); ok {
				body, err = le.EncodeLevelTile(job.level, img.Pix, img.W, img.H)
			} else {
				body, err = enc.EncodeTile(img.Pix, img.W, img.H)
			}
			releaseRGB(img)
			if err != nil {
				onErr(err)
				return
			}
			select {
			case out <- writeJob{level: job.level, col: job.col, row: job.row, body: body}:
			case <-ctx.Done():
				return
			}
		}
	}
}

// sinkDrainer pulls writeJobs and calls sink.WriteTile serially. Stores the
// first error in *firstErr; subsequent errors are dropped.
func sinkDrainer(jobs <-chan writeJob, sink TileSink, firstErr *error, onTile func()) {
	for job := range jobs {
		var err error
		if job.dropped {
			err = sink.(DroppedSink).WriteDropped(job.level, job.col, job.row) // Run checks the sink is one
		} else {
			err = sink.WriteTile(job.level, job.col, job.row, job.body)
		}
		if err != nil {
			if *firstErr == nil {
				*firstErr = err
			}
			continue
		}
		if onTile != nil {
			onTile()
		}
	}
}
