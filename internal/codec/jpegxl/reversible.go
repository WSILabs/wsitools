//go:build !nojxl

package jpegxl

/*
#cgo pkg-config: libjxl
#include <stdlib.h>
#include <jxl/encode.h>
#include <jxl/version.h>

// wsi_jxl_recompress recompresses jpg, a complete JPEG, as a JPEG XL
// container with JPEG reconstruction data (a jbrd box), so the JPEG can be
// rebuilt byte for byte. LF smoothing is off: libjxl 0.11 and 0.12 rebuild
// another JPEG from a frame with it on (wsireader#166). Before 0.13 there is
// no setting, and every encoder left it off.
//
// One thread: callers recompress tiles on their own worker pool.
//
// On success, *outbuf is a malloc'd buffer of *outsize bytes; caller frees.
// Returns 0 on success; -2 when libjxl can't keep reconstruction data for
// this JPEG (JXL_ENC_ERR_JBRD) or can't read it as a JPEG it recompresses
// (arithmetic coding, 12-bit, CMYK, ...); -3 when libjxl rejects the
// smoothing setting; -1 on any other error.
static int wsi_jxl_recompress(
    const unsigned char *jpg, size_t jpg_size, int effort,
    unsigned char **outbuf, size_t *outsize)
{
    *outbuf = NULL;
    *outsize = 0;
    int rc = -1;

    JxlEncoder *enc = JxlEncoderCreate(NULL);
    if (!enc) return -1;
    if (JxlEncoderStoreJPEGMetadata(enc, JXL_TRUE) != JXL_ENC_SUCCESS) goto done;

    JxlEncoderFrameSettings *fs = JxlEncoderFrameSettingsCreate(enc, NULL);
    if (!fs) goto done;
    if (JxlEncoderFrameSettingsSetOption(fs, JXL_ENC_FRAME_SETTING_EFFORT, effort) != JXL_ENC_SUCCESS) goto done;
#if JPEGXL_NUMERIC_VERSION >= JPEGXL_COMPUTE_NUMERIC_VERSION(0, 13, 0)
    if (JxlEncoderFrameSettingsSetOption(fs, JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS, 0) != JXL_ENC_SUCCESS) {
        rc = -3;
        goto done;
    }
#endif

    if (JxlEncoderAddJPEGFrame(fs, jpg, jpg_size) != JXL_ENC_SUCCESS) {
        rc = -2;
        goto done;
    }
    JxlEncoderCloseInput(enc);

    size_t cap = jpg_size + 4096;
    *outbuf = (unsigned char *)malloc(cap);
    if (!*outbuf) goto done;
    for (;;) {
        unsigned char *next_out = *outbuf + *outsize;
        size_t avail_out = cap - *outsize;
        JxlEncoderStatus s = JxlEncoderProcessOutput(enc, &next_out, &avail_out);
        *outsize = (size_t)(next_out - *outbuf);
        if (s == JXL_ENC_SUCCESS) {
            rc = 0;
            break;
        }
        if (s != JXL_ENC_NEED_MORE_OUTPUT) {
            if (JxlEncoderGetError(enc) == JXL_ENC_ERR_JBRD) rc = -2;
            break;
        }
        size_t newcap = cap * 2;
        unsigned char *grown = (unsigned char *)realloc(*outbuf, newcap);
        if (!grown) break;
        *outbuf = grown;
        cap = newcap;
    }

done:
    if (rc != 0 && *outbuf) {
        free(*outbuf);
        *outbuf = NULL;
        *outsize = 0;
    }
    JxlEncoderDestroy(enc);
    return rc;
}

static unsigned int wsi_jxl_encoder_version(void) { return (unsigned int)JxlEncoderVersion(); }
*/
import "C"

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"
)

// ErrNotReversible is returned by RecompressJPEG when libjxl can't
// recompress a JPEG so that it rebuilds byte for byte: an arithmetic-coded,
// 12-bit or CMYK JPEG, or reconstruction data libjxl can't build.
var ErrNotReversible = errors.New("codec/jpegxl: libjxl can't recompress this JPEG reversibly")

// DefaultEffort is libjxl's default encoder effort.
const DefaultEffort = 7

// RecompressJPEG recompresses jpg, a complete JPEG of width × height
// pixels, as reversible JPEG XL (wsitools#176): a JPEG XL container
// carrying JPEG reconstruction data, LF smoothing off, and a box with the
// JPEG's length and SHA-256 (wsireader's AddJPEGDigest). Before returning,
// it rebuilds the JPEG from the result and checks it equals jpg, so what it
// returns is known to restore. effort is libjxl's, 1 to 9 (0 for the
// default, 7).
func RecompressJPEG(jpg []byte, width, height, effort int) ([]byte, error) {
	if len(jpg) == 0 {
		return nil, fmt.Errorf("codec/jpegxl: empty JPEG")
	}
	if effort == 0 {
		effort = DefaultEffort
	}
	if effort < 1 || effort > 9 {
		return nil, fmt.Errorf("codec/jpegxl: effort %d isn't 1 to 9", effort)
	}
	var outBuf *C.uchar
	var outSize C.size_t
	rc := C.wsi_jxl_recompress((*C.uchar)(unsafe.Pointer(&jpg[0])), C.size_t(len(jpg)), C.int(effort), &outBuf, &outSize)
	runtime.KeepAlive(jpg)
	switch rc {
	case 0:
	case -2:
		return nil, ErrNotReversible
	case -3:
		return nil, fmt.Errorf("codec/jpegxl: libjxl %s rejected turning LF smoothing off", EncoderVersion())
	default:
		return nil, fmt.Errorf("codec/jpegxl: recompressing the JPEG failed (%d)", int(rc))
	}
	jxl := C.GoBytes(unsafe.Pointer(outBuf), C.int(outSize))
	C.free(unsafe.Pointer(outBuf))

	jxl, err := wsijxl.AddJPEGDigest(jxl, jpg)
	if err != nil {
		return nil, fmt.Errorf("codec/jpegxl: add the JPEG digest: %w", err)
	}
	back, err := wsijxl.ReconstructJPEG(jxl, width, height)
	if err != nil {
		return nil, fmt.Errorf("codec/jpegxl: rebuilding the recompressed JPEG: %w", err)
	}
	if !bytes.Equal(back, jpg) {
		return nil, fmt.Errorf("codec/jpegxl: the recompressed JPEG rebuilds to different bytes: %w", ErrNotReversible)
	}
	return jxl, nil
}

// EncoderVersion is the linked libjxl's version, as "0.13.0".
func EncoderVersion() string {
	v := uint(C.wsi_jxl_encoder_version())
	return fmt.Sprintf("%d.%d.%d", v/1000000, v/1000%1000, v%1000)
}
