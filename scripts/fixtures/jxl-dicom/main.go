// Command jxl-dicom makes the JPEG Baseline source series and the JPEG XL
// tile cases for wsireader's JPEG XL work (WSILabs/wsitools#185, for
// WSILabs/wsireader#155 and #156). make.sh turns the source series into the
// JPEG XL DICOM series with dcmjs and checks the results; see README.md.
//
//	go run ./scripts/fixtures/jxl-dicom series -src 3DHISTECH-1 -out DIR
//	go run ./scripts/fixtures/jxl-dicom tiles -out DIR SLIDE...
//	go run ./scripts/fixtures/jxl-dicom frames -out DIR FILE.dcm...
//
// series writes, from one tissue area of a DICOM slide's levels 0 and 1:
//
//   - jpeg/: JPEG Baseline, 128 × 96 frames. Level 0 is 300 × 200 (3 × 3
//     frames, the right and bottom ones padded with the slide's own pixels
//     beyond the area), level 1 is the same area at 150 × 100 (2 × 2), and
//     a 150 × 100 thumbnail.
//   - jpeg-sparse/: the same with level 0's centre frame left out
//     (TILED_SPARSE).
//   - jxl-wsitools/: level frames in lossy JPEG XL from wsitools' encoder,
//     coded in RGB, not XYB (the WSM image lists no XYB Photometric
//     Interpretation, and RGB is the label),
//     written by wsitools' DICOM writer (1.2.840.10008.1.2.4.112). Its
//     thumbnail stays JPEG: the writer copies only JPEG or JPEG 2000
//     associated images.
//
// tiles writes, for one level-0 tile of each TIFF slide: NAME.tile (the
// abbreviated tile as stored), NAME.jpegtables (the level's JPEGTables tag),
// NAME.prefix (wsireader's Level.TilePrefix) and NAME.jpg (the full JPEG,
// wsireader.SpliceJPEGTile of the prefix and the tile, checked against
// Level.TileInto).
//
// frames writes each encapsulated frame of each DICOM file as
// FILE-NNN.bin, for comparing frames across series.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all"

	"github.com/wsilabs/wsitools/internal/codec"
	_ "github.com/wsilabs/wsitools/internal/codec/all"
	"github.com/wsilabs/wsitools/internal/codec/jpeg"
	"github.com/wsilabs/wsitools/internal/dicomwriter"
	"github.com/wsilabs/wsitools/internal/source"
)

