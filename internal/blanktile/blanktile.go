// Package blanktile builds a tile of one uniform color that a level can
// store in place of its background tiles: the shared blank tile of
// sparsify (WSILabs/wsitools#144). A TIFF-family level points every
// background slot at one such tile (streamwriter / cogwsiwriter
// NewSharedTile).
//
// The tile must decode correctly wherever its level's own tiles do, so it
// is built to match them:
//
//   - A level the writer encodes itself (a re-encode, or a lossless codec)
//     gets the tile from that encoder: Encode, or Raw for a tile copy of an
//     uncompressed, LZW or deflate level.
//
//   - A JPEG level copied verbatim gets a tile framed like its own tiles:
//     JPEG keeps a sample tile's headers (markers, frame, restart interval,
//     scan) and replaces only its entropy-coded data, written with the
//     level's own quantization and Huffman tables. It works the same on a
//     stored tile body that relies on the level's JPEGTables (tag 347) and
//     on a standalone tile.
//
//   - A JPEG 2000, HTJ2K, WebP, AVIF or JPEG XL level copied verbatim gets
//     a tile from wsitools' encoder for the codec, set to decode as a sample
//     tile does and checked against it (Like): for JPEG 2000, YCbCr with the
//     sample's subsampling (the Aperio-33003 convention) or RGB with the MCT.
//
// A level these can't match is ErrUnsupported.
package blanktile

import (
	"errors"
	"fmt"
	"math"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/codec/deflate"
	"github.com/wsilabs/wsitools/internal/codec/lzw"
	"github.com/wsilabs/wsitools/internal/codec/none"
)

// RGB is an 8-bit sRGB color.
type RGB [3]uint8

// ErrUnsupported reports a level whose tiles this package can't match.
var ErrUnsupported = errors.New("blanktile: unsupported tile framing")

// Encode returns a w×h tile of color c encoded by enc.
func Encode(enc codec.Encoder, w, h int, c RGB) ([]byte, error) {
	px := make([]byte, w*h*3)
	for i := 0; i < len(px); i += 3 {
		px[i], px[i+1], px[i+2] = c[0], c[1], c[2]
	}
	return enc.EncodeTile(px, w, h, nil)
}

// Raw returns a w×h tile of color c for a level of 3×8-bit RGB stored with
// TIFF compression tag compression (1 none, 5 LZW, 8 or 32946 deflate) and
// TIFF Predictor predictor (0 or 1 none, 2 horizontal).
func Raw(compression uint16, predictor, w, h int, c RGB) ([]byte, error) {
	var name string
	switch compression {
	case none.TIFFCompressionNone:
		name = "none"
	case lzw.TIFFCompressionLZW:
		name = "lzw"
	case deflate.TIFFCompressionDeflate, 32946:
		name = "deflate"
	default:
		return nil, fmt.Errorf("%w: compression %d", ErrUnsupported, compression)
	}
	q := codec.Quality{Knobs: map[string]string{}}
	switch predictor {
	case 0, 1:
		if name != "none" {
			q.Knobs["predictor"] = "1"
		}
	case 2:
		if name == "none" {
			return nil, fmt.Errorf("%w: predictor 2 on an uncompressed level", ErrUnsupported)
		}
		q.Knobs["predictor"] = "2"
	default:
		return nil, fmt.Errorf("%w: predictor %d", ErrUnsupported, predictor)
	}
	f, err := codec.Lookup(name)
	if err != nil {
		return nil, err
	}
	enc, err := f.NewEncoder(codec.LevelGeometry{TileWidth: w, TileHeight: h}, q)
	if err != nil {
		return nil, err
	}
	defer enc.Close()
	return Encode(enc, w, h, c)
}

