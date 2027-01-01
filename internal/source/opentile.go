package source

import (
	"fmt"
	"image"
	"os"
	"sync"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	_ "github.com/wsilabs/wsireader/decoder/all" // register all tile decoders (incl. LZW/none/Deflate) so DecodedTile works for any source compression
	_ "github.com/wsilabs/wsireader/formats/all"
	dicom "github.com/wsilabs/wsireader/formats/dicom"
	svsfmt "github.com/wsilabs/wsireader/formats/svs"
)

// Open is the entry point. Opens the file via wsireader and returns a
// Source backed by wsireader's synthesized tile geometry. Formats with
// zero tile geometry on level 0 (genuinely unhandled future cases) are
// rejected with ErrUnsupportedFormat.
func Open(path string) (Source, error) {
	src, _, err := OpenWithSlide(path)
	return src, err
}

// OpenWithSlide opens the file and returns BOTH the Source wrapper and the raw
// opentile slide. Callers needing *wsireader.Level (raster materialization in the
// downsample/crop DICOM emitters) use the slide; everything else uses the
// Source. Applies the same DICOM-dir ambiguity guard and zero-geometry check as
// the original Open, and refuses a slide that isn't RGB brightfield
// (CheckBrightfield).
// Close the returned Source (not the slide directly); Source.Close closes the underlying slide.
func OpenWithSlide(path string) (Source, *wsireader.Slide, error) {
	return openWithSlide(path, false)
}

// OpenAnyWithSlide is OpenWithSlide without the CheckBrightfield refusal, for
// read-only commands (info) that report on a slide without reading its pixels
// as RGB.
func OpenAnyWithSlide(path string) (Source, *wsireader.Slide, error) {
	return openWithSlide(path, true)
}

func openWithSlide(path string, anyPixels bool) (Source, *wsireader.Slide, error) {
	// Safe-by-default: a directory holding >1 distinct WSM series is ambiguous;
	// refuse rather than silently opening the dominant one. A single .dcm is
	// never ambiguous, so only check dirs.
	if fi, statErr := os.Stat(path); statErr == nil && fi.IsDir() {
		if infos, lerr := dicom.ListWSMSeries(path); lerr == nil && len(infos) > 1 {
			return nil, nil, &AmbiguousSeriesError{Path: path, Series: infos}
		}
	}
	t, err := wsireader.OpenFile(path)
	if err != nil {
		return nil, nil, &OpenError{Path: path, Err: err}
	}
	// Sanity: confirm wsireader has synthesized tile geometry for this
	// format. Stripped / single-frame formats (NDPI, OME-OneFrame) are
	// handled internally by wsireader's readers, which synthesize
	// (Size, TileSize, Grid). If a future format reports zero TileSize
	// on level 0, reject early with a clear diagnostic rather than
	// surfacing the failure deep in the transcode pipeline.
	plane := planeFor(t, anyPixels)
	if plane != nil && len(plane.Levels) > 0 {
		levels := plane.Levels
		lvl0 := levels[0]
		if lvl0.TileSize.W == 0 || lvl0.TileSize.H == 0 {
			t.Close()
			return nil, nil, &OpenError{Path: path, Err: fmt.Errorf("%w: %s reports zero tile geometry on level 0", ErrUnsupportedFormat, t.Format())}
		}
	}
	if !anyPixels {
		if err := CheckBrightfield(t); err != nil {
			t.Close()
			return nil, nil, &OpenError{Path: path, Err: err}
		}
	}
	src := FromSlide(t, path).(*opentileSource)
	src.anyPixels = anyPixels
	src.plane = plane
	return src, t, nil
}

// planeFor is the plane a source reads: the default plane for a read-only
// command (anyPixels), else the write commands' selection (WritePlane).
func planeFor(t *wsireader.Slide, anyPixels bool) *wsireader.Plane {
	if anyPixels {
		return t.Default()
	}
	return WritePlane(t)
}

// FromSlide wraps an already-open opentile slide as a Source, without reopening
// the file. Used by callers that already hold a *wsireader.Slide (e.g. the crop
// emitter, whose front-end opened the slide). The returned Source's Close closes
// the underlying slide. It reads the write commands' selected plane
// (WritePlane), bound now.
func FromSlide(t *wsireader.Slide, path string) Source {
	// ReadSourceImageDescription returns ("", err) for non-TIFF sources (IFE) —
	// silence the error and treat "" as "no description".
	desc, _ := ReadSourceImageDescription(path)
	return &opentileSource{t: t, path: path, desc: desc, plane: WritePlane(t)}
}

