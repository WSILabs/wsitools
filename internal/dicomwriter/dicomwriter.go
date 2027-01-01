package dicomwriter

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"math"
	"strings"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/frame"
	"github.com/WSILabs/dicom/pkg/tag"

	"github.com/wsilabs/wsireader/decoder"
	wsijxl "github.com/wsilabs/wsireader/decoder/jpegxl"
	"github.com/wsilabs/wsireader/tileorder"
	"github.com/wsilabs/wsitools/internal/source"
)

// Options controls the DICOM write. Associated enables emitting the slide's
// associated images (label/overview/thumbnail/…) as separate instances.
// L0ImageType, when non-nil, overrides level 0's ImageType (4 values) — used by
// transform emitters (downsample/crop) where L0 is no longer ORIGINAL.
type Options struct {
	Associated  bool
	L0ImageType []string
	// Identity is the slide identification written into every instance
	// (ResolveIdentity). Zero → a DICOM source's own identifiers, else
	// placeholders.
	Identity Identity
	// TileOrder is the order each level's frames are stored in. nil or
	// row-major writes TILED_FULL instances, whose frames are row-major by
	// definition. Any other order writes TILED_SPARSE instances, where each
	// frame carries its own Plane Position (Slide) (wsitools#93).
	TileOrder tileorder.OrderStrategy
	// FocalPlanes, when it holds more than one source, makes every VOLUME
	// instance a Z-stack: each level holds the frames of every plane, one
	// plane after another from the glass toward the coverslip (the TILED_FULL
	// order, PS3.3 C.7.6.17.3). Each is a plane of the same pyramid
	// (source.PlaneView), so its levels match src's; src supplies the
	// metadata and associated images. FocalPlaneSpacingMicrons is the
	// distance between adjacent planes. A Z-stack must be TILED_FULL (a
	// TileOrder of row-major).
	FocalPlanes              []source.Source
	FocalPlaneSpacingMicrons float64
	// OnFrame, when set, is called after each VOLUME frame is read, for
	// progress reporting (FrameCount gives the total); an error it returns
	// (a cancel) stops the write.
	OnFrame func() error
	// EmptyTiles leaves out a VOLUME tile whose read reports
	// wsireader.ErrSparseTile (an empty cell), instead of failing: a level
	// with any such tile is written TILED_SPARSE, its frames only the tiles
	// that hold data, each with its Plane Position (Slide) (wsitools#144
	// scaffolding). One focal plane only. Off: every tile must hold data.
	EmptyTiles bool
	// DerivationDescription, when set, is written as Derivation Description
	// (0008,2111) in every VOLUME instance, with a Contributing Equipment
	// item naming wsitools as the modifying equipment and the same text as
	// its Contribution Description: how the image was derived from its
	// source (sparsify records its provenance here).
	DerivationDescription string
	// LossyHistory, when set, is the lossy compression each VOLUME level's
	// image (by index and Total Pixel Matrix size) went through before this
	// write (nil for a level with none), so
	// Lossy Image Compression stays "01" and Method and Ratio list every
	// step (PS3.3 C.7.6.1.1.5; wsitools#227). Unset: the frames' own coding
	// only.
	LossyHistory func(level int, size image.Point) *LossyHistory
	// AllowXYB labels JPEG XL frames coded in XYB with Photometric
	// Interpretation XYB. The WSM image lists no XYB until DICOM CP 2693 is
	// final, so it is opt-in; without it such frames are refused
	// (ErrJPEGXLXYB; wsitools#230).
	AllowXYB bool
	// Slide, when set, keeps a DICOM source's slide coordinates: its
	// Frame of Reference and each instance's origin, orientation and
	// spacing (wsitools#270). nil: origin 0,0, orientation 0\1\0\1\0\0 and
	// a new Frame of Reference.
	Slide *SlidePlacement
	// Carried, when set, is a DICOM source's patient, study, specimen and
	// equipment attributes (Carried), written into every instance in place
	// of the writer's own, with wsitools added to its Contributing
	// Equipment (wsitools#261). nil: the writer's placeholders.
	Carried []*dicom.Element
	// SourceImageType, when set, is a DICOM source's VOLUME levels' Image
	// Type by size: a level whose frames are copied as stored keeps its own
	// (RESAMPLED stays RESAMPLED; wsitools#260), unless L0ImageType is set.
	SourceImageType map[image.Point][]string
	// Originals, when set, records each instance's pre-archive identity and
	// provenance in its Original Attributes Sequence (a reversible archive),
	// and Restores writes them back (its restore; wsitools#260). Instances
	// are matched by role and size.
	Originals, Restores Records
}

