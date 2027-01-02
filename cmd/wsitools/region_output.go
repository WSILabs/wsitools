package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/wsilabs/wsireader/decoder"
	otresample "github.com/wsilabs/wsireader/resample"

	"github.com/wsilabs/wsitools/internal/codec"
	jpegcodec "github.com/wsilabs/wsitools/internal/codec/jpeg"
	"github.com/wsilabs/wsitools/internal/memlimit"
	"github.com/wsilabs/wsitools/internal/tiff"
)

// regionKind is the image format region writes, from the output's
// extension (wsitools#137).
type regionKind string

const (
	regionPNG  regionKind = "png"
	regionJPEG regionKind = "jpeg"
	regionTIFF regionKind = "tiff"
)

// regionOutputKind is the format of the output path's extension.
func regionOutputKind(path string) (regionKind, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return regionPNG, nil
	case ".jpg", ".jpeg":
		return regionJPEG, nil
	case ".tif", ".tiff":
		return regionTIFF, nil
	}
	return "", withCode(codeUsage, "", fmt.Errorf("--output %q: name a .png, .jpg (.jpeg) or .tif (.tiff) file", path))
}

// regionJPEGMax is JPEG's largest width or height.
const regionJPEGMax = 65535

// regionResampleKernel is the --resample filter. area is the exact area
// average, wsireader's box filter; region never enlarges, so every
// choice shrinks or keeps the size.
func regionResampleKernel(s string) (otresample.Kernel, error) {
	switch s {
	case "", "area":
		return otresample.Box, nil
	case "lanczos":
		return otresample.Lanczos, nil
	case "bilinear":
		return otresample.Bilinear, nil
	case "nearest":
		return otresample.Nearest, nil
	}
	return 0, withCode(codeUsage, "", fmt.Errorf("--resample: want area, lanczos, bilinear or nearest, got %q", s))
}

// errRegionEnlarge refuses an output larger than its region: region only
// keeps or shrinks the size.
func errRegionEnlarge(what string, rw, rh int) error {
	return withCode(codeUsage, "", fmt.Errorf("%s is larger than the %dx%d region; region doesn't enlarge", what, rw, rh))
}

// regionScaledSize is the output size of an rw×rh level-0 region under
// --scale s (0 < s ≤ 1).
func regionScaledSize(s float64, rw, rh int) (int, int, error) {
	if !(s > 0) {
		return 0, 0, withCode(codeUsage, "", fmt.Errorf("--scale must be more than 0, got %g", s))
	}
	if s > 1 {
		return 0, 0, errRegionEnlarge(fmt.Sprintf("--scale %g", s), rw, rh)
	}
	return max(1, int(math.Round(float64(rw)*s))), max(1, int(math.Round(float64(rh)*s))), nil
}

// regionSizeOf is the output size --size W or W,H gives an rw×rh region:
// W alone keeps the region's aspect ratio.
func regionSizeOf(spec string, rw, rh int) (int, int, error) {
	parts := strings.Split(spec, ",")
	if len(parts) > 2 {
		return 0, 0, withCode(codeUsage, "", fmt.Errorf("--size %q: want W or W,H", spec))
	}
	vals := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 1 {
			return 0, 0, withCode(codeUsage, "", fmt.Errorf("--size %q: want W or W,H, positive whole numbers", spec))
		}
		vals[i] = n
	}
	w := vals[0]
	h := max(1, int(math.Round(float64(rh)*float64(w)/float64(rw))))
	if len(vals) == 2 {
		h = vals[1]
	}
	if w > rw || h > rh {
		return 0, 0, errRegionEnlarge(fmt.Sprintf("--size %dx%d", w, h), rw, rh)
	}
	return w, h, nil
}

// regionBytesPerPixel is about how much memory writing one output pixel
// takes: the decoded pixels, plus PNG's filtered copy (a byte per row
// more), plus the encoded file.
func regionBytesPerPixel(kind regionKind, samples int) int64 {
	if kind == regionPNG {
		return int64(samples) + 4 + 3
	}
	return int64(samples) + 3
}