// JPEG returns a tile of color c framed like sample, a tile of the same
// level as the level stores it. tables is the level's JPEGTables (tag 347)
// when its tiles rely on it, else nil; tables the sample carries itself take
// precedence. rgb reports that the level's components are R, G, B (TIFF
// PhotometricInterpretation 2 on a JPEG level, as in Aperio SVS, or an
// Adobe APP14 marker with transform 0) rather than Y, Cb, Cr.
//
// Only baseline and extended sequential Huffman JPEG with 8-bit samples is
// supported; progressive, lossless and arithmetic-coded tiles are
// ErrUnsupported.
func JPEG(sample, tables []byte, rgb bool, c RGB) ([]byte, error) {
	var st jpegState
	if len(tables) > 0 {
		if _, err := st.walk(tables, false); err != nil {
			return nil, fmt.Errorf("blanktile: JPEG tables: %w", err)
		}
	}
	sos, err := st.walk(sample, true)
	if err != nil {
		return nil, fmt.Errorf("blanktile: sample tile: %w", err)
	}
	if st.frame == nil || st.scan == nil {
		return nil, errors.New("blanktile: sample tile has no frame or scan header")
	}
	data, err := st.entropy(componentValues(c, len(st.frame.comps), rgb))
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, sos+len(data)+2)
	out = append(out, sample[:sos]...)
	out = append(out, data...)
	return append(out, 0xFF, 0xD9), nil
}

// componentValues is c in the level's component space.
func componentValues(c RGB, n int, rgb bool) []int {
	r, g, b := float64(c[0]), float64(c[1]), float64(c[2])
	y := 0.299*r + 0.587*g + 0.114*b
	if n == 1 {
		return []int{clamp8(y)}
	}
	if rgb {
		return []int{int(c[0]), int(c[1]), int(c[2])}
	}
	cb := -0.168736*r - 0.331264*g + 0.5*b + 128
	cr := 0.5*r - 0.418688*g - 0.081312*b + 128
	return []int{clamp8(y), clamp8(cb), clamp8(cr)}
}

func clamp8(v float64) int {
	return int(math.Max(0, math.Min(255, math.Round(v))))
}

type huffCode struct {
	code uint32
	n    uint8
}

type frameComp struct {
	id, h, v, tq int
}

type frame struct {
	w, h  int
	comps []frameComp
}

type scanComp struct {
	comp   int // index into frame.comps
	td, ta int
}

type jpegState struct {
	q0    [4]int // DC quantizer of each table (0 = not defined)
	dc    [4]map[byte]huffCode
	ac    [4]map[byte]huffCode
	ri    int
	frame *frame
	scan  []scanComp
}

// walk reads b's marker segments: DQT, DHT and DRI from any stream, and the
// frame and scan headers from the sample (stopping after the scan header,
// whose end it returns).
func (s *jpegState) walk(b []byte, sample bool) (int, error) {
	if len(b) < 2 || b[0] != 0xFF || b[1] != 0xD8 {
		return 0, errors.New("no SOI marker")
	}
	for i := 2; i < len(b); {
		if b[i] != 0xFF {
			return 0, fmt.Errorf("expected a marker at byte %d", i)
		}
		if i+1 >= len(b) {
			break
		}
		m := b[i+1]
		switch {
		case m == 0xFF:
			i++
			continue
		case m == 0xD9:
			if sample {
				return 0, errors.New("EOI before the scan header")
			}
			return i, nil
		case m == 0x01 || (m >= 0xD0 && m <= 0xD7):
			i += 2
			continue
		}
		if i+4 > len(b) {
			return 0, errors.New("truncated marker segment")
		}
		ln := int(b[i+2])<<8 | int(b[i+3])
		if ln < 2 || i+2+ln > len(b) {
			return 0, errors.New("truncated marker segment")
		}
		seg := b[i+4 : i+2+ln]
		next := i + 2 + ln
		switch {
		case m == 0xDB:
			if err := s.dqt(seg); err != nil {
				return 0, err
			}
		case m == 0xC4:
			if err := s.dht(seg); err != nil {
				return 0, err
			}
		case m == 0xDD:
			if len(seg) < 2 {
				return 0, errors.New("short DRI")
			}
			s.ri = int(seg[0])<<8 | int(seg[1])
		case m == 0xC0 || m == 0xC1:
			if err := s.sof(seg); err != nil {
				return 0, err
			}
		case m >= 0xC2 && m <= 0xCF && m != 0xC4 && m != 0xC8 && m != 0xCC:
			return 0, fmt.Errorf("%w: SOF%d (only baseline and extended sequential Huffman)", ErrUnsupported, m-0xC0)
		case m == 0xDA:
			if !sample {
				return 0, errors.New("scan in the tables stream")
			}
			if err := s.sos(seg); err != nil {
				return 0, err
			}
			return next, nil
		}
		i = next
	}
	if sample {
		return 0, errors.New("no scan header")
	}
	return len(b), nil
}

