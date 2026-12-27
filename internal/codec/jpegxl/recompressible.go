package jpegxl

import (
	"encoding/binary"
	"fmt"
)

// CheckRecompressible reads jpg's header, up to its first scan, for what
// libjxl can't recompress with reconstruction data: arithmetic coding,
// lossless or hierarchical JPEG, a precision other than 8 bits, or other
// than 1 or 3 components (CMYK). It returns an error wrapping
// ErrNotReversible naming the first, or nil. Passing it doesn't promise
// RecompressJPEG succeeds (libjxl can still refuse the tables), but a
// JPEG failing it is refused. It runs in every build.
func CheckRecompressible(jpg []byte) error {
	if len(jpg) < 4 || jpg[0] != 0xFF || jpg[1] != 0xD8 {
		return fmt.Errorf("not a JPEG: %w", ErrNotReversible)
	}
	for i := 2; i+4 <= len(jpg); {
		if jpg[i] != 0xFF {
			return fmt.Errorf("a damaged JPEG header: %w", ErrNotReversible)
		}
		m := jpg[i+1]
		if m == 0xFF {
			i++
			continue
		}
		if m == 0xDA { // SOS: the header is read
			return nil
		}
		n := int(binary.BigEndian.Uint16(jpg[i+2:]))
		if n < 2 || i+2+n > len(jpg) {
			return fmt.Errorf("a damaged JPEG header: %w", ErrNotReversible)
		}
		seg := jpg[i+4 : i+2+n]
		switch {
		case m == 0xCC:
			return fmt.Errorf("arithmetic coding: %w", ErrNotReversible)
		case m >= 0xC0 && m <= 0xCF && m != 0xC4 && m != 0xC8:
			switch m {
			case 0xC0, 0xC1, 0xC2: // baseline, extended, progressive Huffman
			case 0xC3:
				return fmt.Errorf("lossless JPEG: %w", ErrNotReversible)
			case 0xC5, 0xC6, 0xC7:
				return fmt.Errorf("hierarchical JPEG: %w", ErrNotReversible)
			default:
				return fmt.Errorf("arithmetic coding: %w", ErrNotReversible)
			}
			if len(seg) < 6 {
				return fmt.Errorf("a damaged frame header: %w", ErrNotReversible)
			}
			if p := seg[0]; p != 8 {
				return fmt.Errorf("%d-bit samples: %w", p, ErrNotReversible)
			}
			if c := seg[5]; c != 1 && c != 3 {
				return fmt.Errorf("%d components: %w", c, ErrNotReversible)
			}
		}
		i += 2 + n
	}
	return fmt.Errorf("no scan in the JPEG: %w", ErrNotReversible)
}
