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
		// SVS tiles are JPEG or JPEG 2000. ImageScope writes LZW and uncompressed
		// only through its TIFF export (an "Aperio TIFF": Aperio header, .tif),
		// never as SVS, so they are gated here even though readers open them;
		// --allow-nonconformant writes that Aperio TIFF. Deflate is not an Aperio
		// codec at all and our SVS reader does not decode it. (wsitools#18)
		return containerCaps{
			conformant:    []string{"jpeg", "jpeg2000"},
			nonconformant: []string{"htj2k", "avif", "webp", "jpegxl", "lzw", "none", "deflate"},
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
			conformant: []string{"jpeg", "jpeg2000", "htj2k"},
			redirect:   "DICOM has no transfer syntax for that codec; use jpeg, jpeg2000, or htj2k",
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

// aperioTIFFCodec reports whether codec is one Aperio writes only as an
// Aperio TIFF (ImageScope's TIFF export), not as SVS.
func aperioTIFFCodec(container, codec string) bool {
	return container == "svs" && (codec == "lzw" || codec == "none")
}

// nonconformantReason says why codec is non-conformant for container, for an
// error message.
func nonconformantReason(container, codec string) string {
	if aperioTIFFCodec(container, codec) {
		return "Aperio writes " + codec + " slides as Aperio TIFF, not SVS; use --to tiff for a lossless TIFF"
	}
	return "not readable as " + container
}

// nonconformantWarning describes what --allow-nonconformant writes.
func nonconformantWarning(container, codec string) string {
	if aperioTIFFCodec(container, codec) {
		return "this writes an Aperio TIFF (Aperio header, " + codec + " tiles), as ImageScope's TIFF export does, not an SVS"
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
		return "", fmt.Errorf("--codec %s produces a non-conformant %s (%s); pass --allow-nonconformant to write it anyway", codec, container, nonconformantReason(container, codec))
	}
	msg := fmt.Sprintf("--codec %s is not supported for --to %s", codec, container)
	if caps.redirect != "" {
		msg += " (" + caps.redirect + ")"
	}
	if len(caps.conformant) > 0 {
		msg += "; supported: " + strings.Join(caps.conformant, ", ")
	}
	return "", fmt.Errorf("%s", msg)
}
