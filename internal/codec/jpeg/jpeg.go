//go:build !nocgo

// Package jpeg provides a vanilla libjpeg-turbo-backed JPEG encoder.
// Output is YCbCr+4:2:0 chroma-subsampled JPEG with embedded
// DQT/DHT tables when EncodeStandalone is used, or abbreviated
// tiles (no tables; expected to be combined with LevelHeader via
// TIFF tag 347) when EncodeTile is used.
//
// By default: no Adobe APP14 marker and no raw-RGB storage, so vanilla
// decoders render the output correctly. Knobs let a rebuild match how a
// source was encoded (pyramidize, wsitools#213): colorspace=rgb stores the
// R, G and B samples as they are (Aperio's framing), with an Adobe APP14
// marker unless adobe=false (for an SVS, whose reader adds one); dqt gives
// the quantization tables (the DQT segments, base64url) and tq which table
// each component uses, in place of the quality's scaled standard tables.
package jpeg

/*
#cgo pkg-config: libjpeg
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <jpeglib.h>

// wsi_jpeg_opts is how a tile is encoded beyond its quality: raw RGB
// (rgb), the Adobe marker (adobe), explicit quantization tables (ntables of
// them, natural order, in tables[0..3]) and each component's table (tq).
typedef struct {
    int rgb, adobe;
    int ntables;
    unsigned int tables[4][64];
    int have[4];
    int tq[3];
} wsi_jpeg_opts;

// wsi_setup sets cinfo up for one encode: defaults, then the quality's
// tables, the colorspace, the sampling and any explicit tables.
static void wsi_setup(struct jpeg_compress_struct *cinfo, int quality,
    int luma_h, int luma_v, const wsi_jpeg_opts *o) {
    jpeg_set_defaults(cinfo);                // → YCbCr output, 4:2:0
    jpeg_set_quality(cinfo, quality, TRUE);
    if (o && o->rgb) {
        // R, G and B stored as they are: no color transform, components
        // named R, G, B, and (unless adobe is 0) an Adobe APP14 marker
        // with transform 0, as Aperio's tiles are framed.
        jpeg_set_colorspace(cinfo, JCS_RGB);
        cinfo->write_Adobe_marker = o->adobe ? TRUE : FALSE;
        cinfo->write_JFIF_header = FALSE;
        for (int c = 0; c < 3; c++) {
            cinfo->comp_info[c].h_samp_factor = 1;
            cinfo->comp_info[c].v_samp_factor = 1;
        }
    } else {
        // Chroma subsampling = ratio of luma to (1,1) chroma sampling factors:
        // (2,2)=4:2:0, (2,1)=4:2:2, (1,1)=4:4:4. Lets a re-encode match the source.
        cinfo->comp_info[0].h_samp_factor = luma_h;
        cinfo->comp_info[0].v_samp_factor = luma_v;
        cinfo->comp_info[1].h_samp_factor = 1;
        cinfo->comp_info[1].v_samp_factor = 1;
        cinfo->comp_info[2].h_samp_factor = 1;
        cinfo->comp_info[2].v_samp_factor = 1;
    }
    if (o && o->ntables > 0) {
        for (int t = 0; t < 4; t++) {
            if (o->have[t]) {
                jpeg_add_quant_table(cinfo, t, o->tables[t], 100, FALSE);
            }
        }
        for (int c = 0; c < 3; c++) {
            cinfo->comp_info[c].quant_tbl_no = o->tq[c];
        }
    }
    if (o && (o->rgb || o->ntables > 0)) {
        // Only the tables a component uses: jpeg_write_tables writes every
        // table libjpeg holds, and an unused one (the standard chroma table
        // beside RGB's one) is what keeps libjxl from recompressing a JPEG
        // reversibly (wsitools#176).
        int used[NUM_QUANT_TBLS] = {0};
        for (int c = 0; c < 3; c++) {
            used[cinfo->comp_info[c].quant_tbl_no] = 1;
        }
        for (int t = 0; t < NUM_QUANT_TBLS; t++) {
            if (!used[t]) {
                cinfo->quant_tbl_ptrs[t] = NULL;
            }
        }
    }
}

static int wsi_encode_vanilla(
    const unsigned char *rgb, int w, int h, int quality, int abbreviated,
    int luma_h, int luma_v, const wsi_jpeg_opts *opts,
    unsigned char **outBuf, unsigned long *outSize) {

    struct jpeg_compress_struct cinfo;
    struct jpeg_error_mgr jerr;
    cinfo.err = jpeg_std_error(&jerr);
    jpeg_create_compress(&cinfo);

    *outBuf = NULL;
    *outSize = 0;
    jpeg_mem_dest(&cinfo, outBuf, outSize);

    cinfo.image_width = w;
    cinfo.image_height = h;
    cinfo.input_components = 3;
    cinfo.in_color_space = JCS_RGB;
    wsi_setup(&cinfo, quality, luma_h, luma_v, opts);

    if (abbreviated) {
        jpeg_suppress_tables(&cinfo, TRUE);
    }
    jpeg_start_compress(&cinfo, !abbreviated);

    JSAMPROW row_pointer[1];
    int row_stride = w * 3;
    while (cinfo.next_scanline < cinfo.image_height) {
        row_pointer[0] = (JSAMPROW)(rgb + cinfo.next_scanline * row_stride);
        jpeg_write_scanlines(&cinfo, row_pointer, 1);
    }

    jpeg_finish_compress(&cinfo);
    jpeg_destroy_compress(&cinfo);
    return 0;
}

static int wsi_compute_tables(int quality, const wsi_jpeg_opts *opts, unsigned char **outBuf, unsigned long *outSize) {
    struct jpeg_compress_struct cinfo;
    struct jpeg_error_mgr jerr;
    cinfo.err = jpeg_std_error(&jerr);
    jpeg_create_compress(&cinfo);

    *outBuf = NULL;
    *outSize = 0;
    jpeg_mem_dest(&cinfo, outBuf, outSize);

    cinfo.image_width = 16;
    cinfo.image_height = 16;
    cinfo.input_components = 3;
    cinfo.in_color_space = JCS_RGB;
    wsi_setup(&cinfo, quality, 2, 2, opts);

    jpeg_write_tables(&cinfo);
    jpeg_destroy_compress(&cinfo);
    return 0;
}
*/
import "C"