// FrameCount is the number of VOLUME frames written for src's levels
// first..last (inclusive) when each holds planes focal planes.
func FrameCount(src source.Source, first, last, planes int) int64 {
	if planes < 1 {
		planes = 1
	}
	var n int64
	for i, l := range src.Levels() {
		if i >= first && i <= last {
			g := l.Grid()
			n += int64(g.X) * int64(g.Y) * int64(planes)
		}
	}
	return n
}

// volumePlanes is the planes a VOLUME instance holds: opts.FocalPlanes for a
// Z-stack, else src alone.
func volumePlanes(src source.Source, opts Options) []source.Source {
	if len(opts.FocalPlanes) > 1 {
		return opts.FocalPlanes
	}
	return []source.Source{src}
}

// checkZStack refuses a Z-stack the writer can't express: a TILED_SPARSE
// one, an unusable spacing, or planes whose level doesn't match src's.
func checkZStack(src source.Source, level int, planes []source.Source, opts Options, sparse bool) error {
	if len(planes) < 2 {
		return nil
	}
	if sparse {
		return fmt.Errorf("a Z-stack (%d focal planes) must be TILED_FULL: write it row-major", len(planes))
	}
	if d := opts.FocalPlaneSpacingMicrons; !(d > 0) || math.IsInf(d, 0) {
		return fmt.Errorf("a Z-stack needs a positive spacing between focal planes, got %g µm", d)
	}
	ref := src.Levels()[level]
	for z, pl := range planes {
		levels := pl.Levels()
		if level >= len(levels) {
			return fmt.Errorf("focal plane %d has %d levels, want at least %d", z, len(levels), level+1)
		}
		l := levels[level]
		if l.Size() != ref.Size() || l.TileSize() != ref.TileSize() || l.Compression() != ref.Compression() {
			return fmt.Errorf("focal plane %d level %d is %v tiles %v %v; the pyramid's is %v tiles %v %v",
				z, level, l.Size(), l.TileSize(), l.Compression(), ref.Size(), ref.TileSize(), ref.Compression())
		}
	}
	return nil
}

// errSkipAssociated marks an associated image that can't be tile-copied (e.g. an
// unsupported codec); WritePyramid logs and skips it rather than failing.
var errSkipAssociated = errors.New("associated image skipped")

// associatedSupported reports whether an associated image's codec can be
// tile-copied into DICOM (the single source of truth for the codec gate).
func associatedSupported(c source.Compression) bool {
	return c == source.CompressionJPEG || c == source.CompressionJPEG2000
}

// SharedUIDs are the UIDs shared by every instance in a pyramid Series: the
// Study, Series, FrameOfReference, and DimensionOrganization. Each instance still
// gets its own SOPInstanceUID.
type SharedUIDs struct {
	Study, Series, FrameOfReference, DimensionOrg string
	// Pyramid is shared by every VOLUME instance in the pyramid (the Pyramid IOD
	// linkage); associated images do not carry it.
	Pyramid string
	// Specimen is the SpecimenUID shared by every instance of the slide (one
	// physical specimen). Empty → each instance gets a fresh one.
	Specimen string
}

// newSharedUIDs generates a fresh set of series-level UIDs (one per Study /
// Series / FrameOfReference / DimensionOrganization / Pyramid).
func newSharedUIDs() SharedUIDs {
	return SharedUIDs{
		Study:            NewUID(),
		Series:           NewUID(),
		FrameOfReference: NewUID(),
		DimensionOrg:     NewUID(),
		Pyramid:          NewUID(),
		Specimen:         NewUID(),
	}
}

// WriteVolumeInstance emits ONE conformant DICOM WSM VOLUME instance for src
// level `level` to w, copying the source's compressed JPEG tiles verbatim. The
// source's selected level must carry JPEG-baseline tiles (DICOM sources always
// do; non-DICOM sources are codec-gated in buildDescriptor).
func WriteVolumeInstance(w io.Writer, src source.Source, level int, opts Options) error {
	return writeInstance(w, src, level, level+1, opts.Restores.restoredShared(opts.Slide.sharedFor(newSharedUIDs())), opts)
}

// Pyramid is one pyramid of a series WriteSeries writes: Src reads its
// representative plane (levels, metadata), and FocalPlanes, when it holds
// more than one source, makes it a Z-stack (as Options.FocalPlanes).
type Pyramid struct {
	Src                      source.Source
	FocalPlanes              []source.Source
	FocalPlaneSpacingMicrons float64
}