type opentileSource struct {
	t    *wsireader.Slide
	path string
	desc string
	// plane is the plane the source reads, bound when it's opened: the
	// write commands' selection (SelectPlane), or the default plane for a
	// read-only source. PlaneView binds another plane of the same slide.
	plane *wsireader.Plane
	// anyPixels marks a read-only source (OpenAnyWithSlide), which reads
	// the default plane whatever the write selection, and whose planes
	// needn't be RGB.
	anyPixels bool
	// view marks a PlaneView: it shares its parent's slide and leaves
	// closing it to the parent.
	view bool

	closeOnce sync.Once
	closeErr  error
}

func (s *opentileSource) Format() string                 { return string(s.t.Format()) }
func (s *opentileSource) SourceImageDescription() string { return s.desc }

// Close closes the slide. It is idempotent: an edit closes its source before
// renaming the output over the input (Windows can't replace an open file),
// and the caller's deferred Close then does nothing.
func (s *opentileSource) Close() error {
	if s.view {
		return nil
	}
	s.closeOnce.Do(func() { s.closeErr = s.t.Close() })
	return s.closeErr
}

func (s *opentileSource) Levels() []Level {
	if s.plane == nil {
		return nil
	}
	levels := s.plane.Levels
	out := make([]Level, 0, len(levels))
	srgb := s.srgb()
	for i := range levels {
		out = append(out, &opentileLevel{lvl: &levels[i], index: i, srgb: srgb})
	}
	return out
}

// srgb reports whether the source converts its pyramid's pixels to sRGB:
// a write source under --icc apply (WriteSRGB).
func (s *opentileSource) srgb() bool { return !s.anyPixels && WriteSRGB() }

func (s *opentileSource) Associated() []AssociatedImage {
	src := s.t.AssociatedImages()
	if !s.anyPixels {
		src = WriteAssociated(s.t)
	}
	out := make([]AssociatedImage, 0, len(src))
	for _, a := range src {
		out = append(out, &opentileAssociated{a: a, slide: s.t})
	}
	return out
}

func (s *opentileSource) Metadata() Metadata {
	md := s.t.Metadata()
	m := Metadata{
		Make:                md.ScannerManufacturer,
		Model:               md.ScannerModel,
		SerialNumber:        md.ScannerSerial,
		Writer:              md.Writer,
		Magnification:       md.Magnification,
		AcquisitionDateTime: md.AcquisitionDateTime,
		Raw:                 map[string]string{},
	}
	if len(md.ScannerSoftware) > 0 {
		m.Software = md.ScannerSoftware[0]
	}
	if s.plane != nil {
		if p := s.plane.Pyramid(); p != nil && p.ExtendedDepthOfField {
			m.ExtendedDepthOfField = true
			m.EDFFocalPlanes = p.EDFFocalPlanes
			m.EDFFocalPlaneSpacingMicrons = p.EDFFocalPlaneSpacingMicrons
		}
	}
	// Copy the reader's full property bag (aperio.*, wsi-tools.*, …) so info and
	// other consumers can surface provenance without reaching back into opentile.
	if len(md.Properties) > 0 {
		m.Properties = make(map[string]string, len(md.Properties))
		for k, v := range md.Properties {
			m.Properties[k] = v
		}
	}
	// Cross-format scale: wsireader normalizes every format's native
	// pixel size into MicronsPerPixelX/Y. Prefer that; fall back to the
	// SVS-specific struct only when the cross-format value is absent.
	m.MPPX = md.MPP.X
	m.MPPY = md.MPP.Y
	m.MPP, _ = OneMPP(md.MPP.X, md.MPP.Y) // 0 when the pixels aren't square
	if smd, ok := svsfmt.MetadataOf(s.t); ok {
		if m.MPPX == 0 && smd.MPP != 0 {
			m.MPPX, m.MPPY, m.MPP = smd.MPP, smd.MPP, smd.MPP
		}
		if smd.Filename != "" {
			m.Raw["filename"] = smd.Filename
		}
	}
	m.ICCProfile = s.t.ICCProfile()
	if !s.anyPixels {
		m.ICCProfile = WriteICC(m.ICCProfile) // --icc
	}
	return m
}

type opentileLevel struct {
	lvl   *wsireader.Level
	index int
	// srgb converts decoded pixels to sRGB (--icc apply).
	srgb bool
}

// decodeOpts are the options of the level's decodes: RGB, converted to
// sRGB under --icc apply.
func (l *opentileLevel) decodeOpts() []wsireader.DecodeOption {
	if l.srgb {
		return []wsireader.DecodeOption{wsireader.WithFormat(decoder.RGB8), wsireader.WithSRGB()}
	}
	return []wsireader.DecodeOption{wsireader.WithFormat(decoder.RGB8)}
}

