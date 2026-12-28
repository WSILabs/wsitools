//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WSILabs/dicom/pkg/tag"
)

// TestDICOMJPEGXL (wsitools#214): --codec jpegxl into DICOM writes lossy
// JPEG XL coded in RGB, not XYB (the WSM image lists no XYB Photometric
// Interpretation), as JPEG XL (.112), labeled RGB and lossy
// (ISO_18181_1); --quality 100 writes JPEG XL Lossless (.110), RGB.
func TestDICOMJPEGXL(t *testing.T) {
	bin := buildOnce(t)
	in := filepath.Join(testdir(t), "svs/CMU-1-Small-Region.svs")
	if _, err := os.Stat(in); err != nil {
		t.Skip("CMU-1-Small-Region.svs missing")
	}
	dir := t.TempDir()
	for _, c := range []struct {
		name, quality, ts, lossy, method string
	}{
		{"lossy", "85", "1.2.840.10008.1.2.4.112", "01", "ISO_18181_1"},
		// The lossy flag isn't checked for lossless output: a lossy source
		// should keep "01" (wsitools#227).
		{"lossless", "100", "1.2.840.10008.1.2.4.110", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := filepath.Join(dir, c.name)
			if o, err := runCLI(bin, "convert", "--to", "dicom", "--codec", "jpegxl", "--quality", c.quality, "-o", out, in); err != nil {
				t.Fatalf("%v\n%s", err, o)
			}
			ts := dcmStrings(t, out, tag.TransferSyntaxUID, false)
			photo := dcmStrings(t, out, tag.PhotometricInterpretation, false)
			lossy := dcmStrings(t, out, tag.LossyImageCompression, false)
			method := dcmStrings(t, out, tag.LossyImageCompressionMethod, false)
			pyramid := 0
			for name, v := range ts {
				if !strings.HasPrefix(v, "1.2.840.10008.1.2.4.11") {
					continue // an associated image (JPEG)
				}
				pyramid++
				if v != c.ts || photo[name] != "RGB" || (c.lossy != "" && (lossy[name] != c.lossy || method[name] != c.method)) {
					t.Errorf("%s: transfer syntax %s, %s, lossy %q %q; want %s, RGB, %q %q",
						name, v, photo[name], lossy[name], method[name], c.ts, c.lossy, c.method)
				}
			}
			if pyramid == 0 {
				t.Fatalf("no JPEG XL instance among %v", ts)
			}
			if o, err := runCLI(bin, "validate", out); err != nil {
				t.Errorf("validate: %v\n%s", err, o)
			}
		})
	}
}
