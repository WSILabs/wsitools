package blanktile

import (
	"bytes"
	"compress/zlib"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"
	_ "github.com/wsilabs/wsireader/formats/all"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/codec/jpeg"
)

var colors = []RGB{{255, 255, 255}, {243, 243, 243}, {203, 193, 180}, {0, 0, 0}, {30, 200, 90}}

// decodeJPEG decodes a standalone JPEG through wsireader's decoder.
func decodeJPEG(t *testing.T, b []byte) *decoder.Image {
	t.Helper()
	f, ok := decoder.Get("jpeg")
	if !ok {
		t.Skip("no JPEG decoder in this build")
	}
	d := f.New()
	defer d.Close()
	img, err := d.Decode(b, decoder.DecodeOptions{Format: decoder.RGB8})
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return img
}

// checkUniform fails unless every pixel of img is within tol of c.
func checkUniform(t *testing.T, img *decoder.Image, w, h int, c RGB, tol int) {
	t.Helper()
	if img.Width != w || img.Height != h {
		t.Fatalf("decoded %dx%d, want %dx%d", img.Width, img.Height, w, h)
	}
	worst := 0
	for y := range h {
		row := img.Pix[y*img.Stride:]
		for x := range w {
			for k := range 3 {
				worst = max(worst, abs(int(row[3*x+k])-int(c[k])))
			}
		}
	}
	if worst > tol {
		p := img.Pix[:3]
		t.Fatalf("color %v: a pixel is off by %d (> %d); first pixel %v", c, worst, tol, p)
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// splice joins a tables stream and an abbreviated tile into one stream.
func splice(tables, body []byte) []byte {
	out := append([]byte{}, tables[:len(tables)-2]...) // drop EOI
	return append(out, body[2:]...)                    // drop SOI
}

// sosAt is the offset of the SOS marker in a JPEG stream's header.
func sosAt(t *testing.T, b []byte) int {
	t.Helper()
	for i := 2; i+3 < len(b); {
		if b[i] != 0xFF {
			t.Fatalf("no marker at %d", i)
		}
		if b[i+1] == 0xDA {
			return i
		}
		i += 2 + (int(b[i+2])<<8 | int(b[i+3]))
	}
	t.Fatal("no SOS")
	return 0
}

// TestJPEGFromEncoder builds blank tiles framed like wsitools' own JPEG
// tiles, abbreviated (with the level's tables) and standalone, for each
// chroma subsampling, and checks they decode to the color.
func TestJPEGFromEncoder(t *testing.T) {
	const w, h = 240, 256 // not a multiple of every MCU size
	px := make([]byte, w*h*3)
	for i := range px {
		px[i] = byte(i * 7 % 251) // busy content, so the sample isn't blank already
	}
	for _, sub := range []string{"420", "422", "440", "444"} {
		enc, err := jpeg.New(codec.LevelGeometry{TileWidth: w, TileHeight: h},
			codec.Quality{Knobs: map[string]string{"q": "90", "subsampling": sub}})
		if err != nil {
			t.Fatal(err)
		}
		body, err := enc.EncodeTile(px, w, h, nil)
		if err != nil {
			t.Fatal(err)
		}
		standalone, err := enc.EncodeStandalone(px, w, h)
		if err != nil {
			t.Fatal(err)
		}
		tables := enc.LevelHeader()
		for _, c := range colors {
			blank, err := JPEG(body, tables, false, c)
			if err != nil {
				t.Fatalf("%s abbreviated: %v", sub, err)
			}
			if !bytes.Equal(blank[:sosAt(t, blank)], body[:sosAt(t, body)]) {
				t.Fatalf("%s: the blank tile's header differs from the sample's", sub)
			}
			checkUniform(t, decodeJPEG(t, splice(tables, blank)), w, h, c, 2)

			blank, err = JPEG(standalone, nil, false, c)
			if err != nil {
				t.Fatalf("%s standalone: %v", sub, err)
			}
			checkUniform(t, decodeJPEG(t, blank), w, h, c, 2)
			if len(blank) > len(standalone)/10 {
				t.Errorf("%s: blank tile is %d bytes, the busy tile %d", sub, len(blank), len(standalone))
			}
		}
	}
}

// TestJPEGRestartInterval adds a restart interval to a sample's header:
// the blank tile must carry RST markers where a decoder expects them.
func TestJPEGRestartInterval(t *testing.T) {
	const w, h = 256, 256
	enc, err := jpeg.New(codec.LevelGeometry{TileWidth: w, TileHeight: h}, codec.Quality{})
	if err != nil {
		t.Fatal(err)
	}
	px := make([]byte, w*h*3)
	standalone, err := enc.EncodeStandalone(px, w, h)
	if err != nil {
		t.Fatal(err)
	}
	for _, ri := range []int{1, 3, 7, 64} {
		s := sosAt(t, standalone)
		sample := append(append(append([]byte{}, standalone[:s]...), 0xFF, 0xDD, 0, 4, byte(ri>>8), byte(ri)), standalone[s:]...)
		blank, err := JPEG(sample, nil, false, RGB{203, 193, 180})
		if err != nil {
			t.Fatal(err)
		}
		if n := bytes.Count(blank, []byte{0xFF, 0xD0}); n == 0 {
			t.Fatalf("ri=%d: no RST0 marker", ri)
		}
		checkUniform(t, decodeJPEG(t, blank), w, h, RGB{203, 193, 180}, 2)
	}
}

func TestJPEGUnsupported(t *testing.T) {
	// A progressive frame header.
	sample := []byte{0xFF, 0xD8, 0xFF, 0xC2, 0, 11, 8, 0, 16, 0, 16, 1, 1, 0x11, 0}
	if _, err := JPEG(sample, nil, false, RGB{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("progressive: err = %v, want ErrUnsupported", err)
	}
	if _, err := JPEG([]byte{1, 2, 3}, nil, false, RGB{}); err == nil {
		t.Fatal("garbage: no error")
	}
}

func TestRaw(t *testing.T) {
	const w, h = 16, 8
	c := RGB{203, 193, 180}
	want := make([]byte, w*h*3)
	for i := 0; i < len(want); i += 3 {
		want[i], want[i+1], want[i+2] = c[0], c[1], c[2]
	}
	b, err := Raw(1, 0, w, h, c)
	if err != nil || !bytes.Equal(b, want) {
		t.Fatalf("none: %v", err)
	}
	for _, pred := range []int{1, 2} {
		b, err := Raw(8, pred, w, h, c)
		if err != nil {
			t.Fatal(err)
		}
		zr, err := zlib.NewReader(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		if pred == 2 { // undo horizontal differencing
			for y := range h {
				row := got[y*w*3 : (y+1)*w*3]
				for i := 3; i < len(row); i++ {
					row[i] += row[i-3]
				}
			}
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("deflate predictor %d: wrong pixels", pred)
		}
		if _, err := Raw(5, pred, w, h, c); err != nil {
			t.Fatalf("lzw predictor %d: %v", pred, err)
		}
	}
	if _, err := Raw(1, 2, w, h, c); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("none with predictor 2: err = %v", err)
	}
	if _, err := Raw(33003, 0, w, h, c); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("JPEG 2000: err = %v", err)
	}
}

// TestJPEGFixtures builds blank tiles framed like real scanners' tiles:
// from a stored tile body with the level's JPEGTables (tag 347) where the
// level has them, and from the standalone tile wsireader assembles. The
// body's blank tile is checked through wsireader's own splice of tables
// into a body (the bytes between the body's scan header and the tile's).
func TestJPEGFixtures(t *testing.T) {
	dir := os.Getenv("WSI_TOOLS_TESTDIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "sample_files")
	}
	slides := []string{
		"svs/CMU-1-Small-Region.svs", // Aperio: tag 347, RGB components, APP14 spliced
		"svs/scan_620_.svs",
		"generic-tiff/CMU-1.tiff",
		"ndpi/CMU-1.ndpi",
		"philips-tiff/Philips-1.tiff",
		"scn/Leica-1.scn",
		"bif/Ventana-1.bif",
		"ome-tiff/CMU-1-Small-Region.ome.tiff",
		"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff",
		"dicom/Leica-4",
		"dicom/scan_621_grundium_dicom",
	}
	ran := 0
	for _, rel := range slides {
		p := filepath.Join(dir, rel)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		ran++
		t.Run(rel, func(t *testing.T) {
			s, err := wsireader.OpenFile(p)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			for i := range s.Default().Levels {
				l := &s.Default().Levels[i]
				if l.Compression != wsireader.CompressionJPEG {
					continue
				}
				tile, err := l.Tile(0, 0)
				if err != nil {
					t.Fatalf("level %d: %v", i, err)
				}
				dec := decodeJPEG(t, tile)
				w, h := dec.Width, dec.Height
				rgb := standaloneRGB(tile)
				for _, c := range colors {
					blank, err := JPEG(tile, nil, rgb, c)
					if err != nil {
						t.Fatalf("level %d standalone: %v", i, err)
					}
					checkUniform(t, decodeJPEG(t, blank), w, h, c, 3)
				}

				var tables []byte
				if tags, ok := l.TIFFTags(); ok {
					if tg, ok := tags.Tag(347); ok {
						tables = tg.Raw
					}
				}
				buf := make([]byte, l.TileBodyMaxSize())
				n, err := l.TileBodyInto(0, 0, buf)
				if err != nil {
					t.Fatalf("level %d body: %v", i, err)
				}
				body := buf[:n]
				if bytes.Equal(body, tile) {
					continue // the level stores standalone tiles
				}
				// wsireader inserts its prefix right before the scan header.
				bs, ts := sosAt(t, body), sosAt(t, tile)
				inserted := tile[bs:ts]
				if !bytes.Equal(tile[:bs], body[:bs]) || !bytes.Equal(tile[ts:], body[bs:]) {
					t.Fatalf("level %d: tile isn't body + prefix at the scan header", i)
				}
				for _, c := range colors {
					// The stored body has no APP14: its components are what
					// the level's photometric says, which wsireader's splice
					// turns into the standalone tile's marker.
					blank, err := JPEG(body, tables, rgb, c)
					if err != nil {
						t.Fatalf("level %d body: %v", i, err)
					}
					s := sosAt(t, blank)
					joined := append(append(append([]byte{}, blank[:s]...), inserted...), blank[s:]...)
					checkUniform(t, decodeJPEG(t, joined), w, h, c, 3)
				}
			}
		})
	}
	if ran == 0 {
		t.Skip("no fixtures under " + dir)
	}
}

// standaloneRGB reports whether a standalone JPEG's components are R, G, B,
// as libjpeg decides: an Adobe APP14 marker's transform 0, else component
// IDs 'R','G','B'.
func standaloneRGB(b []byte) bool {
	ids := false
	for i := 2; i+3 < len(b) && b[i] == 0xFF; {
		m := b[i+1]
		ln := int(b[i+2])<<8 | int(b[i+3])
		seg := b[i+4 : min(i+2+ln, len(b))]
		switch {
		case m == 0xEE && len(seg) >= 12 && string(seg[:5]) == "Adobe":
			return seg[11] == 0
		case (m == 0xC0 || m == 0xC1) && len(seg) >= 15 && seg[5] == 3:
			ids = seg[6] == 'R' && seg[9] == 'G' && seg[12] == 'B'
		case m == 0xDA:
			return ids
		}
		i += 2 + ln
	}
	return ids
}