func (l *opentileLevel) Index() int { return l.index }
func (l *opentileLevel) Size() image.Point {
	return image.Point{X: l.lvl.Size.W, Y: l.lvl.Size.H}
}
func (l *opentileLevel) TileSize() image.Point {
	return image.Point{X: l.lvl.TileSize.W, Y: l.lvl.TileSize.H}
}
func (l *opentileLevel) Grid() image.Point {
	return image.Point{X: l.lvl.Grid.W, Y: l.lvl.Grid.H}
}
func (l *opentileLevel) Overlapping() bool { return l.lvl.Overlapping }
func (l *opentileLevel) TileMaxSize() int  { return l.lvl.TileMaxSize() }

func (l *opentileLevel) TileInto(x, y int, dst []byte) (int, error) {
	return l.lvl.TileInto(x, y, dst)
}

func (l *opentileLevel) DecodedTile(x, y int) (*decoder.Image, error) {
	return l.lvl.DecodedTile(x, y, l.decodeOpts()...)
}

// StitchedGrid is the canonical ceil(Size/TileSize) display grid. For an
// overlapping (stitched BIF) level it differs from Grid (which counts the raw
// overlapping stored tiles); for every other format it equals Grid.
func (l *opentileLevel) StitchedGrid() image.Point {
	g := l.lvl.StitchedGrid()
	return image.Point{X: g.W, Y: g.H}
}

// StitchedTile decodes the canonical display tile at (x, y) — for an overlapping
// level it composites the stitched image into a clean, non-overlapping partition
// of Size; for every other format it equals DecodedTile. wsireader ≥ v0.50.0.
func (l *opentileLevel) StitchedTile(x, y int) (*decoder.Image, error) {
	return l.lvl.StitchedTile(x, y, l.decodeOpts()...)
}

func (l *opentileLevel) Compression() Compression {
	return mapOpentileCompression(l.lvl.Compression)
}

// Predictor is the level's TIFF Predictor (tag 317) — see LevelPredictor.
func (l *opentileLevel) Predictor() int { return l.lvl.Predictor }

type opentileAssociated struct {
	a     wsireader.AssociatedImage
	slide *wsireader.Slide
}

// OwnICC is the profile the source stores on the image itself (wsireader's
// ColorSourceOwn), or nil. See OwnICCProfiler.
func (a *opentileAssociated) OwnICC() []byte {
	if c, p := a.slide.AssociatedColor(a.a); c == wsireader.ColorSourceOwn {
		return p
	}
	return nil
}

func (a *opentileAssociated) Type() string {
	return string(a.a.Type())
}
func (a *opentileAssociated) Size() image.Point {
	sz := a.a.Size()
	return image.Point{X: sz.W, Y: sz.H}
}
func (a *opentileAssociated) Bytes() ([]byte, error) { return a.a.Bytes() }
func (a *opentileAssociated) Decode(opts decoder.DecodeOptions) (*decoder.Image, error) {
	return a.a.Decode(opts)
}
func (a *opentileAssociated) Compression() Compression {
	return mapOpentileCompression(a.a.Compression())
}
func (a *opentileAssociated) IFDOffset() (int64, bool) {
	return a.a.IFDOffset()
}
func (a *opentileAssociated) Source() (wsireader.AssociatedEncoding, bool) {
	return a.a.Encoding()
}

// CompressionOf maps an opentile compression to the source.Compression vocab.
// Exposed so callers holding a raw *wsireader.Slide (e.g. crop) can resolve the
// source codec without re-opening via source.Open.
func CompressionOf(c wsireader.Compression) Compression { return mapOpentileCompression(c) }

func mapOpentileCompression(c wsireader.Compression) Compression {
	switch c {
	case wsireader.CompressionJPEG:
		return CompressionJPEG
	case wsireader.CompressionJP2K:
		return CompressionJPEG2000
	case wsireader.CompressionLZW:
		return CompressionLZW
	case wsireader.CompressionDeflate:
		return CompressionDeflate
	case wsireader.CompressionNone:
		return CompressionNone
	case wsireader.CompressionAVIF:
		return CompressionAVIF
	case wsireader.CompressionIRIS:
		return CompressionIrisProprietary
	case wsireader.CompressionWebP:
		return CompressionWebP
	case wsireader.CompressionJPEGXL:
		return CompressionJPEGXL
	case wsireader.CompressionHTJ2K:
		return CompressionHTJ2K
	case wsireader.CompressionPNG:
		return CompressionPNG
	}
	return CompressionUnknown
}
