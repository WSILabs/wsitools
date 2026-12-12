package main

import (
	"strings"
	"testing"
)

func TestValidateCodec(t *testing.T) {
	cases := []struct {
		container, codec string
		allow            bool
		wantErr          bool
		wantWarn         bool
	}{
		// conformant → ok, no warn
		{"tiff", "jpeg2000", false, false, false},
		{"svs", "jpeg2000", false, false, false},
		{"cog-wsi", "avif", false, false, false},
		{"dzi", "png", false, false, false},
		{"dicom", "htj2k", false, false, false},
		// jpegxl round-trips through opentile-go v0.60.2 (#107 fix), so it's
		// conformant for the permissive TIFF-family containers now (wsitools#24).
		{"tiff", "jpegxl", false, false, false},
		{"cog-wsi", "jpegxl", false, false, false},
		// nonconformant → error by default, warn under --allow
		{"ome-tiff", "avif", false, true, false},
		{"ome-tiff", "avif", true, false, true},
		// SVS/OME still gate jpegxl (Aperio/OpenSlide + OME readers don't read it).
		{"ome-tiff", "jpegxl", false, true, false},
		{"svs", "jpegxl", false, true, false},
		{"svs", "avif", false, true, false},
		{"svs", "avif", true, false, true},
		// unsupported → hard error regardless of --allow
		{"dicom", "avif", false, true, false},
		{"dicom", "avif", true, true, false},
		{"dzi", "avif", false, true, false},
		{"dzi", "avif", true, true, false},
		{"szi", "jpeg2000", true, true, false},
		// lossless TIFF codecs (wsitools#18): conformant for tiff / ome-tiff /
		// cog-wsi; svs takes lzw (Aperio's SVS spec lists it) but gates none and
		// deflate; unsupported for dicom and dzi.
		{"tiff", "lzw", false, false, false},
		{"tiff", "deflate", false, false, false},
		{"tiff", "none", false, false, false},
		{"ome-tiff", "lzw", false, false, false},
		{"ome-tiff", "deflate", false, false, false},
		{"ome-tiff", "none", false, false, false},
		{"cog-wsi", "lzw", false, false, false},
		{"cog-wsi", "none", false, false, false},
		{"svs", "lzw", false, false, false},
		{"svs", "none", false, true, false},
		{"svs", "none", true, false, true},
		{"svs", "deflate", false, true, false},
		{"svs", "deflate", true, false, true},
		{"dicom", "lzw", true, true, false},
		{"dzi", "none", true, true, false},
	}
	for _, c := range cases {
		t.Run(c.container+"/"+c.codec, func(t *testing.T) {
			warn, err := validateCodec(c.container, c.codec, c.allow)
			if (err != nil) != c.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, c.wantErr)
			}
			if (warn != "") != c.wantWarn {
				t.Fatalf("warn=%q wantWarn=%v", warn, c.wantWarn)
			}
		})
	}
}

// TestSVSUncompressedGateCitesSpec: the svs gate for uncompressed names the
// real reason (outside Aperio's SVS codec list), not "not readable", since our
// reader does open it (wsitools#18).
func TestSVSUncompressedGateCitesSpec(t *testing.T) {
	_, err := validateCodec("svs", "none", false)
	if err == nil || !strings.Contains(err.Error(), "SVS spec") || strings.Contains(err.Error(), "not readable") {
		t.Errorf("svs/none error = %v, want the SVS spec reason", err)
	}
	warn, err := validateCodec("svs", "none", true)
	if err != nil || !strings.Contains(warn, "SVS spec") {
		t.Errorf("svs/none allowed: warn %q, err %v", warn, err)
	}
	if _, err := validateCodec("svs", "deflate", false); err == nil || !strings.Contains(err.Error(), "not readable") {
		t.Errorf("svs/deflate error = %v, want not readable", err)
	}
}

func TestContainerCapabilitiesIFE(t *testing.T) {
	caps := containerCapabilities("ife")
	for _, c := range []string{"jpeg", "avif"} {
		if !codecInSet(caps.conformant, c) {
			t.Errorf("ife should accept %s", c)
		}
	}
	for _, c := range []string{"jpeg2000", "htj2k", "jpegxl", "webp", "png"} {
		if codecInSet(caps.conformant, c) {
			t.Errorf("ife should NOT list %s conformant", c)
		}
	}
}
