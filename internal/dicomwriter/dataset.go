package dicomwriter

import (
	"fmt"
	"image"
	"slices"
	"strconv"
	"time"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"

	"github.com/wsilabs/wsitools/internal/source"
)

// formatDS formats a float64 as a DICOM DS (Decimal String) value guaranteed to
// fit the VR's 16-character limit. It uses the shortest round-tripping form, then
// reduces significant digits until it fits — non-integer per-level downsample
// ratios (e.g. an SVS whose level sizes aren't exact powers of two) can otherwise
// yield 20+ char PixelSpacing values that dciodvfy rejects.
func formatDS(v float64) string {
	s := strconv.FormatFloat(v, 'g', -1, 64)
	if len(s) <= 16 {
		return s
	}
	for prec := 15; prec >= 1; prec-- {
		if s = strconv.FormatFloat(v, 'g', prec, 64); len(s) <= 16 {
			return s
		}
	}
	return s[:16]
}

// writerSoftware is the value emitted for Manufacturer / SoftwareVersions.
// dicomwriter is an internal/ package and cannot import package main (the
// CLI's version.go), so it carries its own identity constant.
const writerSoftware = "wsitools"

// Transfer syntax + SOP class for the WSM VOLUME instance we emit.
const (
	wsmSOPClassUID  = "1.2.840.10008.5.1.4.1.1.77.1.6" // VLWholeSlideMicroscopyImageStorage
	jpegBaselineTS  = "1.2.840.10008.1.2.4.50"         // JPEG Baseline (Process 1)
	jp2kLosslessTS  = "1.2.840.10008.1.2.4.90"         // JPEG 2000 (Lossless Only)
	jp2kTS          = "1.2.840.10008.1.2.4.91"         // JPEG 2000 Image Compression
	htj2kLosslessTS = "1.2.840.10008.1.2.4.201"        // High-Throughput JPEG 2000 (Lossless Only)
	htj2kTS         = "1.2.840.10008.1.2.4.203"        // High-Throughput JPEG 2000 Image Compression
	jpegxlTS        = "1.2.840.10008.1.2.4.112"        // JPEG XL (general; valid lossy or lossless)
)

// UIDSet holds the generated UIDs for one instance. The caller populates these
// via NewUID() so the writer stays deterministic-input / no-hidden-state.
type UIDSet struct {
	SOP, Study, Series, FrameOfReference, DimensionOrg string
	// Pyramid is the shared PyramidUID linking the VOLUME instances of one
	// pyramid (DICOM Pyramid IOD). Empty on associated images, which are not
	// pyramid levels and must not carry it.
	Pyramid string
	// Specimen is the SpecimenUID (0040,0554) of the slide's one specimen, the
	// same in every instance of the slide. Empty → a fresh UID for this instance.
	Specimen string
}

// ImageDescriptor carries the codec/colorspace attributes derived from a tile's
// codestream (independent of geometry or image flavor).
type ImageDescriptor struct {
	TransferSyntax  string // 1.2.840.10008.1.2.4.{50|90|91}
	Photometric     string // RGB | YBR_FULL_422 | YBR_FULL | YBR_ICT | YBR_RCT | MONOCHROME2
	SamplesPerPixel int    // 1 or 3
	ICCProfile      []byte // carried or synthesized; non-empty for color
	Lossy           bool   // LossyImageCompression "01" (true) vs "00" (false)
	LossyMethod     string // "ISO_10918_1" | "ISO_15444_1" (empty when lossless)
	LossyRatio      float64
	// LossyMethods and LossyRatios, when set, are every lossy step the image
	// went through, earliest first (withLossyHistory), written in place of
	// LossyMethod and LossyRatio, the frames' own.
	LossyMethods []string
	LossyRatios  []float64
}