const (
	frameW, frameH = 128, 96
	l0W, l0H       = 300, 200 // level 0's Total Pixel Matrix
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: jxl-dicom series|tiles|frames [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "series":
		err = runSeries(os.Args[2:])
	case "tiles":
		err = runTiles(os.Args[2:])
	case "frames":
		err = runFrames(os.Args[2:])
	default:
		err = fmt.Errorf("unknown mode %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "jxl-dicom:", err)
		os.Exit(1)
	}
}

func runSeries(args []string) error {
	fs := flag.NewFlagSet("series", flag.ExitOnError)
	src := fs.String("src", "", "DICOM slide (directory) to take the area from")
	out := fs.String("out", "", "output directory")
	x0 := fs.Int("x", 26880, "level-0 x of the area")
	y0 := fs.Int("y", 28800, "level-0 y of the area")
	fs.Parse(args)
	if *src == "" || *out == "" {
		return errors.New("-src and -out are required")
	}
	s, err := wsireader.OpenFile(*src)
	if err != nil {
		return err
	}
	defer s.Close()
	plane := s.Default()
	// Each level is read whole-frame-sized, so the edge frames' padding is
	// the slide's own pixels beyond the area.
	read := func(level, x, y, w, h int) (*decoder.Image, error) {
		lv, err := plane.Level(level)
		if err != nil {
			return nil, err
		}
		return lv.ReadRegion(wsireader.Region{Origin: wsireader.Point{X: x, Y: y}, Size: wsireader.Size{W: w, H: h}}, wsireader.WithFormat(decoder.RGB8))
	}
	grid := func(w, h int) (int, int) { return (w + frameW - 1) / frameW, (h + frameH - 1) / frameH }
	gx0, gy0 := grid(l0W, l0H)
	gx1, gy1 := grid(l0W/2, l0H/2)
	p0, err := read(0, *x0, *y0, gx0*frameW, gy0*frameH)
	if err != nil {
		return err
	}
	p1, err := read(1, *x0/2, *y0/2, gx1*frameW, gy1*frameH)
	if err != nil {
		return err
	}
	md := s.Metadata()
	meta := source.Metadata{Make: md.ScannerManufacturer, Model: md.ScannerModel, MPP: md.MPP.X, MPPX: md.MPP.X, MPPY: md.MPP.Y, Magnification: md.Magnification}

	jpegFrame, err := newJPEG(frameW, frameH)
	if err != nil {
		return err
	}
	jpegThumb, err := newJPEG(l0W/2, l0H/2)
	if err != nil {
		return err
	}
	thumb, err := jpegThumb.EncodeStandalone(crop(p1, 0, 0, l0W/2, l0H/2), l0W/2, l0H/2)
	if err != nil {
		return err
	}
	jxlFac, err := codec.Lookup("jpegxl")
	if err != nil {
		return err
	}
	jxl, err := jxlFac.NewEncoder(codec.LevelGeometry{TileWidth: frameW, TileHeight: frameH, PixelFormat: codec.PixelFormatRGB8}, codec.Quality{Knobs: map[string]string{"xyb": "false"}})
	if err != nil {
		return err
	}
	defer jxl.Close()

	encodeJPEG := func(px []byte) ([]byte, error) { return jpegFrame.EncodeStandalone(px, frameW, frameH) }
	encodeJXL := func(px []byte) ([]byte, error) { return jxl.EncodeTile(px, frameW, frameH, nil) }
	build := func(comp source.Compression, enc func([]byte) ([]byte, error), drop image.Point) (*memSource, error) {
		ms := &memSource{meta: meta, assoc: []source.AssociatedImage{&memAssoc{typ: "thumbnail", size: image.Pt(l0W/2, l0H/2), b: thumb}}}
		for i, lv := range []struct {
			p      *decoder.Image
			w, h   int
			gx, gy int
		}{{p0, l0W, l0H, gx0, gy0}, {p1, l0W / 2, l0H / 2, gx1, gy1}} {
			ml := &memLevel{index: i, size: image.Pt(lv.w, lv.h), grid: image.Pt(lv.gx, lv.gy), comp: comp, tiles: map[image.Point][]byte{}}
			for ty := 0; ty < lv.gy; ty++ {
				for tx := 0; tx < lv.gx; tx++ {
					if i == 0 && image.Pt(tx, ty) == drop {
						continue
					}
					b, err := enc(crop(lv.p, tx*frameW, ty*frameH, frameW, frameH))
					if err != nil {
						return nil, err
					}
					ml.tiles[image.Pt(tx, ty)] = b
				}
			}
			ms.levels = append(ms.levels, ml)
		}
		return ms, nil
	}
	none := image.Pt(-1, -1)
	for _, c := range []struct {
		dir    string
		comp   source.Compression
		enc    func([]byte) ([]byte, error)
		drop   image.Point
		sparse bool
	}{
		{"jpeg", source.CompressionJPEG, encodeJPEG, none, false},
		{"jpeg-sparse", source.CompressionJPEG, encodeJPEG, image.Pt(1, 1), true},
		{"jxl-wsitools", source.CompressionJPEGXL, encodeJXL, none, false},
	} {
		ms, err := build(c.comp, c.enc, c.drop)
		if err != nil {
			return fmt.Errorf("%s: %w", c.dir, err)
		}
		dir := filepath.Join(*out, c.dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		err = dicomwriter.WritePyramid(ms, dicomwriter.Options{Associated: true, EmptyTiles: c.sparse}, func(name string) (io.WriteCloser, error) {
			return os.Create(filepath.Join(dir, name+".dcm"))
		})
		if err != nil {
			return fmt.Errorf("%s: %w", c.dir, err)
		}
		fmt.Println("wrote", dir)
	}
	return nil
}

func newJPEG(w, h int) (*jpeg.Encoder, error) {
	return jpeg.New(codec.LevelGeometry{TileWidth: w, TileHeight: h, PixelFormat: codec.PixelFormatRGB8},
		codec.Quality{Knobs: map[string]string{"q": "90", "subsampling": "420"}})
}

// crop is a tight RGB copy of img's w × h block at (x, y).
func crop(img *decoder.Image, x, y, w, h int) []byte {
	out := make([]byte, 0, w*h*3)
	for r := y; r < y+h; r++ {
		row := img.Pix[r*img.Stride+x*3:]
		out = append(out, row[:w*3]...)
	}
	return out
}

func runTiles(args []string) error {
	fs := flag.NewFlagSet("tiles", flag.ExitOnError)
	out := fs.String("out", "", "output directory")
	fs.Parse(args)
	if *out == "" || fs.NArg() == 0 {
		return errors.New("-out and at least one slide are required")
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	for _, path := range fs.Args() {
		if err := writeTile(path, *out); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

// writeTile writes the first stored level-0 tile from the middle of the
// slide at path on, in row-major order (a Philips TIFF leaves background
// tiles unstored).
func writeTile(path, out string) error {
	s, err := wsireader.OpenFile(path)
	if err != nil {
		return err
	}
	defer s.Close()
	lv, err := s.Default().Level(0)
	if err != nil {
		return err
	}
	g := lv.Grid
	var tx, ty int
	var loc wsireader.TileLocation
	for i := g.H/2*g.W + g.W/2; ; i++ {
		if i >= g.W*g.H {
			return errors.New("no stored tile from the middle on")
		}
		tx, ty = i%g.W, i/g.W
		if loc, err = lv.TileLocation(tx, ty); err == nil {
			break
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	stored := make([]byte, loc.Length)
	if _, err := f.ReadAt(stored, loc.Offset); err != nil {
		return err
	}
	body := make([]byte, lv.TileMaxSize())
	n, err := lv.TileBodyInto(tx, ty, body)
	if err != nil {
		return err
	}
	if !bytes.Equal(body[:n], stored) {
		return errors.New("TileBodyInto differs from the stored tile")
	}
	prefix := lv.TilePrefix()
	full, err := wsireader.SpliceJPEGTile(prefix, stored)
	if err != nil {
		return err
	}
	ti := make([]byte, lv.TileMaxSize()+len(prefix))
	n, err = lv.TileInto(tx, ty, ti)
	if err != nil {
		return err
	}
	if !bytes.Equal(ti[:n], full) {
		return errors.New("SpliceJPEGTile differs from TileInto")
	}
	tables, err := jpegTables(path, loc.Offset)
	if err != nil {
		return err
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	for ext, b := range map[string][]byte{".tile": stored, ".jpegtables": tables, ".prefix": prefix, ".jpg": full} {
		if err := os.WriteFile(filepath.Join(out, name+ext), b, 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("%s: tile (%d,%d) of %dx%d, %d bytes stored, %d with tables\n", name, tx, ty, g.W, g.H, len(stored), len(full))
	return nil
}

// jpegTables is the JPEGTables (347) of the IFD whose tiles include the one
// stored at off.
func jpegTables(path string, off int64) ([]byte, error) {
	ifds, err := source.WalkIFDsRaw(path)
	if err != nil {
		return nil, err
	}
	for _, r := range ifds {
		var tables []byte
		hit := false
		for _, e := range r.Entries {
			switch e.Tag {
			case 347:
				tables = e.Raw
			case 324:
				hit = hit || holds(e, r.ByteOrder, off)
			}
		}
		if hit {
			if tables == nil {
				return nil, errors.New("the tile's IFD has no JPEGTables")
			}
			return tables, nil
		}
	}
	return nil, errors.New("no IFD holds the tile")
}

// holds reports whether the TileOffsets entry e lists off.
func holds(e source.RawEntry, bo interface {
	Uint32([]byte) uint32
	Uint64([]byte) uint64
}, off int64) bool {
	size := 4
	if e.Type == 16 { // LONG8
		size = 8
	}
	for i := 0; i+size <= len(e.Raw); i += size {
		var v uint64
		if size == 4 {
			v = uint64(bo.Uint32(e.Raw[i:]))
		} else {
			v = bo.Uint64(e.Raw[i:])
		}
		if int64(v) == off {
			return true
		}
	}
	return false
}

func runFrames(args []string) error {
	fs := flag.NewFlagSet("frames", flag.ExitOnError)
	out := fs.String("out", "", "output directory")
	fs.Parse(args)
	if *out == "" || fs.NArg() == 0 {
		return errors.New("-out and at least one file are required")
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	for _, path := range fs.Args() {
		ds, err := dicom.ParseFile(path, nil)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		el, err := ds.FindElementByTag(tag.PixelData)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		info := dicom.MustGetPixelDataInfo(el.Value)
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		for i, fr := range info.Frames {
			if !fr.Encapsulated {
				return fmt.Errorf("%s: frame %d is not encapsulated", path, i)
			}
			if err := os.WriteFile(filepath.Join(*out, fmt.Sprintf("%s-%03d.bin", name, i)), fr.EncapsulatedData.Data, 0o644); err != nil {
				return err
			}
		}
		fmt.Printf("%s: %d frames\n", path, len(info.Frames))
	}
	return nil
}

// memSource is a pyramid held in memory.
type memSource struct {
	levels []source.Level
	assoc  []source.AssociatedImage
	meta   source.Metadata
}

func (m *memSource) Format() string                       { return "wsitools-fixture" }
func (m *memSource) Levels() []source.Level               { return m.levels }
func (m *memSource) Associated() []source.AssociatedImage { return m.assoc }
func (m *memSource) Metadata() source.Metadata            { return m.meta }
func (m *memSource) SourceImageDescription() string       { return "" }
func (m *memSource) Close() error                         { return nil }

// memLevel's missing tiles read as wsireader.ErrSparseTile.
type memLevel struct {
	index      int
	size, grid image.Point
	comp       source.Compression
	tiles      map[image.Point][]byte
}

func (l *memLevel) Index() int                      { return l.index }
func (l *memLevel) Size() image.Point               { return l.size }
func (l *memLevel) TileSize() image.Point           { return image.Pt(frameW, frameH) }
func (l *memLevel) Grid() image.Point               { return l.grid }
func (l *memLevel) Overlapping() bool               { return false }
func (l *memLevel) Compression() source.Compression { return l.comp }
func (l *memLevel) TileMaxSize() int {
	n := 0
	for _, b := range l.tiles {
		n = max(n, len(b))
	}
	return n
}
func (l *memLevel) TileInto(x, y int, dst []byte) (int, error) {
	b, ok := l.tiles[image.Pt(x, y)]
	if !ok {
		return 0, &wsireader.TileError{Level: l.index, X: x, Y: y, Err: wsireader.ErrSparseTile}
	}
	if len(dst) < len(b) {
		return 0, io.ErrShortBuffer
	}
	return copy(dst, b), nil
}
func (l *memLevel) DecodedTile(x, y int) (*decoder.Image, error) {
	return nil, errors.New("memLevel: no decode")
}

type memAssoc struct {
	typ  string
	size image.Point
	b    []byte
}

func (a *memAssoc) Type() string                    { return a.typ }
func (a *memAssoc) Size() image.Point               { return a.size }
func (a *memAssoc) Compression() source.Compression { return source.CompressionJPEG }
func (a *memAssoc) Bytes() ([]byte, error)          { return a.b, nil }
func (a *memAssoc) Decode(decoder.DecodeOptions) (*decoder.Image, error) {
	return nil, errors.New("memAssoc: no decode")
}
func (a *memAssoc) Source() (wsireader.AssociatedEncoding, bool) {
	return wsireader.AssociatedEncoding{}, false
}
func (a *memAssoc) IFDOffset() (int64, bool) { return 0, false }
