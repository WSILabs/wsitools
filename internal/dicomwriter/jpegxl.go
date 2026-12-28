package dicomwriter

import (
	"errors"
	"fmt"
	"image"

	otdecoder "github.com/wsilabs/wsireader/decoder"
	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"

	"github.com/wsilabs/wsitools/internal/source"
)

// JPEG XL frames' transfer syntax and color (wsitools#214;
// docs/superpowers/specs/2026-12-27-dicom-jpegxl-design.md). A JPEG XL
// header doesn't say whether its stream is lossless or coded in XYB, so a
// level that knows how its frames were made says so (JPEGXLModer), and the
// writer labels them by PS3.5 Table 8.2.15-1 and the WSM image's
// Photometric Interpretations (PS3.3 C.8.12.4.1.5), which list no XYB.

const (
	jpegxlLosslessTS      = "1.2.840.10008.1.2.4.110" // JPEG XL Lossless
	jpegxlRecompressionTS = "1.2.840.10008.1.2.4.111" // JPEG XL JPEG Recompression
)

// recompressedJPEGColor labels a JPEG XL frame carrying JPEG reconstruction
// data (a JPEG recompressed losslessly, as --reversible writes) as JPEG XL
// JPEG Recompression (.111), whose attributes are the JPEG's (PS3.5
// A.4.12): its Photometric Interpretation, read from the JPEG the frame
// rebuilds, and its lossy compression, ISO_10918_1. YBR_FULL, which .111
// doesn't allow, is YBR_FULL_422 (Table 8.2.15-1). lossyRatio, from the
// JPEG XL frames' bytes, is scaled to the JPEG's by this frame's sizes.
// ts is the frame's size, which bounds the rebuild.
func recompressedJPEGColor(jxl []byte, ts image.Point, icc []byte, lossyRatio float64) (ImageDescriptor, error) {
	jpg, err := wsijxl.ReconstructJPEG(jxl, ts.X, ts.Y)
	if err != nil {
		return ImageDescriptor{}, fmt.Errorf("rebuild the JPEG of a JPEG XL frame with reconstruction data: %w", err)
	}
	desc, err := codecColor(jpg, source.CompressionJPEG, icc, lossyRatio*float64(len(jxl))/float64(len(jpg)))
	if err != nil {
		return ImageDescriptor{}, err
	}
	desc.TransferSyntax = jpegxlRecompressionTS
	if desc.Photometric == "YBR_FULL" {
		desc.Photometric = "YBR_FULL_422"
	}
	return desc, nil
}

// JPEGXLMode is how a level's JPEG XL frames were coded.
type JPEGXLMode int

const (
	// JPEGXLUnknown: no level said; the frames are labeled JPEG XL (.112),
	// lossy, as before.
	JPEGXLUnknown JPEGXLMode = iota
	// JPEGXLLossless: lossless JPEG XL, in RGB (.110).
	JPEGXLLossless
	// JPEGXLLossyRGB: lossy JPEG XL coded in RGB, not XYB (.112, RGB).
	JPEGXLLossyRGB
	// JPEGXLLossyXYB: lossy JPEG XL coded in XYB (.112, XYB), written only
	// with Options.AllowXYB (wsitools#230).
	JPEGXLLossyXYB
)

// ErrJPEGXLXYB refuses JPEG XL frames coded in XYB without
// Options.AllowXYB: the WSM image's Photometric Interpretations (PS3.3
// C.8.12.4.1.5) list no XYB until DICOM CP 2693 is final, and labeling them
// RGB would misdescribe them (wsitools#230).
var ErrJPEGXLXYB = errors.New("JPEG XL frames are coded in XYB, which the Whole Slide Microscopy image doesn't list as a Photometric Interpretation until DICOM CP 2693 is final")

// ErrJPEGXLColor refuses JPEG XL frames that no Photometric Interpretation
// allowed for JPEG XL (.112: XYB, YBR_RCT, RGB; PS3.5 Table 8.2.15-1)
// describes: coded in YCbCr without JPEG reconstruction data, or coded in a
// way the codestream's headers don't show (an embedded ICC profile, say).
var ErrJPEGXLColor = errors.New("JPEG XL frames are coded in a color encoding no JPEG XL Photometric Interpretation describes")

// jpegxlPhotometric is the Photometric Interpretation of a JPEG XL frame
// copied as it is (one without JPEG reconstruction data, which
// recompressedJPEGColor labels), from its coded color (wsireader#181).
func jpegxlPhotometric(info otdecoder.CodestreamInfo) (string, error) {
	switch info.ColorEncoding {
	case otdecoder.ColorGrayscale:
		return "MONOCHROME2", nil
	case otdecoder.ColorRGB:
		return "RGB", nil
	case otdecoder.ColorXYB:
		if info.Components == 1 {
			return "", fmt.Errorf("%w (grayscale coded in XYB)", ErrJPEGXLColor)
		}
		return "XYB", nil // refused by writeInstance without Options.AllowXYB
	case otdecoder.ColorYCbCr:
		return "", fmt.Errorf("%w (YCbCr without JPEG reconstruction data)", ErrJPEGXLColor)
	default:
		return "", fmt.Errorf("%w (%s)", ErrJPEGXLColor, info.ColorEncoding)
	}
}

// JPEGXLModer is a source level that knows how its JPEG XL frames were
// coded.
type JPEGXLModer interface {
	JPEGXLMode() JPEGXLMode
}

// withJPEGXLMode is desc for a level whose JPEG XL frames were coded in
// mode: its transfer syntax, lossy status and Photometric Interpretation.
// desc is unchanged for frames that aren't JPEG XL or a mode not known.
func withJPEGXLMode(desc ImageDescriptor, mode JPEGXLMode) ImageDescriptor {
	if desc.TransferSyntax != jpegxlTS {
		return desc
	}
	rgb := desc.SamplesPerPixel == 3
	switch mode {
	case JPEGXLLossless:
		desc.TransferSyntax = jpegxlLosslessTS
		desc.Lossy, desc.LossyMethod = false, ""
		if rgb {
			desc.Photometric = "RGB"
		}
	case JPEGXLLossyRGB:
		desc.Lossy, desc.LossyMethod = true, "ISO_18181_1"
		if rgb {
			desc.Photometric = "RGB"
		}
	case JPEGXLLossyXYB:
		desc.Lossy, desc.LossyMethod = true, "ISO_18181_1"
		if rgb {
			desc.Photometric = "XYB"
		}
	}
	return desc
}
