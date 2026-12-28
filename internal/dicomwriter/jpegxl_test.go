package dicomwriter

import "testing"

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
