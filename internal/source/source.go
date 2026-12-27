// Package source is a thin adapter between the wsitools CLI and wsireader.
// It exposes a unified streaming-friendly tile API over wsireader's
// synthesized tile geometry. Whatever wsireader's various format-specific
// quirks are, the CLI consumes them through the Source interface uniformly.
package source

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	dicom "github.com/wsilabs/wsireader/formats/dicom"
)

// Source is what the transcode CLI consumes. Wraps an wsireader Tiler.
type Source interface {
	// Format returns one of the wsireader.Format* string values.
	Format() string

	// Levels returns the pyramid levels in order, L0 first.
	Levels() []Level

	// Associated returns the source's associated images (label, macro,
	// thumbnail, overview, probability, map) — the union of what
	// wsireader's various format-specific readers expose.
	Associated() []AssociatedImage

	// Metadata returns cross-format scanner / acquisition facts.
	Metadata() Metadata

	// SourceImageDescription returns the L0 IFD's raw ImageDescription
	// string for TIFF-dialect sources, or "" for non-TIFF sources (IFE).
	// Errors are silenced — a missing or malformed tag yields "".
	SourceImageDescription() string

	// Close releases the source's file handles. Implementations must make it
	// idempotent: in-place edits close the source before replacing its file.
	Close() error
}

// Level is one pyramid level.
type Level interface {
	Index() int
	Size() image.Point     // image dimensions in pixels
	TileSize() image.Point // tile dimensions; preserved verbatim on output
	Grid() image.Point     // tilesX × tilesY
	// Overlapping reports whether this level's stored tiles overlap (a stitched
	// BIF level): Grid then does NOT tile Size, and per-tile accessors return the
	// raw overlapping tiles — consumers must read via the region API
	// (ScaledStrips) and must not verbatim tile-copy. wsireader #71 / v0.48.0.
	Overlapping() bool
	Compression() Compression

	// TileMaxSize returns an upper bound on any tile's compressed-byte
	// length on this level — sized for sync.Pool buffers.
	TileMaxSize() int

	// TileInto writes the raw compressed tile bytes at (x, y) into dst
	// and returns the number of bytes written. dst must have len >=
	// TileMaxSize(); shorter buffers return io.ErrShortBuffer. The
	// returned slice (dst[:n]) is the canonical byte form for the
	// transcode/downsample decoder pipeline.
	TileInto(x, y int, dst []byte) (int, error)

	// DecodedTile decodes the tile at (x, y) to RGB pixels via wsireader's
	// level-decode, which handles EVERY source compression (JPEG / JPEG 2000 /
	// LZW / uncompressed / Deflate / …) with the TIFF tile-dims + predictor
	// context that standalone codec-of-bytes decode lacks. Use this for the
	// transcode / hash decode paths rather than picking a codec by compression.
	DecodedTile(x, y int) (*decoder.Image, error)
}

// AssociatedImage is one of label / macro / thumbnail / overview /
// probability / map / associated.
type AssociatedImage interface {
	// Type returns the associated-image type (label/macro/thumbnail/...),
	// mirroring wsireader's AssociatedImage.Type().
	Type() string
	Size() image.Point
	Compression() Compression
	Bytes() ([]byte, error) // self-contained encoded blob

	// Decode returns the faithfully-decoded pixels (delegates to wsireader,
	// which owns all codec / LZW-predictor / TIFF-strip handling).
	Decode(opts decoder.DecodeOptions) (*decoder.Image, error)

	// Source returns the faithful on-disk source form (verbatim strips + TIFF
	// tags) for byte-identical re-emission into a new standalone TIFF; ok=false
	// for synthesized / tiled / non-TIFF associated images. Delegates to
	// wsireader's AssociatedImage.Encoding() (GH opentile-go#22).
	Source() (wsireader.AssociatedEncoding, bool)

	// IFDOffset returns the byte offset of the backing TIFF IFD for
	// TIFF-family slides; ok=false otherwise.
	IFDOffset() (int64, bool)
}

// Compression mirrors wsireader's Compression enum.
type Compression int

const (
	CompressionUnknown Compression = iota
	CompressionJPEG
	CompressionJPEG2000
	CompressionLZW
	CompressionDeflate
	CompressionNone
	CompressionAVIF
	CompressionIrisProprietary
	CompressionWebP
	CompressionJPEGXL
	CompressionHTJ2K
	CompressionPNG
)

