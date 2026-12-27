package jpegxl

import (
	"bytes"
	"encoding/binary"
)

// jpegDigestUUID is the uuid of the box wsireader's AddJPEGDigest adds,
// recording the length and SHA-256 of the JPEG a container rebuilds.
var jpegDigestUUID = []byte{0xB2, 0x21, 0x43, 0xD6, 0x8B, 0x31, 0x43, 0x65, 0xB8, 0x4E, 0x72, 0x84, 0x1A, 0x53, 0x54, 0xC0}

// HasJPEGDigest reports whether jxl, a JPEG XL container, has a JPEG
// digest box (wsireader's AddJPEGDigest), so that rebuilding its JPEG is
// checked. It reads only the container's boxes, so it works in every
// build.
func HasJPEGDigest(jxl []byte) bool {
	for len(jxl) >= 8 {
		size := uint64(binary.BigEndian.Uint32(jxl))
		typ := string(jxl[4:8])
		hdr := uint64(8)
		switch size {
		case 0:
			size = uint64(len(jxl))
		case 1:
			if len(jxl) < 16 {
				return false
			}
			size, hdr = binary.BigEndian.Uint64(jxl[8:]), 16
		}
		if size < hdr || size > uint64(len(jxl)) {
			return false
		}
		if typ == "uuid" && bytes.HasPrefix(jxl[hdr:size], jpegDigestUUID) {
			return true
		}
		jxl = jxl[size:]
	}
	return false
}
