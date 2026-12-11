package dicomwriter

import (
	"bytes"
	"encoding/binary"
	"math"
	"reflect"
	"testing"
)

func TestBasicOffsetTable(t *testing.T) {
	// Each entry is the previous one plus an 8-byte item header and the
	// previous frame's bytes.
	if got, want := basicOffsetTable([]int{4, 2, 6}), []uint32{0, 12, 22}; !reflect.DeepEqual(got, want) {
		t.Errorf("basicOffsetTable = %v, want %v", got, want)
	}
	if got := basicOffsetTable([]int{10}); !reflect.DeepEqual(got, []uint32{0}) {
		t.Errorf("single frame = %v, want [0]", got)
	}
	// The last frame may start at exactly MaxUint32 ...
	if got := basicOffsetTable([]int{math.MaxUint32 - 8, 2}); len(got) != 2 || got[1] != math.MaxUint32 {
		t.Errorf("frame at MaxUint32 = %v, want [0 %d]", got, uint32(math.MaxUint32))
	}
	// ... but one byte further can't be held: the table is left empty.
	if got := basicOffsetTable([]int{math.MaxUint32 - 7, 2}); got != nil {
		t.Errorf("frame past MaxUint32 = %v, want nil (empty table)", got)
	}
}

// checkBasicOffsetTable walks the encapsulated Pixel Data items of a written
// instance and checks that the Basic Offset Table holds each frame item's
// offset (WSILabs/wsitools#49). It returns the number of frames.
func checkBasicOffsetTable(t *testing.T, b []byte) int {
	t.Helper()
	pos := bytes.Index(b, []byte{0xE0, 0x7F, 0x10, 0x00, 'O', 'B', 0, 0, 0xFF, 0xFF, 0xFF, 0xFF})
	if pos < 0 {
		t.Fatal("no encapsulated Pixel Data element")
	}
	p := pos + 12
	item := func() (tag uint32, value []byte) {
		if p+8 > len(b) {
			t.Fatalf("item header at %d overruns the file", p)
		}
		tag = binary.LittleEndian.Uint32(b[p:])
		n := int(binary.LittleEndian.Uint32(b[p+4:]))
		if p+8+n > len(b) {
			t.Fatalf("item at %d overruns the file", p)
		}
		value = b[p+8 : p+8+n]
		p += 8 + n
		return tag, value
	}
	const itemTag, seqDelim = 0xE000FFFE, 0xE0DDFFFE
	tag, bot := item()
	if tag != itemTag {
		t.Fatalf("first item tag %08x, want the Basic Offset Table item", tag)
	}
	first := p
	var offsets []uint32
	for {
		start := p
		tag, _ := item()
		if tag == seqDelim {
			break
		}
		if tag != itemTag {
			t.Fatalf("tag %08x at %d, want an item", tag, start)
		}
		offsets = append(offsets, uint32(start-first))
	}
	if len(bot) == 0 {
		return len(offsets) // empty table: allowed
	}
	var got []uint32
	for i := 0; i+4 <= len(bot); i += 4 {
		got = append(got, binary.LittleEndian.Uint32(bot[i:]))
	}
	if !reflect.DeepEqual(got, offsets) {
		n := min(len(got), 8)
		t.Fatalf("Basic Offset Table %v... (%d entries) doesn't match the frame items %v... (%d)", got[:n], len(got), offsets[:min(len(offsets), 8)], len(offsets))
	}
	return len(offsets)
}

// A written VOLUME instance's Basic Offset Table points at every frame.
func TestWriteVolumeInstanceBasicOffsetTable(t *testing.T) {
	src := openDICOMFixture(t, "scan_621_grundium_dicom")
	defer src.Close()
	for level := range src.Levels() {
		grid := src.Levels()[level].Grid()
		if grid.X*grid.Y > 2000 {
			continue // keep the test small; the smaller levels have 64 and 1024 frames
		}
		var out bytes.Buffer
		if err := WriteVolumeInstance(&out, src, level, Options{}); err != nil {
			t.Fatalf("level %d: WriteVolumeInstance: %v", level, err)
		}
		if n := checkBasicOffsetTable(t, out.Bytes()); n != grid.X*grid.Y {
			t.Errorf("level %d: %d frames, want %d", level, n, grid.X*grid.Y)
		}
	}
}