// WriteSeries writes several pyramids of one slide into one series, as
// 3DHISTECH stores a Z-stack beside its extended-depth-of-field image:
// every instance shares the Study, Series, Frame of Reference and
// specimen; each pyramid gets its own Pyramid UID; Instance Numbers run
// on across the pyramids, then the associated images (pyrs[0].Src's, when
// opts.Associated). Instances are named "pyramid-<p>-level-<n>". The
// pyramids' own FocalPlanes replace opts.FocalPlanes.
func WriteSeries(pyrs []Pyramid, opts Options, newWriter func(name string) (io.WriteCloser, error)) error {
	if len(pyrs) == 0 {
		return errors.New("no pyramid to write")
	}
	shared := opts.Restores.restoredShared(opts.Slide.sharedFor(newSharedUIDs()))
	instanceNumber := 1
	for p, pyr := range pyrs {
		if p > 0 {
			shared.Pyramid = NewUID()
		}
		po := opts
		po.FocalPlanes, po.FocalPlaneSpacingMicrons = pyr.FocalPlanes, pyr.FocalPlaneSpacingMicrons
		for level := range pyr.Src.Levels() {
			if err := writeNamed(newWriter, fmt.Sprintf("pyramid-%d-level-%d", p, level), func(w io.Writer) error {
				return writeInstance(w, pyr.Src, level, instanceNumber, shared, po)
			}); err != nil {
				return err
			}
			instanceNumber++
		}
	}
	if !opts.Associated {
		return nil
	}
	return writeAssociatedAll(pyrs[0].Src, shared, instanceNumber, opts, newWriter)
}

// writeNamed opens the writer for instance name, writes it with write, and
// closes it.
func writeNamed(newWriter func(name string) (io.WriteCloser, error), name string, write func(io.Writer) error) error {
	w, err := newWriter(name)
	if err != nil {
		return fmt.Errorf("open writer for %s: %w", name, err)
	}
	werr := write(w)
	cerr := w.Close()
	if werr != nil {
		return fmt.Errorf("write %s: %w", name, werr)
	}
	if cerr != nil {
		return fmt.Errorf("close %s: %w", name, cerr)
	}
	return nil
}

// WritePyramid emits the full resolution pyramid (one WSM VOLUME instance per
// level) and, when opts.Associated, the slide's associated images — all sharing
// the Study/Series/FrameOfReference/DimensionOrganization UIDs, with InstanceNumber
// continuing across levels then associated images. newWriter supplies a writer per
// instance, keyed by a name ("level-0", "label", …); WritePyramid closes each.
func WritePyramid(src source.Source, opts Options, newWriter func(name string) (io.WriteCloser, error)) error {
	shared := opts.Restores.restoredShared(opts.Slide.sharedFor(newSharedUIDs()))
	levels := src.Levels()
	for level := range levels {
		if err := writeNamed(newWriter, fmt.Sprintf("level-%d", level), func(w io.Writer) error {
			return writeInstance(w, src, level, level+1, shared, opts)
		}); err != nil {
			return err
		}
	}
	if !opts.Associated {
		return nil
	}
	return writeAssociatedAll(src, shared, len(levels)+1, opts, newWriter)
}

// writeAssociatedAll writes src's associated images, numbered from
// instanceNumber, skipping (with a warning) any that can't be tile-copied.
func writeAssociatedAll(src source.Source, shared SharedUIDs, instanceNumber int, opts Options, newWriter func(name string) (io.WriteCloser, error)) error {
	for _, a := range src.Associated() {
		name := a.Type()
		// Buffer the instance first so a skip (or any write error) never leaves a
		// stray 0-byte file behind: only create the output writer once we have a
		// complete instance to commit.
		var buf bytes.Buffer
		var geo *Geometry
		if g, ok := opts.Slide.associated(a.Type(), a.Size()); ok {
			geo = &g
		}
		if err := writeAssociatedAt(&buf, src, a, shared, instanceNumber, opts.Identity, AssociatedExtra{Geometry: geo, Carried: opts.Carried, Originals: opts.Originals, Restores: opts.Restores}); err != nil {
			if errors.Is(err, errSkipAssociated) {
				slog.Warn("skipping associated image", "type", name, "reason", err)
				continue
			}
			return fmt.Errorf("write associated %s: %w", name, err)
		}
		w, err := newWriter(name)
		if err != nil {
			return fmt.Errorf("open writer for %s: %w", name, err)
		}
		_, werr := w.Write(buf.Bytes())
		cerr := w.Close()
		if werr != nil {
			return fmt.Errorf("write associated %s: %w", name, werr)
		}
		if cerr != nil {
			return fmt.Errorf("close associated %s: %w", name, cerr)
		}
		instanceNumber++
	}
	return nil
}

