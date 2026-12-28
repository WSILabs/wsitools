package main

import (
	"bytes"
	"errors"
	"image"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"
	"github.com/wsilabs/wsireader/tileorder"

	"github.com/wsilabs/wsitools/internal/codec"
	jpegcodec "github.com/wsilabs/wsitools/internal/codec/jpeg"
	"github.com/wsilabs/wsitools/internal/codec/jpegxl"
	"github.com/wsilabs/wsitools/internal/source"
)

// TestFrameOrder: the DICOM writer's frame order, row-major or a tile
// order's, as the reversible wrapper converts batches in.
func TestFrameOrder(t *testing.T) {
	got := frameOrder(image.Point{X: 3, Y: 2}, nil)
	want := []image.Point{{0, 0}, {1, 0}, {2, 0}, {0, 1}, {1, 1}, {2, 1}}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row-major %v, want %v", got, want)
		}
	}
	col := frameOrder(image.Point{X: 3, Y: 2}, tileorder.ColumnMajor)
	if len(col) != 6 || col[1] != (image.Point{X: 0, Y: 1}) {
		t.Errorf("column-major %v", col)
	}
}

// frameLevel is a DICOM level held in memory: frames by tile, nil for a
// sparse one. reads counts each frame's reads.
type frameLevel struct {
	frames map[image.Point][]byte
	grid   image.Point
	tile   int
	comp   source.Compression

	mu    sync.Mutex
	reads map[image.Point]int
}

func (l *frameLevel) Index() int                      { return 0 }
func (l *frameLevel) Size() image.Point               { return l.grid.Mul(l.tile) }
func (l *frameLevel) TileSize() image.Point           { return image.Point{X: l.tile, Y: l.tile} }
func (l *frameLevel) Grid() image.Point               { return l.grid }
func (l *frameLevel) Overlapping() bool               { return false }
func (l *frameLevel) Compression() source.Compression { return l.comp }
func (l *frameLevel) DecodedTile(int, int) (*decoder.Image, error) {
	return nil, errors.New("not decoded")
}

func (l *frameLevel) TileMaxSize() int {
	m := 0
	for _, f := range l.frames {
		m = max(m, len(f))
	}
	return m
}

func (l *frameLevel) TileInto(x, y int, dst []byte) (int, error) {
	pt := image.Point{X: x, Y: y}
	l.mu.Lock()
	l.reads[pt]++
	l.mu.Unlock()
	f := l.frames[pt]
	if f == nil {
		return 0, wsireader.ErrSparseTile
	}
	if len(f) > len(dst) {
		return 0, io.ErrShortBuffer
	}
	return copy(dst, f), nil
}

// frameSource is a DICOM source of one frameLevel.
type frameSource struct{ lvl source.Level }

func (s frameSource) Format() string                       { return string(wsireader.FormatDICOM) }
func (s frameSource) Levels() []source.Level               { return []source.Level{s.lvl} }
func (s frameSource) Associated() []source.AssociatedImage { return nil }
func (s frameSource) Metadata() source.Metadata            { return source.Metadata{} }
func (s frameSource) SourceImageDescription() string       { return "" }
func (s frameSource) Close() error                         { return nil }

// testFrames is a 4×3 grid of distinct 32×32 JPEG frames, (2,1) sparse.
func testFrames(t *testing.T) map[image.Point][]byte {
	t.Helper()
	enc, err := jpegcodec.New(codec.LevelGeometry{}, codec.Quality{Knobs: map[string]string{"q": "85"}})
	if err != nil {
		t.Fatal(err)
	}
	frames := map[image.Point][]byte{}
	for y := range 3 {
		for x := range 4 {
			if x == 2 && y == 1 {
				continue
			}
			rgb := make([]byte, 32*32*3)
			for i := range rgb {
				rgb[i] = byte(i*(x+1) + y*40)
			}
			jpg, err := enc.EncodeStandalone(rgb, 32, 32)
			if err != nil {
				t.Fatal(err)
			}
			frames[image.Point{X: x, Y: y}] = jpg
		}
	}
	return frames
}

