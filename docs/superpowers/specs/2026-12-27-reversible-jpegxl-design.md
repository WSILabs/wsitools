# Reversible JPEG XL: Design

**Status:** settled with the maintainer on 2026-12-27; built in `WSILabs/wsitools#207` to `WSILabs/wsitools#211`. Phase 3
of WSILabs/wsitools#176. Each question below ends with the decision.

**Goal:** an archival step that recompresses a slide's JPEG tiles as JPEG XL
with no further image loss, and a restore step that gives back every tile's
JPEG and every level's JPEGTables byte for byte. On `WSILabs/wsitools#176`'s sample, the tiles
were about 31% smaller.

## What's already built

| Piece | Where |
|---|---|
| Splice the tables a tile uses into it, for a complete JPEG libjxl can recompress with reconstruction data | `wsireader.ReferencedJPEGTables`, `wsireader.SpliceJPEGTile` (WSILabs/wsireader#156) |
| Rebuild the JPEG from a JPEG XL tile, bounded by the expected size, checked against a recorded digest | `jpegxl.ReconstructJPEG` (wsireader) |
| Record the JPEG's length and SHA-256 in the container | `jpegxl.AddJPEGDigest` (wsireader) |
| Tell whether a JPEG XL tile carries reconstruction data, without decoding | `jpegxl.HasJPEGReconstruction` (wsireader) |
| Take the spliced tables back out, byte for byte | `wsireader.UnspliceJPEGTile` |
| JPEG XL tiles in TIFF (compression 50002), read by wsireader, tifffile/imagecodecs, GDAL | `internal/codec/jpegxl` (from pixels), wsireader's `decoder/jpegxl` |
| Tile copy that keeps shared and missing tiles, JPEG tiles abbreviated | `copyTIFFLevels`, `writeCOGWSI` (`WSILabs/wsitools#179`, `WSILabs/wsitools#182`, `WSILabs/wsitools#193`) |
| libjxl 0.13 in every build | `WSILabs/wsitools#205` (vcpkg), Homebrew, msys2 |
| Native provenance per format | sparsify, depyramidize (`sparsify_write.go`) |

## Settled by `WSILabs/wsitools#176`'s findings and `WSILabs/wsireader#156` and `WSILabs/wsireader#166`

- **Only TIFF compression 50002 can hold it.** Reconstruction data lives in
  the JPEG XL container's `jbrd` box. Compression 52546 (DNG 1.7) is a bare
  codestream in libtiff and tifffile.
- **Few readers open the archive.** OpenSlide and Bio-Formats/QuPath have
  no JPEG XL, so an archive is for storage and must be restored before most
  viewers can open it. The docs say so.
- **Splice only the tables a tile uses.** libjxl can't keep reconstruction
  data for a JPEG that defines an unused quantization table differing from
  the used one, as Philips TIFF and ImageScope tables do.
  `ReferencedJPEGTables` drops those; a full splice fails on them.
- **Smoothing off.** Recompress with `JXL_ENC_FRAME_SETTING_JPEG_RECON_LFS
  = 0`, as every encoder before libjxl 0.13 did. libjxl 0.11 and 0.12 then
  rebuild the JPEG exactly too (wsireader#166). Encoders before 0.13 have no
  setting and are already off. If libjxl rejects the setting, archiving
  fails rather than writing smoothed frames.
- **A digest in every tile** (`AddJPEGDigest`), so a reader whose libjxl
  rebuilds another JPEG refuses rather than returning it.

## Decisions

### 1. Command line

Options:
- a `--reversible` flag on `convert`/`transcode`, meaning "the JPEG
  bitstreams are kept exactly", in both directions;
- archive and restore commands;
- both.

**Decided: `--reversible`.**

```sh
wsitools transcode --codec jpegxl --reversible --allow-nonconformant -o archive.svs slide.svs   # archive
wsitools transcode --codec jpeg --reversible -o restored.svs archive.svs                        # restore
```

- With `--codec jpegxl` on a JPEG source, it archives. With `--codec jpeg`
  on an archive, it restores.
- It is strict: it refuses rather than re-encoding pixels, in both
  directions.
- It refuses with `--factor`, `--rect`, `--tile-size`, `--quality` other
  than `effort=N`, and `--keep-levels` combined with restore. Archiving
  composes with `--keep-levels` (depyramidize first) and with a sparsified
  source.
- `--quality effort=N` sets libjxl's effort, default 7.

### 2. Containers

**Decided: the TIFF family, each into its own format:** SVS, TIFF,
OME-TIFF and COG-WSI. Restore is then mechanical.
- An SVS or OME-TIFF archive needs `--allow-nonconformant`, as any SVS or
  OME-TIFF with JPEG XL tiles does (`capabilities.go`; Bio-Formats has no
  JPEG XL). Found while building step 2.
- A Philips TIFF archives into a generic TIFF, the TIFF it is.
- `--reversible` refuses a cross-format target and every other target.
  DICOM's JPEG XL JPEG Recompression (1.2.840.10008.1.2.4.111) stays phase 4.

### 3. Where the archive keeps the originals

Restoring a level needs its original JPEGTables (tag 347, written back byte
for byte), the prefix spliced into its tiles (to take the tables back out),
and its original Photometric (an SVS level is RGB or YCbCr). wsitools'
private tags 65080–65087 are all in use.

**Decided: new private tags**, extending wsitools' range, on each archived
level:

| Tag | Name | Type | Holds |
|---|---|---|---|
| 65088 | WSISourceJPEGTables | UNDEFINED | the level's tag 347, verbatim |
| 65089 | WSISourceTilePrefix | UNDEFINED | the level's `TilePrefix()` at archive time |
| 65090 | WSISourcePhotometric | SHORT | the level's original Photometric |

- A level without JPEGTables (standalone JPEG tiles) gets 65090 only.
- `dump-ifds` names them. Other readers ignore them.
- Restore takes out `ReferencedJPEGTables(65089, jpeg)` with
  `UnspliceJPEGTile`, so it needs no wsireader internals.

### 4. A tile that can't be recompressed reversibly

A TIFF level has one compression, so it can't mix JPEG and JPEG XL tiles.
Examples: an arithmetic-coded, 12-bit or CMYK JPEG, or reconstruction data
libjxl can't build.

**Decided: refuse the slide**, naming the level and tile, and write nothing.

### 5. How a reader knows an archive is reversible

Three marks, from the tile up:

1. **Each tile:** a JPEG XL container with a `jbrd` box and the digest box.
   Any libjxl reader can tell (libjxl reports `JXL_DEC_JPEG_RECONSTRUCTION`).
   wsireader's `HasJPEGReconstruction` tells from the boxes alone.
2. **Each level:** tags 65088–65090, which only archived levels carry.
3. **The slide:** provenance in the format's native place, as sparsify
   writes it: `wsitools/<v> transcode reversible-jpegxl libjxl=<version>
   lfs=0 effort=<n>`. SVS: `|WSITools Transcode = ...` (the key sparsify's
   and depyramidize's helpers derive from the command); OME:
   `CommentAnnotation` `Annotation:wsitools-transcode`; TIFF and COG-WSI:
   the provenance string. Restore removes it.

wsitools shows it:
- `info` marks the level `jpegxl (reversible)`. `info --json` adds
  `"reversible": true` per level, from the level tags and the first stored
  tile.
- `info` shows the quality of the JPEG a level's tiles rebuild.
- `validate` checks that every tile of a marked level has reconstruction
  data and a digest, and rebuilds its JPEG against the digest; that stands
  in for the decode probe, which an SVS or OME-TIFF reader can't run on
  JPEG XL. A good archive gets a `reversible-jpegxl` finding: a warning for
  SVS and OME-TIFF (their viewers have no JPEG XL), information otherwise.
  A tile that fails is an `irreversible-tile` error.

## Archive, per tile

1. Read the stored body (`TileBodyInto`), or the shared blank tile once.
2. `ref := ReferencedJPEGTables(level.TilePrefix(), body)`, then
   `jpg := SpliceJPEGTile(ref, body)`.
3. Encode: `JxlEncoderStoreJPEGMetadata(enc, JXL_TRUE)` (which turns on the
   container), `JxlEncoderAddJPEGFrame`, `JPEG_RECON_LFS = 0`, `effort`.
4. `jxl = AddJPEGDigest(jxl, jpg)`.
5. **Verify:** `ReconstructJPEG(jxl, tileW, tileH)` must equal `jpg`.
   Reconstruction is cheap compared with encoding. A mismatch fails the run.
6. Write `jxl` as the tile. A tile that grows stays JPEG XL (one
   compression per level); the report counts them.

- Shared blank tiles are recompressed once and stay shared.
- Missing tiles stay missing.
- Associated images are copied unchanged.
- Tiles run on the worker pool.

## Restore, per tile

1. `jpg := ReconstructJPEG(jxl, tileW, tileH)`. The digest is checked, and
   a tile without `jbrd` is refused.
2. `ref := ReferencedJPEGTables(tag65089, jpg)`, then
   `body := UnspliceJPEGTile(ref, jpg)`.
3. Write `body` with the level's compression 7, tag 347 from 65088, and
   Photometric from 65090. Drop tags 65088–65090.

## Guarantees (for the docs)

| | Guaranteed | Not guaranteed |
|---|---|---|
| Archive | every tile's JPEG and every level's JPEGTables recoverable byte for byte; no new image loss | readability in viewers without JPEG XL |
| Restore | the original tiles and JPEGTables exactly | the original file byte for byte (IFD order, offsets, padding differ) |

## Dry run

`--dry-run --json` recompresses a sample of tiles per level and
extrapolates: estimated bytes per level, labeled as an estimate with the
sample size. It also reports which tiles would be refused, from a scan of
every tile's JPEG header.

## Tests

- **Unit:**
  - the JPEG-input encoder with LFS off;
  - refusals: arithmetic, 12-bit and CMYK JPEGs synthesized with libjpeg;
  - private-tag round trip;
  - flag combinations.
- **Integration:**
  - archive then restore: CMU-1-Small-Region (SVS, APP14), a Philips TIFF
    (unused quantization table), an ImageScope SVS, a wsitools-written TIFF
    (JFIF YCbCr), a sparsified SVS (shared blank) and a depyramidized SVS.
    Per-tile stored bytes and tag 347 must equal the source's, and
    `validate` must pass on archive and restore.
  - `info` and `validate` show the marks.
- **Interop:** tifffile/imagecodecs decodes the archive's pixels to the
  source's. Run by hand on 2026-12-28 (wsitools#215) with tifffile
  2026.12.12 and imagecodecs 2026.11.11:
  - It decoded every archive (SVS, OME-TIFF, TIFF, COG-WSI), identically to
    wsireader's libjxl decode where wsireader decodes one.
  - Against the source JPEGs' decode, mean 0.45 to 0.8 for YCbCr JPEGs, and
    about 3.5 (max 54) for Aperio's RGB JPEGs: a JPEG XL decoder's own
    decode of the coefficients. The JPEGs restore byte for byte.
  - The RGB JPEGs' gap is mostly a uniform darkening of
    `(1024 mod q_DC)/8` levels per channel. libjxl's encoder stores the
    level shift of a non-YCbCr JPEG's DC as `1024 / q_DC` rounded down
    (enc_frame.cc in 0.13.0). Reconstruction subtracts the same value, so
    JPEGs rebuild exactly; decoders (libjxl, jxl-oxide 0.12.6, which
    agree) are short by the remainder. Aperio's `q_DC` of 27 gives 3.125,
    measured −3.13 (signed mean). The 3.8 absolute mean adds the usual
    IDCT rounding. Found by the wsireader team, 2026-12-29.
  - A check that compares an archive's decoded pixels with the source
    JPEG's decode must allow up to `(q_DC − 1)/8` levels of uniform
    darkening for RGB JPEG sources.
  - wsireader's SVS and OME-TIFF readers didn't decode JPEG XL tiles.
    They do since wsireader v0.100.0, and `TestReversibleArchive` checks
    that every archive decodes to the same pixels.

## Build order

1. **Encoder:** the JPEG-input mode in `internal/codec/jpegxl`, with LFS off
   and verify.
2. **Tags and archive:** the private tags, then `--reversible` archiving in
   `copyTIFFLevels` and `writeCOGWSI` as a per-tile byte transform.
3. **Restore.**
4. **Marks:** `info`, `validate`, provenance.
5. **Dry run, then docs.**
