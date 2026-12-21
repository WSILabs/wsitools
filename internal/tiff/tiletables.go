package tiff

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// TileTable is one tiled IFD's TileOffsets and TileByteCounts, as stored.
type TileTable struct {
	IFDOffset uint64
	Offsets   []uint64
	Counts    []uint64
	// OffsetsAt and CountsAt are where each array's values sit in the file
	// (in the IFD entry when they fit there), each value OffsetsSize and
	// CountsSize bytes (2, 4 or 8), for patching a table in place.
	OffsetsAt, CountsAt     uint64
	OffsetsSize, CountsSize int
}

// ReadTileTables reads the tile tables of every tiled IFD in the TIFF at
// path (classic or BigTIFF, either byte order): the top-level chain in
// order, each followed by its SubIFDs. Stripped IFDs are skipped. It reads
// only what it needs, for checking what a writer stored (shared and empty
// tiles, verbatim tile copies) without a full reader.
func ReadTileTables(path string) ([]TileTable, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := &tableReader{f: f}
	if err := r.header(); err != nil {
		return nil, err
	}
	var out []TileTable
	seen := map[uint64]bool{}
	var walk func(off uint64, chain bool) error
	walk = func(off uint64, chain bool) error {
		for off != 0 {
			if seen[off] {
				return fmt.Errorf("tiff: IFD loop at %d", off)
			}
			seen[off] = true
			ifd, err := r.ifd(off)
			if err != nil {
				return err
			}
			if ifd.offsets != nil {
				out = append(out, TileTable{IFDOffset: off, Offsets: ifd.offsets.vals, Counts: ifd.counts.vals,
					OffsetsAt: ifd.offsets.at, CountsAt: ifd.counts.at,
					OffsetsSize: ifd.offsets.size, CountsSize: ifd.counts.size})
			}
			for _, s := range ifd.subIFDs {
				if err := walk(s, false); err != nil {
					return err
				}
			}
			if !chain {
				return nil
			}
			off = ifd.next
		}
		return nil
	}
	if err := walk(r.first, true); err != nil {
		return nil, err
	}
	return out, nil
}

type tableReader struct {
	f     io.ReaderAt
	bo    binary.ByteOrder
	big   bool
	first uint64
}

type tableIFD struct {
	offsets, counts *tableArray
	subIFDs         []uint64
	next            uint64
}

// tableArray is an integer array entry's values and where they sit.
type tableArray struct {
	vals []uint64
	at   uint64
	size int
}

func (r *tableReader) header() error {
	h := make([]byte, 16)
	if _, err := r.f.ReadAt(h[:8], 0); err != nil {
		return fmt.Errorf("tiff: header: %w", err)
	}
	switch string(h[:2]) {
	case "II":
		r.bo = binary.LittleEndian
	case "MM":
		r.bo = binary.BigEndian
	default:
		return fmt.Errorf("tiff: not a TIFF")
	}
	switch r.bo.Uint16(h[2:]) {
	case 42:
		r.first = uint64(r.bo.Uint32(h[4:]))
	case 43:
		r.big = true
		if _, err := r.f.ReadAt(h, 0); err != nil {
			return fmt.Errorf("tiff: header: %w", err)
		}
		r.first = r.bo.Uint64(h[8:])
	default:
		return fmt.Errorf("tiff: not a TIFF")
	}
	return nil
}

func (r *tableReader) ifd(off uint64) (tableIFD, error) {
	var out tableIFD
	cntSize, entSize, nextSize := 2, 12, 4
	if r.big {
		cntSize, entSize, nextSize = 8, 20, 8
	}
	b := make([]byte, cntSize)
	if _, err := r.f.ReadAt(b, int64(off)); err != nil {
		return out, fmt.Errorf("tiff: IFD at %d: %w", off, err)
	}
	var n uint64
	if r.big {
		n = r.bo.Uint64(b)
	} else {
		n = uint64(r.bo.Uint16(b))
	}
	if n > 4096 {
		return out, fmt.Errorf("tiff: IFD at %d: %d entries", off, n)
	}
	body := make([]byte, int(n)*entSize+nextSize)
	if _, err := r.f.ReadAt(body, int64(off)+int64(cntSize)); err != nil {
		return out, fmt.Errorf("tiff: IFD at %d: %w", off, err)
	}
	for i := 0; i < int(n); i++ {
		e := body[i*entSize : (i+1)*entSize]
		tag, typ := r.bo.Uint16(e), r.bo.Uint16(e[2:])
		if tag != TagTileOffsets && tag != TagTileByteCounts && tag != TagSubIFDs {
			continue
		}
		entryAt := off + uint64(cntSize) + uint64(i*entSize)
		a, err := r.values(e, typ, entryAt)
		if err != nil {
			return out, fmt.Errorf("tiff: IFD at %d tag %d: %w", off, tag, err)
		}
		switch tag {
		case TagTileOffsets:
			out.offsets = a
		case TagTileByteCounts:
			out.counts = a
		default:
			out.subIFDs = a.vals
		}
	}
	nb := body[int(n)*entSize:]
	if r.big {
		out.next = r.bo.Uint64(nb)
	} else {
		out.next = uint64(r.bo.Uint32(nb))
	}
	if (out.offsets == nil) != (out.counts == nil) || out.offsets != nil && len(out.offsets.vals) != len(out.counts.vals) {
		return out, fmt.Errorf("tiff: IFD at %d: tile offsets and byte counts don't match", off)
	}
	return out, nil
}

// values reads an integer array entry (SHORT, LONG, LONG8 or IFD/IFD8) whose
// IFD entry starts at entryAt.
func (r *tableReader) values(e []byte, typ uint16, entryAt uint64) (*tableArray, error) {
	var size int
	switch typ {
	case 3:
		size = 2
	case 4, 13:
		size = 4
	case 16, 18:
		size = 8
	default:
		return nil, fmt.Errorf("type %d", typ)
	}
	var count uint64
	var inline []byte
	at := entryAt + 8
	if r.big {
		count, inline = r.bo.Uint64(e[4:]), e[12:20]
		at = entryAt + 12
	} else {
		count, inline = uint64(r.bo.Uint32(e[4:])), e[8:12]
	}
	if count > 1<<28 {
		return nil, fmt.Errorf("count %d", count)
	}
	data := inline
	if need := int(count) * size; need > len(inline) {
		if r.big {
			at = r.bo.Uint64(inline)
		} else {
			at = uint64(r.bo.Uint32(inline))
		}
		data = make([]byte, need)
		if _, err := r.f.ReadAt(data, int64(at)); err != nil {
			return nil, err
		}
	}
	out := make([]uint64, count)
	for i := range out {
		switch size {
		case 2:
			out[i] = uint64(r.bo.Uint16(data[i*2:]))
		case 4:
			out[i] = uint64(r.bo.Uint32(data[i*4:]))
		default:
			out[i] = r.bo.Uint64(data[i*8:])
		}
	}
	return &tableArray{vals: out, at: at, size: size}, nil
}
