package bifwriter

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// fakeLevel is a tiny in-memory TileSource: a 2x2 tile grid of distinct
// 1-byte "tiles" (not real JPEG: these tests check structure and tags, not
// decodability; TestWritePyramidRowMajorAndOpens uses real tiles).
type fakeLevel struct{}

func (fakeLevel) SizeW() int       { return 3 }
func (fakeLevel) SizeH() int       { return 3 }
func (fakeLevel) TileW() int       { return 2 }
func (fakeLevel) TileH() int       { return 2 }
func (fakeLevel) TileMaxSize() int { return 1 }
func (fakeLevel) TileInto(x, y int, dst []byte) (int, error) {
	dst[0] = byte(10*y + x) // encodes (col,row) so we can locate it in the file
	return 1, nil
}

// bufAt is an in-memory io.WriterAt backing.
type bufAt struct{ b []byte }

func (w *bufAt) WriteAt(p []byte, off int64) (int, error) {
	end := int(off) + len(p)
	if end > len(w.b) {
		w.b = append(w.b, make([]byte, end-len(w.b))...)
	}
	copy(w.b[off:], p)
	return len(p), nil
}

// pyramidTags returns, for each pyramid (level=) IFD of a BigTIFF BIF in w,
// its tag entries as tag -> {type, count, value-or-offset}.
func pyramidTags(t *testing.T, f []byte) []map[uint16][3]uint64 {
	t.Helper()
	var out []map[uint16][3]uint64
	for off := binary.LittleEndian.Uint64(f[8:]); off != 0; {
		n := binary.LittleEndian.Uint64(f[off:])
		e := map[uint16][3]uint64{}
		p := off + 8
		for i := uint64(0); i < n; i++ {
			e[binary.LittleEndian.Uint16(f[p:])] = [3]uint64{
				uint64(binary.LittleEndian.Uint16(f[p+2:])),
				binary.LittleEndian.Uint64(f[p+4:]),
				binary.LittleEndian.Uint64(f[p+12:]),
			}
			p += 20
		}
		if d := e[270]; d[1] > 0 && bytes.HasPrefix(f[d[2]:d[2]+d[1]], []byte("level=")) {
			out = append(out, e)
		}
		off = binary.LittleEndian.Uint64(f[p:])
	}
	return out
}

// TestWritePyramidAssembles: structural assembly with fake tiles: BigTIFF, the
// <iScan> and <EncodeInfo> markers, and the DP 200 default color tags
// (YCbCr, 2x2 subsampling, no ICC) when a level doesn't set them.
func TestWritePyramidAssembles(t *testing.T) {
	var w bufAt
	ov := Overview{W: 2, H: 2, RGB: make([]byte, 2*2*3)}
	if err := WritePyramid(&w, []PyramidLevel{{Src: fakeLevel{}, Mag: 40}}, ov, IScanMeta{Magnification: 40, ScanRes: 0.25}, nil); err != nil {
		t.Fatalf("WritePyramid: %v", err)
	}
	if !bytes.HasPrefix(w.b, []byte{0x49, 0x49, 0x2B, 0x00}) {
		t.Errorf("output is not little-endian BigTIFF: % x", w.b[:8])
	}
	for _, m := range []string{"<iScan", "<EncodeInfo"} {
		if !bytes.Contains(w.b, []byte(m)) {
			t.Errorf("output missing %s marker", m)
		}
	}
	levels := pyramidTags(t, w.b)
	if len(levels) != 1 {
		t.Fatalf("got %d pyramid IFDs, want 1", len(levels))
	}
	if got := levels[0][262][2] & 0xFFFF; got != 6 {
		t.Errorf("default Photometric = %d, want 6 (YCbCr)", got)
	}
	if got := levels[0][530][2] & 0xFFFFFFFF; got != 2|2<<16 {
		t.Errorf("default YCbCrSubSampling = %#x, want 2,2", got)
	}
	if _, ok := levels[0][34675]; ok {
		t.Error("ICC profile written without one being set")
	}
}

// TestWritePyramidColorTags (wsitools#14): each level's Photometric and
// YCbCrSubSampling come from its PyramidLevel (they must describe the copied
// tiles), and the ICC profile is written as tag 34675 (UNDEFINED) on the level
// that carries it: level 0, as on a DP 200.
func TestWritePyramidColorTags(t *testing.T) {
	icc := []byte("fake ICC profile bytes")
	var w bufAt
	ov := Overview{W: 2, H: 2, RGB: make([]byte, 2*2*3)}
	err := WritePyramid(&w, []PyramidLevel{
		{Src: fakeLevel{}, Mag: 40, Photometric: 2, YCbCrSubSampling: [2]uint16{1, 1}, ICCProfile: icc},
		{Src: fakeLevel{}, Mag: 20, Photometric: 6, YCbCrSubSampling: [2]uint16{2, 1}},
	}, ov, IScanMeta{Magnification: 40, ScanRes: 0.25}, nil)
	if err != nil {
		t.Fatalf("WritePyramid: %v", err)
	}
	levels := pyramidTags(t, w.b)
	if len(levels) != 2 {
		t.Fatalf("got %d pyramid IFDs, want 2", len(levels))
	}
	for i, want := range []struct{ photo, sub uint64 }{{2, 1 | 1<<16}, {6, 2 | 1<<16}} {
		if got := levels[i][262][2] & 0xFFFF; got != want.photo {
			t.Errorf("level %d Photometric = %d, want %d", i, got, want.photo)
		}
		if got := levels[i][530][2] & 0xFFFFFFFF; got != want.sub {
			t.Errorf("level %d YCbCrSubSampling = %#x, want %#x", i, got, want.sub)
		}
	}
	e, ok := levels[0][34675]
	if !ok {
		t.Fatal("level 0: no ICC profile tag")
	}
	if e[0] != 7 || !bytes.Equal(w.b[e[2]:e[2]+e[1]], icc) {
		t.Errorf("level 0 ICC tag type %d / bytes differ, want UNDEFINED with the profile", e[0])
	}
	if _, ok := levels[1][34675]; ok {
		t.Error("level 1 carries an ICC profile; only level 0 should")
	}
}
