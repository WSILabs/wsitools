package dicomwriter

import (
	"errors"
	"fmt"
	"image"
	"math"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/frame"
	"github.com/WSILabs/dicom/pkg/tag"
	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// encapsulatePixelData reads every tile of level `level` of each plane and
// re-encapsulates the verbatim compressed frame bytes into a single
// encapsulated PixelData element. Frames follow frameTiles, the tile each
// frame holds, when it is non-nil (TILED_SPARSE, one plane). Otherwise they
// are in TILED_FULL order: along each row, down the rows, then plane by
// plane (PS3.3 C.7.6.17.3), frameIndex = z*gridX*gridY + ty*gridX + tx.
//
// For a DICOM source, TileInto returns the raw encapsulated JPEG frame bytes
// exactly as stored, so the copy is byte-for-byte — except an odd-length frame
// is padded with a trailing 0x00 to satisfy DICOM's even-length fragment
// requirement (PS3.5 §7.5/§A.4). Pixel content is unchanged, since JPEG decoders
// stop at the EOI marker.
//
// The returned Element is HAND-BUILT (VR "OB", undefined length) rather than
// constructed via dicom.NewElement(tag.PixelData, ...): NewElement forces
// VR "OW" with ValueLength=0, which sends dicom.Write down the native branch
// and SIGSEGVs on a nil NativeData. See smoke_test.go.
//
// The second return value is the total compressed byte count across all frames,
// used by the caller to compute LossyImageCompressionRatio.
//
// With emptyTiles, a tile whose read reports wsireader.ErrSparseTile is left
// out (Options.EmptyTiles); then kept is the tile each written frame holds,
// in frame order, for a TILED_SPARSE instance. kept is nil when every tile
// was written.
func encapsulatePixelData(planes []source.Source, level int, frameTiles []image.Point, onFrame func() error, emptyTiles bool) (_ *dicom.Element, _ int64, kept []image.Point, _ error) {
	src := planes[0]
	if level < 0 || level >= len(src.Levels()) {
		return nil, 0, nil, fmt.Errorf("level %d out of range (0..%d)", level, len(src.Levels())-1)
	}
	grid := src.Levels()[level].Grid()
	if frameTiles == nil {
		frameTiles = make([]image.Point, 0, grid.X*grid.Y)
		for ty := 0; ty < grid.Y; ty++ {
			for tx := 0; tx < grid.X; tx++ {
				frameTiles = append(frameTiles, image.Point{X: tx, Y: ty})
			}
		}
	}

	frames := make([]*frame.Frame, 0, len(frameTiles)*len(planes))
	var totalBytes int64
	written := make([]image.Point, 0, len(frameTiles))
	empty := 0
	for z, pl := range planes {
		lvl := pl.Levels()[level]
		buf := make([]byte, lvl.TileMaxSize())
		for _, t := range frameTiles {
			tx, ty := t.X, t.Y
			n, err := lvl.TileInto(tx, ty, buf)
			if err != nil && emptyTiles && len(planes) == 1 && errors.Is(err, wsireader.ErrSparseTile) {
				empty++
				if onFrame != nil {
					if err := onFrame(); err != nil {
						return nil, 0, nil, err
					}
				}
				continue
			}
			if err != nil {
				if len(planes) > 1 {
					return nil, 0, nil, fmt.Errorf("focal plane %d: read tile (%d,%d): %w", z, tx, ty, err)
				}
				return nil, 0, nil, fmt.Errorf("read tile (%d,%d): %w", tx, ty, err)
			}
			written = append(written, t)
			// Copy out of the reused buffer before the next iteration overwrites it.
			data := append([]byte(nil), buf[:n]...)
			totalBytes += int64(n)
			if onFrame != nil {
				if err := onFrame(); err != nil {
					return nil, 0, nil, err
				}
			}
			// DICOM encapsulated fragment Items must have even length
			// (PS3.5 §7.5/§A.4). Pad an odd-length JPEG frame with a
			// trailing 0x00; decoders ignore bytes after the EOI marker,
			// so pixel data is preserved verbatim.
			if len(data)%2 != 0 {
				data = append(data, 0x00)
			}
			frames = append(frames, &frame.Frame{
				Encapsulated:     true,
				EncapsulatedData: frame.EncapsulatedFrame{Data: data},
			})
		}
	}

	if empty > 0 {
		if len(frames) == 0 {
			return nil, 0, nil, fmt.Errorf("level %d: every tile is empty; an instance needs at least one frame", level)
		}
		kept = written
	}

	pdValue, err := dicom.NewValue(dicom.PixelDataInfo{
		IsEncapsulated: true,
		Offsets:        basicOffsetTable(frameLengths(frames)),
		Frames:         frames,
	})
	if err != nil {
		return nil, 0, nil, fmt.Errorf("build PixelData value: %w", err)
	}
	elem := &dicom.Element{
		Tag:                    tag.PixelData,
		ValueRepresentation:    tag.VRPixelData,
		RawValueRepresentation: "OB",                  // encapsulated => OB, not OW
		ValueLength:            tag.VLUndefinedLength, // 0xffffffff => encapsulated branch
		Value:                  pdValue,
	}
	return elem, totalBytes, kept, nil
}

// basicOffsetTable returns the Basic Offset Table for frames of the given
// (even-padded) byte lengths, written one fragment each: entry i is the byte
// offset of frame i's item tag, counted from the first item tag after the
// table (PS3.5 §A.4). Each item is an
// 8-byte tag + length followed by the (even-padded) frame bytes. Readers use
// the table to find a frame without reading the ones before it.
//
// The entries are 32-bit, so when a frame starts 4 GiB or more into the
// pixel data the table can't hold it; then it returns nil, which writes the
// empty table the standard allows (readers walk the items instead). A
// non-empty table must be correct: an all-zero one, which this writer used
// to emit, makes readers that trust it return the first frame for every
// tile (WSILabs/wsitools#49).
func basicOffsetTable(lengths []int) []uint32 {
	offsets := make([]uint32, len(lengths))
	var off uint64
	for i, n := range lengths {
		if off > math.MaxUint32 {
			return nil
		}
		offsets[i] = uint32(off)
		off += 8 + uint64(n)
	}
	return offsets
}

// frameLengths returns each frame's encapsulated byte count.
func frameLengths(frames []*frame.Frame) []int {
	out := make([]int, len(frames))
	for i, f := range frames {
		out[i] = len(f.EncapsulatedData.Data)
	}
	return out
}