// checkRegionFits refuses, before anything is read, an output whose
// pixels wouldn't fit in the memory limit, saying how large it is.
func checkRegionFits(kind regionKind, w, h, samples int) error {
	if kind == regionJPEG && (w > regionJPEGMax || h > regionJPEGMax) {
		return withCode(codeUsage, "", fmt.Errorf("a %dx%d JPEG is too large: JPEG holds at most %d pixels on a side; write a .tif or .png, or ask for a smaller --size or --scale", w, h, regionJPEGMax))
	}
	need := int64(w) * int64(h) * regionBytesPerPixel(kind, samples)
	if budget := memlimit.Budget(); budget > 0 && need > budget {
		return unsupportedOp(fmt.Errorf("the %dx%d output needs about %s of memory, more than the %s limit (--max-memory); ask for a smaller --size or --scale, or a smaller --rect",
			w, h, formatBytes(need), formatBytes(budget)))
	}
	return nil
}

// regionPixels is img's pixels as tightly packed rows (stride = width ×
// samples).
func regionPixels(img *decoder.Image) []byte {
	row := img.Width * img.Format.BytesPerPixel()
	if img.Stride == row {
		return img.Pix[:row*img.Height]
	}
	out := make([]byte, row*img.Height)
	for y := 0; y < img.Height; y++ {
		copy(out[y*row:(y+1)*row], img.Pix[y*img.Stride:])
	}
	return out
}

// writeRegionImage writes img to path as kind, with profile (when not
// empty) where the format keeps one: PNG iCCP, JPEG APP2, TIFF tag 34675.
// quality is JPEG's.
//
// PNG and TIFF report their encoding as a phase of rows (wsitools#282);
// JPEG's encode is one call, a phase of unknown length.
func writeRegionImage(img *decoder.Image, kind regionKind, path string, profile []byte, quality int) error {
	switch kind {
	case regionJPEG:
		startPhase("encoding")
		if img.Format != decoder.RGB8 {
			return withCode(codeUsage, "", errors.New("--format rgba: JPEG has no alpha; write a .png or .tif"))
		}
		// 4:4:4: a figure keeps its color edges, which 4:2:0 blurs.
		enc, err := jpegcodec.New(codec.LevelGeometry{}, codec.Quality{Knobs: map[string]string{"q": strconv.Itoa(quality), "subsampling": "444"}})
		if err != nil {
			return err
		}
		data, err := enc.EncodeStandalone(regionPixels(img), img.Width, img.Height)
		if err != nil {
			return err
		}
		if len(profile) > 0 {
			data = jpegWithICC(data, profile)
		}
		return os.WriteFile(path, data, 0o644)
	case regionTIFF:
		return writeFlatTIFF(path, img, profile)
	}
	return writePNG(path, img, profile)
}

// jpegWithICC is the JPEG with profile in APP2 ICC_PROFILE segments (ICC
// specification, annex B.4), after SOI and any JFIF APP0.
func jpegWithICC(jpg, profile []byte) []byte {
	const chunk = 65519 // 65535 - 2 (length) - 12 (ICC_PROFILE\0) - 2 (sequence, count)
	n := (len(profile) + chunk - 1) / chunk
	var seg bytes.Buffer
	for i := 0; i < n; i++ {
		part := profile[i*chunk : min((i+1)*chunk, len(profile))]
		seg.Write([]byte{0xFF, 0xE2})
		_ = binary.Write(&seg, binary.BigEndian, uint16(2+12+2+len(part)))
		seg.WriteString("ICC_PROFILE\x00")
		seg.Write([]byte{byte(i + 1), byte(n)})
		seg.Write(part)
	}
	at := 2 // after SOI
	if len(jpg) > 6 && jpg[2] == 0xFF && jpg[3] == 0xE0 {
		at = 4 + int(binary.BigEndian.Uint16(jpg[4:6])) // after APP0
	}
	out := make([]byte, 0, len(jpg)+seg.Len())
	out = append(out, jpg[:at]...)
	out = append(out, seg.Bytes()...)
	return append(out, jpg[at:]...)
}

// regionStripBytes is about how many uncompressed bytes each TIFF strip
// holds.
const regionStripBytes = 1 << 20

