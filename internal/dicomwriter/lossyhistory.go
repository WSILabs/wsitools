package dicomwriter

import (
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// Lossy Image Compression Method terms for lossy steps DICOM defines none
// for. Method's values are Defined Terms, which "may be extended by
// implementers" (PS3.5 6.3); these are documented in docs/commands.md.
const (
	MethodWebP = "WEBP" // lossy WebP (VP8)
	MethodAVIF = "AVIF" // AVIF (AV1, ISO/IEC 23000-22)
)

// LossyHistory is the lossy compression an image went through before this
// write (PS3.3 C.7.6.1.1.5; wsitools#227). Methods and Ratios correspond,
// earliest step first.
type LossyHistory struct {
	Lossy   bool
	Methods []string
	Ratios  []float64
	// Carried: the frames are written as they were stored and Methods and
	// Ratios are their recorded history, own coding included (a DICOM
	// source's, copied or recompressed reversibly): written as they are.
	// Otherwise the frames' own lossy coding, if any, follows the steps.
	Carried bool
}

// withLossyHistory applies h to d, the frames' own coding: Lossy Image
// Compression stays "01" once any step was lossy, and Method and Ratio list
// every lossy step, earliest first.
func withLossyHistory(d ImageDescriptor, h LossyHistory) ImageDescriptor {
	if h.Carried && len(h.Methods) > 0 {
		d.Lossy = true
		d.LossyMethods = append([]string(nil), h.Methods...)
		d.LossyRatios = append([]float64(nil), h.Ratios...)
		return d
	}
	if h.Carried {
		// Nothing recorded: the frames' own coding, kept lossy if the
		// source said so.
		d.Lossy = d.Lossy || h.Lossy
		return d
	}
	methods := append([]string(nil), h.Methods...)
	ratios := append([]float64(nil), h.Ratios...)
	if d.Lossy && d.LossyMethod != "" {
		methods = append(methods, d.LossyMethod)
		ratios = append(ratios, d.LossyRatio)
	}
	d.Lossy = d.Lossy || h.Lossy
	if len(methods) > 0 {
		d.LossyMethods, d.LossyRatios = methods, ratios
	}
	return d
}

// StoredLossy is the lossy step lvl's tiles are stored with, judged by its
// first stored tile as the writer would label it: its method (MethodWebP or
// MethodAVIF where DICOM defines none) and the level's ratio, its
// uncompressed size over its stored bytes (approximate, as C.7.6.1.1.5.2
// allows). Lossless storage (LZW, Deflate, PNG, none, lossless JPEG 2000)
// is no step: Lossy false.
func StoredLossy(lvl source.Level) (LossyHistory, error) {
	tile, err := firstStoredTile(lvl)
	if err != nil {
		return LossyHistory{}, err
	}
	if tile == nil {
		return LossyHistory{}, nil // no tile holds data
	}
	var method string
	switch c := lvl.Compression(); c {
	case source.CompressionLZW, source.CompressionDeflate, source.CompressionNone, source.CompressionPNG:
		return LossyHistory{}, nil
	case source.CompressionWebP:
		if isLosslessWebP(tile) {
			return LossyHistory{}, nil
		}
		method = MethodWebP
	case source.CompressionAVIF:
		// Lossless AVIF is rare and not cheap to tell; over-claiming lossy
		// is the safer mistake.
		method = MethodAVIF
	case source.CompressionJPEG, source.CompressionJPEG2000, source.CompressionHTJ2K, source.CompressionJPEGXL:
		desc, err := frameColor(tile, c, lvl.TileSize(), nil, 1)
		if err != nil {
			return LossyHistory{}, err
		}
		if !desc.Lossy {
			return LossyHistory{}, nil
		}
		method = desc.LossyMethod
	default:
		return LossyHistory{}, fmt.Errorf("level %d: no lossy history for %s tiles", lvl.Index(), c)
	}
	return LossyHistory{Lossy: true, Methods: []string{method}, Ratios: []float64{storedRatio(lvl, len(tile))}}, nil
}

// firstStoredTile is lvl's first tile in row-major order that holds data,
// or nil when none does.
func firstStoredTile(lvl source.Level) ([]byte, error) {
	buf := make([]byte, lvl.TileMaxSize())
	g := lvl.Grid()
	for y := range g.Y {
		for x := range g.X {
			n, err := lvl.TileInto(x, y, buf)
			if errors.Is(err, wsireader.ErrSparseTile) || errors.Is(err, wsireader.ErrTileNotStored) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("level %d: read tile (%d,%d): %w", lvl.Index(), x, y, err)
			}
			return buf[:n], nil
		}
	}
	return nil, nil
}

// storedRatio is lvl's uncompressed size over the bytes its tiles are
// stored in, from the source's tile tables (tiles with no stored bytes, a
// sparse level's empty ones, left out); where those don't say, the first
// stored tile's ratio (of probeBytes) stands in.
func storedRatio(lvl source.Level, probeBytes int) float64 {
	ts, g := lvl.TileSize(), lvl.Grid()
	perTile := int64(ts.X) * int64(ts.Y) * 3
	var stored, tiles int64
	for y := range g.Y {
		for x := range g.X {
			if loc, ok := source.TileLocationOf(lvl, x, y); ok {
				stored += loc.Length
				tiles++
			}
		}
	}
	if stored == 0 {
		return float64(perTile) / float64(max(probeBytes, 1))
	}
	return float64(tiles*perTile) / float64(stored)
}

// isLosslessWebP reports whether a WebP stream is VP8L (lossless): the
// RIFF chunks after its header hold a VP8L image chunk, not a VP8 one.
func isLosslessWebP(b []byte) bool {
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return false
	}
	for off := 12; off+8 <= len(b); {
		id := string(b[off : off+4])
		size := int(uint32(b[off+4]) | uint32(b[off+5])<<8 | uint32(b[off+6])<<16 | uint32(b[off+7])<<24)
		switch id {
		case "VP8L":
			return true
		case "VP8 ":
			return false
		}
		off += 8 + size + size&1
	}
	return false
}