func (s *jpegState) dqt(seg []byte) error {
	for len(seg) > 0 {
		pq, tq := int(seg[0]>>4), int(seg[0]&15)
		n := 64 * (1 + pq)
		if tq > 3 || pq > 1 || len(seg) < 1+n {
			return errors.New("bad DQT")
		}
		if pq == 0 {
			s.q0[tq] = int(seg[1])
		} else {
			s.q0[tq] = int(seg[1])<<8 | int(seg[2])
		}
		seg = seg[1+n:]
	}
	return nil
}

func (s *jpegState) dht(seg []byte) error {
	for len(seg) > 0 {
		if len(seg) < 17 {
			return errors.New("bad DHT")
		}
		tc, th := int(seg[0]>>4), int(seg[0]&15)
		if tc > 1 || th > 3 {
			return errors.New("bad DHT")
		}
		total := 0
		for _, n := range seg[1:17] {
			total += int(n)
		}
		if len(seg) < 17+total {
			return errors.New("bad DHT")
		}
		codes := map[byte]huffCode{}
		syms := seg[17 : 17+total]
		code, k := uint32(0), 0
		for l := 1; l <= 16; l++ {
			for range int(seg[l]) {
				codes[syms[k]] = huffCode{code, uint8(l)}
				code++
				k++
			}
			code <<= 1
		}
		if tc == 0 {
			s.dc[th] = codes
		} else {
			s.ac[th] = codes
		}
		seg = seg[17+total:]
	}
	return nil
}

func (s *jpegState) sof(seg []byte) error {
	if len(seg) < 6 {
		return errors.New("short SOF")
	}
	if seg[0] != 8 {
		return fmt.Errorf("%w: %d-bit samples", ErrUnsupported, seg[0])
	}
	f := &frame{h: int(seg[1])<<8 | int(seg[2]), w: int(seg[3])<<8 | int(seg[4])}
	n := int(seg[5])
	if n != 1 && n != 3 {
		return fmt.Errorf("%w: %d components", ErrUnsupported, n)
	}
	if len(seg) < 6+3*n || f.w == 0 || f.h == 0 {
		return errors.New("bad SOF")
	}
	for i := range n {
		c := seg[6+3*i:]
		fc := frameComp{id: int(c[0]), h: int(c[1] >> 4), v: int(c[1] & 15), tq: int(c[2])}
		if fc.h < 1 || fc.h > 4 || fc.v < 1 || fc.v > 4 || fc.tq > 3 {
			return errors.New("bad SOF component")
		}
		f.comps = append(f.comps, fc)
	}
	s.frame = f
	return nil
}

func (s *jpegState) sos(seg []byte) error {
	if s.frame == nil {
		return errors.New("scan before frame")
	}
	if len(seg) < 1 {
		return errors.New("short SOS")
	}
	n := int(seg[0])
	if len(seg) < 1+2*n+3 {
		return errors.New("short SOS")
	}
	if n != len(s.frame.comps) {
		return fmt.Errorf("%w: a scan of %d of %d components", ErrUnsupported, n, len(s.frame.comps))
	}
	ss, se, a := seg[1+2*n], seg[2+2*n], seg[3+2*n]
	if ss != 0 || se != 63 || a != 0 {
		return fmt.Errorf("%w: spectral selection or approximation in a sequential scan", ErrUnsupported)
	}
	for i := range n {
		id, t := int(seg[1+2*i]), seg[2+2*i]
		idx := -1
		for j, fc := range s.frame.comps {
			if fc.id == id {
				idx = j
			}
		}
		if idx < 0 {
			return fmt.Errorf("scan component %d isn't in the frame", id)
		}
		s.scan = append(s.scan, scanComp{comp: idx, td: int(t >> 4), ta: int(t & 15)})
	}
	return nil
}