// deflateTIFFStrip is rows y0..y1 of pix, with horizontal differencing
// (Predictor 2), as one zlib stream; row is scratch of rowBytes.
func deflateTIFFStrip(pix, row []byte, rowBytes, spp, y0, y1 int) ([]byte, error) {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	for y := y0; y < y1; y++ {
		copy(row, pix[y*rowBytes:(y+1)*rowBytes])
		for i := rowBytes - 1; i >= spp; i-- {
			row[i] -= row[i-spp]
		}
		if _, err := zw.Write(row); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return z.Bytes(), nil
}

// writeFlatTIFF writes img as a one-image baseline TIFF: Deflate strips
// with horizontal differencing (Predictor 2), RGB or RGB with unassociated
// alpha, the ICC profile in tag 34675, and BigTIFF when the file would
// pass the classic limit.
func writeFlatTIFF(path string, img *decoder.Image, profile []byte) error {
	spp := img.Format.BytesPerPixel()
	if spp != 3 && spp != 4 {
		return fmt.Errorf("tiff: %d samples per pixel", spp)
	}
	pix := regionPixels(img)
	rowBytes := img.Width * spp
	rowsPerStrip := max(1, regionStripBytes/rowBytes)
	// The strips are independent, so they're deflated in parallel
	// (wsitools#282).
	bar := newRowProgress("encoding", int64(img.Height))
	defer bar.Wait()
	strips := make([][]byte, (img.Height+rowsPerStrip-1)/rowsPerStrip)
	errs := make([]error, len(strips))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < min(runtime.NumCPU(), len(strips)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			row := make([]byte, rowBytes)
			for s := range jobs {
				strips[s], errs[s] = deflateTIFFStrip(pix, row, rowBytes, spp, s*rowsPerStrip, min((s+1)*rowsPerStrip, img.Height))
				bar.Add(int64(min((s+1)*rowsPerStrip, img.Height) - s*rowsPerStrip))
			}
		}()
	}
	for s := range strips {
		jobs <- s
	}
	close(jobs)
	wg.Wait()
	var dataBytes uint64
	for s, err := range errs {
		if err != nil {
			return err
		}
		dataBytes += uint64(len(strips[s]))
	}

	bigtiff := tiff.AutoPromote(dataBytes, uint64(len(profile))+uint64(len(strips))*16+4096)
	offsets := make([]uint64, len(strips))
	counts := make([]uint64, len(strips))
	at := uint64(tiff.HeaderSize(bigtiff))
	for i, s := range strips {
		offsets[i], counts[i] = at, uint64(len(s))
		at += uint64(len(s))
	}
	ifdAt := at + at%2 // IFDs start on a word boundary

	b := tiff.NewEntryBuilder(bigtiff)
	b.AddLong(tiff.TagImageWidth, []uint32{uint32(img.Width)})
	b.AddLong(tiff.TagImageLength, []uint32{uint32(img.Height)})
	bits := make([]uint16, spp)
	for i := range bits {
		bits[i] = 8
	}
	b.AddShort(tiff.TagBitsPerSample, bits)
	b.AddShort(tiff.TagCompression, []uint16{tiff.CompressionDeflate})
	b.AddShort(tiff.TagPhotometricInterpretation, []uint16{2}) // RGB
	if err := b.AddTileOffsets(tiff.TagStripOffsets, offsets); err != nil {
		return err
	}
	b.AddShort(tiff.TagSamplesPerPixel, []uint16{uint16(spp)})
	b.AddLong(tiff.TagRowsPerStrip, []uint32{uint32(rowsPerStrip)})
	if err := b.AddTileOffsets(tiff.TagStripByteCounts, counts); err != nil {
		return err
	}
	b.AddShort(tiff.TagPlanarConfiguration, []uint16{1})
	b.AddASCII(tiff.TagSoftware, "wsitools/"+Version)
	b.AddShort(tiff.TagPredictor, []uint16{2})
	if spp == 4 {
		b.AddShort(338, []uint16{2}) // ExtraSamples: unassociated alpha
	}
	if len(profile) > 0 {
		b.AddUndefined(tiff.TagICCProfile, profile)
	}
	ifd, ext, err := b.Encode(ifdAt)
	if err != nil {
		return err
	}

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := tiff.WriteHeader(f, bigtiff, ifdAt); err != nil {
		f.Close()
		return err
	}
	for i, s := range strips {
		if _, err := f.WriteAt(s, int64(offsets[i])); err != nil {
			f.Close()
			return err
		}
	}
	if _, err := f.WriteAt(append(ifd, ext...), int64(ifdAt)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
