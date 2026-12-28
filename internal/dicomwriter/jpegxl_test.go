package dicomwriter

import (
	"errors"
	"testing"

	otdecoder "github.com/wsilabs/wsireader/decoder"
)

// TestWithJPEGXLMode (wsitools#214): a level's JPEG XL mode sets its
// transfer syntax, lossy status and Photometric Interpretation.
func TestWithJPEGXLMode(t *testing.T) {
	base := ImageDescriptor{TransferSyntax: jpegxlTS, Photometric: "YBR_FULL_422", SamplesPerPixel: 3, Lossy: true, LossyMethod: "ISO_18181_1"}
	for _, c := range []struct {
		mode              JPEGXLMode
		ts, photo, method string
		lossy             bool
	}{
		{JPEGXLUnknown, jpegxlTS, "YBR_FULL_422", "ISO_18181_1", true},
		{JPEGXLLossless, jpegxlLosslessTS, "RGB", "", false},
		{JPEGXLLossyRGB, jpegxlTS, "RGB", "ISO_18181_1", true},
		{JPEGXLLossyXYB, jpegxlTS, "XYB", "ISO_18181_1", true},
	} {
		got := withJPEGXLMode(base, c.mode)
		if got.TransferSyntax != c.ts || got.Photometric != c.photo || got.Lossy != c.lossy || got.LossyMethod != c.method {
			t.Errorf("mode %d: %+v", c.mode, got)
		}
	}
	jpeg := ImageDescriptor{TransferSyntax: jpegBaselineTS, Photometric: "YBR_FULL_422", SamplesPerPixel: 3}
	if got := withJPEGXLMode(jpeg, JPEGXLLossless); got.TransferSyntax != jpegBaselineTS || got.Photometric != "YBR_FULL_422" {
		t.Errorf("a JPEG level changed: %+v", got)
	}
}

// TestJPEGXLPhotometric (wsitools#230): a JPEG XL frame copied as it is is
// labeled by its coded color (wsireader#181): RGB, MONOCHROME2 or XYB
// (which writeInstance refuses without Options.AllowXYB); YCbCr without
// reconstruction data, grayscale coded in XYB and an unknown coding have no
// JPEG XL Photometric Interpretation and are refused.
func TestJPEGXLPhotometric(t *testing.T) {
	for _, c := range []struct {
		color      otdecoder.ColorEncoding
		components int
		want       string
		err        error
	}{
		{otdecoder.ColorRGB, 3, "RGB", nil},
		{otdecoder.ColorGrayscale, 1, "MONOCHROME2", nil},
		{otdecoder.ColorXYB, 3, "XYB", nil},
		{otdecoder.ColorXYB, 1, "", ErrJPEGXLColor},
		{otdecoder.ColorYCbCr, 3, "", ErrJPEGXLColor},
		{otdecoder.ColorUnknown, 3, "", ErrJPEGXLColor},
	} {
		got, err := jpegxlPhotometric(otdecoder.CodestreamInfo{ColorEncoding: c.color, Components: c.components})
		if got != c.want || !errors.Is(err, c.err) || (c.err == nil) != (err == nil) {
			t.Errorf("%s, %d components: %q, %v; want %q, %v", c.color, c.components, got, err, c.want, c.err)
		}
	}
}