// associatedFlavor maps a source associated-image type to its DICOM ImageType[2]
// flavor and [3] value, plus SpecimenLabelInImage.
func associatedFlavor(t string) (imageType []string, specimenLabel string) {
	switch t {
	case "label":
		return []string{"DERIVED", "PRIMARY", "LABEL", "NONE"}, "YES"
	case "thumbnail":
		return []string{"DERIVED", "PRIMARY", "THUMBNAIL", "RESAMPLED"}, "NO"
	default: // overview, macro, and any other → OVERVIEW
		return []string{"DERIVED", "PRIMARY", "OVERVIEW", "NONE"}, "YES"
	}
}

// associatedICC is the ICC profile an associated instance carries. A color
// instance must carry one (PS3.3 C.8.12.5, ICC Profile Type 1C), so it is
// never nil.
//   - A thumbnail is made from the pyramid: the slide's profile, as the
//     pyramid's levels get it.
//   - A label or overview comes from a separate camera, which the slide's
//     profile doesn't describe: the profile the source stores on that image,
//     else sRGB's (wsitools#254). sRGB is how any viewer shows an untagged
//     image, so the image looks as it did in the source. A Leica GT450
//     stores none on its labels and overviews, and its slide profile is
//     13 MB.
//
// Under --icc ignore or apply, every instance gets sRGB's: md.ICCProfile is
// nil then, and so is WriteICC of the image's own profile.
func associatedICC(md source.Metadata, a source.AssociatedImage) []byte {
	var icc []byte
	if a.Type() == "thumbnail" {
		icc = md.ICCProfile
	} else if p, ok := a.(source.OwnICCProfiler); ok {
		icc = source.WriteICC(p.OwnICC())
	}
	if len(icc) == 0 {
		return srgbICCProfile
	}
	return icc
}

// WriteAssociatedInstance emits ONE associated-image DICOM instance (label /
// macro / thumbnail / overview) to w, using caller-supplied series-shared UIDs
// and instance number — the surgical-edit entry point (no full-pyramid write).
// It reuses writeAssociated, which encapsulates a tile-copyable codec verbatim or
// stores a decoded image as native RGB, and sets the SlideLabel module for
// label/overview. Its identity is the source's own (an edited DICOM series keeps
// its Container Identifier and friends), with extra's carried attributes and
// geometry.
func WriteAssociatedInstance(w io.Writer, src source.Source, a source.AssociatedImage, shared SharedUIDs, instanceNumber int, extra AssociatedExtra) error {
	return writeAssociatedAt(w, src, a, shared, instanceNumber, Identity{}, extra)
}

// AssociatedExtra is what a DICOM source gives an associated instance.
type AssociatedExtra struct {
	// Geometry, when set, places it in the slide coordinate system (the
	// source's, or that of the image it replaces; wsitools#270). nil: the
	// placeholders.
	Geometry *Geometry
	// Carried is the source's patient, study, specimen and equipment
	// attributes (Carried; wsitools#261).
	Carried []*dicom.Element
	// Originals and Restores are as in Options.
	Originals, Restores Records
}

// writeAssociated is writeAssociatedAt with the placeholder geometry.
func writeAssociated(w io.Writer, src source.Source, a source.AssociatedImage, shared SharedUIDs, instanceNumber int, id Identity) error {
	return writeAssociatedAt(w, src, a, shared, instanceNumber, id, AssociatedExtra{})
}

