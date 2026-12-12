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
		// cog-wsi; gated for svs (Aperio writes lzw/none only as Aperio TIFF);
		// unsupported for dicom and dzi.
		{"tiff", "lzw", false, false, false},
		{"tiff", "deflate", false, false, false},
		{"tiff", "none", false, false, false},
		{"ome-tiff", "lzw", false, false, false},
		{"ome-tiff", "deflate", false, false, false},
		{"ome-tiff", "none", false, false, false},
		{"cog-wsi", "lzw", false, false, false},
		{"cog-wsi", "none", false, false, false},
		{"svs", "lzw", false, true, false},
		{"svs", "lzw", true, false, true},
		{"svs", "none", false, true, false},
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

// TestSVSLosslessGateExplainsAperioTIFF: the svs gate for lzw/none names the
// real reason (Aperio TIFF, not SVS), not "not readable" (wsitools#18).
func TestSVSLosslessGateExplainsAperioTIFF(t *testing.T) {
	for _, c := range []string{"lzw", "none"} {
		_, err := validateCodec("svs", c, false)
		if err == nil || !strings.Contains(err.Error(), "Aperio TIFF") || strings.Contains(err.Error(), "not readable") {
			t.Errorf("svs/%s error = %v, want the Aperio TIFF reason", c, err)
		}
		warn, err := validateCodec("svs", c, true)
		if err != nil || !strings.Contains(warn, "Aperio TIFF") {
			t.Errorf("svs/%s allowed: warn %q, err %v", c, warn, err)
		}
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