import (
	"encoding/base64"
	"fmt"
	"runtime"
	"strconv"
	"unsafe"

	"github.com/wsilabs/wsitools/internal/codec"
	"github.com/wsilabs/wsitools/internal/tiff"
)

func init() {
	codec.Register(Factory{})
}

type Factory struct{}

func (Factory) Name() string { return "jpeg" }

func (Factory) NewEncoder(g codec.LevelGeometry, q codec.Quality) (codec.Encoder, error) {
	return New(g, q)
}

type Encoder struct {
	geometry     codec.LevelGeometry
	quality      int
	lumaH, lumaV int // chroma subsampling via luma sampling factors (default 2,2 = 4:2:0)
	tables       []byte
	opts         C.wsi_jpeg_opts // colorspace, Adobe marker and explicit tables
}

func New(g codec.LevelGeometry, q codec.Quality) (*Encoder, error) {
	e := &Encoder{geometry: g, quality: 85, lumaH: 2, lumaV: 2}
	if v, ok := q.Knobs["q"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 100 {
			e.quality = n
		}
	}
	// Optional "subsampling" knob (444 / 422 / 420) lets a re-encode match the
	// source's chroma subsampling instead of forcing 4:2:0.
	switch q.Knobs["subsampling"] {
	case "444":
		e.lumaH, e.lumaV = 1, 1
	case "422":
		e.lumaH, e.lumaV = 2, 1
	case "440":
		e.lumaH, e.lumaV = 1, 2
	case "420", "":
		e.lumaH, e.lumaV = 2, 2
	default:
		return nil, fmt.Errorf("codec/jpeg: unknown subsampling %q (want 444|422|440|420)", q.Knobs["subsampling"])
	}
	if err := e.setOpts(q.Knobs); err != nil {
		return nil, err
	}
	if err := e.computeTables(); err != nil {
		return nil, err
	}
	return e, nil
}

// zigzagToNatural maps a DQT table's zigzag order to natural (row-major)
// order: jpeg_natural_order, as libjpeg defines it.
var zigzagToNatural = [64]int{
	0, 1, 8, 16, 9, 2, 3, 10,
	17, 24, 32, 25, 18, 11, 4, 5,
	12, 19, 26, 33, 40, 48, 41, 34,
	27, 20, 13, 6, 7, 14, 21, 28,
	35, 42, 49, 56, 57, 50, 43, 36,
	29, 22, 15, 23, 30, 37, 44, 51,
	58, 59, 52, 45, 38, 31, 39, 46,
	53, 60, 61, 54, 47, 55, 62, 63,
}

// setOpts reads the colorspace, adobe, dqt and tq knobs.
func (e *Encoder) setOpts(k map[string]string) error {
	e.opts.adobe = 1
	switch k["colorspace"] {
	case "rgb":
		e.opts.rgb = 1
	case "", "ycbcr":
	default:
		return fmt.Errorf("codec/jpeg: unknown colorspace %q (want rgb|ycbcr)", k["colorspace"])
	}
	if k["adobe"] == "false" {
		e.opts.adobe = 0
	}
	if v := k["dqt"]; v != "" {
		segs, err := base64.RawURLEncoding.DecodeString(v)
		if err != nil {
			return fmt.Errorf("codec/jpeg: dqt: %w", err)
		}
		if err := e.addDQT(segs); err != nil {
			return err
		}
		tq := k["tq"]
		if tq == "" {
			tq = "011"
		}
		if len(tq) != 3 {
			return fmt.Errorf("codec/jpeg: tq %q: want a table per component, e.g. 011", tq)
		}
		for c := 0; c < 3; c++ {
			t := int(tq[c] - '0')
			if t < 0 || t > 3 || e.opts.have[t] == 0 {
				return fmt.Errorf("codec/jpeg: tq %q names table %c, which dqt doesn't give", tq, tq[c])
			}
			e.opts.tq[c] = C.int(t)
		}
	}
	return nil
}