func (c Compression) String() string {
	switch c {
	case CompressionJPEG:
		return "jpeg"
	case CompressionJPEG2000:
		return "jpeg2000"
	case CompressionLZW:
		return "lzw"
	case CompressionDeflate:
		return "deflate"
	case CompressionNone:
		return "none"
	case CompressionAVIF:
		return "avif"
	case CompressionIrisProprietary:
		return "iris-proprietary"
	case CompressionWebP:
		return "webp"
	case CompressionJPEGXL:
		return "jpegxl"
	case CompressionHTJ2K:
		return "htj2k"
	case CompressionPNG:
		return "png"
	}
	return "unknown"
}

// Metadata is the cross-format scanner / acquisition info.
type Metadata struct {
	Make, Model, Software, SerialNumber string
	// Writer identifies the software that WROTE this file, as distinct from
	// Software (the scanner/acquisition software). For wsitools-produced files
	// this is "wsitools/<version>"; opentile derives it per format (OME Creator,
	// the generic-TIFF wsi-tools provenance block, the cog-wsi version tag, …).
	Writer              string
	Magnification       float64
	MPP                 float64 // one µm/px for both axes, by OneMPP (0 if unknown or not square)
	MPPX                float64 // µm/px, X axis; 0 if unknown
	MPPY                float64 // µm/px, Y axis; 0 if unknown
	ICCProfile          []byte  // embedded color profile; nil if none
	AcquisitionDateTime time.Time
	Raw                 map[string]string
	// Properties is the reader's full vendor/provenance key→value bag (opentile's
	// Metadata.Properties): aperio.*, tiff.*, wsi-tools.*, cog-wsi.* and friends.
	// Distinct from Raw (a small, writer-consumed bag). nil if the reader exposes
	// none. Read-only — do not mutate.
	Properties map[string]string
	// ExtendedDepthOfField marks pixels the scanner combined from several
	// focal planes (focus stacking), as the plane read belongs to an EDF
	// pyramid. EDFFocalPlanes and EDFFocalPlaneSpacingMicrons say how: the
	// number of planes combined and their spacing in µm, 0 when the file
	// doesn't record them. The DICOM writer labels its output EDF from
	// these (PS3.3 C.8.12.4).
	ExtendedDepthOfField        bool
	EDFFocalPlanes              int
	EDFFocalPlaneSpacingMicrons float64
}

// AmbiguousSeriesError is returned by Open when a directory input resolves to
// more than one distinct DICOM WSM series. A single .dcm instance is never
// ambiguous (it anchors to its own SeriesUID).
type AmbiguousSeriesError struct {
	Path   string
	Series []dicom.SeriesInfo
}

func (e *AmbiguousSeriesError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s contains %d distinct WSM series:\n", e.Path, len(e.Series))
	for _, s := range e.Series {
		fmt.Fprintf(&b, "  • %s  (%s %s, %d levels, %gx)\n",
			s.SeriesUID, s.Manufacturer, s.Model, s.LevelCount, s.Magnification)
	}
	b.WriteString("Specify one by passing the path to a .dcm instance of the series you want.")
	return b.String()
}

var (
	// ErrUnsupportedFormat is returned by Open for source formats whose
	// wsireader reader reports zero tile geometry on level 0. Call sites
	// wrap this sentinel with a format-specific diagnostic via fmt.Errorf.
	ErrUnsupportedFormat = errors.New("source: format unsupported")

	// ErrUnsupportedSourceCompression is returned when a tile uses a
	// compression we can't decode (e.g., Iris-proprietary).
	ErrUnsupportedSourceCompression = errors.New("source: source compression not decodable")
)

// LevelPredictor returns the TIFF Predictor (tag 317) of l's RAW tile bytes:
// 2 for horizontal differencing, 0 for none. Decoded reads (DecodedTile)
// already reverse it; a writer that copies raw tiles (TileInto) verbatim into
// a TIFF must emit the same Predictor on that level, or every reader decodes
// the differenced rows as pixels (wsireader#50). Levels that don't report a
// predictor (non-TIFF sources, synthesized levels) have none.
func LevelPredictor(l Level) uint16 {
	if p, ok := l.(interface{ Predictor() int }); ok && p.Predictor() > 1 {
		return uint16(p.Predictor())
	}
	return 0
}
