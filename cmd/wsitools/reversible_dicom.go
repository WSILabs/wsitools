package main

import (
	"errors"
	"fmt"
	"image"
	"io"
	"sync"

	"github.com/wsilabs/wsireader"
	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/source"
)

// Reversible JPEG XL archives in DICOM (wsitools#214;
// docs/superpowers/specs/2026-12-27-dicom-jpegxl-design.md). A DICOM JPEG
// frame is a complete JPEG, with no tables shared across frames, so each
// is recompressed as it is and nothing else needs keeping: the frames are
// JPEG XL JPEG Recompression (.111), which the writer labels from the JPEG
// each rebuilds, and restoring writes the rebuilt JPEGs as JPEG Baseline.

// dicomSource is src, a DICOM slide, with every level archived or
// restored. A level's frames are converted as the writer reads them, in
// order (tile order order, nil for row-major), a batch at a time on the
// archive's workers.
func (a *reversibleArchive) dicomSource(src source.Source, order tileorder.OrderStrategy) (source.Source, error) {
	if err := a.checkSource(src); err != nil {
		return nil, err
	}
	levels := make([]source.Level, len(src.Levels()))
	for i, lvl := range src.Levels() {
		tiles := frameOrder(lvl.Grid(), order)
		pos := make(map[image.Point]int, len(tiles))
		for j, t := range tiles {
			pos[t] = j
		}
		levels[i] = &reversibleDICOMLevel{
			Level:   lvl,
			la:      a.dicomLevel(lvl),
			tiles:   tiles,
			pos:     pos,
			batch:   a.batchSize(),
			workers: a.workers,
		}
	}
	return &reversibleDICOM{Source: src, levels: levels}, nil
}

// dicomLevel sets up archiving or restoring lvl, a DICOM level: its frames
// are complete JPEGs, or their recompressions, so there is nothing to keep
// but the frames.
func (a *reversibleArchive) dicomLevel(lvl source.Level) *levelArchive {
	ts := lvl.TileSize()
	return &levelArchive{lvl: lvl, restore: a.restore, width: ts.X, height: ts.Y, effort: a.effort}
}

// checkDICOMLevel refuses a DICOM level --reversible can't archive (not
// JPEG) or restore (not JPEG XL with JPEG reconstruction data, judged by
// its first frame; every frame is checked as it is rebuilt).
func (a *reversibleArchive) checkDICOMLevel(lvl source.Level) error {
	c := lvl.Compression()
	if !a.restore {
		if c != source.CompressionJPEG {
			return unsupportedOp(fmt.Errorf("--reversible archives JPEG frames; level %d is %s", lvl.Index(), c))
		}
		return nil
	}
	notArchive := unsupportedOp(fmt.Errorf("--reversible --codec jpeg restores a reversible JPEG XL archive (JPEG XL JPEG Recompression frames); level %d isn't one (%s)", lvl.Index(), c))
	if c != source.CompressionJPEGXL {
		return notArchive
	}
	buf := make([]byte, lvl.TileMaxSize())
	g := lvl.Grid()
	for y := range g.Y {
		for x := range g.X {
			n, err := lvl.TileInto(x, y, buf)
			if errors.Is(err, wsireader.ErrSparseTile) {
				continue
			}
			if err != nil {
				return fmt.Errorf("--reversible: level %d: read frame (%d,%d): %w", lvl.Index(), x, y, err)
			}
			if !wsijxl.HasJPEGReconstruction(buf[:n]) {
				return notArchive
			}
			return nil
		}
	}
	return nil
}

// frameOrder is the order the DICOM writer reads a level's frames in:
// row-major, or order's.
func frameOrder(grid image.Point, order tileorder.OrderStrategy) []image.Point {
	w, h := uint32(grid.X), uint32(grid.Y)
	tiles := make([]image.Point, 0, grid.X*grid.Y)
	for i := uint32(0); i < w*h; i++ {
		x, y := i%w, i/w
		if order != nil && order != tileorder.RowMajor {
			x, y = order.IndexToXY(i, w, h)
		}
		tiles = append(tiles, image.Point{X: int(x), Y: int(y)})
	}
	return tiles
}

// reversibleDICOM is a DICOM source with its levels archived or restored.
type reversibleDICOM struct {
	source.Source
	levels []source.Level
}

func (s *reversibleDICOM) Levels() []source.Level { return s.levels }

// reversibleDICOMLevel is a DICOM level whose frames are archived or
// restored as they are read.
type reversibleDICOMLevel struct {
	source.Level
	la *levelArchive
	// tiles is the order the writer reads frames in; pos is each tile's
	// place in it.
	tiles   []image.Point
	pos     map[image.Point]int
	batch   int
	workers int

	mu sync.Mutex
	// frames are the converted frames of the batch last converted, and
	// first the first frame's, which the writer reads again to label the
	// level.
	frames map[image.Point]convertedFrame
	first  *convertedFrame
}

// convertedFrame is a frame converted, or why it couldn't be.
type convertedFrame struct {
	data []byte
	err  error
}

func (l *reversibleDICOMLevel) Compression() source.Compression {
	if l.la.restore {
		return source.CompressionJPEG
	}
	return source.CompressionJPEGXL
}

// TileMaxSize bounds a converted frame: a recompressed JPEG is smaller
// than the JPEG, plus its container's boxes; a rebuilt JPEG is at most
// what wsireader's ReconstructJPEG allows.
func (l *reversibleDICOMLevel) TileMaxSize() int {
	stored := l.Level.TileMaxSize()
	if l.la.restore {
		return 16*l.la.width*l.la.height + 16*stored + 1<<20
	}
	return stored + stored/4 + 4096
}

func (l *reversibleDICOMLevel) TileInto(x, y int, dst []byte) (int, error) {
	pt := image.Point{X: x, Y: y}
	l.mu.Lock()
	f, ok := l.frames[pt]
	if !ok && l.first != nil && len(l.tiles) > 0 && l.tiles[0] == pt {
		f, ok = *l.first, true
	}
	if !ok {
		l.convertFrom(pt)
		f = l.frames[pt]
	}
	l.mu.Unlock()
	if f.err != nil {
		return 0, f.err
	}
	if len(f.data) > len(dst) {
		return 0, io.ErrShortBuffer
	}
	return copy(dst, f.data), nil
}

// convertFrom converts the batch of frames starting at pt in the writer's
// order, in place of the batch converted before.
func (l *reversibleDICOMLevel) convertFrom(pt image.Point) {
	start, ok := l.pos[pt]
	batch := []image.Point{pt}
	if ok {
		batch = l.tiles[start:min(start+l.batch, len(l.tiles))]
	}
	out := make([]convertedFrame, len(batch))
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(max(l.workers, 1), len(batch)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, l.Level.TileMaxSize())
			for i := range next {
				t := batch[i]
				n, err := l.Level.TileInto(t.X, t.Y, buf)
				if err != nil {
					out[i].err = err // a sparse frame stays one
					continue
				}
				data, err := l.la.convert(buf[:n])
				if err != nil {
					out[i].err = reversibleError(l.Index(), fmt.Errorf("frame (%d,%d): %w", t.X, t.Y, err))
					continue
				}
				out[i].data = data
			}
		}()
	}
	for i := range batch {
		next <- i
	}
	close(next)
	wg.Wait()
	l.frames = make(map[image.Point]convertedFrame, len(batch))
	for i, t := range batch {
		l.frames[t] = out[i]
		if ok && start+i == 0 {
			first := out[i]
			l.first = &first
		}
	}
}
