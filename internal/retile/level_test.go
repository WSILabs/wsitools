package retile

import (
	"context"
	"testing"
	"time"
)

func TestEdgeTileDimsInteriorAndEdge(t *testing.T) {
	// 300-wide image, 256 tiles: col0 = 256, col1 = 44.
	if tw, _ := edgeTileDims(300, 300, 256, 0, 0); tw != 256 {
		t.Errorf("interior tw = %d, want 256", tw)
	}
	if tw, th := edgeTileDims(300, 300, 256, 1, 1); tw != 44 || th != 44 {
		t.Errorf("edge (tw,th) = (%d,%d), want (44,44)", tw, th)
	}
}

func TestLevelBuilderEmitsTilesForCompletedStrip(t *testing.T) {
	// 512×512 level, tile 256, overlap 1 → cols=2 rows=2. L_max builder, no child.
	jobs := make(chan encodeJob, 16)
	lb := &levelBuilder{
		spec: LevelSpec{Index: 1, Width: 512, Height: 512, Cols: 2, Rows: 2, TileW: 256, TileH: 256, Overlap: 1},
		jobs: jobs, ctx: context.Background(),
	}
	lb.feed(makeRGB(512, 256, 0))
	lb.feed(makeRGB(512, 256, 1))
	lb.flush()
	close(jobs)

	var n int
	rowsSeen := map[int]int{}
	for j := range jobs {
		n++
		rowsSeen[j.row]++
	}
	if n != 4 {
		t.Errorf("emitted %d tiles, want 4", n)
	}
	if rowsSeen[0] != 2 || rowsSeen[1] != 2 {
		t.Errorf("rows distribution: %v, want row0×2 + row1×2", rowsSeen)
	}
}

func TestLevelBuilderCascade(t *testing.T) {
	// L2 width 512 → L1 256 → L0 128; tile 256, overlap 0.
	jobs := make(chan encodeJob, 32)
	ctx := context.Background()
	coarsest := &levelBuilder{spec: LevelSpec{Index: 0, Width: 128, Height: 128, Cols: 1, Rows: 1, TileW: 256, TileH: 256}, jobs: jobs, ctx: ctx}
	mid := &levelBuilder{spec: LevelSpec{Index: 1, Width: 256, Height: 256, Cols: 1, Rows: 1, TileW: 256, TileH: 256}, child: coarsest, jobs: jobs, ctx: ctx}
	top := &levelBuilder{spec: LevelSpec{Index: 2, Width: 512, Height: 512, Cols: 2, Rows: 2, TileW: 256, TileH: 256}, child: mid, jobs: jobs, ctx: ctx}

	top.feed(makeRGB(512, 256, 1))
	top.feed(makeRGB(512, 256, 2))
	top.flush()
	close(jobs)

	counts := map[int]int{}
	for j := range jobs {
		counts[j.level]++
	}
	if counts[2] != 4 || counts[1] != 1 || counts[0] != 1 {
		t.Errorf("level tile counts = %v, want {2:4, 1:1, 0:1}", counts)
	}
}

func TestLevelBuilderIntermediateSkipsEmitButReduces(t *testing.T) {
	// L2 (512, emit) → L1 (256, INTERMEDIATE) → L0 (128, emit); tile 256, overlap 0.
	// The middle level must enqueue ZERO encodeJobs but still feed the coarsest.
	jobs := make(chan encodeJob, 32)
	ctx := context.Background()
	coarsest := &levelBuilder{spec: LevelSpec{Index: 0, Width: 128, Height: 128, Cols: 1, Rows: 1, TileW: 256, TileH: 256}, jobs: jobs, ctx: ctx}
	mid := &levelBuilder{spec: LevelSpec{Index: -1, Width: 256, Height: 256, Cols: 1, Rows: 1, TileW: 256, TileH: 256, Intermediate: true}, child: coarsest, jobs: jobs, ctx: ctx}
	top := &levelBuilder{spec: LevelSpec{Index: 1, Width: 512, Height: 512, Cols: 2, Rows: 2, TileW: 256, TileH: 256}, child: mid, jobs: jobs, ctx: ctx}

	top.feed(makeRGB(512, 256, 1))
	top.feed(makeRGB(512, 256, 2))
	top.flush()
	close(jobs)

	counts := map[int]int{}
	for j := range jobs {
		counts[j.level]++
	}
	if counts[1] != 4 {
		t.Errorf("top (emit) tiles = %d, want 4", counts[1])
	}
	if counts[-1] != 0 {
		t.Errorf("intermediate level emitted %d tiles, want 0", counts[-1])
	}
	if counts[0] != 1 {
		t.Errorf("coarsest (emit, fed through the intermediate) tiles = %d, want 1 (chain must still run)", counts[0])
	}
}