// readFrame is a wrapped level's frame at pt.
func readFrame(lvl source.Level, pt image.Point) ([]byte, error) {
	buf := make([]byte, lvl.TileMaxSize())
	n, err := lvl.TileInto(pt.X, pt.Y, buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// TestReversibleDICOMLevel (wsitools#214): the wrapper archives and
// restores every frame in the writer's frame order, in batches, a sparse
// frame staying sparse; each frame is read from the source once (the first
// frame, which the writer reads again to label the level, is kept); a
// frame read out of order is still right; restoring gives back every JPEG.
func TestReversibleDICOMLevel(t *testing.T) {
	if jpegxl.EncoderVersion() == "" {
		t.Skip("no JPEG XL (-tags nojxl)")
	}
	frames := testFrames(t)
	for _, order := range []tileorder.OrderStrategy{nil, tileorder.ColumnMajor, tileorder.HilbertCurve} {
		name := "row-major"
		if order != nil {
			name = order.Name()
		}
		t.Run(name, func(t *testing.T) {
			src := &frameLevel{frames: frames, grid: image.Point{X: 4, Y: 3}, tile: 32, comp: source.CompressionJPEG, reads: map[image.Point]int{}}
			a := &reversibleArchive{effort: 1, workers: 1} // batches of 4
			ws, err := a.dicomSource(frameSource{src}, order)
			if err != nil {
				t.Fatal(err)
			}
			lvl := ws.Levels()[0]
			if lvl.Compression() != source.CompressionJPEGXL {
				t.Fatalf("archive compression %s", lvl.Compression())
			}
			archived := map[image.Point][]byte{}
			for _, pt := range frameOrder(src.grid, order) {
				jxl, err := readFrame(lvl, pt)
				if frames[pt] == nil {
					if !errors.Is(err, wsireader.ErrSparseTile) {
						t.Fatalf("%v: sparse frame read %v", pt, err)
					}
					continue
				}
				if err != nil {
					t.Fatalf("%v: %v", pt, err)
				}
				jpg, err := wsijxl.ReconstructJPEG(jxl, 32, 32)
				if err != nil || !bytes.Equal(jpg, frames[pt]) {
					t.Fatalf("%v: the archived frame doesn't rebuild its JPEG (%v)", pt, err)
				}
				archived[pt] = jxl
			}
			// The writer's second read of the first frame, for the label.
			first := frameOrder(src.grid, order)[0]
			if _, err := readFrame(lvl, first); err != nil {
				t.Fatal(err)
			}
			for pt, n := range src.reads {
				if n != 1 {
					t.Errorf("%v read %d times from the source, want once", pt, n)
				}
			}
			// Out of order: a frame from a batch already passed.
			mid := image.Point{X: 1, Y: 1}
			if got, err := readFrame(lvl, mid); err != nil || !bytes.Equal(got, archived[mid]) {
				t.Errorf("%v read out of order: %v", mid, err)
			}

			arch := &frameLevel{frames: archived, grid: src.grid, tile: 32, comp: source.CompressionJPEGXL, reads: map[image.Point]int{}}
			r := &reversibleArchive{restore: true, workers: 2}
			rs, err := r.dicomSource(frameSource{arch}, order)
			if err != nil {
				t.Fatal(err)
			}
			rl := rs.Levels()[0]
			if rl.Compression() != source.CompressionJPEG {
				t.Fatalf("restored compression %s", rl.Compression())
			}
			for _, pt := range frameOrder(src.grid, order) {
				jpg, err := readFrame(rl, pt)
				if frames[pt] == nil {
					if !errors.Is(err, wsireader.ErrSparseTile) {
						t.Fatalf("%v: restored sparse frame read %v", pt, err)
					}
					continue
				}
				if err != nil || !bytes.Equal(jpg, frames[pt]) {
					t.Fatalf("%v: the restored frame isn't the JPEG (%v)", pt, err)
				}
			}
		})
	}
}

// TestReversibleDICOMRefusals: archiving refuses a level that isn't JPEG,
// restoring one that isn't an archive's, and a frame that can't be
// converted is an error naming it.
func TestReversibleDICOMRefusals(t *testing.T) {
	if jpegxl.EncoderVersion() == "" {
		t.Skip("no JPEG XL (-tags nojxl)")
	}
	frames := testFrames(t)
	grid := image.Point{X: 4, Y: 3}
	jp2k := &frameLevel{frames: frames, grid: grid, tile: 32, comp: source.CompressionJPEG2000, reads: map[image.Point]int{}}
	if _, err := (&reversibleArchive{workers: 1}).dicomSource(frameSource{jp2k}, nil); err == nil || !strings.Contains(err.Error(), "archives JPEG frames") {
		t.Errorf("archiving a JPEG 2000 level: %v", err)
	}
	jpeg := &frameLevel{frames: frames, grid: grid, tile: 32, comp: source.CompressionJPEG, reads: map[image.Point]int{}}
	if _, err := (&reversibleArchive{restore: true, workers: 1}).dicomSource(frameSource{jpeg}, nil); err == nil || !strings.Contains(err.Error(), "isn't one") {
		t.Errorf("restoring a JPEG level: %v", err)
	}
	// A JPEG XL level whose frames have no reconstruction data.
	plain := map[image.Point][]byte{}
	enc, err := jpegxl.Factory{}.NewEncoder(codec.LevelGeometry{}, codec.Quality{Knobs: map[string]string{"q": "85"}})
	if err != nil {
		t.Fatal(err)
	}
	jxl, err := enc.EncodeTile(make([]byte, 32*32*3), 32, 32, nil)
	if err != nil {
		t.Fatal(err)
	}
	plain[image.Point{}] = jxl
	pl := &frameLevel{frames: plain, grid: image.Point{X: 1, Y: 1}, tile: 32, comp: source.CompressionJPEGXL, reads: map[image.Point]int{}}
	if _, err := (&reversibleArchive{restore: true, workers: 1}).dicomSource(frameSource{pl}, nil); err == nil || !strings.Contains(err.Error(), "isn't one") {
		t.Errorf("restoring plain JPEG XL: %v", err)
	}
	// A frame that isn't a JPEG, in a JPEG level.
	bad := map[image.Point][]byte{}
	for pt, f := range frames {
		bad[pt] = f
	}
	bad[image.Point{X: 3, Y: 0}] = []byte("not a JPEG")
	bl := &frameLevel{frames: bad, grid: grid, tile: 32, comp: source.CompressionJPEG, reads: map[image.Point]int{}}
	ws, err := (&reversibleArchive{effort: 1, workers: 2}).dicomSource(frameSource{bl}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readFrame(ws.Levels()[0], image.Point{X: 3, Y: 0}); err == nil || !strings.Contains(err.Error(), "frame (3,0)") {
		t.Errorf("a bad frame: %v", err)
	}
	if _, err := readFrame(ws.Levels()[0], image.Point{X: 0, Y: 1}); err != nil {
		t.Errorf("a good frame after a bad one: %v", err)
	}
}
