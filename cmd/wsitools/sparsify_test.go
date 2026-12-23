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

// TestJPEGDecodesRGB follows libjpeg's colorspace rule for a 3-component
// stream: JFIF, then Adobe APP14, then the component IDs.
func TestJPEGDecodesRGB(t *testing.T) {
	sof := func(a, b, c byte) []byte {
		return []byte{0xFF, 0xC0, 0, 17, 8, 0, 16, 0, 16, 3, a, 0x11, 0, b, 0x11, 0, c, 0x11, 0}
	}
	jfif := []byte{0xFF, 0xE0, 0, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0}
	adobe := func(tr byte) []byte {
		return []byte{0xFF, 0xEE, 0, 14, 'A', 'd', 'o', 'b', 'e', 0, 100, 0, 0, 0, 0, tr}
	}
	stream := func(parts ...[]byte) []byte {
		b := []byte{0xFF, 0xD8}
		for _, p := range parts {
			b = append(b, p...)
		}
		return append(b, 0xFF, 0xDA, 0, 2)
	}
	for _, c := range []struct {
		name string
		tile []byte
		rgb  bool
	}{
		{"ids 0,1,2 (Grundium DICOM)", stream(sof(0, 1, 2)), false},
		{"ids 1,2,3", stream(sof(1, 2, 3)), false},
		{"ids R,G,B", stream(sof('R', 'G', 'B')), true},
		{"Adobe transform 0 (Aperio)", stream(adobe(0), sof(0, 1, 2)), true},
		{"Adobe transform 1", stream(adobe(1), sof('R', 'G', 'B')), false},
		{"JFIF over Adobe", stream(jfif, adobe(0), sof(0, 1, 2)), false},
	} {
		if got := jpegDecodesRGB(c.tile); got != c.rgb {
			t.Errorf("%s: rgb %v, want %v", c.name, got, c.rgb)
		}
	}
}