// writeAssociated emits one associated image as a single-frame WSM instance.
// A tile-copyable codec (JPEG / JPEG 2000) held as one stream is stored
// verbatim-encapsulated; any other codec (e.g. an LZW label — not a DICOM
// transfer syntax), or an image stored as several tiles (Bio-Formats' tiled
// OME-TIFF associated images, which have no one stream to copy), is decoded
// via wsireader and stored as uncompressed native RGB (lossless).
// extra.Geometry, when set, is its slide geometry; with a spacing, it replaces the one worked
// out from level 0's MPP, and the imaged volume is the image's own extent.
func writeAssociatedAt(w io.Writer, src source.Source, a source.AssociatedImage, shared SharedUIDs, instanceNumber int, id Identity, extra AssociatedExtra) error {
	md := src.Metadata()
	icc := associatedICC(md, a)
	imageType, specimenLabel := associatedFlavor(a.Type())
	mppX, mppY := baseMPP(md)

	spec := instanceSpec{
		Size:                 a.Size(),
		TileSize:             a.Size(), // single frame = whole image
		NumFrames:            1,
		ImageType:            imageType,
		SpecimenLabelInImage: specimenLabel,
		InstanceNumber:       instanceNumber,
		Magnification:        md.Magnification,
		Identity:             id,
	}

	var pd *dicom.Element
	var body []byte
	if associatedSupported(a.Compression()) {
		// No single stream (several tiles): decode it below instead.
		if b, err := a.Bytes(); err == nil {
			body = b
		} else {
			slog.Debug("associated image has no single stream; decoding it", "type", a.Type(), "err", err)
		}
	}
	if body != nil {
		// Verbatim encapsulated tile-copy (JPEG / JPEG 2000).
		uncompressed := int64(a.Size().X) * int64(a.Size().Y) * 3
		lossyRatio := 1.0
		if len(body) > 0 {
			lossyRatio = float64(uncompressed) / float64(len(body))
		}
		// codecColor probes the image bytes directly (codec-driven) — associated
		// images always derive their photometric from the codestream, never the
		// DICOM-source hardcode that buildDescriptor applies to pyramid levels.
		desc, err := codecColor(body, a.Compression(), icc, lossyRatio)
		if err != nil {
			return fmt.Errorf("%w: %s codec probe: %v", errSkipAssociated, a.Type(), err)
		}
		spec.ImageDescriptor = desc
		if pd, err = encapsulateOneFrame(body); err != nil {
			return err
		}
	} else {
		// Decode (opentile owns codec/predictor) → store uncompressed native RGB.
		di, err := a.Decode(decoder.DecodeOptions{Format: decoder.RGB8})
		if err != nil {
			return fmt.Errorf("%w: %s decode: %v", errSkipAssociated, a.Type(), err)
		}
		spec.ImageDescriptor = ImageDescriptor{
			TransferSyntax:  explicitVRLE,
			Photometric:     "RGB",
			SamplesPerPixel: 3,
			ICCProfile:      icc,
			Lossy:           false,
			LossyMethod:     "",
			LossyRatio:      1.0,
		}
		// Decoded image dimensions are authoritative for geometry.
		spec.Size = image.Point{X: di.Width, Y: di.Height}
		spec.TileSize = spec.Size
		if pd, err = nativePixelData(tightRGB(di), di.Height, di.Width, 3); err != nil {
			return err
		}
	}

	// Spatial attributes derive from the final spec.Size (authoritative for the
	// decoded branch; identical to a.Size() for the encapsulated branch).
	spec.PixelSpacingX, spec.PixelSpacingY, spec.ImagedVolumeW, spec.ImagedVolumeH =
		levelSpatial(src.Levels()[0].Size(), spec.Size, mppX, mppY)
	spec.Carried = extra.Carried
	if geo := extra.Geometry; geo != nil {
		spec.Slide = *geo
		if geo.SpacingX > 0 && geo.SpacingY > 0 {
			spec.PixelSpacingX, spec.PixelSpacingY = geo.SpacingX, geo.SpacingY
			spec.ImagedVolumeW = float64(spec.Size.X) * geo.SpacingX
			spec.ImagedVolumeH = float64(spec.Size.Y) * geo.SpacingY
		}
	}

	uids := UIDSet{
		SOP:              NewUID(),
		Study:            shared.Study,
		Series:           shared.Series,
		FrameOfReference: shared.FrameOfReference,
		DimensionOrg:     shared.DimensionOrg,
		Specimen:         shared.Specimen,
	}
	role := strings.ToLower(imageType[2])
	applyRecords(&spec, &uids, extra.Originals.of(role, spec.Size), extra.Restores.of(role, spec.Size))
	ds, err := assembleWSMDataset(src, uids, spec)
	if err != nil {
		return err
	}
	ds.Elements = append(ds.Elements, pd)
	return dicom.Write(w, ds)
}

// applyRecords has spec record original (an archive), or take back
// restore's identity (a restore; wsitools#260): its SOP Instance, Series
// and Pyramid UIDs, Instance Number and Image Type here, the rest in the
// dataset (instanceSpec.Restore).
func applyRecords(spec *instanceSpec, uids *UIDSet, original, restore *InstanceRecord) {
	spec.Original = original
	r := restore
	if r == nil {
		return
	}
	spec.Restore = r
	uids.SOP, uids.Series = r.SOPInstanceUID, r.SeriesInstanceUID
	if r.PyramidUID != "" && uids.Pyramid != "" {
		uids.Pyramid = r.PyramidUID
	}
	if r.InstanceNumber > 0 {
		spec.InstanceNumber = r.InstanceNumber
	}
	if len(r.ImageType) == 4 {
		spec.ImageType = r.ImageType
	}
}

