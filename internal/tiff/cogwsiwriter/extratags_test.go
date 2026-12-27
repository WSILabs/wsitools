package cogwsiwriter_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/tiff"
	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

// TestLevelExtraTags: a level's ExtraTags are written on its IFD, inline
// or external, in classic TIFF and BigTIFF, within the layout's reserve.
func TestLevelExtraTags(t *testing.T) {
	big := bytes.Repeat([]byte{0xAB, 0xCD, 0xEF}, 401) // external, odd length
	small := []byte{1, 2, 3}                           // inline
	for _, c := range []struct {
		name string
		mode cogwsiwriter.BigTIFFMode
	}{{"classic", cogwsiwriter.BigTIFFOff}, {"bigtiff", cogwsiwriter.BigTIFFOn}} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "x.tiff")
			w, err := cogwsiwriter.Create(out, cogwsiwriter.Options{ToolsVersion: "test", BigTIFF: c.mode})
			if err != nil {
				t.Fatal(err)
			}
			defer w.Abort()
			h, err := w.AddLevel(cogwsiwriter.LevelSpec{
				ImageWidth: 8, ImageHeight: 8, TileWidth: 8, TileHeight: 8,
				Compression: 1, Photometric: 2, SamplesPerPixel: 3,
				BitsPerSample: []uint16{8, 8, 8}, IsL0: true,
				ExtraTags: []tiff.RawTag{
					{Tag: tiff.TagWSISourceJPEGTables, Type: tiff.TypeUNDEFINED, Value: big},
					{Tag: tiff.TagWSISourceTilePrefix, Type: tiff.TypeUNDEFINED, Value: small},
					{Tag: tiff.TagWSISourcePhotometric, Type: tiff.TypeSHORT, Value: []uint16{6}},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := h.WriteTile(0, 0, make([]byte, 8*8*3)); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			s, err := wsireader.OpenFile(out)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			tags, ok := s.Default().Levels[0].TIFFTags()
			if !ok {
				t.Fatal("no TIFF tags")
			}
			for _, want := range []struct {
				tag uint16
				raw []byte
			}{{tiff.TagWSISourceJPEGTables, big}, {tiff.TagWSISourceTilePrefix, small}} {
				if g, ok := tags.Tag(want.tag); !ok || !bytes.Equal(g.Raw, want.raw) {
					t.Errorf("tag %d: %d bytes, want %d", want.tag, len(g.Raw), len(want.raw))
				}
			}
			if g, ok := tags.Tag(tiff.TagWSISourcePhotometric); !ok {
				t.Error("no tag 65090")
			} else if v, ok := g.Uints(); !ok || len(v) != 1 || v[0] != 6 {
				t.Errorf("tag 65090 = %v", v)
			}
		})
	}
}
