package dicomwriter

// JPEG XL frames' transfer syntax and color (wsitools#214;
// docs/superpowers/specs/2026-12-27-dicom-jpegxl-design.md). A JPEG XL
// header doesn't say whether its stream is lossless or coded in XYB, so a
// level that knows how its frames were made says so (JPEGXLModer), and the
// writer labels them by PS3.5 Table 8.2.15-1 and the WSM image's
// Photometric Interpretations (PS3.3 C.8.12.4.1.5), which list no XYB.

const (
	jpegxlLosslessTS = "1.2.840.10008.1.2.4.110" // JPEG XL Lossless
)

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
)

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
	}
	return desc
}
