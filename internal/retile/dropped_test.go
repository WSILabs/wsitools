package retile

import (
	"bytes"
	"context"
	stdjpeg "image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/resample"
)

// droppedSink records the tiles written and the tiles dropped, by level.
type droppedSink struct {
	mu      sync.Mutex
	written map[[3]int][]byte
	dropped map[[3]int]bool
}

func (s *droppedSink) WriteTile(level, col, row int, encoded []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.written[[3]int{level, col, row}] = append([]byte(nil), encoded...)
	return nil
}

func (s *droppedSink) WriteDropped(level, col, row int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropped[[3]int{level, col, row}] = true
	return nil
}

// TestRunDroppedAndPrepareStrip: a dropped tile goes to WriteDropped instead
// of being encoded; PrepareStrip sees every level-0 strip, top to bottom,
// and what it paints reaches the smaller levels (wsitools#252).
func TestRunDroppedAndPrepareStrip(t *testing.T) {
	path := filepath.Join(testdir(), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("fixture missing: %v", err)
	}
	slide, err := wsireader.OpenFile(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer slide.Close()
	l0 := slide.Default().Levels[0]
	size := wsireader.Size{W: l0.Size.W, H: l0.Size.H}
	levels := ComputeLevels(size, 256, 256, 0, 2, 3)
	levels[0].Intermediate = true
	levels[0].Index = -1
	levels[1].Index, levels[2].Index = 0, 1

	drop := func(level, col, row int) bool { return level == 0 && (col+row)%2 == 0 }
	var ys []int
	paint := [3]byte{10, 200, 30}
	sink := &droppedSink{written: map[[3]int][]byte{}, dropped: map[[3]int]bool{}}
	err = Run(context.Background(), Spec{
		Slide: slide, SrcRegion: wsireader.Region{Size: size}, OutL0: size, Levels: levels,
		Kernel: resample.Nearest, Encoder: stubJPEG{}, Sink: sink, Workers: 4,
		Dropped: drop,
		PrepareStrip: func(s *RGBImage, y int) {
			ys = append(ys, y)
			for i := 0; i+2 < len(s.Pix); i += 3 {
				s.Pix[i], s.Pix[i+1], s.Pix[i+2] = paint[0], paint[1], paint[2]
			}
		},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for i, y := range ys {
		if y != i*256 {
			t.Fatalf("strip %d at y=%d, want %d (all: %v)", i, y, i*256, ys)
		}
	}
	if len(ys) != (size.H+255)/256 {
		t.Errorf("%d strips, want %d", len(ys), (size.H+255)/256)
	}
	for _, lv := range levels[1:] {
		for row := range lv.Rows {
			for col := range lv.Cols {
				k := [3]int{lv.Index, col, row}
				_, w := sink.written[k]
				d := sink.dropped[k]
				if want := drop(lv.Index, col, row); d != want || w == want {
					t.Errorf("level %d tile (%d,%d): written %v, dropped %v; want dropped %v", lv.Index, col, row, w, d, want)
				}
			}
		}
	}
	for k, b := range sink.written {
		img, err := stdjpeg.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%v: %v", k, err)
		}
		r, g, bl, _ := img.At(0, 0).RGBA()
		if d := absDiff(int(r>>8), int(paint[0])) + absDiff(int(g>>8), int(paint[1])) + absDiff(int(bl>>8), int(paint[2])); d > 12 {
			t.Errorf("%v: pixel (%d,%d,%d), want the painted %v", k, r>>8, g>>8, bl>>8, paint)
		}
	}
}

func absDiff(a, b int) int {
	if a > b {
		return a - b
	}
	return b - a
}

// TestRunDroppedNeedsDroppedSink: Dropped with a sink that can't store a
// dropped tile is refused before any work.
func TestRunDroppedNeedsDroppedSink(t *testing.T) {
	err := Run(context.Background(), Spec{
		Levels: []LevelSpec{{Width: 1, Height: 1, Cols: 1, Rows: 1, TileW: 1, TileH: 1}},
		Sink:   &captureSink{}, Dropped: func(int, int, int) bool { return true },
	})
	if err == nil || !strings.Contains(err.Error(), "Spec.Dropped") {
		t.Fatalf("Run = %v, want the Spec.Dropped refusal", err)
	}
}
