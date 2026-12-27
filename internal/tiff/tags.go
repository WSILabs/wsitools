package tiff

// Standard TIFF tag IDs we use (subset of TIFF 6.0 §2 plus BigTIFF
// additions). Centralized so writers don't redeclare them.
const (
	TagNewSubfileType            uint16 = 254
	TagImageWidth                uint16 = 256
	TagImageLength               uint16 = 257
	TagBitsPerSample             uint16 = 258
	TagCompression               uint16 = 259
	TagPhotometricInterpretation uint16 = 262
	TagImageDescription          uint16 = 270
	TagMake                      uint16 = 271
	TagModel                     uint16 = 272
	TagStripOffsets              uint16 = 273
	TagSamplesPerPixel           uint16 = 277
	TagRowsPerStrip              uint16 = 278
	TagStripByteCounts           uint16 = 279
	TagPlanarConfiguration       uint16 = 284
	TagPredictor                 uint16 = 317 // 1 none / 2 horizontal differencing (LZW/Deflate)
	TagSubIFDs                   uint16 = 330
	TagSoftware                  uint16 = 305
	TagDateTime                  uint16 = 306
	TagTileWidth                 uint16 = 322
	TagTileLength                uint16 = 323
	TagTileOffsets               uint16 = 324
	TagTileByteCounts            uint16 = 325
	TagSampleFormat              uint16 = 339
	TagJPEGTables                uint16 = 347
	TagXResolution               uint16 = 282
	TagYResolution               uint16 = 283
	TagResolutionUnit            uint16 = 296
	TagYCbCrSubSampling          uint16 = 530
	TagICCProfile                uint16 = 34675 // embedded ICC color profile (UNDEFINED)
	TagImageDepth                uint16 = 32997 // z-depth; Aperio writes 1 (LONG)
)

// TIFF Compression tag values we support. The Compression tag (259)
// itself is declared above; these are the value-space constants.
const (
	CompressionNone     uint16 = 1
	CompressionLZW      uint16 = 5
	CompressionJPEG     uint16 = 7
	CompressionDeflate  uint16 = 8
	CompressionJPEG2000 uint16 = 33003 // Aperio JPEG 2000 — YCbCr convention (reader converts YCbCr→RGB)
	// CompressionJPEG2000RGB is Aperio's JPEG 2000 RGB code: the codestream's
	// components are already RGB, so a reader must NOT apply a YCbCr→RGB
	// conversion. Use this for RGB J2K tiles (what wsitools' encoder produces);
	// 33003 is only correct for a genuinely YCbCr codestream. (wsitools#44)
	CompressionJPEG2000RGB uint16 = 33005
	// New: wsi-tools-private compression tag values used by extension codecs.
	// These are in the private/experimental TIFF tag range; they are not
	// registered with Adobe but match the values wsireader's
	// generictiff classifier recognizes.
	CompressionWebP   uint16 = 50001 // Adobe-allocated
	CompressionJPEGXL uint16 = 50002 // Adobe-allocated (draft)
	CompressionAVIF   uint16 = 60001 // wsitools private/experimental range
	CompressionHTJ2K  uint16 = 60003 // wsitools private/experimental range
)

// ResolutionUnitCentimeter is the ResolutionUnit (296) value for
// pixels-per-centimeter.
const ResolutionUnitCentimeter uint16 = 3

// TagGDALNoData is GDAL's GDAL_NODATA (ASCII): the value GDAL reads an
// empty tile (offset and byte count 0) as, and treats as no data.
const TagGDALNoData uint16 = 42113

// WSI private tag IDs (range 65080–65090) reserved by wsitools.
// See docs/superpowers/specs/2026-05-20-cog-wsi-format.md §5.2; 65088–65090
// are reversible JPEG XL's (docs/superpowers/specs/2026-12-27-reversible-jpegxl-design.md).
const (
	TagWSIImageType     uint16 = 65080
	TagWSILevelIndex    uint16 = 65081
	TagWSILevelCount    uint16 = 65082
	TagWSISourceFormat  uint16 = 65083
	TagWSIToolsVersion  uint16 = 65084
	TagWSIMPPX          uint16 = 65085
	TagWSIMPPY          uint16 = 65086
	TagWSIMagnification uint16 = 65087

	// A reversible JPEG XL archive's level (--reversible) keeps what
	// restoring its JPEG tiles needs: the source level's JPEGTables (tag
	// 347) verbatim, the prefix wsireader spliced into its tiles
	// (Level.TilePrefix), and its Photometric.
	TagWSISourceJPEGTables  uint16 = 65088 // UNDEFINED
	TagWSISourceTilePrefix  uint16 = 65089 // UNDEFINED
	TagWSISourcePhotometric uint16 = 65090 // SHORT
)