func TestLevelBuilderEmitRowRespectsContext(t *testing.T) {
	jobs := make(chan encodeJob) // zero-buffer: unconditional send blocks forever
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	lb := &levelBuilder{
		spec: LevelSpec{Index: 1, Width: 512, Height: 256, Cols: 2, Rows: 1, TileW: 256, TileH: 256},
		cur:  makeRGB(512, 256, 0), jobs: jobs, ctx: ctx,
	}
	done := make(chan struct{})
	go func() { lb.emitRow(0); close(done) }()
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		t.Fatalf("emitRow blocked despite canceled context")
	}
	select {
	case j := <-jobs:
		t.Errorf("unexpected encodeJob delivered: level=%d col=%d", j.level, j.col)
	default:
	}
}

// TestLevelBuilderUnevenStripHeights: a 240-row level over a 256-row
// intermediate octave over a 240-row level (a select-octave transcode of a
// source with 240 px tiles, wsitools#140). The intermediate's strips don't
// hold a whole number of its parent's half-strips; no row may be dropped, so
// the coarsest level gets every tile row, each with its own pixels.
func TestLevelBuilderUnevenStripHeights(t *testing.T) {
	const topW, topH = 960, 3840 // 16 strips of 240 rows
	jobs := make(chan encodeJob, 256)
	ctx := context.Background()
	coarsest := &levelBuilder{spec: LevelSpec{Index: 1, Width: 240, Height: 960, Cols: 1, Rows: 4, TileW: 240, TileH: 240}, jobs: jobs, ctx: ctx}
	mid := &levelBuilder{spec: LevelSpec{Index: -1, Width: 480, Height: 1920, TileW: 256, TileH: 256, Intermediate: true}, child: coarsest, jobs: jobs, ctx: ctx}
	top := &levelBuilder{spec: LevelSpec{Index: 0, Width: topW, Height: topH, Cols: 4, Rows: 16, TileW: 240, TileH: 240}, child: mid, jobs: jobs, ctx: ctx}

	// Every row y of the top level holds y/4 (low byte in R, high in G), so
	// two 2× box reductions leave row m of the coarsest level holding m.
	for y0 := 0; y0 < topH; y0 += 240 {
		strip := &RGBImage{Pix: make([]byte, topW*240*3), Stride: topW * 3, W: topW, H: 240}
		for y := 0; y < 240; y++ {
			v := (y0 + y) / 4
			for x := 0; x < topW; x++ {
				i := y*strip.Stride + x*3
				strip.Pix[i], strip.Pix[i+1] = byte(v), byte(v>>8)
			}
		}
		top.feed(strip)
	}
	top.flush()
	close(jobs)

	counts := map[int]int{}
	for j := range jobs {
		counts[j.level]++
		if j.level != 1 {
			continue
		}
		img := j.image()
		if img.H != 240 {
			t.Errorf("coarsest row %d: tile height %d, want 240", j.row, img.H)
		}
		for _, y := range []int{0, img.H - 1} {
			got := int(img.Pix[y*img.Stride]) | int(img.Pix[y*img.Stride+1])<<8
			if want := j.row*240 + y; got != want {
				t.Errorf("coarsest row %d, line %d: holds source row %d, want %d", j.row, y, got, want)
			}
		}
	}
	if counts[0] != 64 || counts[1] != 4 {
		t.Errorf("tiles per level = %v, want {0:64, 1:4}", counts)
	}
}

// TestCopyRGBBandEdges: the row-at-a-time copy fills columns outside the
// source with white and copies the rest, as the per-pixel copy did.
func TestCopyRGBBandEdges(t *testing.T) {
	src := makeRGB(10, 4, 9)
	for _, srcX := range []int{-3, 0, 4, 8, 12, -20} {
		const w, h = 6, 3
		dst := &RGBImage{Pix: make([]byte, w*h*3), Stride: w * 3, W: w, H: h}
		copyRGBBand(dst, 0, src, 1, srcX, w, h)
		for r := 0; r < h; r++ {
			for c := 0; c < w; c++ {
				want := []byte{0xFF, 0xFF, 0xFF}
				if sx := srcX + c; sx >= 0 && sx < src.W {
					i := (1+r)*src.Stride + sx*3
					want = src.Pix[i : i+3]
				}
				i := r*dst.Stride + c*3
				if got := dst.Pix[i : i+3]; got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
					t.Fatalf("srcX %d, (%d,%d): %v, want %v", srcX, c, r, got, want)
				}
			}
		}
	}
}
