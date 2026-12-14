package streamwriter

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"

	"github.com/wsilabs/wsitools/internal/tiff/tileorder"
)

// TestTileOrderPlacement (wsitools#84): with a reordering strategy, each tile
// is recorded at its own grid position (TileOffsets is raster-indexed) while
// the tile data sits in the file in strategy order. A row-major producer with a
// tiny reorder capacity forces most tiles through the spill, the path that used
// to deadlock.
func TestTileOrderPlacement(t *testing.T) {
	const tw, th, gx, gy = 16, 16, 7, 5
	body := func(x, y int) []byte { return bytes.Repeat([]byte{byte(y*gx + x + 1)}, tw*th*3) }
	for _, order := range []tileorder.OrderStrategy{tileorder.RowMajor, tileorder.HilbertCurve, tileorder.Morton} {
		t.Run(order.Name(), func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "out.tiff")
			w, err := Create(out, Options{ToolsVersion: "test", DefaultReorderCapacity: 2})
			if err != nil {
				t.Fatal(err)
			}
			defer w.Abort()
			h, err := w.AddLevel(LevelSpec{
				ImageWidth: tw * gx, ImageHeight: th * gy, TileWidth: tw, TileHeight: th,
				Compression: 1, Photometric: 2, SamplesPerPixel: 3, BitsPerSample: []uint16{8, 8, 8},
				WSIImageType: "pyramid", Order: order,
			})
			if err != nil {
				t.Fatal(err)
			}
			for y := 0; y < gy; y++ {
				for x := 0; x < gx; x++ {
					if err := h.WriteTile(uint32(x), uint32(y), body(x, y)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := w.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if m, _ := filepath.Glob(filepath.Join(dir, "*.reorder")); len(m) != 0 {
				t.Errorf("reorder spills left behind: %v", m)
			}

			sl, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatal(err)
			}
			defer sl.Close()
			lv := sl.Levels()[0]
			offs := map[[2]int]int64{}
			for p, r := range lv.TileLocations(context.Background()) {
				if r.Err != nil {
					t.Fatalf("TileLocation %v: %v", p, r.Err)
				}
				offs[[2]int{p.X, p.Y}] = r.Location.Offset
			}
			for y := 0; y < gy; y++ {
				for x := 0; x < gx; x++ {
					got, err := lv.Tile(x, y)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(got, body(x, y)) {
						t.Fatalf("tile (%d,%d) holds tile %d's bytes", x, y, int(got[0])-1)
					}
				}
			}
			prev := int64(-1)
			for i := uint32(0); i < gx*gy; i++ {
				x, y := order.IndexToXY(i, gx, gy)
				off := offs[[2]int{int(x), int(y)}]
				if off <= prev {
					t.Fatalf("tile data not in %s order at index %d", order.Name(), i)
				}
				prev = off
			}
		})
	}
}
