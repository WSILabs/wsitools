package main

import (
	"testing"

	"github.com/wsilabs/wsitools/internal/sparsify"
)

func TestParseRGB(t *testing.T) {
	if c, err := parseRGB("243, 242,0"); err != nil || c != [3]uint8{243, 242, 0} {
		t.Errorf("parseRGB: %v %v", c, err)
	}
	for _, bad := range []string{"", "1,2", "1,2,3,4", "1,2,256", "-1,2,3", "a,b,c"} {
		if _, err := parseRGB(bad); err == nil {
			t.Errorf("parseRGB(%q) accepted", bad)
		}
	}
}

// TestSparsifyMap draws each kind of tile with its own character.
func TestSparsifyMap(t *testing.T) {
	d := sparsify.NewGrid(4, 2)
	for _, i := range []int{1, 2, 3, 5} {
		d.Bits[i] = true
	}
	filled := sparsify.NewGrid(4, 2)
	filled.Bits[6] = true
	p := &sparsify.Plan{
		Levels:  []sparsify.Level{{Dropped: d}},
		Rescued: []sparsify.TileCheck{{X: 0, Y: 1}},
		Filled:  filled,
	}
	got := sparsifyMap(p)
	want := []string{"m...", "r.fm"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("map %q, want %q", got, want)
	}
}
