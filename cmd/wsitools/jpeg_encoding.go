package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/wsilabs/wsitools/internal/source"
)

// jpegEncoding is how a JPEG level was encoded, beyond its pixels: what a
// rebuild needs to encode a level the same way (pyramidize, wsitools#213).
// depyramidize records it for each dropped level.
type jpegEncoding struct {
	dqt []byte // the DQT segments, as stored
	tq  string // each component's quantization table, e.g. "011" or "000"
	rgb bool   // R, G and B stored as they are (Aperio), not YCbCr
}

// jpegEncodingOf is lvl's encoding, read from its first stored tile; ok is
// false for a level that isn't JPEG or whose tile can't be read.
func jpegEncodingOf(lvl source.Level) (jpegEncoding, bool) {
	if lvl.Compression() != source.CompressionJPEG {
		return jpegEncoding{}, false
	}
	g := lvl.Grid()
	buf := make([]byte, lvl.TileMaxSize())
	tile, err := firstStoredTile(g.X, g.Y, func(x, y int) ([]byte, error) {
		n, err := lvl.TileInto(x, y, buf)
		return buf[:n], err
	})
	if err != nil {
		return jpegEncoding{}, false
	}
	return jpegEncodingFrom(tile)
}

// jpegEncodingFrom reads the encoding of jpg, a complete JPEG: its DQT
// segments, its components' tables (SOF0/SOF1/SOF2, three components) and
// whether it stores RGB.
func jpegEncodingFrom(jpg []byte) (jpegEncoding, bool) {
	var e jpegEncoding
	for i := 2; i+4 <= len(jpg) && jpg[i] == 0xFF; {
		m := jpg[i+1]
		if m == 0xDA {
			break
		}
		n := int(jpg[i+2])<<8 | int(jpg[i+3])
		if n < 2 || i+2+n > len(jpg) {
			return jpegEncoding{}, false
		}
		seg := jpg[i+4 : i+2+n]
		switch m {
		case 0xDB:
			e.dqt = append(e.dqt, jpg[i:i+2+n]...)
		case 0xC0, 0xC1, 0xC2:
			if len(seg) < 6 || seg[5] != 3 || len(seg) < 6+9 {
				return jpegEncoding{}, false
			}
			var tq strings.Builder
			for c := 0; c < 3; c++ {
				fmt.Fprintf(&tq, "%d", seg[6+3*c+2])
			}
			e.tq = tq.String()
		}
		i += 2 + n
	}
	if len(e.dqt) == 0 || len(e.tq) != 3 {
		return jpegEncoding{}, false
	}
	e.rgb = jpegDecodesRGB(jpg) // as a decoder reads it, not the TIFF tag a copy needs
	return e, true
}

// recordToken is e as depyramidize's record writes it, after a level's
// quality: "/rgb/tq000/<DQT, base64url>", or "/same" for the level
// before's encoding (prev).
func (e jpegEncoding) recordToken(prev *jpegEncoding) string {
	if prev != nil && e.rgb == prev.rgb && e.tq == prev.tq && bytes.Equal(e.dqt, prev.dqt) {
		return "/same"
	}
	cs := "ycbcr"
	if e.rgb {
		cs = "rgb"
	}
	return "/" + cs + "/tq" + e.tq + "/" + base64.RawURLEncoding.EncodeToString(e.dqt)
}

// knobs are the JPEG encoder knobs that encode a level as e did. svs drops
// the Adobe marker from an RGB level's tiles: an SVS reader adds one to
// every tile of a level tagged RGB, as Aperio's tiles have none.
func (e jpegEncoding) knobs(svs bool) map[string]string {
	k := map[string]string{"dqt": base64.RawURLEncoding.EncodeToString(e.dqt), "tq": e.tq}
	if e.rgb {
		k["colorspace"] = "rgb"
		if svs {
			k["adobe"] = "false"
		}
	}
	return k
}
