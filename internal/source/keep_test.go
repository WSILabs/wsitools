package source

import (
	"context"
	"image"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
)

type fakeLevel struct {
	idx  int
	size image.Point
}

func (l fakeLevel) Index() int                                   { return l.idx }
func (l fakeLevel) Size() image.Point                            { return l.size }
func (l fakeLevel) TileSize() image.Point                        { return image.Pt(256, 256) }
func (l fakeLevel) Grid() image.Point                            { return image.Pt(1, 1) }
func (l fakeLevel) Overlapping() bool                            { return false }
func (l fakeLevel) Compression() Compression                     { return CompressionJPEG }
func (l fakeLevel) TileMaxSize() int                             { return 1 }
func (l fakeLevel) TileInto(x, y int, dst []byte) (int, error)   { return 0, nil }
func (l fakeLevel) DecodedTile(x, y int) (*decoder.Image, error) { return nil, nil }

// locLevel also reports tile locations, as a file's level does.
type locLevel struct{ fakeLevel }

func (l locLevel) tileLocation(x, y int) (wsireader.TileLocation, error) {
	return wsireader.TileLocation{Offset: int64(100 * l.idx), Length: 10}, nil
}

type fakeSource struct {
	Source
	levels []Level
}

func (s fakeSource) Levels() []Level { return s.levels }

func TestKeepLevels(t *testing.T) {
	src := fakeSource{levels: []Level{
		locLevel{fakeLevel{0, image.Pt(4000, 4000)}},
		locLevel{fakeLevel{1, image.Pt(2000, 2000)}},
		fakeLevel{2, image.Pt(1000, 1000)},
		locLevel{fakeLevel{3, image.Pt(500, 500)}},
	}}
	k, err := KeepLevels(src, []int{0, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	ls := k.Levels()
	if len(ls) != 3 {
		t.Fatalf("%d levels", len(ls))
	}
	for i, want := range []int{4000, 1000, 500} {
		if ls[i].Index() != i || ls[i].Size().X != want {
			t.Errorf("level %d: index %d, width %d; want %d, %d", i, ls[i].Index(), ls[i].Size().X, i, want)
		}
	}
	// Tile locations come through from levels that have them.
	if loc, ok := TileLocationOf(ls[2], 0, 0); !ok || loc.Offset != 300 {
		t.Errorf("kept source level 3: %+v %v", loc, ok)
	}
	if _, ok := TileLocationOf(ls[1], 0, 0); ok {
		t.Error("a level without locations reports one")
	}
	if SharedLocations(context.Background(), ls[0]) != nil {
		t.Error("an unshared level reports shared locations")
	}

	for _, bad := range [][]int{nil, {1}, {0, 0}, {0, 3, 2}, {0, 4}, {0, -1}} {
		if _, err := KeepLevels(src, bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestWithTileReader(t *testing.T) {
	lvl := locLevel{fakeLevel{2, image.Pt(1000, 1000)}}
	w := WithTileReader(lvl, func(x, y int, dst []byte) (int, error) {
		return copy(dst, "body"), nil
	}, 7)
	buf := make([]byte, 8)
	if n, err := w.TileInto(0, 0, buf); err != nil || string(buf[:n]) != "body" {
		t.Errorf("TileInto: %q %v", buf[:n], err)
	}
	if w.TileMaxSize() != 7 || w.Index() != 2 {
		t.Errorf("TileMaxSize %d, Index %d", w.TileMaxSize(), w.Index())
	}
	if loc, ok := TileLocationOf(w, 0, 0); !ok || loc.Offset != 200 {
		t.Errorf("tile location lost: %+v %v", loc, ok)
	}
	if _, ok := StoredJPEGOf(w); ok {
		t.Error("a fake level reports a stored JPEG")
	}
}