// entropy writes the scan's entropy-coded data for a frame of uniform
// component values vals: every block's DC coefficient is the quantized
// value and every AC coefficient is zero (one EOB).
func (s *jpegState) entropy(vals []int) ([]byte, error) {
	f := s.frame
	type compCode struct {
		dcq    int
		blocks int // blocks per MCU
		dc, ac map[byte]huffCode
	}
	hmax, vmax := 1, 1
	for _, c := range f.comps {
		hmax, vmax = max(hmax, c.h), max(vmax, c.v)
	}
	codes := make([]compCode, len(s.scan))
	for i, sc := range s.scan {
		fc := f.comps[sc.comp]
		q := s.q0[fc.tq]
		if q == 0 {
			return nil, fmt.Errorf("blanktile: quantization table %d isn't defined", fc.tq)
		}
		if sc.td > 3 || sc.ta > 3 || s.dc[sc.td] == nil || s.ac[sc.ta] == nil {
			return nil, fmt.Errorf("blanktile: Huffman table DC %d / AC %d isn't defined", sc.td, sc.ta)
		}
		// A uniform block's DC coefficient is 8×(value−128).
		dcq := int(math.Round(float64(8*(vals[sc.comp]-128)) / float64(q)))
		codes[i] = compCode{dcq: dcq, blocks: fc.h * fc.v, dc: s.dc[sc.td], ac: s.ac[sc.ta]}
	}
	var mcus int
	if len(s.scan) == 1 {
		// A one-component scan is not interleaved: its MCU is one block.
		fc := f.comps[s.scan[0].comp]
		bw := ceilDiv(ceilDiv(f.w*fc.h, hmax), 8)
		bh := ceilDiv(ceilDiv(f.h*fc.v, vmax), 8)
		mcus = bw * bh
		codes[0].blocks = 1
	} else {
		mcus = ceilDiv(f.w, 8*hmax) * ceilDiv(f.h, 8*vmax)
	}

	var w bitWriter
	pred := make([]int, len(codes))
	for m := range mcus {
		if s.ri > 0 && m > 0 && m%s.ri == 0 {
			w.pad()
			w.out = append(w.out, 0xFF, byte(0xD0+(m/s.ri-1)%8))
			clear(pred)
		}
		for i, cc := range codes {
			for range cc.blocks {
				diff := cc.dcq - pred[i]
				pred[i] = cc.dcq
				size := bitLen(diff)
				hc, ok := cc.dc[byte(size)]
				if !ok {
					return nil, fmt.Errorf("blanktile: the DC Huffman table has no code for size %d", size)
				}
				w.put(hc.code, hc.n)
				if size > 0 {
					v := diff
					if v < 0 {
						v += 1<<size - 1
					}
					w.put(uint32(v), uint8(size))
				}
				eob, ok := cc.ac[0x00]
				if !ok {
					return nil, errors.New("blanktile: the AC Huffman table has no end-of-block code")
				}
				w.put(eob.code, eob.n)
			}
		}
	}
	w.pad()
	return w.out, nil
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }

func bitLen(v int) int {
	if v < 0 {
		v = -v
	}
	n := 0
	for v > 0 {
		n++
		v >>= 1
	}
	return n
}

// bitWriter packs Huffman codes MSB first, stuffing a zero after each 0xFF.
type bitWriter struct {
	out  []byte
	acc  uint32
	nacc uint8
}

func (w *bitWriter) put(code uint32, n uint8) {
	for n > 0 {
		take := min(n, 8-w.nacc)
		n -= take
		bits := (code >> n) & (1<<take - 1)
		w.acc = w.acc<<take | bits
		w.nacc += take
		if w.nacc == 8 {
			w.emit(byte(w.acc))
			w.acc, w.nacc = 0, 0
		}
	}
}

// pad fills the last byte with one bits, as the standard requires before
// a marker.
func (w *bitWriter) pad() {
	if w.nacc > 0 {
		w.put(1<<(8-w.nacc)-1, 8-w.nacc)
	}
}

func (w *bitWriter) emit(b byte) {
	w.out = append(w.out, b)
	if b == 0xFF {
		w.out = append(w.out, 0x00)
	}
}