// tightRGB returns a tightly-packed Height*Width*3 RGB buffer from a decoder.Image,
// stripping any row stride padding (decoder may over-allocate Stride for SIMD).
func tightRGB(di *decoder.Image) []byte {
	rowBytes := di.Width * 3
	if di.Stride == rowBytes {
		return di.Pix[:di.Height*rowBytes]
	}
	out := make([]byte, di.Height*rowBytes)
	for y := 0; y < di.Height; y++ {
		copy(out[y*rowBytes:(y+1)*rowBytes], di.Pix[y*di.Stride:y*di.Stride+rowBytes])
	}
	return out
}

// writeInstance assembles + writes one WSM VOLUME instance for src level `level`
// (Instance Number instanceNumber) to w, using the shared UIDs and a fresh
// SOPInstanceUID.
func writeInstance(w io.Writer, src source.Source, level, instanceNumber int, shared SharedUIDs, opts Options) error {
	if level < 0 || level >= len(src.Levels()) {
		return fmt.Errorf("level %d out of range (0..%d)", level, len(src.Levels())-1)
	}
	lvl := src.Levels()[level]
	size := lvl.Size()
	tileSize := lvl.TileSize()
	grid := lvl.Grid()
	frameTiles := sparseFrameTiles(grid, opts.TileOrder)
	planes := volumePlanes(src, opts)
	if err := checkZStack(src, level, planes, opts, frameTiles != nil); err != nil {
		return err
	}
	pd, compressedBytes, kept, err := encapsulatePixelData(planes, level, frameTiles, opts.OnFrame, opts.EmptyTiles)
	if err != nil {
		return err
	}
	numFrames := grid.X * grid.Y * len(planes)
	if kept != nil {
		// Empty tiles left out: TILED_SPARSE, a frame per tile with data.
		frameTiles, numFrames = kept, len(kept)
	}
	uncompressed := int64(numFrames) * int64(tileSize.X) * int64(tileSize.Y) * 3
	lossyRatio := 1.0
	if compressedBytes > 0 {
		lossyRatio = float64(uncompressed) / float64(compressedBytes)
	}

	// Probe a tile that holds data: the first frame's.
	var probe image.Point
	if kept != nil {
		probe = kept[0]
	}
	desc, err := buildDescriptor(src, level, probe, lossyRatio)
	if err != nil {
		return err
	}
	if m, ok := src.Levels()[level].(JPEGXLModer); ok {
		desc = withJPEGXLMode(desc, m.JPEGXLMode())
	}
	if desc.Photometric == "XYB" && !opts.AllowXYB {
		return fmt.Errorf("level %d: %w", level, ErrJPEGXLXYB)
	}
	if opts.LossyHistory != nil {
		if h := opts.LossyHistory(level, src.Levels()[level].Size()); h != nil {
			desc = withLossyHistory(desc, *h)
		}
	}

	// ImageType: a DICOM source re-emission is DERIVED at every level (P0); a
	// non-DICOM level 0 is the native acquisition (ORIGINAL), reduced levels DERIVED.
	// opts.L0ImageType, when non-nil, marks a derived transform pyramid (downsample/
	// crop): L0 carries the override and every reduced level below it is a resampled
	// derivative (DERIVED/…/RESAMPLED), regardless of source format. This precedes the
	// dicom branch so a DICOM-source derived pyramid does not mis-stamp its lowers NONE.
	var imageType []string
	switch {
	case level == 0 && opts.L0ImageType != nil:
		imageType = opts.L0ImageType
	case opts.L0ImageType != nil:
		// Derived transform pyramid (downsample/crop): every reduced level below
		// L0 is a resampled derivative, regardless of source format.
		imageType = []string{"DERIVED", "PRIMARY", "VOLUME", "RESAMPLED"}
	case src.Format() == "dicom" && len(opts.SourceImageType[size]) == 4:
		// Frames copied as stored keep the source level's (wsitools#260).
		imageType = opts.SourceImageType[size]
	case src.Format() == "dicom":
		imageType = []string{"DERIVED", "PRIMARY", "VOLUME", "NONE"}
	case level == 0:
		imageType = []string{"ORIGINAL", "PRIMARY", "VOLUME", "NONE"}
	default:
		imageType = []string{"DERIVED", "PRIMARY", "VOLUME", "RESAMPLED"}
	}

	md := src.Metadata()
	mppX, mppY := baseMPP(md)
	psX, psY, imgW, imgH := levelSpatial(src.Levels()[0].Size(), size, mppX, mppY)

	spec := instanceSpec{
		Size:                 size,
		TileSize:             tileSize,
		NumFrames:            numFrames,
		ImageType:            imageType,
		SpecimenLabelInImage: "NO",
		InstanceNumber:       instanceNumber,
		PixelSpacingX:        psX,
		PixelSpacingY:        psY,
		ImagedVolumeW:        imgW,
		ImagedVolumeH:        imgH,
		Magnification:        md.Magnification,
		ImageDescriptor:      desc,
		Identity:             opts.Identity,
		FrameTiles:           frameTiles,
		FocalPlanes:          len(planes),
		Derivation:           opts.DerivationDescription,
		Carried:              opts.Carried,
	}
	if len(planes) > 1 {
		spec.FocalPlaneSpacingMicrons = opts.FocalPlaneSpacingMicrons
	}
	if g, ok := opts.Slide.level(size); ok {
		spec.Slide = g
		// A level on the source's own pixel grid keeps the spacing it
		// recorded, so its pixels sit where the source put them.
		if g.SpacingX > 0 && g.SpacingY > 0 {
			spec.PixelSpacingX, spec.PixelSpacingY = g.SpacingX, g.SpacingY
		}
	}

	uids := UIDSet{
		SOP:              NewUID(),
		Study:            shared.Study,
		Series:           shared.Series,
		FrameOfReference: shared.FrameOfReference,
		DimensionOrg:     shared.DimensionOrg,
		Pyramid:          shared.Pyramid, // VOLUME instances share the PyramidUID
		Specimen:         shared.Specimen,
	}
	applyRecords(&spec, &uids, opts.Originals.of("volume", size), opts.Restores.of("volume", size))
	ds, err := assembleWSMDataset(src, uids, spec)
	if err != nil {
		return err
	}
	ds.Elements = append(ds.Elements, pd)
	return dicom.Write(w, ds)
}

