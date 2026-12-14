package bifwriter

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsitools/internal/source"
)

// TestWritePyramidRowMajorAndOpens: WritePyramid emits a BIF that opens as bif
// and stores each level's tiles ROW-MAJOR: the bytes at TILE_OFFSETS[row*cols+col]
// are the source's tile (col,row), as on a real DP 200 (Ventana-1.bif's own
// <Frame> nodes) and as bio-formats/QuPath expect. Uses the source's real level(s) plus
// a tiny synthetic overview.
func TestWritePyramidRowMajorAndOpens(t *testing.T) {
	src, err := source.Open(filepath.Join(fixtureDir(t), "svs", "CMU-1-Small-Region.svs"))
	if err != nil {
		t.Skipf("open source: %v", err)
	}
	defer src.Close()
	lvl := src.Levels()[0]

	ov := Overview{W: 4, H: 4, RGB: make([]byte, 4*4*3)}
	levels := []PyramidLevel{{Src: FromLevel(lvl), Mag: 20}}

	out := filepath.Join(t.TempDir(), "pyr.bif")
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := WritePyramid(f, levels, ov, IScanMeta{Magnification: 20, ScanRes: 0.499}, nil); err != nil {
		f.Close()
		t.Fatalf("WritePyramid: %v", err)
	}
	f.Close()

	got, err := source.Open(out)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer got.Close()
	if got.Format() != "bif" {
		t.Fatalf("detected %q, want bif", got.Format())
	}

	// Reader-independent row-major placement check on the level-0 pyramid IFD.
	bl := parseBIFLevel(t, out)
	cols := ceilDivT(lvl.Size().X, lvl.TileSize().X)
	rows := ceilDivT(lvl.Size().Y, lvl.TileSize().Y)
	if bl.tw != lvl.TileSize().X || bl.th != lvl.TileSize().Y {
		t.Fatalf("tile size %dx%d != source %dx%d", bl.tw, bl.th, lvl.TileSize().X, lvl.TileSize().Y)
	}
	if len(bl.tileBytes) != cols*rows {
		t.Fatalf("tile count %d != %d", len(bl.tileBytes), cols*rows)
	}
	buf := make([]byte, lvl.TileMaxSize())
	for row := 0; row < rows; row++ {
		for col := 0; col < cols; col++ {
			n, err := lvl.TileInto(col, row, buf)
			if err != nil {
				t.Fatalf("source TileInto(%d,%d): %v", col, row, err)
			}
			if !bytes.Equal(bl.tileBytes[row*cols+col], buf[:n]) {
				t.Fatalf("level-0 tile (%d,%d) not at row-major index %d", col, row, row*cols+col)
			}
		}
	}
}

func TestWritePyramidRejectsBadOverview(t *testing.T) {
	levels := []PyramidLevel{{Src: fakeLevel{}, Mag: 40}}
	var w bufAt
	err := WritePyramid(&w, levels, Overview{W: 4, H: 4, RGB: []byte{1, 2, 3}}, IScanMeta{}, nil)
	if err == nil {
		t.Fatal("expected error for mismatched overview RGB length")
	}
}

func TestWritePyramidRejectsNoLevels(t *testing.T) {
	var w bufAt
	if err := WritePyramid(&w, nil, Overview{}, IScanMeta{}, nil); err == nil {
		t.Fatal("expected error for zero levels")
	}
}

// TestWritePyramidProbability (wsitools#13): Overview.Probability is written as
// IFD 1 "Probability_Image" (LZW, multi-strip) and reads back through wsireader
// as the "probability" associated image with exactly the written pixels; the
// chain still reaches the pyramid. Without it there's no such image.
func TestWritePyramidProbability(t *testing.T) {
	src, err := source.Open(filepath.Join(fixtureDir(t), "svs", "CMU-1-Small-Region.svs"))
	if err != nil {
		t.Skipf("open source: %v", err)
	}
	defer src.Close()
	const w, h = 40, 150 // 3 strips of 64 rows
	prob := make([]byte, w*h)
	for i := range prob {
		prob[i] = byte(i * 7 % 256)
	}
	for _, withProb := range []bool{true, false} {
		ov := Overview{W: w, H: h, RGB: make([]byte, w*h*3)}
		if withProb {
			ov.Probability = prob
		}
		out := filepath.Join(t.TempDir(), "p.bif")
		f, err := os.Create(out)
		if err != nil {
			t.Fatal(err)
		}
		err = WritePyramid(f, []PyramidLevel{{Src: FromLevel(src.Levels()[0]), Mag: 20}}, ov, IScanMeta{Magnification: 20, ScanRes: 0.5}, nil)
		f.Close()
		if err != nil {
			t.Fatalf("WritePyramid: %v", err)
		}
		got, err := source.Open(out)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		if n := len(got.Levels()); n != 1 {
			t.Errorf("withProb=%v: %d pyramid levels, want 1", withProb, n)
		}
		var pa source.AssociatedImage
		for _, a := range got.Associated() {
			if a.Type() == "probability" {
				pa = a
			}
		}
		if !withProb {
			if pa != nil {
				t.Error("probability image present without Overview.Probability")
			}
			got.Close()
			continue
		}
		if pa == nil {
			got.Close()
			t.Fatal("no probability associated image")
		}
		di, err := pa.Decode(decoder.DecodeOptions{Format: decoder.PixelFormatRGB})
		got.Close()
		if err != nil {
			t.Fatalf("decode probability: %v", err)
		}
		if di.Width != w || di.Height != h {
			t.Fatalf("probability %dx%d, want %dx%d", di.Width, di.Height, w, h)
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if v := di.Pix[y*di.Stride+x*3]; v != prob[y*w+x] {
					t.Fatalf("probability px (%d,%d) = %d, want %d", x, y, v, prob[y*w+x])
				}
			}
		}
	}
}