// addDQT reads DQT segments (FF DB, length, then per table Pq|Tq and 64
// values, 8- or 16-bit, in zigzag order) into the encoder's tables.
func (e *Encoder) addDQT(b []byte) error {
	for len(b) > 0 {
		if len(b) < 4 || b[0] != 0xFF || b[1] != 0xDB {
			return fmt.Errorf("codec/jpeg: dqt isn't DQT segments")
		}
		n := int(b[2])<<8 | int(b[3])
		if n < 2 || 2+n > len(b) {
			return fmt.Errorf("codec/jpeg: dqt: a segment runs past the data")
		}
		seg := b[4 : 2+n]
		for len(seg) > 0 {
			pq, tq := int(seg[0]>>4), int(seg[0]&0x0F)
			size := 64 * (pq + 1)
			if tq > 3 || pq > 1 || len(seg) < 1+size {
				return fmt.Errorf("codec/jpeg: dqt: a damaged table")
			}
			for k := 0; k < 64; k++ {
				v := int(seg[1+k])
				if pq == 1 {
					v = int(seg[1+2*k])<<8 | int(seg[2+2*k])
				}
				e.opts.tables[tq][zigzagToNatural[k]] = C.uint(v)
			}
			e.opts.have[tq] = 1
			e.opts.ntables++
			seg = seg[1+size:]
		}
		b = b[2+n:]
	}
	return nil
}

func (e *Encoder) LevelHeader() []byte        { return e.tables }
func (e *Encoder) TIFFCompressionTag() uint16 { return tiff.CompressionJPEG }
func (e *Encoder) TIFFPhotometric() uint16 {
	if e.opts.rgb != 0 {
		return codec.PhotometricRGB
	}
	return codec.PhotometricYCbCr
}
func (e *Encoder) Close() error               { return nil }

func (e *Encoder) computeTables() error {
	var buf *C.uchar
	var size C.ulong
	if ret := C.wsi_compute_tables(C.int(e.quality), &e.opts, &buf, &size); ret != 0 {
		return fmt.Errorf("codec/jpeg: compute_tables failed (ret=%d)", int(ret))
	}
	defer C.free(unsafe.Pointer(buf))
	e.tables = C.GoBytes(unsafe.Pointer(buf), C.int(size))
	return nil
}

// EncodeTile encodes rgb as an abbreviated JPEG tile (no DQT/DHT).
// Combine with LevelHeader via TIFF tag 347 for decodable output.
func (e *Encoder) EncodeTile(rgb []byte, w, h int, dst []byte) ([]byte, error) {
	out, err := e.encodeRaw(rgb, w, h, true)
	if err != nil {
		return nil, fmt.Errorf("codec/jpeg: EncodeTile: %w", err)
	}
	if dst != nil && cap(dst) >= len(out) {
		dst = dst[:len(out)]
		copy(dst, out)
		return dst, nil
	}
	return out, nil
}

// EncodeStandalone encodes rgb as a complete self-contained JPEG
// (SOI + DQT + DHT + SOS + scan + EOI). Used for DZI/SZI per-tile.
func (e *Encoder) EncodeStandalone(rgb []byte, w, h int) ([]byte, error) {
	out, err := e.encodeRaw(rgb, w, h, false)
	if err != nil {
		return nil, fmt.Errorf("codec/jpeg: EncodeStandalone: %w", err)
	}
	return out, nil
}

func (e *Encoder) encodeRaw(rgb []byte, w, h int, abbreviated bool) ([]byte, error) {
	if len(rgb) < w*h*3 {
		return nil, fmt.Errorf("codec/jpeg: rgb buffer too small (have %d, need %d)", len(rgb), w*h*3)
	}
	var outBuf *C.uchar
	var outSize C.ulong

	abbr := C.int(0)
	if abbreviated {
		abbr = 1
	}
	ret := C.wsi_encode_vanilla(
		(*C.uchar)(unsafe.Pointer(&rgb[0])),
		C.int(w), C.int(h),
		C.int(e.quality), abbr,
		C.int(e.lumaH), C.int(e.lumaV), &e.opts,
		&outBuf, &outSize,
	)
	runtime.KeepAlive(rgb)
	if ret != 0 {
		return nil, fmt.Errorf("codec/jpeg: encode failed (ret=%d)", int(ret))
	}
	defer C.free(unsafe.Pointer(outBuf))
	return C.GoBytes(unsafe.Pointer(outBuf), C.int(outSize)), nil
}