// sparseFrameTiles returns the tile each frame holds, in order, for a level
// stored as TILED_SPARSE: every tile of the grid, in order's sequence. It
// returns nil for nil or row-major, which is written as TILED_FULL.
func sparseFrameTiles(grid image.Point, order tileorder.OrderStrategy) []image.Point {
	if order == nil || order == tileorder.RowMajor {
		return nil
	}
	w, h := uint32(grid.X), uint32(grid.Y)
	tiles := make([]image.Point, 0, grid.X*grid.Y)
	for i := uint32(0); i < w*h; i++ {
		x, y := order.IndexToXY(i, w, h)
		tiles = append(tiles, image.Point{X: int(x), Y: int(y)})
	}
	return tiles
}

// baseMPP returns the source's base (level-0) microns-per-pixel with the per-axis
// → symmetric fallback.
func baseMPP(md source.Metadata) (mppX, mppY float64) {
	mppX, mppY = md.MPPX, md.MPPY
	if mppX == 0 {
		mppX = md.MPP
	}
	if mppY == 0 {
		mppY = md.MPP
	}
	return mppX, mppY
}

// codecColor derives the DICOM codec/colorspace attributes from a tile/frame's
// codestream bytes via wsireader's header-only CodestreamInspector (no full
// decode), then maps the codec-domain facts onto DICOM (see codecinspect.go).
// Supports JPEG-baseline / JPEG 2000 / HTJ2K / JPEG XL frame-copy.
func codecColor(tile []byte, comp source.Compression, icc []byte, lossyRatio float64) (ImageDescriptor, error) {
	insp, ok := inspectorFor(comp)
	if !ok {
		return ImageDescriptor{}, fmt.Errorf("unsupported codec %s (JPEG-baseline, JPEG 2000, HTJ2K, or JPEG XL only)", comp)
	}
	info, err := insp.Inspect(tile)
	if err != nil {
		return ImageDescriptor{}, fmt.Errorf("inspect source %s codestream: %w", comp, err)
	}
	return descriptorFromInspect(info, comp, icc, lossyRatio)
}

