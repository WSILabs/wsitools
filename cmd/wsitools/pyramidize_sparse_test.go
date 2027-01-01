package main

import (
	"testing"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/retile"
	"github.com/wsilabs/wsitools/internal/sparsify"
)

func TestSparsifyBackground(t *testing.T) {
	for _, c := range []struct {
		rec  string
		want [3]uint8
		ok   bool
	}{
		{"wsitools/0.52.0 sparsify mask=detector threshold=8.0 margin=0 check=all min-object=40um2 background=249,248,247", [3]uint8{249, 248, 247}, true},
		{"wsitools/0.52.0 sparsify mask=supplied background=0,0,0 rect=1,2,3,4", [3]uint8{}, true},
		{"wsitools/0.52.0 sparsify mask=supplied background=256,0,0", [3]uint8{}, false},
		{"", [3]uint8{}, false},
	} {
		got, ok := sparsifyBackground(c.rec)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%q: %v, %v; want %v, %v", c.rec, got, ok, c.want, c.ok)
		}
	}
}

// TestPyrSparsePaint: only the dropped level-0 tiles are painted, clipped
// to the strip and the level's edge.
func TestPyrSparsePaint(t *testing.T) {
	g := sparsify.NewGrid(3, 2) // 3x2 tiles of 4x4 over a 10x7 level
	g.Set(1, 0, true)
	g.Set(2, 1, true)
	s := &pyrSparse{l0: g, size: wsireader.Size{W: 10, H: 7}, tile: wsireader.Size{W: 4, H: 4}, bg: [3]uint8{7, 8, 9}}
	// A strip of rows 2..5 (it crosses the tile-row boundary at 4).
	strip := &retile.RGBImage{W: 10, H: 4, Stride: 30, Pix: make([]byte, 120)}
	s.paint(strip, 2)
	for y := range strip.H {
		for x := range strip.W {
			ly := y + 2
			want := (x/4 == 1 && ly/4 == 0) || (x/4 == 2 && ly/4 == 1)
			got := strip.Pix[y*30+x*3] == 7 && strip.Pix[y*30+x*3+1] == 8 && strip.Pix[y*30+x*3+2] == 9
			zero := strip.Pix[y*30+x*3] == 0
			if want != got || (!want && !zero) {
				t.Errorf("(%d,%d): painted %v, want %v", x, ly, got, want)
			}
		}
	}
}

// TestPyrSparseDropped: a rebuilt level drops a tile only over dropped
// level-0 tiles, by the written size, and a grid that doesn't match the
// level's is an error.
func TestPyrSparseDropped(t *testing.T) {
	g := sparsify.NewGrid(4, 2)
	for x := range 2 {
		for y := range 2 {
			g.Set(x, y, true) // the left half
		}
	}
	g.Set(3, 0, true)
	s := &pyrSparse{l0: g, size: wsireader.Size{W: 16, H: 8}, tile: wsireader.Size{W: 4, H: 4}}
	chain := retile.ComputeLevels(s.size, 4, 4, 0, 2, 2)
	chain[0].Intermediate = true
	drop, err := s.dropped(chain)
	if err != nil {
		t.Fatal(err)
	}
	// Level 1 is 8x4: 2x1 tiles, each over 2x2 level-0 tiles.
	if !drop(1, 0, 0) || drop(1, 1, 0) {
		t.Errorf("level 1: dropped %v %v, want true false", drop(1, 0, 0), drop(1, 1, 0))
	}
	chain[1].Cols = 5
	if _, err := s.dropped(chain); err == nil {
		t.Error("a mismatched grid passed")
	}
}

func TestJoinProvenance(t *testing.T) {
	sp := "wsitools/0.52.0 sparsify mask=supplied background=1,2,3"
	dp := "wsitools/0.52.0 depyramidize kept=0 dropped=1:8x8/4/jpeg"
	j := joinProvenance(sp, "", dp)
	if j != sp+" | "+dp {
		t.Fatalf("joined %q", j)
	}
	if got := provenanceIn(j, "sparsify"); got != sp {
		t.Errorf("sparsify's record read back as %q", got)
	}
	if got := provenanceIn(j, "depyramidize"); got != dp {
		t.Errorf("depyramidize's record read back as %q", got)
	}
	if joinProvenance("", dp) != dp {
		t.Error("an empty record added a separator")
	}
}
