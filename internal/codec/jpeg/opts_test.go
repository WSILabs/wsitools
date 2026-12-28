//go:build !nocgo

package jpeg

import (
	"bytes"
	"encoding/base64"
	"os"
	"testing"

	"github.com/wsilabs/wsitools/internal/codec"
)

// dqtSegments is the DQT segments of a complete JPEG, as they appear.
func dqtSegments(t *testing.T, jpg []byte) []byte {
	t.Helper()
	var out []byte
	for i := 2; i+4 <= len(jpg); {
		m := jpg[i+1]
		if m == 0xDA {
			break
		}
		n := int(jpg[i+2])<<8 | int(jpg[i+3])
		if m == 0xDB {
			out = append(out, jpg[i:i+2+n]...)
		}
		i += 2 + n
	}
	return out
}

// TestEncoderSourceTables (wsitools#213): with an Aperio tile's tables and
// colorspace, a tile is encoded the way the source's were: the same DQT,
// components R, G, B on table 0, and an Adobe marker unless adobe=false.
func TestEncoderSourceTables(t *testing.T) {
	src, err := os.ReadFile("../jpegxl/testdata/aperio.jpg")
	if err != nil {
		t.Fatal(err)
	}
	dqt := dqtSegments(t, src)
	if len(dqt) == 0 {
		t.Fatal("no DQT in aperio.jpg")
	}
	knobs := map[string]string{"colorspace": "rgb", "dqt": base64.RawURLEncoding.EncodeToString(dqt), "tq": "000"}
	e, err := New(codec.LevelGeometry{TileWidth: 16, TileHeight: 16}, codec.Quality{Knobs: knobs})
	if err != nil {
		t.Fatal(err)
	}
	if e.TIFFPhotometric() != codec.PhotometricRGB {
		t.Errorf("photometric %d, want RGB", e.TIFFPhotometric())
	}
	rgb := bytes.Repeat([]byte{200, 120, 160}, 16*16)
	jpg, err := e.EncodeStandalone(rgb, 16, 16)
	if err != nil {
		t.Fatal(err)
	}
	if got := dqtSegments(t, jpg); !bytes.Equal(tablesOnly(got), tablesOnly(dqt)) {
		t.Errorf("tables differ from the source's:\n got % x\nwant % x", got, dqt)
	}
	if !bytes.Contains(jpg, []byte("Adobe")) {
		t.Error("no Adobe marker")
	}
	sof := bytes.Index(jpg, []byte{0xFF, 0xC0})
	if sof < 0 || !bytes.Equal([]byte{jpg[sof+10], jpg[sof+13], jpg[sof+16]}, []byte("RGB")) {
		t.Errorf("components aren't R, G, B")
	}
	if tq := []byte{jpg[sof+12], jpg[sof+15], jpg[sof+18]}; !bytes.Equal(tq, []byte{0, 0, 0}) {
		t.Errorf("components' tables %v, want 0, 0, 0", tq)
	}
	// The level header carries the same tables.
	if got := dqtSegments(t, e.LevelHeader()); !bytes.Equal(tablesOnly(got), tablesOnly(dqt)) {
		t.Error("the level header's tables differ from the source's")
	}

	knobs["adobe"] = "false"
	e2, err := New(codec.LevelGeometry{}, codec.Quality{Knobs: knobs})
	if err != nil {
		t.Fatal(err)
	}
	jpg2, err := e2.EncodeStandalone(rgb, 16, 16)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(jpg2, []byte("Adobe")) {
		t.Error("an Adobe marker with adobe=false")
	}

	for _, bad := range []map[string]string{
		{"colorspace": "cmyk"},
		{"dqt": "!!"},
		{"dqt": base64.RawURLEncoding.EncodeToString(dqt), "tq": "011"}, // table 1 isn't given
	} {
		if _, err := New(codec.LevelGeometry{}, codec.Quality{Knobs: bad}); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

// tablesOnly is DQT segments' tables, whatever segments they come in (one
// segment of several tables or one per table).
func tablesOnly(dqt []byte) []byte {
	var out []byte
	for len(dqt) >= 4 {
		n := int(dqt[2])<<8 | int(dqt[3])
		out = append(out, dqt[4:2+n]...)
		dqt = dqt[2+n:]
	}
	return out
}