// buildDescriptor derives the codec/color attributes for src level `level` from
// its tile at probe, which must hold data.
func buildDescriptor(src source.Source, level int, probe image.Point, lossyRatio float64) (ImageDescriptor, error) {
	md := src.Metadata()
	icc := md.ICCProfile
	if len(icc) == 0 {
		icc = srgbICCProfile
	}
	if src.Format() == "dicom" {
		// Frames are copied VERBATIM (see encapsulatePixelData), so the
		// TransferSyntax must match the source frames' actual codec — not a
		// hardcoded JPEG-baseline. Probe the level's compression.
		lvl := src.Levels()[level]
		switch comp := lvl.Compression(); comp {
		case source.CompressionJPEG, source.CompressionJPEG2000, source.CompressionHTJ2K, source.CompressionJPEGXL:
			// Probe the actual frame and derive the descriptor from its codestream
			// header (transfer syntax + photometric): JPEG-baseline → .50 with
			// YBR_FULL_422 / YBR_FULL / RGB per the SOF (an RGB-framed source such as
			// a Leica DICOM stays RGB, not mislabeled YBR); JP2K → .90/.91, HTJ2K →
			// .201/.203, JXL → .112. This holds for both a verbatim frame-copy and a
			// re-encoded frame (spool/derivedsource), so the header always matches the
			// frame's real subsampling — no hardcoded YBR_FULL_422.
			buf := make([]byte, lvl.TileMaxSize())
			n, err := lvl.TileInto(probe.X, probe.Y, buf)
			if err != nil {
				return ImageDescriptor{}, fmt.Errorf("read frame (%d,%d) for codec probe: %w", probe.X, probe.Y, err)
			}
			return frameColor(buf[:n], comp, lvl.TileSize(), icc, lossyRatio)
		default:
			return ImageDescriptor{}, fmt.Errorf(
				"--to dicom: DICOM source frames are %s, which is not a DICOM transfer syntax; only JPEG-baseline / JPEG 2000 / HTJ2K / JPEG XL frame-copy verbatim — pass --codec jpeg to re-encode", comp)
		}
	}
	lvl := src.Levels()[level]
	comp := lvl.Compression()
	if comp != source.CompressionJPEG && comp != source.CompressionJPEG2000 &&
		comp != source.CompressionHTJ2K && comp != source.CompressionJPEGXL {
		return ImageDescriptor{}, fmt.Errorf(
			"--to dicom: level %d is %s, which is not a DICOM transfer syntax; only JPEG-baseline / JPEG 2000 / HTJ2K / JPEG XL tile-copy verbatim — pass --codec jpeg to re-encode", level, comp)
	}
	buf := make([]byte, lvl.TileMaxSize())
	n, err := lvl.TileInto(probe.X, probe.Y, buf)
	if err != nil {
		return ImageDescriptor{}, fmt.Errorf("read tile (%d,%d) for codec probe: %w", probe.X, probe.Y, err)
	}
	return frameColor(buf[:n], comp, lvl.TileSize(), icc, lossyRatio)
}

// frameColor is codecColor for a level's frame of tile size ts, except that
// a JPEG XL frame carrying JPEG reconstruction data is labeled as the JPEG
// recompression it is (recompressedJPEGColor).
func frameColor(tile []byte, comp source.Compression, ts image.Point, icc []byte, lossyRatio float64) (ImageDescriptor, error) {
	if comp == source.CompressionJPEGXL && wsijxl.HasJPEGReconstruction(tile) {
		return recompressedJPEGColor(tile, ts, icc, lossyRatio)
	}
	return codecColor(tile, comp, icc, lossyRatio)
}

// encapsulateOneFrame builds an encapsulated single-frame PixelData element from
// one compressed image (an associated image's whole-image codestream). Mirrors
// encapsulatePixelData's hand-built OB/undefined-length element; odd-length frames
// are padded to even per DICOM's fragment rule.
func encapsulateOneFrame(body []byte) (*dicom.Element, error) {
	data := append([]byte(nil), body...)
	if len(data)%2 != 0 {
		data = append(data, 0x00)
	}
	pdValue, err := dicom.NewValue(dicom.PixelDataInfo{
		IsEncapsulated: true,
		Offsets:        []uint32{0},
		Frames:         []*frame.Frame{{Encapsulated: true, EncapsulatedData: frame.EncapsulatedFrame{Data: data}}},
	})
	if err != nil {
		return nil, fmt.Errorf("build associated PixelData value: %w", err)
	}
	return &dicom.Element{
		Tag:                    tag.PixelData,
		ValueRepresentation:    tag.VRPixelData,
		RawValueRepresentation: "OB",
		ValueLength:            tag.VLUndefinedLength,
		Value:                  pdValue,
	}, nil
}