// instanceSpec is everything that varies per WSM instance (pyramid level or
// associated image). assembleWSMDataset is a pure builder over src's shared slide
// metadata + this spec.
type instanceSpec struct {
	Size      image.Point // TotalPixelMatrix (X=cols, Y=rows)
	TileSize  image.Point // Rows=Y, Columns=X (the frame size)
	NumFrames int

	ImageType            []string // 4 elements; [2] = VOLUME|LABEL|OVERVIEW|THUMBNAIL
	SpecimenLabelInImage string   // "YES" | "NO"
	InstanceNumber       int

	PixelSpacingX, PixelSpacingY float64 // mm
	ImagedVolumeW, ImagedVolumeH float64 // mm
	Magnification                float64 // objective lens power (0 if unknown)

	ImageDescriptor // embedded codec/color (promotes TransferSyntax/Photometric/…)

	// Identity is the slide identification (wsitools#47). A zero value falls back
	// to a DICOM source's own identifiers, else placeholders (withDefaults).
	Identity Identity

	// FrameTiles, when non-nil, is the tile each frame holds, in frame
	// order: the instance is TILED_SPARSE, and each frame gets a Plane
	// Position (Slide). nil is TILED_FULL (wsitools#93).
	FrameTiles []image.Point

	// FocalPlanes is the number of focal planes the instance holds (0 or 1:
	// one). FocalPlaneSpacingMicrons is the distance between adjacent ones,
	// set when there are several.
	FocalPlanes              int
	FocalPlaneSpacingMicrons float64

	// Derivation is the Derivation Description (0008,2111), and the
	// Contribution Description of a Contributing Equipment item naming
	// wsitools as the modifying equipment; "" omits both.
	Derivation string

	// Slide places the image in the slide coordinate system: its Total
	// Pixel Matrix Origin, Image Orientation (Slide) and, for sparse
	// frames, their Plane Positions (Slide). A zero orientation is the
	// placeholder for a source with no slide coordinates: origin 0,0 and
	// 0\1\0\1\0\0 (wsitools#270).
	Slide Geometry

	// Carried is a DICOM source's patient, study, specimen and equipment
	// attributes (Carried), written in place of the writer's own
	// (wsitools#261). nil: the writer's.
	Carried []*dicom.Element

	// Original, when set, is recorded in the Original Attributes Sequence:
	// the instance as it was before a reversible archive (wsitools#260).
	// Restore, when set, is written back: its Content Date and Time,
	// Derivation Description and Contributing Equipment replace the
	// writer's (the caller sets its UIDs, number and Image Type).
	Original, Restore *InstanceRecord
}

// slide is spec's slide geometry, the placeholder when it has none.
func (spec instanceSpec) slide() Geometry {
	if spec.Slide.Orientation == ([6]float64{}) {
		return Geometry{Orientation: defaultOrientation}
	}
	return spec.Slide
}

// formatCoord formats a slide coordinate or direction cosine as a DS, with
// no negative zero.
func formatCoord(v float64) string {
	if v == 0 {
		return "0"
	}
	return formatDS(v)
}

// dimensionIndices is each tile column's and each tile row's Dimension
// Index Value among the frames' tiles: its ordinal among the columns (rows)
// that hold a frame, from 1 with no gaps. PS3.3 C.7.6.17.1 makes index
// values "an ordinal number starting from 1 and monotonically increasing by
// 1", independent of the Column (Row) Position they index, so a level
// missing a whole tile column or row doesn't skip a number
// (wsitools#269). With every column and row present it is the tile's
// column (row) plus 1.
func dimensionIndices(tiles []image.Point) (col, row map[int]int) {
	xs, ys := map[int]bool{}, map[int]bool{}
	for _, t := range tiles {
		xs[t.X], ys[t.Y] = true, true
	}
	return ordinals(xs), ordinals(ys)
}

