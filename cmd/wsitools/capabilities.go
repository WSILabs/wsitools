package main

import (
	"fmt"
	"strings"
)

// containerCaps describes a container's codec support. Codecs in neither set are
// unsupported (no encoder / no container slot).
type containerCaps struct {
	conformant    []string // wsitools writes it AND opentile reads it back
	nonconformant []string // writable bytes, NOT readable as this format
	redirect      string   // hint appended to an unsupported-codec error
}

// containerCapabilities is the single source of truth for codec×container support.
// Values are VERIFIED by the Phase-2 round-trip matrix (see the plan/spec).
// Forward-looking: this is the seam to delegate to an opentile capability API.
func containerCapabilities(container string) containerCaps {
	switch container {
	case "tiff":
		// Generic TIFF has no codec authority (unlike SVS/OME/DICOM): any codec
		// carried by a TIFF Compression tag is structurally valid, and wsitools
		// already writes non-libtiff private tags freely (e.g. jpeg2000=33003, the
		// Aperio convention). Every codec wsitools can write also round-trips
		// through our own reader (jpegxl decode fixed in opentile-go v0.60.2 /
		// #107), so none are gated. (wsitools#24)
		return containerCaps{
			conformant: []string{"jpeg", "jpeg2000", "htj2k", "avif", "webp", "jpegxl", "lzw", "deflate", "none"},
		}
	case "svs":
		// Aperio's SVS spec ("Digital Slides and Third-Party Data Interchange",
		// docs/, p. 14): SVS images "may be compressed with LZW (lossless)
		// compression, or with JPEG or JPEG2000". Uncompressed appears there only
		// for plain TIFF, and Deflate not at all (our SVS reader can't decode
		// it), so both are gated. (wsitools#18)
		return containerCaps{
			conformant:    []string{"jpeg", "jpeg2000", "lzw"},
			nonconformant: []string{"htj2k", "avif", "webp", "jpegxl", "none", "deflate"},
		}
	case "ome-tiff":
		// OME-TIFF allows LZW, Deflate (zlib) and uncompressed planes.
		return containerCaps{
			conformant:    []string{"jpeg", "jpeg2000", "lzw", "deflate", "none"},
			nonconformant: []string{"htj2k", "avif", "webp", "jpegxl"},
		}
	case "cog-wsi":
		// opentile-go v0.60.2 (#107) decodes JPEG-XL-in-TIFF, so jpegxl now
		// round-trips through our reader and is conformant — it was gated only on
		// that decoder bug (wsitools#24), not on any container limitation.
		return containerCaps{
			conformant: []string{"jpeg", "jpeg2000", "htj2k", "avif", "webp", "jpegxl", "lzw", "deflate", "none"},
		}
	case "dicom":
		return containerCaps{
			// JPEG XL: transfer syntaxes .110/.112, coded in RGB (wsitools#214).
			conformant: []string{"jpeg", "jpeg2000", "htj2k", "jpegxl"},
			redirect:   "DICOM has no transfer syntax for that codec; use jpeg, jpeg2000, htj2k or jpegxl",
		}
	case "dzi", "szi":
		return containerCaps{
			conformant: []string{"jpeg", "png"},
			redirect:   "Deep Zoom tiles are jpeg or png",
		}
	case "bif":
		return containerCaps{
			conformant: []string{"jpeg"},
			redirect:   "BIF is a JPEG container, written by verbatim tile-copy",
		}
	case "ife":
		return containerCaps{
			conformant: []string{"jpeg", "avif"},
			redirect:   "IFE tiles are jpeg or avif",
		}
	default:
		return containerCaps{}
	}
}

// svsSpecCodecGap reports a codec our reader can open in an SVS but that
// Aperio's SVS spec does not list (SVS codecs: LZW, JPEG, JPEG 2000).
func svsSpecCodecGap(container, codec string) bool {
	return container == "svs" && codec == "none"
}

// nonconformantReason says why codec is non-conformant for container, for an
// error message.
func nonconformantReason(container, codec string) string {
	if svsSpecCodecGap(container, codec) {
		return "Aperio's SVS spec allows only LZW, JPEG and JPEG 2000; use --to tiff, or --codec lzw for a lossless SVS"
	}
	return "not readable as " + container
}

// nonconformantWarning describes what --allow-nonconformant writes.
func nonconformantWarning(container, codec string) string {
	if svsSpecCodecGap(container, codec) {
		return "uncompressed tiles are outside Aperio's SVS spec (LZW, JPEG, JPEG 2000); readers may still open the file"
	}
	return "the bytes are valid but this tool's reader cannot open them as " + container
}

func codecInSet(set []string, v string) bool {
	for _, s := range set {
		if s == v {
			return true
		}
	}
	return false
}

// validateCodec classifies a (container, codec) pair into conformant / nonconformant
// / unsupported. Returns a non-empty warning for nonconformant-but-allowed; a
// non-nil error (abort before I/O) for nonconformant-without-allow or unsupported.
func validateCodec(container, codec string, allowNonconformant bool) (string, error) {
	caps := containerCapabilities(container)
	if codecInSet(caps.conformant, codec) {
		return "", nil
	}
	if codecInSet(caps.nonconformant, codec) {
		if allowNonconformant {
			return fmt.Sprintf("--codec %s into %s is non-conformant: %s", codec, container, nonconformantWarning(container, codec)), nil
		}
		return "", withCode(codeUnsupportedCodec, "", fmt.Errorf("--codec %s produces a non-conformant %s (%s); pass --allow-nonconformant to write it anyway", codec, container, nonconformantReason(container, codec)))
	}
	msg := fmt.Sprintf("--codec %s is not supported for --to %s", codec, container)
	if caps.redirect != "" {
		msg += " (" + caps.redirect + ")"
	}
	if len(caps.conformant) > 0 {
		msg += "; supported: " + strings.Join(caps.conformant, ", ")
	}
	return "", withCode(codeUnsupportedCodec, "", fmt.Errorf("%s", msg))
}
