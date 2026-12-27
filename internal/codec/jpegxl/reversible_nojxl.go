//go:build nojxl

package jpegxl

import "errors"

// ErrNotReversible: see reversible.go.
var ErrNotReversible = errors.New("codec/jpegxl: libjxl can't recompress this JPEG reversibly")

// DefaultEffort is libjxl's default encoder effort.
const DefaultEffort = 7

// RecompressJPEG fails: this build has no JPEG XL (-tags nojxl).
func RecompressJPEG(jpg []byte, width, height, effort int) ([]byte, error) {
	return nil, errors.New("codec/jpegxl: JPEG XL is not built in (-tags nojxl)")
}

// EncoderVersion is "" without JPEG XL.
func EncoderVersion() string { return "" }