// ordinals numbers the keys of set 1, 2, ... in ascending order.
func ordinals(set map[int]bool) map[int]int {
	keys := make([]int, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make(map[int]int, len(keys))
	for i, k := range keys {
		out[k] = i + 1
	}
	return out
}

// perFrameItems builds the Per-Frame Functional Groups Sequence of a
// TILED_SPARSE instance: for each frame, its Dimension Index Values and its
// Plane Position (Slide). Positions are 1-based pixels in the Total Pixel
// Matrix. The slide offsets (mm) are those of the frame's top-left pixel,
// from the instance's origin along its Image Orientation (Slide)
// (instanceSpec.Slide; wsitools#270).
func perFrameItems(mk func(tag.Tag, any) *dicom.Element, spec instanceSpec) [][]*dicom.Element {
	colIndex, rowIndex := dimensionIndices(spec.FrameTiles)
	geo := spec.slide()
	items := make([][]*dicom.Element, len(spec.FrameTiles))
	for i, t := range spec.FrameTiles {
		col := t.X*spec.TileSize.X + 1
		row := t.Y*spec.TileSize.Y + 1
		x, y := geo.At(col-1, row-1, spec.PixelSpacingX, spec.PixelSpacingY)
		items[i] = []*dicom.Element{
			mk(tag.FrameContentSequence, [][]*dicom.Element{
				{mk(tag.DimensionIndexValues, []int{colIndex[t.X], rowIndex[t.Y]})},
			}),
			mk(tag.PlanePositionSlideSequence, [][]*dicom.Element{
				{
					mk(tag.XOffsetInSlideCoordinateSystem, []string{formatCoord(x)}),
					mk(tag.YOffsetInSlideCoordinateSystem, []string{formatCoord(y)}),
					mk(tag.ZOffsetInSlideCoordinateSystem, []string{"0.0"}),
					mk(tag.ColumnPositionInTotalImagePixelMatrix, []int{col}),
					mk(tag.RowPositionInTotalImagePixelMatrix, []int{row}),
				},
			}),
		}
	}
	return items
}

// levelSpatial returns PixelSpacing (mm) and the constant ImagedVolume extent (mm)
// for an image of pixel size `size` viewed as a downsample of an L0 of size `l0`
// at base MPP (µm/px). Shared by pyramid levels and associated images. MPP 0 →
// spacing/extent 0.
func levelSpatial(l0, size image.Point, mppX, mppY float64) (psX, psY, imgW, imgH float64) {
	dsX, dsY := 1.0, 1.0
	if size.X > 0 {
		dsX = float64(l0.X) / float64(size.X)
	}
	if size.Y > 0 {
		dsY = float64(l0.Y) / float64(size.Y)
	}
	psX = mppX * dsX / 1000.0
	psY = mppY * dsY / 1000.0
	imgW = float64(l0.X) * mppX / 1000.0
	imgH = float64(l0.Y) * mppY / 1000.0
	return psX, psY, imgW, imgH
}

func assembleWSMDataset(src source.Source, uids UIDSet, spec instanceSpec) (dicom.Dataset, error) {
	md := src.Metadata()
	id := spec.Identity.withDefaults(md)
	slide := spec.slide()
	orientation := make([]string, 6)
	for i, v := range slide.Orientation {
		orientation[i] = formatCoord(v)
	}
	specimenUID := uids.Specimen
	if specimenUID == "" {
		specimenUID = NewUID()
	}
	// strs is a single-valued string element value; empty → zero-length (Type 2).
	strs := func(v string) []string {
		if v == "" {
			return []string{}
		}
		return []string{v}
	}

	now := time.Now().UTC()
	acq := md.AcquisitionDateTime
	if acq.IsZero() {
		acq = now
	}
	contentDA := now.Format("20060102")
	contentTM := now.Format("150405")
	acqDT := acq.Format("20060102150405")

	serial := md.SerialNumber
	if serial == "" {
		serial = writerSoftware
	}

	// Extended Depth of Field: YES for a VOLUME instance whose pixels the
	// scanner combined from several focal planes, with Number of / Distance
	// Between Focal Planes, which PS3.3 C.8.12.4 requires then (Type 1C).
	// When the source doesn't record them, YES can't be written
	// conformantly, so the instance says NO. Associated images are NO.
	edf := md.ExtendedDepthOfField && md.EDFFocalPlanes > 0 && md.EDFFocalPlaneSpacingMicrons > 0 &&
		len(spec.ImageType) > 2 && spec.ImageType[2] == "VOLUME"
	edfFlag := "NO"
	if edf {
		edfFlag = "YES"
	}

	// A Z-stack: Total Pixel Matrix Focal Planes N, and Imaged Volume Depth
	// (µm, the volume's extent; PS3.3 C.8.12.4.1.2) N × the spacing, as the
	// 3DHISTECH Z-stack records it (5 µm for 5 planes 1 µm apart).
	focalPlanes := max(spec.FocalPlanes, 1)
	zStack := focalPlanes > 1 && spec.FocalPlaneSpacingMicrons > 0
	volumeDepth := 1.0
	if zStack {
		volumeDepth = float64(focalPlanes) * spec.FocalPlaneSpacingMicrons
	}

	methods, ratios := []string{spec.LossyMethod}, []string{fmt.Sprintf("%.4g", spec.LossyRatio)}
	if len(spec.LossyMethods) > 0 {
		methods, ratios = spec.LossyMethods, make([]string, len(spec.LossyRatios))
		for i, r := range spec.LossyRatios {
			ratios[i] = fmt.Sprintf("%.4g", r)
		}
	}
	lossyFlag := "00"
	if spec.Lossy {
		lossyFlag = "01"
	}

	// mk wraps NewElement, accumulating the first error.
	var firstErr error
	mk := func(t tag.Tag, v any) *dicom.Element {
		e, err := dicom.NewElement(t, v)
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("NewElement(%v): %w", t, err)
		}
		return e
	}
	// dimensionIndex builds a Dimension Index Sequence item for a TILED_SPARSE
	// position attribute in the Plane Position (Slide) functional group, its
	// elements in ascending tag order like every item here.
	dimensionIndex := func(t tag.Tag, label string) []*dicom.Element {
		return []*dicom.Element{
			mk(tag.DimensionOrganizationUID, []string{uids.DimensionOrg}),
			mk(tag.DimensionIndexPointer, []int{int(t.Group), int(t.Element)}),
			mk(tag.FunctionalGroupPointer, []int{int(tag.PlanePositionSlideSequence.Group), int(tag.PlanePositionSlideSequence.Element)}),
			mk(tag.DimensionDescriptionLabel, []string{label}),
		}
	}
	sparse := spec.FrameTiles != nil
	dimOrgType := "TILED_FULL"
	if sparse {
		dimOrgType = "TILED_SPARSE"
	}
	// codeItem builds a coded-concept item (CodeValue/Designator/Meaning).
	codeItem := func(value, scheme, meaning string) []*dicom.Element {
		return []*dicom.Element{
			mk(tag.CodeValue, []string{value}),
			mk(tag.CodingSchemeDesignator, []string{scheme}),
			mk(tag.CodeMeaning, []string{meaning}),
		}
	}

	manufacturer := md.Make
	if manufacturer == "" {
		manufacturer = writerSoftware
	}
	model := md.Model
	if model == "" {
		model = writerSoftware
	}

	opticalPathItem := []*dicom.Element{
		mk(tag.IlluminationTypeCodeSequence, [][]*dicom.Element{
			codeItem("111744", "DCM", "Brightfield illumination"),
		}),
	}
	if len(spec.ICCProfile) > 0 {
		opticalPathItem = append(opticalPathItem, mk(tag.ICCProfile, spec.ICCProfile))
	}
	opticalPathItem = append(opticalPathItem,
		mk(tag.OpticalPathIdentifier, []string{"0"}),
		mk(tag.IlluminationColorCodeSequence, [][]*dicom.Element{
			codeItem("414298005", "SCT", "Full Spectrum"),
		}),
	)
	// Objective Lens Power (0048,0112) — the source magnification, so it survives
	// the DICOM conversion (wsitools#30). Omitted when unknown.
	if spec.Magnification > 0 {
		opticalPathItem = append(opticalPathItem,
			mk(tag.ObjectiveLensPower, []string{formatDS(spec.Magnification)}))
	}

	// Shared Functional Groups, in ascending tag order. A TILED_SPARSE
	// instance also needs the Optical Path Identification macro; its one
	// optical path ("0") is shared by every frame.
	// Pixel Measures: a Z-stack adds Spacing Between Slices (mm), required
	// for TILED_FULL with several focal planes (PS3.3 C.7.6.16.2.1).
	pixelMeasures := []*dicom.Element{mk(tag.SliceThickness, []string{"0.001"})}
	if zStack {
		pixelMeasures = append(pixelMeasures,
			mk(tag.SpacingBetweenSlices, []string{formatDS(spec.FocalPlaneSpacingMicrons / 1000)}))
	}
	// PixelSpacing is row\col == Y\X (DS, ≤16 chars).
	pixelMeasures = append(pixelMeasures, mk(tag.PixelSpacing, []string{
		formatDS(spec.PixelSpacingY),
		formatDS(spec.PixelSpacingX),
	}))
	sharedGroups := []*dicom.Element{
		mk(tag.PixelMeasuresSequence, [][]*dicom.Element{pixelMeasures}),
		mk(tag.WholeSlideMicroscopyImageFrameTypeSequence, [][]*dicom.Element{
			{mk(tag.FrameType, spec.ImageType)},
		}),
	}
	if sparse {
		sharedGroups = append(sharedGroups, mk(tag.OpticalPathIdentificationSequence, [][]*dicom.Element{
			{mk(tag.OpticalPathIdentifier, []string{"0"})},
		}))
	}

	contributor := []*dicom.Element{
		mk(tag.Manufacturer, []string{writerSoftware}),
		mk(tag.SoftwareVersions, []string{writerSoftware}),
		mk(tag.ContributionDateTime, []string{contentDA + contentTM}),
	}
	if spec.Derivation != "" {
		contributor = append(contributor, mk(tag.ContributionDescription, []string{spec.Derivation}))
	}
	contributor = append(contributor, mk(tag.PurposeOfReferenceCodeSequence, [][]*dicom.Element{{
		mk(tag.CodeValue, []string{"109103"}),
		mk(tag.CodingSchemeDesignator, []string{"DCM"}),
		mk(tag.CodeMeaning, []string{"Modifying Equipment"}),
	}}))

	elems := []*dicom.Element{
		// ---- File-meta (group 0002) ----
		mk(tag.FileMetaInformationVersion, []byte{0x00, 0x01}),
		mk(tag.MediaStorageSOPClassUID, []string{wsmSOPClassUID}),
		mk(tag.MediaStorageSOPInstanceUID, []string{uids.SOP}),
		mk(tag.TransferSyntaxUID, []string{spec.TransferSyntax}),
		mk(tag.ImplementationClassUID, []string{NewUID()}),

		// ---- General / SOP Common (group 0008) ----
		// SpecificCharacterSet: UTF-8, only when an identity value isn't ASCII
		// (filtered out below otherwise; the default repertoire then applies).
		mk(tag.SpecificCharacterSet, []string{"ISO_IR 192"}),
		mk(tag.ImageType, spec.ImageType),
		mk(tag.SOPClassUID, []string{wsmSOPClassUID}),
		mk(tag.SOPInstanceUID, []string{uids.SOP}),
		// PyramidUID (0008,0019): shared across the pyramid's VOLUME instances;
		// filtered out below when empty (associated images carry none).
		mk(tag.PyramidUID, []string{uids.Pyramid}),
		// Dates/times (tag-ordered: StudyDate 0020, ContentDate 0023,
		// AcquisitionDateTime 002A, StudyTime 0030, ContentTime 0033).
		mk(tag.StudyDate, []string{contentDA}),
		mk(tag.ContentDate, []string{contentDA}),
		mk(tag.AcquisitionDateTime, []string{acqDT}),
		mk(tag.StudyTime, []string{contentTM}),
		mk(tag.ContentTime, []string{contentTM}),
		mk(tag.AccessionNumber, strs(id.AccessionNumber)),
		mk(tag.Modality, []string{"SM"}),
		mk(tag.Manufacturer, []string{manufacturer}),
		mk(tag.ReferringPhysicianName, []string{}),
		mk(tag.SeriesDescription, strs(id.SeriesDescription)), // filtered when empty
		mk(tag.ManufacturerModelName, []string{model}),
		mk(tag.DerivationDescription, []string{spec.Derivation}), // filtered when empty
		mk(tag.VolumetricProperties, []string{"VOLUME"}),

		// ---- Patient (group 0010) — no patient identity is carried ----
		mk(tag.PatientName, []string{}),
		mk(tag.PatientID, []string{id.PatientID}),
		mk(tag.PatientBirthDate, []string{}),
		mk(tag.PatientSex, []string{}),

		// ---- Equipment (group 0018) ----
		mk(tag.DeviceSerialNumber, []string{serial}),
		mk(tag.SoftwareVersions, []string{writerSoftware}),
		// Contributing Equipment: wsitools as the modifying equipment, when
		// the image is derived or a DICOM source's is carried (filtered out
		// below otherwise).
		mk(tag.ContributingEquipmentSequence, [][]*dicom.Element{contributor}),

		// ---- General Study / Series / FrameOfReference (group 0020) ----
		mk(tag.StudyInstanceUID, []string{uids.Study}),
		mk(tag.SeriesInstanceUID, []string{uids.Series}),
		mk(tag.StudyID, []string{}),
		mk(tag.SeriesNumber, []string{"1"}),
		mk(tag.InstanceNumber, []string{strconv.Itoa(spec.InstanceNumber)}),
		mk(tag.FrameOfReferenceUID, []string{uids.FrameOfReference}),
		mk(tag.PositionReferenceIndicator, []string{"SLIDE_CORNER"}),
		mk(tag.ImageComments, strs(id.ImageComments)), // filtered when empty

		// DimensionOrganization: TILED_FULL, or TILED_SPARSE with a
		// Dimension Index Sequence (filtered out below for TILED_FULL).
		mk(tag.DimensionOrganizationSequence, [][]*dicom.Element{
			{mk(tag.DimensionOrganizationUID, []string{uids.DimensionOrg})},
		}),
		mk(tag.DimensionIndexSequence, [][]*dicom.Element{
			dimensionIndex(tag.ColumnPositionInTotalImagePixelMatrix, "Column Position"),
			dimensionIndex(tag.RowPositionInTotalImagePixelMatrix, "Row Position"),
		}),
		mk(tag.DimensionOrganizationType, []string{dimOrgType}),

		// ---- Image Pixel / WSM frame descriptors (group 0028) ----
		mk(tag.SamplesPerPixel, []int{spec.SamplesPerPixel}),
		mk(tag.PhotometricInterpretation, []string{spec.Photometric}),
		mk(tag.PlanarConfiguration, []int{0}),
		mk(tag.NumberOfFrames, []string{strconv.Itoa(spec.NumFrames)}),
		mk(tag.Rows, []int{spec.TileSize.Y}),
		mk(tag.Columns, []int{spec.TileSize.X}),
		mk(tag.BitsAllocated, []int{8}),
		mk(tag.BitsStored, []int{8}),
		mk(tag.HighBit, []int{7}),
		mk(tag.PixelRepresentation, []int{0}),
		mk(tag.BurnedInAnnotation, []string{"NO"}),
		mk(tag.LossyImageCompression, []string{lossyFlag}),
		mk(tag.LossyImageCompressionRatio, ratios),
		mk(tag.LossyImageCompressionMethod, methods),

		// ---- Specimen (group 0040) ----
		mk(tag.ContainerIdentifier, []string{id.ContainerID}),
		mk(tag.IssuerOfTheContainerIdentifierSequence, [][]*dicom.Element{}),
		mk(tag.ContainerTypeCodeSequence, [][]*dicom.Element{
			codeItem("433466003", "SCT", "Microscope slide"),
		}),
		mk(tag.AcquisitionContextSequence, [][]*dicom.Element{}),
		mk(tag.SpecimenDescriptionSequence, [][]*dicom.Element{
			{
				mk(tag.SpecimenIdentifier, []string{id.ContainerID}),
				mk(tag.SpecimenUID, []string{specimenUID}),
				mk(tag.IssuerOfTheSpecimenIdentifierSequence, [][]*dicom.Element{}),
				mk(tag.SpecimenPreparationSequence, [][]*dicom.Element{}),
			},
		}),

		// ---- Whole Slide Microscopy Image (group 0048) ----
		mk(tag.ImagedVolumeWidth, []float64{spec.ImagedVolumeW}),
		mk(tag.ImagedVolumeHeight, []float64{spec.ImagedVolumeH}),
		mk(tag.ImagedVolumeDepth, []float64{volumeDepth}),
		mk(tag.TotalPixelMatrixColumns, []int{spec.Size.X}),
		mk(tag.TotalPixelMatrixRows, []int{spec.Size.Y}),
		mk(tag.TotalPixelMatrixOriginSequence, [][]*dicom.Element{
			{
				mk(tag.XOffsetInSlideCoordinateSystem, []string{formatCoord(slide.OriginX)}),
				mk(tag.YOffsetInSlideCoordinateSystem, []string{formatCoord(slide.OriginY)}),
				mk(tag.ZOffsetInSlideCoordinateSystem, []string{"0.0"}),
			},
		}),
		mk(tag.SpecimenLabelInImage, []string{spec.SpecimenLabelInImage}),
		mk(tag.FocusMethod, []string{"AUTO"}),
		mk(tag.ExtendedDepthOfField, []string{edfFlag}),
		mk(tag.NumberOfFocalPlanes, []int{md.EDFFocalPlanes}),
		mk(tag.DistanceBetweenFocalPlanes, []float64{md.EDFFocalPlaneSpacingMicrons}),
		mk(tag.ImageOrientationSlide, orientation),
		mk(tag.OpticalPathSequence, [][]*dicom.Element{opticalPathItem}),
		mk(tag.NumberOfOpticalPaths, []int{1}),
		mk(tag.TotalPixelMatrixFocalPlanes, []int{focalPlanes}),

		// ---- Slide Label (group 2200) — required when the image contains the
		// label (SpecimenLabelInImage == "YES", i.e. LABEL/OVERVIEW flavors). Both
		// Type 2. BarcodeValue carries the scanner-recorded barcode when the source
		// has one (Identity.Barcode), else is empty. Filtered out below for
		// instances that do not contain the label.
		mk(tag.LabelText, []string{}),
		mk(tag.BarcodeValue, strs(id.Barcode)),

		// ---- Shared Functional Groups (group 5200) ----
		mk(tag.SharedFunctionalGroupsSequence, [][]*dicom.Element{sharedGroups}),
	}
	if sparse {
		elems = append(elems, mk(tag.PerFrameFunctionalGroupsSequence, perFrameItems(mk, spec)))
	}

	if firstErr != nil {
		return dicom.Dataset{}, firstErr
	}
	// Conditional omissions: LossyImageCompressionRatio + Method are Type 1C (only
	// when "01"); PlanarConfiguration is Type 1C (only when SamplesPerPixel > 1);
	// the SlideLabel module (LabelText + BarcodeValue) is required only when the
	// image contains the label (SpecimenLabelInImage == "YES"); Number of and
	// Distance Between Focal Planes are Type 1C (only when EDF is YES).
	// SpecificCharacterSet and SeriesDescription are written only when needed.
	mono := spec.SamplesPerPixel == 1
	hasLabel := spec.SpecimenLabelInImage == "YES"
	noPyramid := uids.Pyramid == ""
	utf8Values := id.nonASCII()
	{
		kept := elems[:0]
		for _, e := range elems {
			if !utf8Values && e.Tag == tag.SpecificCharacterSet {
				continue
			}
			if id.SeriesDescription == "" && e.Tag == tag.SeriesDescription {
				continue
			}
			if id.ImageComments == "" && e.Tag == tag.ImageComments {
				continue
			}
			if spec.Derivation == "" && (e.Tag == tag.DerivationDescription || (e.Tag == tag.ContributingEquipmentSequence && len(spec.Carried) == 0)) {
				continue
			}
			if !spec.Lossy && (e.Tag == tag.LossyImageCompressionRatio || e.Tag == tag.LossyImageCompressionMethod) {
				continue
			}
			if mono && e.Tag == tag.PlanarConfiguration {
				continue
			}
			if !hasLabel && (e.Tag == tag.LabelText || e.Tag == tag.BarcodeValue) {
				continue
			}
			if noPyramid && e.Tag == tag.PyramidUID {
				continue
			}
			if !sparse && e.Tag == tag.DimensionIndexSequence {
				continue
			}
			if !edf && (e.Tag == tag.NumberOfFocalPlanes || e.Tag == tag.DistanceBetweenFocalPlanes) {
				continue
			}
			kept = append(kept, e)
		}
		elems = kept
	}
	// A DICOM source's patient, study, specimen and equipment (wsitools#261).
	elems = withCarried(elems, spec.Carried, hasLabel, mk)
	if spec.Original != nil {
		elems = append(elems, originalAttributes(spec.Original, now, mk))
	}
	if r := spec.Restore; r != nil {
		elems = withRestored(elems, r)
		for i, e := range elems {
			switch {
			case e.Tag == tag.ContentDate && r.ContentDate != "":
				elems[i] = mk(tag.ContentDate, []string{r.ContentDate})
			case e.Tag == tag.ContentTime && r.ContentTime != "":
				elems[i] = mk(tag.ContentTime, []string{r.ContentTime})
			}
		}
	}
	sortByTag(elems)
	return dicom.Dataset{Elements: elems}, nil
}
