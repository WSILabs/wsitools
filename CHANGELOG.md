# Changelog

All notable changes to wsi-tools will be documented here. The format is loosely based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `capabilities --json` gives a container's fixed tile sizes as
  `tile_sizes`: IFE's `[256]` (wsitools#276). It's absent for containers
  that take any size.
- `info` says when a slide is stitched, i.e. its tiles overlap (a Ventana
  BIF, an MRXS, a Leica SCN of several regions): `Stitched: yes`, and
  `"stitched": true` in `--json` (wsitools#279). Such a slide can't be
  cropped `--lossless`.

### Changed

- `region` compresses PNG and TIFF on every core (wsitools#282). On a
  9215 × 8532 region of an NDPI, TIFF took 3.3 s instead of 25.3 s, with
  byte-identical output, and PNG 3.8 s instead of 34.6 s, with the same
  pixels and a file 0.03% larger. JPEG took about 1.8 s either way.
  - PNG has its own writer: rows filtered in parallel with image/png's
    filter choice, and the image deflated in independent 1 MiB pieces
    joined into one zlib stream, one IDAT each, as pigz does.
  - `--format rgba` keeps the alpha channel in a PNG even when it's
    opaque everywhere. image/png used to drop it.
  - `region` now reports progress: a `reading` phase and an `encoding`
    phase in rows (unit `"rows"`). A JPEG's encoding is a phase of
    unknown length. Before, it sent only `start` and `done`.
  - A `--level` read now goes in bands of about 1024 rows ending on tile
    rows, with the same pixels.

- `pyramidize` builds its first rebuilt level straight from level 0
  through the decoder's own reduction (wsitools#266): libjpeg's IDCT
  scaling at 1/2, 1/4 or 1/8, or JPEG 2000's resolution levels. It used to
  decode level 0 in full and average it 2×2 until it got there. 2×2
  averages still build the smaller levels.
  - On a 108071 × 84441 Leica GT450 slide (levels 4× apart), it took
    48.7 s instead of 88.8 s, with half the CPU.
  - On a 34281 × 30002 one (2× apart), wall time was unchanged, with 31%
    less CPU.
  - The rebuilt levels are slightly closer to the scanner's own: 40.5
    instead of 40.0 dB on the first, and 50.2 instead of 49.3 dB on
    dense tissue of the second.
  - A rebuild is still byte-for-byte repeatable.

  Where level 0's size isn't a multiple of the reduction, the level's last
  column or row averages in background past the edge, where the 2×2
  average repeated the edge pixel. A sparse level 0 is still decoded in
  full.
- A DICOM label or overview now gets the ICC profile the source stores on
  that image, or sRGB's (588 bytes) when it stores none, instead of the
  slide's (wsitools#254). The slide's profile describes the main camera,
  not the label and overview cameras. sRGB is how a viewer shows an
  untagged image, so these images look as they did. A color image must
  carry a profile (PS3.3 C.8.12.5), so none isn't an option. On a Leica
  GT450 slide, whose profile is 13 MB and whose label and overview carry
  none, a DICOM rewrite shrinks from 136.6 to 110.4 MB, and `sparsify` no
  longer makes the slide larger. Replacement labels from `label replace`
  get sRGB's too. Thumbnails keep the slide's profile, and `--icc ignore`
  and `apply` are unchanged.
- `pyramidize` keeps a sparse level 0 sparse (wsitools#252). A rebuilt
  tile over only dropped level-0 tiles is dropped too, as `sparsify` drops
  a smaller level's tiles, and is stored as `sparsify` stores them: the
  level's shared blank tile in SVS, TIFF and OME-TIFF, an empty tile in
  COG-WSI, left out of DICOM and IFE. `sparsify`, `depyramidize`,
  `pyramidize` now gives back the sparse slide's layout: a Leica GT450 SVS
  comes back at 28.2 MB, against 28.8 MB sparse and 33.2 MB before, with
  the sparse slide's stored tiles at every level. Level 0's dropped tiles
  are the ones it leaves out and the ones that share one stored tile of a
  single color. A kept rebuilt tile over both kinds is built with the
  dropped tiles in `sparsify`'s recorded background, else the blank tile's
  color, else white. `depyramidize` and `pyramidize` now keep `sparsify`'s
  record beside their own in the formats with one provenance string
  (DICOM, generic TIFF, COG-WSI) and in IFE. The report gives each level's
  `tiles` and `dropped_tiles`, and a `sparse` summary.

### Fixed

- A command that failed part-way under a progress bar (`--progress bar`,
  or `auto` on a terminal) could hang instead of exiting: mpb waited for
  ever on a bar that never completed. Found through `region` reading past
  a slide's edge.
- Without `--tile-size`, a source whose tiles aren't square and a multiple
  of 16 pixels gave the output tiles that weren't either (wsitools#278).
  An MRXS's 340 × 256 tiles were written as 340 × 340, which TIFF 6.0 and
  strict readers don't allow. Such a source now gets 256 × 256 tiles, with
  a note. An explicit `--tile-size` that isn't a multiple of 16 into SVS,
  TIFF, OME-TIFF, COG-WSI or BIF is now a usage error.
- A lossless crop of a stitched slide, and a dry run this version can't
  plan yet (a stitched source's, for one), are refused with code
  `unsupported_operation` (wsitools#279). They used to be `other` and
  `usage`, so a caller couldn't tell them from a real mistake.
- Into SVS, `--drop-associated thumbnail` and `--no-associated` no longer
  silently keep a thumbnail (wsitools#264). An SVS still always has one,
  since SVS readers take the image after level 0 as the thumbnail: without
  it, Aperio ImageScope reads a one-level slide's label, or a slide's
  first reduced level, as the thumbnail. The kept thumbnail is rendered
  from the written pyramid, and a note now says so. `capabilities --json`
  no longer lists `thumbnail` in SVS's `drop_associated`.
- `sparsify --rect` into SVS with the thumbnail left out rendered the kept
  thumbnail from the whole slide. It now shows the crop.
- A crop or `--factor` reduction of a deep pyramid wrote every level the
  source has, down to a few pixels, and its TIFF or BIF often didn't read
  back (wsitools#277): `convert --to tiff` exited 0 but `info` said
  `unknown format`, and `convert --to bif` failed with `input_unsupported`.
  At those sizes, rounding up drifts the levels' proportions apart, and
  wsireader's generic-TIFF detector no longer sees one pyramid
  (wsireader#227). Crops and reductions now stop at the first level
  that fits in one tile, as a new pyramid already did. Over 1500 × 1200
  crops of 16 slides at factors 1, 2, 4 and 8, 60 of 128 TIFF and BIF
  outputs failed before, from MRXS, NDPI, Philips, OME-TIFF, DICOM, IFE,
  generic TIFF and BIF sources. None fail now.
- A reversible JPEG XL round trip of a DICOM series gives back the
  pre-archive series, not only its frames (wsitools#260). Before:
  - the archive replaced the Derivation Description it inherited
    (`depyramidize`'s or `sparsify`'s record) with its own;
  - the restore wrote none, so `pyramidize` refused a restored level 0
    ("no depyramidize record");
  - the reduced levels lost RESAMPLED, and the associated images were
    renumbered.

  Now the archive joins its record after the inherited one. Each instance
  keeps its pre-archive SOP Instance, Series and Pyramid UIDs, Instance
  Number, Image Type, Content Date and Time, Derivation Description and
  Contributing Equipment in its Original Attributes Sequence (0400,0561).
  The restore writes them back. `sparsify`, `depyramidize`, archive,
  restore, `pyramidize` now works on Leica-4, and the restored series
  matches the pre-archive one instance for instance. Any DICOM→DICOM copy
  of frames as stored also keeps each level's Image Type (RESAMPLED
  stays), and keeps the Derivation Description it inherits.
- `downsample --factor`, `convert --factor` and `crop --factor` are no
  longer softer than the same reduction by `region`, and no longer drift
  up to a pixel across the slide (wsitools#265). The output size is
  rounded down, so the source they read was a shade more than the factor
  (34281 / 8570 = 4.0001). The reader reduced by the factor while decoding
  the JPEG, then box-resampled the rest, a scale of about 1.0001, which
  blended neighboring pixels. They now read exactly factor × output
  pixels, leaving out the partial block past the last output pixel, which
  the rounding already dropped. Against `region`'s reduction of the same
  dense tissue:
  - a Leica GT450 slide went from 38.8 to 48.1 dB at `--factor 4`, 46.5
    to 51.0 dB at 2 and 42.4 to 47.1 dB at 8;
  - a 108071 × 84441 GT450 slide went from 28.8 to 37.2 dB at 4, its
    sharpness from 9.5 to 14.7 (the scanner's own 4x level: 15.3), and
    lost its 1 px shift.
- `region --resample` is honored at 2×, 4× and 8× (wsitools#265). There
  the JPEG or JPEG 2000 decoder reduced the tiles itself, so `area`,
  `lanczos`, `bilinear` and `nearest` gave byte-identical images. Given,
  `--resample` now turns that off and its filter runs. Without it, those
  scales still use the decoder's reduction, which is faster.
- A DICOM→DICOM write keeps the source's patient, study, specimen and
  scanner (wsitools#261), so an archived or processed copy matches back to
  its study in a PACS or VNA. Every write, even a plain `convert`, used to
  put the slide in a new study, with new Study and Specimen UIDs, the
  time of writing as its study and acquisition dates, `WSITOOLS` as the
  patient ID, no patient name or birth date, and `wsitools` as the scanner
  serial number and software version. Now `convert`, `downsample`, `crop`,
  `sparsify`, `depyramidize`, `pyramidize` and `label|overview replace`
  copy from the source as they are:
  - the Patient module;
  - the study (UID, date and time, ID, accession, referring physician,
    description);
  - the Series Number and Description;
  - the Specimen module;
  - the scanner's equipment, and Acquisition DateTime.

  Each write is a new series. wsitools is added to the Contributing
  Equipment after the source's. `--container-id` still sets the Container
  Identifier, and `--anonymous` still starts a new study with the
  placeholders. Two Leica GT450 faults are repaired rather than copied: an
  Acquisition DateTime with a broken UTC offset (`+429496728900`) loses
  the offset, and the specimen item gets its missing Type 2 Specimen
  Preparation Sequence. A non-DICOM source is unchanged.
- `sparsify --min-object` is worked out at a DICOM slide's own resolution
  (wsitools#262). wsireader reports no resolution for a DICOM level, so
  `sparsify` used its 0.5 µm/px fallback on every DICOM slide:
  `min_object_px` was always 160.
  - On a 40x GT450 scan at 0.263 µm/px, it should be 578, the value the
    same scan's SVS gets. So specks a quarter the intended size kept
    their tiles.
  - On Leica-4 at 1.05 µm/px, it should be 36. So real objects could be
    dropped.

  Level 0's resolution now falls back to the slide's before the constant.
  The report's new `mpp_source` says which was used (`level`, `slide` or
  `fallback`), and the text output notes the fallback.
- A DICOM→DICOM write keeps the source's slide coordinates (wsitools#270).
  Every write placed the image at origin 0,0 with orientation
  `0\1\0\1\0\0`, under a new Frame of Reference. After a rewrite of a Leica
  GT450 slide (source origin 23.206, 48.338 mm, orientation
  `0\-1\0\-1\0\0`), the pyramid and the overview both claimed 0,0, so the
  scan area's box on the overview was misplaced. Slide-space annotations no
  longer lined up either. Now `convert`, `downsample`, `crop`, `sparsify`,
  `depyramidize` and `pyramidize` keep the source's Frame of Reference UID.
  Their origins and orientations are set this way:
  - a level on a source level's pixel grid keeps its origin, orientation
    and Pixel Spacing;
  - any other level takes level 0's origin;
  - a crop's levels take it moved to the crop's corner;
  - the label and overview keep theirs.

  A sparse level's frame positions follow. `label|overview replace` puts
  the new image where the old one was, spaced to the same width.
  `--anonymous` writes a new Frame of Reference, still with the
  coordinates. A non-DICOM source is unchanged.
- A sparse DICOM level's Dimension Index Values run 1, 2, ... over the
  tile columns and rows that hold frames (wsitools#269). They were each
  frame's tile column and row, so they skipped a whole column or row that
  `sparsify` left out, and didn't start at 1 when it was the first. PS3.3
  C.7.6.17.1 makes them ordinals starting from 1 and increasing by 1. A
  level with every tile present is unchanged.
- `pyramidize` no longer fails on a sparse DICOM level 0 ("sparse tile (no
  compressed bytes at this position)", wsitools#252): its missing frames
  stay missing, and a sparse IFE level 0's missing tiles stay out too.

- The JPEG quality estimate is exact for libjpeg-family tables, and no
  longer reads low (wsitools#253). It compared a tile's quantization table,
  which a JPEG stores in zigzag order, with the standard table in row
  order, which biased the average low: a Leica GT450 slide at Q=91 read as
  Q≈90, so `depyramidize` recorded q90 and `pyramidize` rebuilt its levels
  at q90. Now a table that libjpeg's scaling produces at some quality
  returns that quality exactly, at every quality from 1 to 100: Aperio's
  CMU-1 reads Q≈30, as its ImageDescription says, not Q≈26. Other tables
  get the average, with the two tables in the same order, and the
  "custom quantization table" note, which the mismatch put on nearly every
  JPEG level, now marks only them (3DHISTECH's, among the fixtures). The
  estimate feeds `info`, the quality `depyramidize` records, the quality
  `pyramidize` builds levels at without a record, and the floor that keeps
  a re-encode (`convert`, `crop`, `downsample`) from going below the
  source's quality.

## [0.52.0] - 2026-12-31

### Added

- `--icc embed|apply|ignore` on `convert`, `crop`, `downsample` and
  `region` (wsitools#134), as ImageScope's Extract Region offers. `embed`,
  the default, keeps the pixels and writes the source's ICC profile, as
  before. `ignore` keeps the pixels and writes no profile. `apply` converts
  the pyramid's pixels from the profile to sRGB, re-encoding them (a copy
  becomes a re-encode in the source's codec), and writes no profile. It
  also converts an associated image built from the pyramid, such as an
  Aperio thumbnail; labels and overviews are copied as they are. DICOM
  always writes a profile for color, sRGB's under `apply` and `ignore`.
  `apply` is refused with `--lossless`, `--reversible` and a copy into BIF,
  and in a build without lcms2. On a source with no profile it keeps the
  pixels, with a note. `capabilities --json` reports `icc_apply`, and the
  dry run reports `icc`. `transcode` takes `--icc` as `convert` does.
  `pyramidize` and `sparsify` take `embed` and `ignore`, and refuse
  `apply`, since they copy level 0's tiles as stored.
- `region` writes the slide's ICC profile in the PNG (an `iCCP` chunk),
  under the default `--icc embed`. It wrote none before.
- `region` writes JPEG (`.jpg`, with `--quality`, 4:4:4) and TIFF
  (`.tif`, Deflate, BigTIFF when large) as well as PNG, by the output's
  extension, and takes `--scale S` or `--size W[,H]` to write a level-0
  rectangle at any size, never larger than the region (wsitools#137).
  `--resample area|lanczos|bilinear|nearest` chooses the filter for
  `--scale`, `--size` and `--max-size`; `area`, the default, is an exact
  area average. An output that wouldn't fit in the memory limit is refused
  before anything is read, with its size.

### Changed

- wsireader v0.101.0. `validate` warns (`nonstandard-compression`) on each
  level of an SVS or OME-TIFF stored as WebP, JPEG XL, AVIF or HTJ2K, which
  neither format defines and OpenSlide and Bio-Formats can't read: the files
  `--allow-nonconformant` writes. Since 0.51.0 these reported plain `valid`.
  The file stays valid (exit 0).
- `validate`'s `reversible-jpegxl` note is information for every format. It
  was a warning for SVS and OME-TIFF; wsireader's `nonstandard-compression`
  warning now covers why. For those formats it still says how to restore
  the archive.
- wsireader v0.102.0, with github.com/WSILabs/dicom v1.1.0-wsilabs.5:
  - `validate` warns (`photometric-mismatch`) when a DICOM JPEG XL
    instance's Photometric Interpretation contradicts how its frames are
    coded (wsitools#230). wsitools' own JPEG XL output passes.
  - DICOM series with an Extended Offset Table in Explicit VR now open;
    before, they failed or ran out of memory.
  - A crafted DICOM header can no longer make reading it allocate
    gigabytes, in wsireader or in the `label`/`macro`/`thumbnail`/
    `overview` edits of a DICOM series. Those edits now also read files
    with an undefined-length UN element, and refuse a truncated file
    instead of reading part of it.
- wsireader v0.103.0:
  - Scaled reads are registered with the slide (wsireader#211). Each
    strip of a scaled read used to be resampled on its own, which
    stretched the output by about a source pixel, varied with the strip
    height, and kept a 2× area average from being exact. Every output
    scaled through it changes slightly: DZI and SZI, `convert` and
    `downsample` levels made by scaling, regenerated thumbnails, and
    `region --max-size`, `--scale` and `--size`. Copies at scale 1 don't
    change.
  - `region --resample area` is an exact area average at every ratio
    (wsireader#200). At 2×, 4× and 8× it is byte for byte what it was.
- wsireader v0.104.0. Lanczos kept its full width when a read enlarges an
  axis (wsireader#212). wsitools never enlarges on purpose, but a DZI or
  SZI level or a thumbnail can enlarge one axis by a hair when its size is
  rounded; a few such pixels change, by at most 2 levels.

## [0.51.0] - 2026-12-29

### Added

- A dry run for any convert into SVS, TIFF, OME-TIFF, COG-WSI or DICOM, and
  for `downsample` (wsitools#133): `convert --dry-run --json` without
  `--rect`, and `downsample --dry-run --json`. They run the real checks and
  print the output pyramid level by level: size, tile size, and whether its
  tiles are copied or re-encoded. They also print an estimated size, with
  copied levels counted from the source's tile tables and re-encoded ones
  sampled. Each document has `kind` `"convert"` or `"downsample"`. Nothing
  is written.
- `pyramidize` writes IFE (wsitools#225). Level 0 is kept as stored and the
  layers are rebuilt 2x apart down to one tile, as IFE lays them out: from
  depyramidize's record, or `--level-ratio 2`. The layers use level 0's
  codec, at level 1's quality and, for JPEG, its tables.
  `--level-factors` is refused for IFE. The record goes in the IFE
  attribute `wsitools-pyramidize`, replacing `wsitools-depyramidize`. An
  IFE depyramidized and then pyramidized gets its layers back at the same
  sizes and estimated quality.

### Fixed

- A lossless JPEG 2000 slide stays lossless when `crop`, `downsample`,
  `convert --factor` (without `--codec`) or `pyramidize` re-encodes it
  (wsitools#218). They keep the source's codec, but re-encoded lossless JPEG
  2000 as lossy JPEG 2000 without saying so. The source's level-0 tile is
  inspected, and a lossless one is re-encoded reversibly: JPEG 2000
  Lossless (`.90`) in DICOM, lossless JPEG 2000 in the TIFF family. A
  lossless HTJ2K slide is refused, since wsitools' HTJ2K encoder is lossy
  only, with a hint to use `convert --codec jpeg2000 --quality
  reversible=true`. DICOM's `--quality` now takes `reversible=true` with
  `--codec jpeg2000`.
- A cancel (`--cancel-on-stdin`, Ctrl-C, SIGTERM) that landed while the retile
  engine was finishing the last tiles, after the source was read, was lost
  (wsitools#222). The encoders stopped and dropped the queued tiles, and the
  command finished, exit 0, with tiles missing. A plain `crop` hit it every
  time on a small region. The engine now reports the cancel, so the command
  exits 130 and leaves no output.

### Changed

- wsireader v0.100.0. Its SVS and OME-TIFF readers decode JPEG XL, WebP,
  AVIF and HTJ2K tiles (TIFF compression 50002, 50001, 60001 and 60003), so
  `region`, `hash --mode pixel`, `convert` and the rest read the
  `--allow-nonconformant` SVS and OME-TIFF files wsitools writes, reversible
  JPEG XL archives included. SVS also gains Deflate. A JPEG XL stream with
  splines, oversized frames or an oversized ICC profile is refused as over
  the decode budget.
- `sparsify --rect` streams its rebuilt levels (wsitools#212), as `crop
  --lossless` has since 0.49.0. The retile engine reads the window from
  the source, computing level 0 only to feed the smaller levels, and spools
  their tiles to a temporary directory. Before, it decoded the whole window
  into memory and was refused when that wouldn't fit; a whole-slide
  `--rect` now works at any size. Odd level sizes now round up, as
  `crop --lossless`'s do: a 625-pixel level halves to 313, not 312, in the
  rebuilt levels and in the dry run's report.

## [0.50.0] - 2026-12-28

### Added

- `convert --to dicom --quality xyb=true` (wsitools#230): lossy JPEG XL
  coded in XYB, labeled `.112` / `XYB`, about 30% smaller than RGB. It's
  opt-in, with a warning, because the Whole Slide Microscopy image lists no
  XYB until DICOM CP 2693 is final. `validate` reports such files as
  `provisional-value`. With a copy, it labels XYB-coded JPEG XL tiles `XYB`.
  DICOM's `--quality` takes the knobs `q` and `xyb`.

### Changed

- A copy of JPEG XL tiles into DICOM is labeled by each stream's coded color
  (wsitools#230), read from its headers (wsireader v0.99.0). Before, any
  3-channel stream was labeled `RGB`. RGB streams are still `.112` / `RGB`.
  XYB streams, such as wsitools' own lossy JPEG XL TIFFs, are refused with
  a hint to add `--quality xyb=true` or `--codec jpegxl`. YCbCr streams
  without JPEG reconstruction data, and streams whose coding the headers
  don't show, are refused: `.112` has no label for them.
- wsireader v0.99.0. GT450 scans report maker `Leica Biosystems` and model
  `GT450 DX`, which changes their DICOM Manufacturer and the `(from ...)`
  banner of conversions. An SVS `Time Zone` now gives the acquisition time
  its UTC offset.

### Fixed

- DICOM output keeps the source's lossy history (wsitools#227). A lossless
  re-encode of a lossy slide was labeled Lossy Image Compression `00`; PS3.3
  C.7.6.1.1.5 says `01` is never reset. Method and Ratio now list every
  lossy step, earliest first: a DICOM source's recorded steps as they are,
  or a non-DICOM source's tile coding at its stored ratio, then the
  output's own step when re-encoded. A copied DICOM slide keeps its recorded
  ratios, where they were computed anew before. WebP and AVIF steps, which
  DICOM has no term for, are written as `WEBP` and `AVIF` (an extension of
  the Defined Terms, PS3.5 6.3). Applies to `convert --to dicom` (copy,
  `--codec`, `--factor`, `--reversible`), `downsample`, `crop`, `sparsify`
  and `pyramidize` into DICOM.
- A `×` in `docs/commands.md`'s JPEG XL note was written in the Windows code
  page, not UTF-8.

- Lossy `convert --to dicom --codec jpegxl` (and `--quality xyb=false` for any
  target) codes its frames in libjxl's modular mode. In v0.49.0 they were
  VarDCT coded in RGB, which libjxl 0.13 handles badly at effort 7 and more:
  red came back up to about 100 levels off in dark nuclei, and a lower
  distance made it worse. Modular keeps every channel close (red within 17
  at the default distance on the JPEG XL DICOM samples) and is smaller than
  VarDCT in RGB was. The JPEG XL DICOM sample recipe's `jxl-wsitools/` is
  coded the same way.

## [0.49.0] - 2026-12-28

### Added

- `--reversible` archives DICOM slides (wsitools#214): `convert --to dicom
  --codec jpegxl --reversible` (or `transcode`) recompresses each JPEG frame
  as JPEG XL JPEG Recompression (`.111`), labeled as the JPEG (its
  Photometric Interpretation, `YBR_FULL_422` for any YCbCr; lossy
  `ISO_10918_1`), and `--codec jpeg --reversible` restores the frames byte
  for byte as JPEG Baseline. `info` and `validate` mark a DICOM archive as
  they do the others, and the dry run covers it. Leica-4's frames shrink
  from 50.4 MB to 41.1 MB. A DICOM archive copies only into DICOM, and a
  copy keeps `.111`.
- `convert --to dicom --codec jpegxl` (wsitools#214) writes JPEG XL frames:
  lossy as JPEG XL (`1.2.840.10008.1.2.4.112`), coded in RGB rather than
  libjxl's XYB and labeled RGB, since the Whole Slide Microscopy image
  lists no XYB Photometric Interpretation; `--quality 100` as JPEG XL
  Lossless (`.110`), RGB. `capabilities` lists jpegxl as conformant for
  DICOM. The JPEG XL encoder's `--quality xyb=false` codes a lossy stream
  without XYB for any target.
- `convert --rect --dry-run --json` (wsitools#133) prints crop's plan, which
  `convert --rect` is, and a crop's dry run now estimates the output's
  size: `estimated_bytes` (a lossless level 0's stored bytes, and each
  re-encoded level from up to 64 sampled tiles encoded at the output's
  codec and quality; within 4% on CMU-1) and `uncompressed_bytes`. Each
  dry-run document carries a `kind` (`"crop"`, `"reversible"`,
  `"pyramidize"`) so a front end can branch on it (wsitools#215). A
  convert without `--rect` or `--reversible` has no dry run yet.
- `pyramidize` (wsitools#213) rebuilds a slide's reduced levels from level
  0, keeping level 0 and the associated images as stored: the reverse of
  `depyramidize`, in the input's format (SVS, TIFF, OME-TIFF, COG-WSI,
  DICOM), streaming. A depyramidized slide's levels come back as they were,
  from its record: at their recorded sizes (even a scanner's rounded-down
  ones), tile sizes and codec, and for JPEG with their own quantization
  tables and colorspace (CMU-1's RGB levels at Q≈59 and Q≈79, tables byte
  for byte). Otherwise `--level-ratio` or `--level-factors` (powers of 2,
  uneven ones too) names the levels, encoded as level 0. `--quality`,
  `--dry-run` and `--json` (`"kind": "pyramidize"`); a warning when the
  smallest level is still large. `info` shows `Pyramidized`. IFE isn't
  written yet.
- `depyramidize` also records each dropped JPEG level's quantization tables
  and colorspace (100 to 200 bytes a level), so `pyramidize` can encode it
  the same way. A DICOM record that would exceed Derivation Description's
  1024 characters keeps none.
- The JPEG encoder can store RGB as is, with or without an Adobe marker,
  and encode with given quantization tables (knobs `colorspace`, `adobe`,
  `dqt`, `tq`).
- `--reversible` on `convert` and `transcode` (wsitools#176): with `--codec
  jpegxl`, an SVS, TIFF, OME-TIFF or COG-WSI slide's JPEG tiles are
  recompressed as JPEG XL that rebuilds each JPEG byte for byte (libjxl's
  JPEG reconstruction data, LF smoothing off, a digest in every tile, and
  every tile checked on write). Each level keeps its JPEGTables, tile prefix
  and Photometric in private tags 65088–65090. The output is the same
  format as the source (a Philips TIFF becomes a generic TIFF); SVS and
  OME-TIFF archives need `--allow-nonconformant`. `--quality effort=N` sets
  libjxl's effort (default 7). A tile libjxl can't recompress reversibly
  refuses the slide. CMU-1.svs's archive is 38% smaller.
  `--codec jpeg --reversible` restores an archive: each level JPEG again,
  with the source's JPEGTables, Photometric and stored tiles byte for byte
  (each tile checked against its digest). CMU-1.svs restores in 9 s.
  An archive says what it is: `info` shows its levels as `jpegxl
  (reversible)`, with the quality of the JPEGs they rebuild (`"reversible":
  true` in `--json`), and its provenance (`metadata.reversible_archive`);
  `validate` rebuilds every archived tile against its digest, reporting a
  `reversible-jpegxl` finding (a warning for SVS and OME-TIFF, whose viewers
  have no JPEG XL) or `irreversible-tile` errors.
  `--dry-run` reads every tile's JPEG header for what libjxl can't
  recompress (arithmetic coding, 12-bit, CMYK, ...), recompresses 24 tiles
  per level to estimate the archive's size (CMU-1.svs: 2.6% high), and writes
  nothing; `--json` prints the report. `capabilities --json` reports
  `reversible` per target. A refusal now names its reason and is an
  `unsupported_operation` error; a refused flag combination is a usage
  error. See docs/commands.md, "Reversible JPEG XL archives".
  A copy of an archive into its own format (`convert`, `--keep-levels`,
  `depyramidize`, associated-image edits) keeps each level's restore tags
  and the provenance, so it still restores; `sparsify`, a lossless crop and
  a copy into another format or DICOM refuse an archive (wsitools#216).

### Changed

- wsireader v0.97.0. An SVS's scanner is read from the oldest banner in its
  description chain, and a conversion's from its "(from X)": a wsitools
  crop of an Aperio scan reports Aperio as the scanner and wsitools as the
  writer, with `aperio.*` properties. Properties of SVS files that wsitools
  converted before are keyed after their scanner too (`aperio.*`, not
  `wsitools/0.26.10.*`). A wsitools crop's or downsample's thumbnail keeps
  the slide's color profile (`WSILabs/wsireader#177`).

### Fixed

- The JPEG XL DICOM sample recipe (`scripts/fixtures/jxl-dicom`, for
  wsireader) codes `jxl-wsitools/`'s lossy `.112` frames in RGB, not XYB, so
  their `RGB` label is true; it was XYB. dcmjs can only code lossy JPEG XL
  in XYB and labels it RGB anyway, so its set is now `jxl-dcmjs-xyb/`, kept
  as a mislabeled sample. `make.sh` checks both with `jxlinfo`.
- An SVS crop or downsample, and an SVS thumbnail given `--description`,
  start their ImageDescription `Aperio Image, wsitools/<version>`. They started
  `Aperio Image Library v<wsitools version>`, which readers took for Aperio's
  library: wsireader reported that as the writer and Aperio as the scanner's
  maker. Conversions to SVS already wrote the new form. A downsample kept the
  source's first line ("Aperio Image Library v10.0.51") although it
  re-encoded every tile; like a crop, it now chains the source's description
  after its own geometry (`<W>x<H> [0,0 <W>x<H>] (<tile>) -> <outW>x<outH>
  ...`, ImageScope's form for a reduced level), with MPP and AppMag scaled.
- `--description` refuses text outside ASCII into SVS, TIFF and COG-WSI,
  which keep it in a TIFF ASCII field: Aperio ImageScope reads those bytes in
  the Windows code page, so UTF-8 showed garbled (`café` as `cafÃ©`).
  OME-TIFF and DICOM take any text.
- A lossless crop (`crop --lossless`, `convert --rect --lossless`) builds
  its smaller levels by streaming the region through the retile engine, as
  `convert --to ife --lossless` does, instead of from the whole region held
  in memory (wsitools#212): a whole CMU-1 now crops losslessly in 9 s under
  `--max-memory 2GB`, where it needed about 6 GB. Odd-sized levels round up
  (as the engine and wsitools' other levels do), where they rounded down. A
  lossless crop into DICOM rebuilds its smaller levels in level 0's codec,
  so a JPEG 2000 or HTJ2K level 0 is no longer refused. `sparsify --rect`
  still holds its window in memory, and is refused, dry run included,
  naming the size, when it won't fit the run's memory (`--max-memory`, else
  physical RAM).
- `--codec jpegxl` on a JPEG slide without `--reversible` notes that it
  re-encodes from pixels and that `--reversible` keeps the JPEGs exactly.
  `--reversible` in a build without JPEG XL (`-tags nojxl`) is refused up
  front instead of at the first tile (wsitools#215).

- `crop`, `downsample`, a lossless crop, `sparsify --rect` and `convert
  --factor` keep a lossless SVS lossless (wsitools#218). An LZW or
  uncompressed source into SVS was re-encoded as JPEG without notice; it is
  now LZW, SVS's lossless codec, named `LZW` in the geometry line as
  ImageScope writes it. A lossless source into DICOM, which has no lossless
  codec wsitools writes, is refused rather than made JPEG; pass `--codec`
  to `convert` to re-encode it.

## [0.48.0] - 2026-12-27

### Added

- `--description TEXT` on `convert`, `crop`, `downsample`, `sparsify` and
  `depyramidize` (wsitools#135) writes a description of the image where each
  target keeps one: in an SVS, a `;` segment after the geometry in level 0's
  and the thumbnail's ImageDescription, where Aperio ImageScope's Extract
  Image Region puts it; `description="..."` in a TIFF or COG-WSI's
  provenance; the OME-XML `<Description>`; DICOM Image Comments. Refused for
  DZI, SZI, IFE and BIF, with `--anonymous`, and for text with `|` or
  control characters. `capabilities --json` reports it per target as
  `description`.

### Changed

- The release binaries build libjxl 0.13.0 (was 0.11.2), as macOS CI and
  msys2 already do. JPEG XL tiles are encoded with 0.13, and JPEG XL files
  that libjxl 0.13 made from JPEGs decode and rebuild as 0.13 does: 0.11
  rebuilds some of them to a different JPEG with no error
  (WSILabs/wsireader#166). The other libraries keep their versions (vcpkg
  overrides).

### Fixed

- A slide whose X and Y pixel sizes differ slightly kept no MPP when
  converted into SVS, and none into OME-TIFF either (wsitools#203). Every
  real NDPI, MIRAX, Philips and 3DHISTECH slide in our fixtures differs, by
  up to 0.3%. Now every place that needs one pixel size uses one rule: equal
  axes give that value; axes within 1% give their mean; if only one is
  known, it's used. SVS, BIF and IFE outputs get that value; crops into
  them, which wrote X, now write the mean too. OME-TIFF and TIFF keep both
  axes. A slide more than 1% apart has non-square pixels, and converting it
  into SVS, BIF or IFE is refused.
- The first line of an Aperio ImageDescription that wsitools writes (a crop,
  a conversion from another format, a thumbnail's description) ends with a
  space, as ImageScope 12.4.7's does. ImageScope's Image Information shows
  the description without its line break, so the version ran into the
  slide size (`v0.47.149152x40960`).

## [0.47.1] - 2026-12-26

### Changed

- An SVS always carries a thumbnail (wsitools#197), since SVS readers take
  the image after level 0 as one: without it, a reader can take the label
  or a reduced level for the thumbnail. (ImageScope, told to leave the
  thumbnail out, writes no reduced levels at all.)
  - `thumbnail remove` on an SVS is refused; use `thumbnail replace`.
  - `--no-associated` and `--drop-associated thumbnail` into SVS write a
    thumbnail rendered from the pyramid instead of none.
    `--drop-associated thumbnail` into SVS is no longer refused, and
    `capabilities --json` lists `thumbnail` in SVS's `drop_associated`.
  - `convert --factor` and `downsample` into SVS render one for a source
    without a thumbnail.
- wsireader v0.96.1 (WSILabs/wsireader#164): its SVS reader frames JPEG
  tiles tagged Photometric YCbCr without the Adobe marker that makes them
  decode as RGB. A tile copy of a YCbCr source into SVS (a Philips TIFF, a
  re-encoded TIFF) now stores the tiles abbreviated, as the source stores
  them, with its JPEGTables, tagged YCbCr, instead of standalone: a plain
  `convert --to svs` of Philips-4 (291.0 MB) was 299.3 MB and is now
  290.8 MB. libtiff decodes it to the source's pixels.

## [0.47.0] - 2026-12-26

### Added

- `info` shows each level's stored bytes and tiles, read from the tile
  table without decoding; `info --json` adds `tiles`, `stored_tiles`,
  `stored_bytes` and `empty_tiles` per level. A tile several cells share
  counts once. First step of `depyramidize` (wsitools#176): it shows what
  the reduced levels cost, for example about 12% of CMU-1.svs's level 0.
- `convert --keep-levels 0,2` copies only the named pyramid levels (the
  indices `info` prints), tiles as stored, shared and missing tiles too,
  renumbered from 0 (wsitools#176). For svs, tiff, ome-tiff, cog-wsi,
  dicom, and ife with level 0 only. A tile copy only: it can't be combined
  with `--codec`, `--factor`, `--rect`, `--tile-size` or `--lossless`.
- `depyramidize` keeps a slide's level 0, copied as stored, and its
  associated images, and drops the reduced levels, in the input's format:
  SVS, TIFF, OME-TIFF, COG-WSI, DICOM or IFE (wsitools#176). The output
  records the dropped levels' sizes, tile sizes, codec and quality (`info`
  shows it as `Depyramidized`). `--dry-run` and `--json` report each level's
  stored bytes, what is dropped and the output's estimated size; on
  CMU-1.svs, 18.6 MB of 169.3 MB. The report notes that viewers are slow
  zoomed out on a one-level slide.
- `--drop-associated label` (or `label,overview`, or repeated) leaves out
  the named associated images and keeps the rest, in `convert`, `crop`,
  `downsample`, `sparsify` and `depyramidize` (wsitools#132). For example,
  drop the label, which may carry patient identifiers, but keep the
  overview and thumbnail. Kinds are named as `info` lists them; one the
  slide lacks is noted, not refused. Into SVS, the thumbnail can't be
  dropped alone (SVS readers take the image after level 0 as the
  thumbnail): use `--no-associated`. `capabilities --json` lists each
  target's `drop_associated` kinds.

### Changed

- Pyramid levels built by the retile engine (re-encoding `convert`,
  `--tile-size`, DZI/SZI, IFE, stitched sources, the DICOM engine,
  `downsample`'s engine) now round each 2×2 average half up instead of
  truncating it (wsitools#183). Truncating made each level about 0.375
  code values darker on average, adding up down the pyramid. Levels built
  through wsireader's `resample.Box` (such as `crop`'s and
  `sparsify --rect`'s level 1) already rounded, so the two now agree.
  Re-encoded levels' pixels change by at most 1 per halving; tile copies
  don't change.
- wsireader v0.96.0. Its scaled-strip reader no longer panics or races when
  a slide is closed (WSILabs/wsireader#157, WSILabs/wsireader#159), and
  JPEG XL decoding stays within a memory budget (WSILabs/wsireader#158).
  `info` and the other read commands now read DICOM in the JPEG XL transfer
  syntaxes as JPEG XL (WSILabs/wsireader#155), where they used to fail.

### Fixed

- A tile copy into SVS, TIFF, OME-TIFF or COG-WSI (`convert` with no
  `--codec`, `--keep-levels`, `sparsify`) stores JPEG tiles abbreviated, as
  the source stores them, with the source's JPEGTables tag (wsitools#192).
  It stored every tile with the tables spliced in and no JPEGTables, about
  290 bytes more per tile: a plain `convert --to svs` of CMU-1.svs was
  156.5 MB at level 0, the source 149.8 MB. An SVS copied into SVS now
  keeps the source's tile bytes; into TIFF, OME-TIFF or COG-WSI each tile
  keeps the Adobe marker that makes an Aperio tile decode as RGB (16 bytes).
  This also makes COG-WSI tile copies follow the COG-WSI spec, which says
  tiles stay abbreviated. A YCbCr source into SVS still stores standalone
  tiles, since SVS readers decode tiles that use the JPEGTables as RGB.
  Sparsify's blank tile is framed like the tiles beside it.
- A copy of a Philips TIFF stores the background tiles the file leaves out
  once per level, instead of one white tile per left-out slot: as one
  shared tile in SVS, TIFF and OME-TIFF, empty in COG-WSI, and left out of
  DICOM (`TILED_SPARSE`). A plain `convert` of Philips-4 (291.0 MB) was
  369.1 MB into TIFF and is now 290.8 MB; into SVS, 299.3 MB.
- `convert --to bif --no-associated` (and a crop or reduce into BIF) put
  the source's overview and label into the BIF's overview anyway. The
  overview is now built from the pyramid, with a blank label band.

## [0.46.0] - 2026-12-25

### Added

- `sparsify --to cog-wsi` (refused in v0.45.0): background tiles are stored
  empty (offset and byte count 0, as GDAL's `SPARSE_OK`), which keeps a
  COG's ascending tile order. The file carries `GDAL_NODATA` 255 so GDAL
  shows them white, as wsireader does; GDAL then also treats pure-white
  pixels as no data. A COG-WSI input sparsifies to COG-WSI again by default.
- COG-WSI spec 0.3 allows empty tiles; wsitools writes `COG_WSI_VERSION=0.3`.
- `scripts/fixtures/jxl-dicom`: makes small JPEG XL DICOM samples (`.111`,
  `.110`, `.112`, from dcmjs-commands and wsitools) and JPEG tile cases for
  wsireader's JPEG XL work (wsitools#185), and checks every recompressed
  frame against its JPEG.

### Fixed

- `convert --to cog-wsi` of a sparse slide (a sparsified SVS or TIFF, or a
  DICOM or IFE with missing tiles) wrote one shared blank tile that many
  slots pointed at, which breaks the ascending tile order a COG requires:
  `validate` warned `block-order-mismatch` (wsitools#178). A DICOM or IFE
  slide's missing tiles are now stored empty, with `GDAL_NODATA` 255, and a
  shared blank tile is copied into each slot, as v0.44.0 wrote a sparsified
  slide's (making it empty would change its color to white).

## [0.45.0] - 2026-12-25

### Added

- **`sparsify`** (wsitools#144): shrink a slide by keeping only the tiles
  that hold tissue. Tissue tiles are copied as stored, byte for byte. Each
  level's background tiles point at one shared blank tile of the
  background color. The output is SVS, generic TIFF or OME-TIFF, or DICOM
  or IFE, which leave background tiles out (DICOM `TILED_SPARSE`). COG-WSI
  is refused as the output: a shared tile breaks the ascending tile order a
  COG requires.
  - A tissue detector picks the tiles to keep from a thumbnail. Every other
    level-0 tile is then checked at full resolution (`--check all`) and kept
    if it holds a stained object of at least `--min-object` µm² (default 40)
    or is more than 1% stained.
  - In the tuning runs over 19 full-size fixture slides, its plans dropped
    2.5 of 15.0 GB of tiles (16.6%), from under 1% to 77% per slide
    (`scripts/qa/sparsify-plan`).
  - The output records how it was made, and `info` shows it as
    `Sparsified` (`metadata.sparsified` in JSON).
  - `--dry-run` reports what would be dropped. `--json` prints the report
    for a dry run or a real one (docs/machine-interface.md).
  - `--rect X,Y,W,H` crops and sparsifies in one pass, cutting the same
    crop as `crop --lossless`: snapped outward to level 0's tile grid, level
    0 copied as stored, the smaller levels rebuilt from it.
  - `--mask FILE` gives the tiles to keep instead of the detector: GeoJSON
    polygons in level-0 pixels, merged, holes honored; `--mask-class`
    picks one class. It links the wsiannotations library, which the C++
    compiler builds from its Go module (`-tags nowsiannotations` leaves it
    out).
  - Multi-region, Z-stack and fluorescence slides are refused.
- The DICOM writer can record how an image was derived (Derivation
  Description and a Contributing Equipment item), and the IFE writer can
  skip a tile without holding back the tiles after it.

### Changed

- wsireader v0.95.0 (wsireader#145 and wsireader#152): a Leica SCN of several
  regions is now stitched, each region at its own offset at every level, so
  `convert` output from one places them correctly.
  - `info` lists a slide's scanned regions (`Regions: N` in the Pyramids
    section; `pyramids[].regions` in JSON, one covering level 0 for an
    ordinary slide).
  - `convert --to dicom` takes stitched sources (Ventana BIF, and a Leica
    SCN of several regions), compositing and re-encoding them as
    `--factor` does. `convert --to bif` still refuses them.
  - `sparsify` names how many regions it refuses ("holds 3 scanned
    regions"), for a multi-region SCN or a BIF of several scanned areas.

- Windows CI now builds with the release's toolchain, winlibs GCC 15.3 and
  vcpkg's `x64-mingw-static` codec libraries, in place of MSYS2's mingw64
  packages. MSYS2 stopped publishing libavif for mingw64 on 2026-12-23,
  which broke the job. Windows CI now covers HTJ2K too. docs/INSTALL.md's
  Windows steps changed to match.
- `sparsify` makes blank tiles for JPEG 2000, HTJ2K, WebP, AVIF and JPEG XL
  levels in the TIFF family (wsitools#168), so it no longer refuses those
  slides. Each is encoded to decode like one of the level's own tiles and
  checked by decoding it back. A tile copy of a sparse DICOM or IFE into the
  TIFF family uses the same blank tiles.
- `convert --codec jpeg2000 --quality colorspace=ycbcr` writes YCbCr tiles
  (Aperio's 33003) without subsampling chroma.

### Fixed

- A tile copy (`convert` with no re-encode) keeps a source's shared and
  missing tiles. Copying a sparsified SVS, TIFF or COG-WSI wrote its shared
  blank tile once per slot, growing past the unsparsified original; it is
  now stored once. Copying a sparsified DICOM failed at its first missing
  tile, to every target but IFE; missing tiles now stay missing in DICOM
  (`TILED_SPARSE`) and become one shared white blank tile in the TIFF
  family and COG-WSI.
- `hash --mode pixel` reads a missing tile (a sparse DICOM or IFE) as white,
  as a region decode does, instead of failing.
- `--codec jpegxl --quality 100` (lossless) failed in the encoder: libjxl
  needs the original color profile for a lossless frame.
- `validate` no longer warns `colorspace-mismatch` on every Aperio JPEG 2000
  33003 file: it read the codestream's stored encoding (YCbCr samples with
  no transform, which reads as RGB) instead of what it decodes to.
- `validate` no longer reports a sparse slide as undecodable when its first
  level-0 tile is empty: it decodes the first tile that holds data.

## [0.44.0] - 2026-12-21

### Added

- **Z-stacks of unknown spacing** (wsireader v0.94.0, wsireader#125). An
  OME-TIFF Z-stack without `PhysicalSizeZ`, as Bio-Formats writes one
  from DICOM, now opens with its focal planes in order and their spacing
  marked unknown. `info` says `Focal planes: 5, spacing unknown`
  (`"focal_plane_spacing_unknown": true` in JSON, every `offset_microns`
  0), and `hash --json` marks its planes the same way. `convert --to
  ome-tiff --z all` (and downsample, crop) keeps every plane and leaves
  `PhysicalSizeZ` out again. DICOM output refuses it before writing, since
  a DICOM Z-stack records the spacing; one plane at a time (`--z N`) still
  converts.

### Changed

- **wsireader v0.94.0** (from v0.92.0). v0.93.0 keeps file names read from
  DZI and MRXS slides inside the slide's folder, names each piece of an
  open error once, and fixes what its new fuzz targets found: Philips
  sparse tiles through `TileInto`, a zero-size level opening, and a DICOM
  file making the parser allocate more than it holds.

## [0.43.0] - 2026-12-21

### Changed

- **JPEG re-encodes run on every core** (wsitools#143): about 3.6× faster
  on 16 logical processors (CMU-1.svs to tiff/JPEG 34.8 s → 9.2 s; a 2 GB
  IFE slide to svs 240 s → 67 s; `--to szi` 35 s → 9.5 s). The retile
  engine cut tiles from strips and box-reduced the levels one pixel at a
  time on the single goroutine that feeds the levels, which held a JPEG
  re-encode to about two cores. Tiles are now cut in the encoder workers,
  a row at a time, and the box reduction is split across the cores. The
  output is unchanged.

- **Error messages say each piece once** (wsitools#142). A slide that
  can't be opened reads `error: <path>: <reason>`, without the repeated
  path and the `open source:`, `source:` and `wsireader:` prefixes
  (`broken.svs: unknown format`, `missing.svs: no such file or directory`,
  `x.ome.tiff: ome-tiff is a fluorescence slide with 5 channels; …`). Every
  command and target reports an existing output as `output <path> already
  exists (use --force)`. Under `--error-format json` the message of these
  errors leaves the path out, as `path` gives it. `region` no longer
  prints its usage after a failure.

### Fixed

- **Re-encoding a slide with 240 px tiles lost or shifted rows in its
  lower levels** (wsitools#140). When the source's levels skip an octave
  (4× apart), the engine builds the skipped one with 256-row strips, which
  half-strips of 120 rows don't fill evenly; the rows that overflowed a
  strip were dropped. The levels below came out short and shifted:
  `convert --to cog-wsi --codec …` failed with "level 1 incomplete", and
  svs, tiff and ome-tiff silently wrote empty tiles at the bottom of those
  levels. Leftover rows now start the next strip.

- **`info` gave a DICOM series' size as its directory entry or one
  instance** (wsitools#141). `size_bytes` (and the size on the `File:`
  line) is now the total of the series' files, whether `info` is given the
  series directory or one of its instances; other files in the directory
  aren't counted.

## [0.42.0] - 2026-12-21

### Added

- **OME-TIFF Z-stacks from every write command.** `--z all` and
  `--pyramid all` into OME-TIFF now combine with `--codec`, `--quality`,
  `--tile-size`, `--factor`, `--target-mag` and `--rect`, and `downsample`
  and `crop` write an OME-TIFF Z-stack from one. Each plane is the pixels
  the same command writes for that plane alone. `--level` and a lossless
  crop are still refused, as for DICOM.

## [0.41.0] - 2026-12-21

### Added

- **`convert --to ome-tiff --z all`** writes every focal plane of a
  Z-stack as one OME `<Image>` with `SizeZ` and `PhysicalSizeZ`, each
  plane a top-level IFD from the glass toward the coverslip with its
  levels as SubIFDs, tiles copied verbatim. `--pyramid all` writes each
  pyramid as its own `<Image>` (an extended-depth-of-field image is named
  so, but OME has no flag for it). The DICOM Z-stack crop reads back with
  every plane's pixels; tifffile reads it as the same `ZYXS` series as
  Bio-Formats' conversion of the crop. Re-encoding, `--factor`, `--rect`, `downsample`
  and `crop` into an OME-TIFF Z-stack are refused for now, as is a pyramid
  whose nominal plane isn't the middle one (OME marks none).
- **OME-TIFF brightfield Z-stacks read** (wsireader v0.92.0, #122 there).
  An OME-TIFF with RGB focal planes opens with every focal plane, and
  `convert --to dicom --z all` keeps each plane's pixels. Such a stack
  must state `PhysicalSizeZ`; one without it is refused (wsireader#125).
  Bio-Formats 9.0.0 writes none when it converts a DICOM Z-stack, so its
  output as written is refused; the wsi-fixtures v18 copy of its
  conversion of the DICOM Z-stack crop has `PhysicalSizeZ` added.

### Changed

- **wsireader v0.91.0 → v0.92.0.** OME-TIFF associated images stored in
  tiles now read, and an OME-TIFF level's MPP honors `PhysicalSizeXUnit`
  (Bio-Formats' conversions of DICOM give mm).

### Fixed

- **tifffile didn't read wsitools' OME-TIFF as OME.** Every `<Image>`
  declared three 1-sample `<Channel>`s for pixels stored interleaved, which
  tifffile refuses ("discontiguous storage"), falling back to plain TIFF
  pages. Each Image now has one 3-sample `<Channel>`, as Bio-Formats
  writes RGB. wsireader reads both forms.
- **`convert --to ome-tiff` from an OME-TIFF wrote files no reader
  opened** when the source's OME-XML no longer described the output: a
  source with several focal planes or images (Leica's, with the macro
  first), or any source converted with `--no-associated`. The source's
  OME-XML was copied unchanged and named pages the output didn't have.
  It is now kept only while it describes the output (one single-plane
  image, then the associated images written, in order and at their
  sizes); otherwise a minimal OME-XML is synthesized, as for other
  sources.
- **Tiled associated images were dropped from DICOM and IFE output.** An
  associated image with no single stream to copy (Bio-Formats tiles them
  in OME-TIFF) is now decoded and stored losslessly, as an LZW one already
  was, instead of skipped with a warning.

## [0.40.0] - 2026-12-20

### Added

- **`capabilities` lists the source formats the build reads** (#109 in
  wsireader). A new `formats` array in `capabilities --json` (still schema
  1: fields are only added) gives each format's name as `info` reports it,
  in the order wsireader tries them, with `path_only` for formats opened
  from a path (a DICOM folder, a bare DZI, a MIRAX `.mrxs`) and `fallback`
  for generic TIFF. It comes from wsireader's own registry, the one
  `OpenFile` consults. The text report gains a `Reads:` line.

### Changed

- **wsireader v0.90.1 → v0.91.0.** BIF levels must be numbered 0 to N−1,
  and a BIF's blank tiles are bounded and no longer cached past the slide.
  wsitools' BIF output already numbers its levels so.
- **`input_unsupported` for a file that isn't a slide** now comes from
  `errors.Is(err, wsireader.ErrUnknownFormat)` instead of matching the
  error's message. The code reported is unchanged.

### Fixed

- **docs/formats.md** said DZI and SZI were output-only; they, and MIRAX,
  are readable sources.

## [0.39.1] - 2026-12-20

### Added

- **Akoya QPTIFF sources** (wsireader v0.90.0). A brightfield Vectra scan
  reads with `info`, `region`, `dump-ifds`, `extract`, `hash` and
  `validate`, and converts to every target, copying its tiled levels
  verbatim (SVS, COG-WSI and DICOM output keep the pixel hash). It has no
  writer, so `downsample`, `crop` and the associated-image edits point to
  `convert`, as for NDPI. A multiplex fluorescence scan is refused by the
  writers, like other fluorescence slides.

### Changed

- **wsireader v0.89.0 → v0.90.1.** Reading a damaged or crafted file no
  longer allocates what its sizes claim: strip-stored associated images
  decode only as far as their rows, and tile, strip and tag sizes are
  checked against the file before they are allocated. Output on valid
  files is unchanged.

### Fixed

- **`region --max-size` on a fluorescence slide** crashed (an index out of
  range) reading the gray channel plane as RGBA. It now previews the
  selected channel in gray, as `region --level` does; a 16-bit channel is
  an error.
- **`convert --to ife` on a fluorescence slide** crashed the same way: it
  skipped the brightfield check every other target makes. It now refuses
  the slide with the same error.

## [0.39.0] - 2026-12-19

### Added

- **`--progress json`: progress events for front ends and scripts** (#105).
  A new global `--progress auto|bar|json|none` flag. `json` writes
  newline-delimited JSON events on stderr, whether or not it is a
  terminal: `start` (with a `schema` version), `phase` (a label and a total
  in tiles, or 0 for work of unknown length), `progress` (done/total, at most
  about ten a second), and `done` (the output, its size and the elapsed
  time). Every write path reports through it: `convert` to every target,
  including DICOM's verbatim copy and COG-WSI's tile copy and final
  assembly, which had no progress bar before, as well as `downsample`, `crop`,
  `transcode` and the edits that rewrite a file. Events always have a
  top-level `"event"` key and `--log-format json` records never do. The
  default, `auto`, behaves as before. Documented, with its stability
  policy, in docs/machine-interface.md.
- **`wsitools capabilities [--json]`** (#106) reports what the binary
  can do: its commands, the codecs it can encode and decode (a build
  without a codec library reports it as unavailable), and for each
  `convert --to` target its conformant and non-conformant codecs, its tile
  orders, and which sources a lossless crop into it can copy. The values
  come from the checks `convert` itself runs (`containerCapabilities`, the
  tile-order and lossless-crop checks, the codec registries). Tests run
  `convert` against the document, so the two can't drift apart. The JSON is
  versioned (`schema: 1`); see docs/machine-interface.md.
- **`--error-format json`: failures with stable error codes** (#107). The
  last stderr line becomes one JSON object, `{"error":{"code","message",
  "path"},"exit_code"}`, with codes such as `usage`, `input_not_found`,
  `input_unsupported`, `input_corrupt`, `output_exists`,
  `unsupported_codec`, `unsupported_operation`, `io` and `canceled`. Exit
  codes are unchanged (1, 2 for `validate`, 130 when interrupted), and so is
  the default `error: …` line.
- **`crop --dry-run [--json]`** (#108) reports the rectangle a crop would
  cut (after `--lossless` snaps it to the tile grid), the codec, the tile
  size and the pyramid it would write, and whether it would overwrite the
  output. It writes nothing. It runs the real crop's resolution and checks,
  so its errors are the real run's, and tests compare its levels with real
  crops in every container, lossless and re-encoded.
- **`region --max-size N`: a bounded-size preview of any slide** (#124).
  It writes the whole slide, or a `--rect` given in level-0 coordinates,
  scaled to at most N pixels on its long side, and never upscales. This
  works for slides without an embedded thumbnail and for single-level
  slides. It streams strips from the coarsest level with the detail, so
  memory stays small: a 512-pixel preview of a 51200x38144 NDPI peaks at
  about 5 MB of heap. `--level` is no longer required when `--max-size` is
  given; the two are mutually exclusive.
- **`--cancel-on-stdin`: a way to cancel that works on Windows** (#107).
  wsitools cancels, cleaning up, when its stdin closes or a `cancel` line
  arrives, just as on SIGINT/SIGTERM.

### Fixed

- **A canceled or failed write leaves nothing behind** (#107). Every write
  command now stops within about a tile of a cancel. The verbatim copies
  (SVS/TIFF/OME-TIFF and COG-WSI tile copy, the DICOM copy, BIF, a lossless
  crop) used to run to the end. Every command exits 130, and leaves no
  output and no temporary files. COG-WSI, SZI and Deep Zoom used to write
  straight to the destination, so a canceled `--force` run destroyed the
  existing output. They now build under a temporary name, as the other
  writers do. Temporary files are all named `.wsitools-*`, so after a
  killed process they can be recognized and removed.

- **The Linux release binaries run on older distributions again** (#123).
  v0.38.0's were built on the GitHub runner image, which had moved to
  Ubuntu 26.04, so they needed glibc 2.43 and didn't start on Ubuntu 24.04.
  They are now built in a manylinux_2_28 container and need glibc 2.28 or
  later (Ubuntu 20.04+, Debian 10+, RHEL 8+). Each release checks the glibc
  and libstdc++ versions the binary needs, and runs it on AlmaLinux 8,
  Ubuntu 20.04, Debian 11 and Ubuntu 24.04 before attaching it.

## [0.38.0] - 2026-12-19

### Added

- **`--z all` writes a DICOM Z-stack** (#119, #121). Every focal plane of the chosen
  pyramid goes into one output: each level is one instance holding every
  plane's frames, plane after plane from the glass toward the coverslip
  (TILED_FULL, PS3.3 C.7.6.17.3). It records Total Pixel Matrix Focal
  Planes, Spacing Between Slices and Imaged Volume Depth. It works wherever
  the output is DICOM: `convert --to dicom` copies the frames verbatim (on
  the 3DHISTECH Z-stack, every plane of the output equals the source's) or
  re-encodes them (`--codec`, `--tile-size`); `--factor`, `downsample` and
  a lossy `crop` reduce or crop every plane alike. The planes must be
  evenly spaced; `--lossless` crops, a non-row-major tile order, other
  targets and `region` refuse it.
- **`--pyramid all` writes a whole DICOM Z-stack** (#120, #121): the
  extended-depth-of-field image and the Z-stack together, in one series,
  each pyramid with its own Pyramid UID, every focal plane included, by
  `convert --to dicom` (a copy hashes the same as the source over every
  plane), `downsample` or `crop`, like `--z all`. A slide whose pyramids a
  DICOM series can't hold (more than two, or two that aren't an EDF image
  and a same-size Z-stack) is refused.

### Fixed

- **A write on Windows no longer fails now and then with "Access is
  denied" as it finishes** (#122). Every writer renames its finished output (a
  temp file, or a temp directory of DICOM instances) into place, and on
  Windows a scanner that opens the new files for a moment made that rename
  fail. It is now retried for a few seconds on "Access is denied" and
  sharing violations.

## [0.37.0] - 2026-12-19

### Added

- **`--pyramid` and `--z` on `convert`, `downsample` and `crop`** (#109)
  choose the image they read, numbered as `info` lists them: a focal plane of a DICOM
  Z-stack (pyramid 1 beside the extended-depth-of-field image), or another
  image of a multi-image OME-TIFF. They used to read only pyramid 0 at its
  nominal focal plane. `--z` defaults to the pyramid's nominal plane; an
  out-of-range number fails naming what the slide holds. Every target
  carries the chosen plane: tile-copy outputs hold its tiles verbatim.
- **`hash --mode pixel` covers every plane** (#112). A slide with more than one
  plane (a DICOM Z-stack and its extended-depth-of-field image, a
  multi-image OME-TIFF) hashes as `sha256-pixel-v3:`, the SHA-256 of one
  `p<pyramid> z<focal plane> <v2 hex>` line per plane; `--json` lists each
  plane's digest. `--pyramid` and `--z` hash one plane as
  `sha256-pixel-v2:`. Single-plane slides keep their `sha256-pixel-v2`
  digests.
- **`region --z`** (#111) reads any focal plane of a Z-stack, and `--pyramid`
  names the pyramid to read. `--image`, its old name, still works but is
  deprecated. `region` used to read only each pyramid's nominal focal plane.
- **`validate` decodes every plane** (#113). The decodability probe (the base tile
  of L0) used to cover the default plane only; it now covers every pyramid,
  channel and focal plane, so an unreadable Z plane or second image fails
  validation. A finding names the pyramid and the first failing plane, and
  counts the failing planes. A multi-plane slide's text header counts the
  planes decoded, and `--json` adds `planes`.
- **`info` says how an extended-depth-of-field image was made** (#117), when the
  file records it: "extended depth of field from 5 focal planes 1 µm
  apart" for the 3DHISTECH Z-stack, and `edf_focal_planes` /
  `edf_focal_plane_spacing_microns` in `--json`.

### Fixed

- **DICOM output of an extended-depth-of-field image is labeled as one**
  (#115).
  The writer always wrote `ExtendedDepthOfField NO`, so a `convert`,
  `downsample` or `crop` of a DICOM Z-stack's EDF image (pyramid 0, the
  default) claimed a single focal plane. It now writes `YES` with Number
  of Focal Planes and Distance Between Focal Planes, which PS3.3 C.8.12.4
  requires then (the 3DHISTECH sample: 5 planes 1 µm apart). A source
  that doesn't record those two still gets `NO`.

### Changed

- **`hash --mode pixel` on a multi-plane slide prints a new digest** (#112). It used
  to hash the default plane only, as `sha256-pixel-v2`, so a change to any
  other plane went unnoticed. Use `--pyramid 0` for the old digest.
- **wsireader v0.89.0** (#114, #116). An NDPI whose focal planes would have opened as
  extra pyramid levels is now refused (no such sample is known). A DICOM
  label, overview or thumbnail reports the size it decodes to (3DHISTECH
  wrote one thumbnail's size swapped), and one whose frame spans several
  fragments reads whole. `validate` now reports a damaged JPEG label,
  overview or thumbnail (`corrupt-data`), and a DICOM one whose recorded
  size doesn't fit its frame (`non-conformant-format`, an error): the
  3DHISTECH Z-stack validates as invalid for its thumbnail. It also warns
  (`missing-metadata`) about a DICOM extended-depth-of-field image that
  doesn't record how many focal planes it combines or how far apart they
  were, which PS3.3 C.8.12.4 requires; wsitools' own output records both.

## [0.36.0] - 2026-12-17

### Added

- **`info` reports pyramids, channels and focal planes** (#101). For fluorescence
  slides (OME-TIFF, Leica SCN, DICOM), OME-TIFF Z-stacks and multi-image
  OME-TIFF, a Pyramids section lists each pyramid's channels (pixel format,
  stored bits, display color, name) and focal planes (count, offset range,
  spacing, nominal plane), and the Levels header names the plane it shows.
  `info` used to show only the default plane's levels, with nothing to say
  a slide had 22 channels or 64 focal planes. `--json` adds a `pyramids`
  array for every slide, brightfield included; brightfield text output is
  unchanged.
- **`info` marks extended-depth-of-field images, and reads DICOM
  Z-stacks** (#102, wsireader v0.85.0). A 3DHISTECH DICOM Z-stack, which used to be
  refused, shows its EDF image as pyramid 0 (`extended depth of field`;
  `extended_depth_of_field` in `--json`) and its 5 focal planes, 1 µm apart,
  as pyramid 1.

### Changed

- **wsireader v0.85.0:** DICOM focal planes (Z) and EDF pyramids. A
  TILED_FULL concatenation missing its last part is now refused instead of
  reading blank tiles, and a folder holding several copies of a series opens
  the complete one. Conversions of a DICOM Z-stack copy pyramid 0, the EDF
  image.
- **`convert`, `downsample` and `crop` warn when the output leaves part of
  the input out** (#104). They write the default image only (pyramid 0 at its
  nominal focal plane) and used to drop the rest without a word: a DICOM
  Z-stack's 5 focal planes beside its extended-depth-of-field image, or the
  other three images of a multi-image OME-TIFF (Leica-2). Now each warns
  once on stderr, naming what is left out.
- **CI fixtures: wsi-fixtures v16** (#103), adding the DICOM Z-stack crop
  and the OME-TIFF fluorescence and Z crops, so their tests run in CI.

## [0.35.0] - 2026-12-17

### Added

- **DICOM output in any `--tile-order`** (#93). `column-major`, `hilbert` and
  `morton` now write TILED_SPARSE instances: frames are stored in that order,
  and each carries a Plane Position (Slide) and Dimension Index Values in the
  Per-Frame Functional Groups. `convert --to dicom`, `downsample` and `crop`
  into DICOM used to accept only row-major, which still writes TILED_FULL and
  stays the default, since some consumers read only TILED_FULL.

### Changed

- **wsireader v0.84.0.** OME-TIFF focal planes (Z-stacks) now open, as a
  plane per channel and focal plane; `info` reports on them, and the write
  commands refuse them as fluorescence like other channel stacks. Levels
  stored in strips are cached within the memory budget, and an OME Image
  claiming more planes than its file holds is refused instead of crashing.
- **`convert --to dzi` writes scale metadata to a `scan-properties.xml`
  beside the `.dzi`** (#29). The file is the one an SZI carries: MPP,
  magnification, scanner details and acquisition time, plus the image size
  that ties it to its `.dzi`. wsireader reads it back (wsireader#7), so
  `info` on the output now reports the source's MPP and magnification. The
  `.dzi` manifest is standard Deep Zoom again: the namespaced `wsi:MPP`,
  `wsi:Magnification` and related attributes written since v0.27.0 are gone,
  since no reader used them. wsireader reads one sidecar per directory, so a
  second DZI into a directory that already holds one is refused without
  `--force`.

### Fixed

- **`convert --to szi --factor` (and `--target-mag`) wrote the source's MPP
  and magnification** into `scan-properties.xml`, not the reduced output's.
  They are now scaled, as for the other targets.

## [0.34.0] - 2026-12-16

### Added

- **`convert --rect --lossless` into any target that can carry the source's
  tiles** (#80). The rectangle snaps out to the source's tile grid, that block
  of level-0 tiles is copied verbatim, and the smaller levels are re-encoded.
  `convert --lossless` used to apply only to `--to dzi|szi`, and `crop
  --lossless` keeps the source's format. For example, an SVS can now be
  cropped straight into a COG-WSI without re-encoding level 0.
  - **Targets:** svs, tiff, ome-tiff and cog-wsi take the codecs they
    tile-copy; dicom takes JPEG or JPEG 2000; bif takes JPEG; ife takes
    256-px JPEG or AVIF.
  - **Refused up front, with the reason:** a source whose tiles the target
    can't carry, `--codec` (the smaller levels use the source's codec), and a
    `--tile-size` other than the source's. `--lossless` with another target
    but no `--rect` is refused too, since a whole-slide convert already copies
    tiles when it can.
  - **Into another format,** level 0 is written as convert's tile-copy writes
    it: standalone tiles, tagged with the photometric their JPEG framing
    implies. An Aperio JPEG tile is RGB only because the SVS reader marks it
    so; copied as a bare body into a TIFF it would decode with the wrong
    colors.
- **`validate` checks a COG-WSI file's declared tile order** (#86). It warns
  (`block-order-mismatch`, per level) when the ghost area's `BLOCK_ORDER`
  disagrees with the order the tiles are stored in. Hilbert and Morton files
  written by wsitools v0.10.0 through v0.32.0 say `ROW_MAJOR`; they read
  fine, but GDAL's COG validator rejects them. Rewriting such a file with
  v0.33.0 or later fixes its header. A `BLOCK_ORDER` wsitools doesn't know
  gets `block-order-unknown`. Both are warnings, so they fail only under
  `--strict`.

### Changed

- **wsireader v0.83.0.** wsireader now opens fluorescence slides: OME-TIFF
  channels (8- and 16-bit), Leica SCN channels and DICOM optical paths, each
  as a gray plane per channel. It also fixes Box resampling at some
  fractional ratios (wsireader#79), which can change downscaled pixels at
  those ratios.
- **Fluorescence slides are refused** by `convert`, `downsample`, `crop` and
  the associated-image edits, with "… is a fluorescence slide with N
  channels; wsitools handles RGB brightfield slides only". wsitools' writers
  are RGB, and reading only the first channel would drop the rest. Leica SCN
  fluorescence used to convert as channel 0 copied into R, G and B. `info`
  still reports on these slides.
- **wsireader v0.81.0** (Slide → Pyramid → Plane → Level, wsireader#42 step
  0). wsitools reads the default plane (pyramid 0, channel 0, the nominal
  focal plane) wherever it used `Slide.Levels()` or `Pyramid(0)`, and
  `region --image N` reads pyramid N's nominal plane. Output is unchanged:
  wsireader returns the same bytes as v0.80.0 for every read.

## [0.33.0] - 2026-12-15

### Added

- **`--tile-order hilbert|morton` for IFE output** (`convert --to ife`, and
  `downsample`/`crop` of an IFE; #85). The option used to be silently ignored
  for IFE. Tile data within each level is laid out along the curve
  (TILE_OFFSETS stays indexed by grid position), so readers fetching byte
  ranges get 2-D locality. Copies that need no re-encoding (IFE→IFE, the
  lossless-crop level 0) read source tiles in curve order. Re-encoding paths
  hold at most 1024 early tiles in memory and spill the rest to a temporary
  file. On CMU-1, Hilbert used about 60 MB more peak memory and 1.6 s more
  than row-major. Output decodes to the same pixels as row-major and is the
  same bytes run to run.
- **`info` reports each level's tile order** (#86): `order hilbert` in the
  text output, `tile_order` in `--json`. The order is measured from the tile
  offsets by wsireader's `Level.TileOrder`, not taken from the format. It is
  `unordered` when no known order fits (Philips, BIF, IFE from Iris), and
  absent when the reader builds the tiles (NDPI). For example, Aperio scanners
  store level 0 column-major and the other levels row-major. A 1×1 or 2×2
  level fits several orders and reports row-major.
- **`--tile-order column-major`** for COG-WSI, TIFF, OME-TIFF and IFE output.

### Changed

- **wsireader v0.79.0.** The tile-order strategies moved from
  `internal/tiff/tileorder` to wsireader's public `tileorder` package, so the
  reader that measures a file's order and the writers that lay it out share
  one definition.
- **Associated-image edits keep the tile order** (#86). `label|macro|
  thumbnail|overview remove|replace` rebuilds a COG-WSI, generic TIFF,
  OME-TIFF or IFE with the order the source is stored in, measured from its
  tile offsets. They used to rewrite every file row-major. TIFF and OME-TIFF
  keep each level's own order. COG-WSI and IFE use level 0's order for the
  whole file. SVS stays row-major, and a source in no known order is rebuilt
  row-major.
- **Tile-copy reads in the output order** (#86). A verbatim copy to TIFF,
  OME-TIFF or SVS, and the level 0 of a lossless crop, now read source tiles in
  the order they will be written. Before, they read row-major, and the writer
  had to hold and spill tiles to reorder them. Copying a Hilbert IFE of CMU-1
  to a Hilbert or Morton TIFF took about 3.2 s instead of 3.5–4.3 s, with
  byte-identical output.
- **COG-WSI spec v0.2** (`docs/superpowers/specs/2026-05-20-cog-wsi-format.md`).
  A level's tiles may be stored row-major, column-major, or along a Hilbert or
  Morton curve. The ghost area's `BLOCK_ORDER` names the order (`ROW_MAJOR`,
  `COLUMN_MAJOR`, `HILBERT`, `MORTON`), and the new §4.3 defines each order
  exactly. COG-WSI output now declares `COG_WSI_VERSION=0.2`. Reading the
  non-row-major files needs wsireader v0.80.0, which wsitools now uses.
- **The COG-WSI writer accepts tiles in any order.** It records where each
  tile went in its spool, instead of requiring row-major arrival. A copy
  reads tiles in the output order, so a Hilbert-to-Hilbert copy reads the
  spool back sequentially too.

### Fixed

- **Hilbert and Morton COG-WSI files declared the wrong order**
  (#86). Since v0.10.0 they claimed `BLOCK_ORDER=ROW_MAJOR` in the ghost
  area, so GDAL's COG validator reported every such file as broken. Their
  tables were right, so readers still found every tile. They now declare their
  real order.
- **`--tile-order hilbert|morton` is now rejected for targets that store
  tiles only in row-major order.** DICOM, BIF, DZI and SZI used to ignore the
  option without a warning. SVS rejected it only after the first level was
  opened; it now fails before any work starts, like the others. DICOM is
  row-major because the writer emits TILED_FULL instances, whose frame order
  is implicitly row-major (Dimension Organization Type (0020,9311)). Another
  order would need TILED_SPARSE with a Plane Position (Slide) per frame.

## [0.32.0] - 2026-12-14

### Added

- **`downsample` and `crop` of an IFE write an IFE**, like the other formats
  with a writer, in the source's codec (JPEG or AVIF; IFE holds one per file).
  `crop --lossless` copies the snapped 256px level-0 tile block verbatim and
  re-encodes the smaller levels in the same codec.

### Changed

- With no `--codec`, `convert --to ife` keeps an AVIF source's codec when it
  re-encodes (it used to switch to JPEG).

### Fixed

- **`convert --to ife` with JPEG tiles wrote files that couldn't be read**
  ("Quantization table 0x00 was not defined"). IFE has no shared
  JPEG-tables tag, but the re-encode path wrote abbreviated tiles that rely on
  one; every tile now carries its own tables. This hit the default codec
  whenever the pyramid was re-encoded (any source not already in 256px
  JPEG/AVIF tiles, and every `--factor`/`--rect`); verbatim copies and AVIF
  were unaffected. Present since v0.23.0; files written this way must be
  converted again.
- **`convert --to ife` keeps the source's JPEG chroma subsampling** (e.g.
  4:4:4) instead of always writing 4:2:0, as the TIFF-family targets already
  did.
- **IFE output is reproducible**: running the same re-encoding `convert --to
  ife`, `downsample` or `crop` twice gives byte-identical files. Tiles were
  written in the order the encoder workers finished them, so each run laid the
  file out differently (the pixels were the same). Tiles are now laid out level
  by level, row-major, as the TIFF writers already do.
- **`--tile-order hilbert` and `morton` work for TIFF and OME-TIFF output**
  (`convert`, `crop`, `downsample`, `transcode`). They were broken two ways
  (#84):
  - A level of more than 1024 tiles hung forever (e.g. any full-size slide).
  - Smaller levels finished but recorded each tile at the wrong grid position,
    scrambling the image.

  Tiles that arrive far ahead of their turn now wait in a temporary file
  instead of blocking, and each tile is recorded at its own position. The
  output decodes to the same pixels as row-major and is the same bytes run to
  run. Row-major output is unchanged. COG-WSI was not affected.

## [0.31.0] - 2026-12-14

### Added

- **BIF output carries the real label and a tissue map** (wsitools#13). A
  DP 200 has no separate label image: readers crop it from the overview's top
  third. That band now holds the source's label image; before, it showed the
  label end of an Aperio macro, which is dark or out of frame. The
  `Probability_Image` tissue map (IFD 1 on a DP 200) is written where it can
  be exact: a BIF source's own map is carried through `convert`/`downsample`/
  `crop`, and a synthesized overview gets one from tissue detection on the
  pyramid thumbnail (`internal/tissue`, a port of openscope-qt's detector;
  Dice 0.98 against Roche's map on Ventana-1). An overview taken from another
  vendor's photo gets none.

## [0.30.0] - 2026-12-14

### Added

- **BIF as a reduce and crop target** (wsitools#11, #12): `convert --to bif`
  now takes `--factor`/`--target-mag`/`--rect`, and `downsample`/`crop` of a
  BIF write a BIF. The reduced or cropped pyramid is written through a
  temporary JPEG TIFF whose tiles are copied into the BIF, so pixels are
  encoded once and a Ventana scan's overlapping tiles are composited: a Roche
  DP 200 slide can now be downsampled or cropped to a BIF. `crop --lossless`
  refuses a source with overlapping tiles, which can't be copied verbatim onto
  a clean grid; drop `--lossless` to re-encode the crop.

### Fixed

- **`convert --to bif` output opens in libtiff-based readers and keeps its
  color profile** (wsitools#14). Every level was tagged YCbCr 4:2:0, the DP 200
  default, even when the copied tiles were 4:4:4 RGB (every Aperio SVS), so
  libtiff, ImageMagick, GDAL and libvips refused the image ("Improper JPEG
  sampling factors") and OpenSlide could pick the wrong color space. Each
  level's Photometric and YCbCrSubSampling now come from its actual tiles, and
  the source ICC profile is written on level 0 (tag 34675), as a DP 200 does.

### Removed

- The BIF writer's early prototype writers (`WriteSingleLevel`,
  `WriteSpecShaped`), superseded by `WritePyramid` (wsitools#15). Internal
  only.

### Changed

- The `--target-mag` errors say "source magnification" instead of "source
  AppMag" (the downsample emitters now share one preamble, wsitools#6).

## [0.29.1] - 2026-12-13

### Fixed

- **`convert --to cog-wsi` no longer fails on BigTIFF output with a thumbnail
  or overview** ("assoc N IFD+external … exceeds reserved … (layout sizing
  bug)"). The layout planner assumed every associated image's `WSIImageType`
  string fits inline in BigTIFF, but `thumbnail` and `overview` don't, so
  large outputs (e.g. CMU-2 with `--codec lzw`) aborted at finalize.

### Changed

- **TIFF, SVS and OME-TIFF output is byte-reproducible** (wsitools#3): the same
  input and flags now give an identical file. `convert --factor`, `downsample`
  and re-encoding `crop` encode all pyramid levels at once, and the levels'
  tiles used to land in the file in whatever order they finished. Each level
  is now stored contiguously, in level order; tiles that arrive early wait in
  a temporary spool file next to the output. Pixels are unchanged; COG-WSI
  output was already reproducible.

## [0.29.0] - 2026-12-13

### Fixed

- **LZW / Deflate sources written with a TIFF Predictor read correctly**
  (wsireader v0.75.0, wsireader#50). wsireader returned the horizontally
  differenced samples of tiled levels as pixels, so such slides (every Aperio
  ImageScope LZW export, and libtiff/GDAL/libvips output with `predictor=2`)
  read as a dark, edge-like image in `hash --mode pixel`, `region`, and every
  conversion that decodes. `convert --to cog-wsi` and associated-image edits of a
  COG-WSI also copied such tiles without their Predictor tag, so the output was
  broken in every reader. Copied tiles now keep tag 317, and the 590 LZW
  fixture's pinned pixel hash is re-pinned to the real image.

### Changed

- **`--codec lzw|deflate` apply horizontal differencing (Predictor 2) by
  default** (wsitools#67): 11–35% smaller on the H&E fixtures, at the same
  speed. `--quality predictor=1` turns it off.
- **LZW, Deflate and uncompressed sources tile-copy verbatim** into tiff,
  ome-tiff and cog-wsi, and LZW into svs, keeping each level's Predictor,
  instead of being decoded and re-encoded.

## [0.28.1] - 2026-12-12

### Fixed

- **`hash --mode pixel` hashes the visible image only** (wsitools#68). It hashed
  whole decoded tiles in tile order, edge-tile padding included, so slides with
  identical pixels could hash differently (a lossless re-encode, or another
  tile size). It now hashes L0 as tight RGB rows, top to bottom. The digests
  change, so the prefix is now `sha256-pixel-v2:` (and `--json` adds a `prefix`
  field); `sha256-pixel:` digests from earlier versions aren't comparable.

## [0.28.0] - 2026-12-12

### Added

- **Lossless TIFF tile encoders: `--codec lzw|deflate|none`** (wsitools#18),
  pure Go, for tiff, ome-tiff and cog-wsi, and `lzw` for svs (Deflate takes
  `--quality level=1..9`). An LZW or uncompressed source (e.g. an ImageScope
  export) now converts to tiff and ome-tiff without `--codec`, and an LZW source
  to svs, re-encoded losslessly in its own codec and pixel-identical to the
  source; before, it was refused unless re-encoded lossy. Aperio's SVS spec
  lists LZW, JPEG and JPEG 2000, so uncompressed and Deflate stay gated for svs,
  with an error citing the spec. DICOM still needs `--codec` for these sources.
  `downsample`, `crop` and `--factor` keep such a source lossless (in its own
  codec) for tiff, ome-tiff and cog-wsi; SVS and DICOM outputs re-encode to JPEG
  as before.

## [0.27.3] - 2026-12-12

### Fixed

- **Ctrl-C stops `convert --to dzi` promptly on NDPI** (via wsireader v0.71.0;
  wsitools#25). A cancel landing in the first strip read could go unseen until
  the level finished, or the whole conversion. Same-size strip reads (the DZI,
  stitched and `--tile-size` retile paths) are now exact copies of the source
  pixels instead of a one-row-offset resample, and ~20× faster.

### Tests

- The round-trip matrix covers sparse DICOM: wsi-fixtures v9's Leica-4 (GT450
  TILED_SPARSE, native label) tile-copies pixel-identically to every target. L0
  is now compared in bands of at most 64 MB, so large slides fit in CI memory.

## [0.27.2] - 2026-12-11

### Fixed

- **Associated images now survive conversion intact** (via wsireader v0.70.0;
  wsitools#59, #60, #61). An OME-TIFF label with an LZW/Deflate predictor came
  out garbled in TIFF-family outputs; SVS thumbnails, and COG-WSI overview and
  thumbnail images, were dropped from DICOM output; an OME-TIFF overview and
  thumbnail stored in several JPEG strips reached DICOM as strip 0 only.

### Tests

- **Write→read round-trip matrix** (wsitools#2): every fixture source × every
  TIFF-family/DICOM target is converted, read back with wsireader and compared
  by pixel hash/PSNR, level by level and per associated image. Expected outcomes
  are pinned, so a new pair or a changed outcome fails the test.
- CI fixtures move to wsi-fixtures v9 (wsitools#57): the Grundium DICOM series
  now comes from its own `dicom-grundium.tar`.

## [0.27.1] - 2026-12-11

### Performance

- **`convert --to cog-wsi` is ~7× faster on Windows** (wsitools#37). The COG-WSI
  writer's finalize pass wrote each tile with its own positioned write, one
  system call per tile, which is slow on Windows: a CMU-2 tile-copy spent ~10 s
  of ~11 s there. Tile and associated-image data now go out through a buffered
  sequential writer that writes the 16-byte alignment padding itself. CMU-2
  (40k tiles, 400 MB) on Windows: 10–11 s → 1.3–1.7 s, on par with `--to tiff`.
  Output is byte-identical.

### Changed

- **DICOM output carries a real slide identifier** (wsitools#47). Container
  Identifier (0040,0512) and Specimen Identifier were the placeholder `WSITOOLS`
  on every slide, so viewers showed every converted slide under the same name.
  They are now, in order: the new `--container-id` flag (`convert`, `downsample`,
  `crop`); a DICOM source's own Container Identifier; the input's file name
  without extension (`CMU-1.svs` → `CMU-1`). The same name is written as Series
  Description, a DICOM source's Accession Number is carried, and a
  scanner-recorded barcode (Leica SCN, Philips TIFF) goes to Barcode Value
  (2200,0005) on label/overview instances, not to the identifier. Non-ASCII
  values are declared UTF-8 (`ISO_IR 192`). `--anonymous` writes `ANONYMOUS`
  instead and omits the rest; it suppresses only these fields and does not
  de-identify the slide. See [DICOM output](docs/commands.md#dicom-output).

### Fixed

- **DICOM: one SpecimenUID per slide.** Every instance (each pyramid level and
  associated image) got its own SpecimenUID, so a slide's instances named
  different specimens. They now share one; an in-place associated-image edit
  reuses the series' existing SpecimenUID.

## [0.27.0] - 2026-12-11

### Changed

- **License: PolyForm Noncommercial 1.0.0**, from Toby C. Cornish, with
  commercial licenses by agreement ([WSILabs licensing](https://github.com/WSILabs/.github/blob/main/LICENSING.md)),
  covering the command line as well as the code. v0.26.12 and earlier stay under
  Apache 2.0.
- **Release archives carry the notices of what's compiled in**: `licenses/` holds the
  license of each Go module (with opentile-go's `NOTICE`, and the licenses of code it
  derives from) and of each statically linked codec library, collected by
  `scripts/collect-licenses.sh`. Earlier archives had only wsitools' own `LICENSE`.
- **Reader: opentile-go v0.61.0 → wsireader v0.68.0** (wsitools#48). opentile-go
  was renamed wsireader (`github.com/wsilabs/wsireader`); v0.68.0 is opentile-go
  v0.67.0 under the new name. Crossing v0.62–v0.67 brings, among others: `OpenFile`
  falls back to pread when a file can't be memory-mapped (some network/FUSE mounts),
  stitched BIF reduced-level `ReadRegion` no longer re-decodes the stored tile per
  frame (a whole OS-1 L9 read went from 51 s to ~10 ms), no white seams on legacy-BIF coarse
  levels, and a stricter DICOM folder scan (only WSM `.dcm` files with the DICM
  preamble count). The reader's memory-budget variable is now
  `WSIREADER_READ_MEMORY_BUDGET` (`OPENTILE_READ_MEMORY_BUDGET` is no longer read).
- **Build: lcms2 is now a cgo dependency** (wsitools#45), linked by the reader's
  `decoder/all` for ICC color management. Install `little-cms2` (Homebrew),
  `liblcms2-dev` (Debian/Ubuntu), `lcms2-devel` (Fedora) or
  `mingw-w64-x86_64-lcms2` (MSYS2), or build with `-tags nolcms2`; wsitools does not
  use color management yet, so the tag costs nothing. CI and the static release
  build (`vcpkg.json`: `lcms`, no default features, since its plugins are GPL) install it.

### Fixed

- **In-place associated-image edits work on Windows.** `label`/`macro`/`thumbnail`
  `remove` and `replace` with `--in-place` failed there with "Access is denied":
  - The output replaced the input while the input was still open. Windows can't
    replace an open file, and Go opens files without `FILE_SHARE_DELETE`.
    `edit.Splice` now closes its input first, and every in-place path closes the
    source slide before the rename (`edit.SpliceParams.BeforeCommit`, a shared
    `commitTemp`). `source.Source.Close` is now idempotent.
  - With `--fsync`, the COG-WSI, OME-TIFF and generic-TIFF/SVS rebuilds
    reopened the temp file read-only to sync it, which Windows refuses. They now
    open it read-write, as `edit.Splice` already did (wsitools#38).
  - The integration tests (`-tags integration`) couldn't run on Windows: the test
    binary was built without `.exe`.
- **DICOM output has a correct Basic Offset Table** (wsitools#49). The writer filled
  the table with zeros, one per frame, which PS3.5 §A.4 doesn't allow: readers that
  trust the table return the first frame for every tile. It now holds each frame's
  offset, or is left empty when the pixel data passes 4 GiB (32-bit entries). Files
  written before stay as they are; wsireader with WSILabs/wsireader#22 reads them
  correctly, and its `Validate` reports the table.
- **`convert --to dzi` cancels more promptly on SIGINT** (wsitools#25, partial).
  The retile engine's strip loop now checks the context per strip (the encoder
  pool already did), so Ctrl-C during a DZI/SZI conversion stops within one strip
  instead of draining the whole L0 read to EOF — ~0.1s for tiled sources (SVS),
  ~0.2s mid-run for NDPI. A residual edge remains: a SIGINT landing inside
  opentile's first NDPI `StripIterator.Next` (one large libjpeg decode of the
  single giant NDPI JPEG) isn't honored until that decode returns — an opentile
  read-side gap, filed upstream.

- **`crop --lossless` of a JPEG 2000 source now produces a chroma-uniform pyramid**
  (wsitools#28). The verbatim L0 keeps the source's 4:2:2 chroma, but the
  re-encoded reduced levels defaulted to the JP2K encoder's 4:4:4 (RGB+MCT,
  tagged 33005) — a pyramid whose L0 was 4:2:2/33003 and whose lowers were
  4:4:4/33005. The JP2K encoder gained an optional chroma-subsampling mode
  (`--quality subsampling=422|420|440`): when subsampling it emits YCbCr/SYCC
  (MCT off) and tags the Aperio YCbCr code 33003 (vs 33005 for the default
  RGB+MCT); `crop`'s reduced-level encoder now matches the source's subsampling,
  so every level is 4:2:2/33003 like the verbatim L0. Non-subsampled (4:4:4)
  sources are unchanged (RGB+MCT/33005, #44-correct). Verified round-trip through
  opentile-go's reader (no read-side change needed) and L0-vs-reduced color
  parity within ±1/channel.

## [0.26.12] - 2026-07-17

### Fixed

- **DICOM re-encode now honors the source's chroma subsampling.** Every JPEG
  re-encode path into DICOM (`convert --to dicom --factor` / `--codec jpeg` /
  differing `--tile-size`, `downsample <dicom>`, lossy `crop <dicom>`, and the
  re-encoded lower levels of a `--lossless` crop) forced the JPEG encoder default
  4:2:0, silently downgrading a 4:2:2 or 4:4:4 source. It now matches the source's
  subsampling — the same honor-source behavior the TIFF family already had.
- **DICOM `PhotometricInterpretation` is derived from the actual frame, not
  hardcoded.** The DICOM-source JPEG descriptor branch hardcoded `YBR_FULL_422`;
  it now probes the frame's codestream (like the JPEG 2000 branch already did), so
  the header always matches the frame: 4:4:4 → `YBR_FULL`, 4:2:2/4:2:0 →
  `YBR_FULL_422`, an RGB-framed JPEG → `RGB`, grayscale → `MONOCHROME2`. This
  keeps header and frame consistent once subsampling is honored, and also corrects
  verbatim re-emission of non-4:2:2 DICOM JPEG sources.

## [0.26.11] - 2026-07-13

### Added

- **`info` surfaces each level's codestream facts: effective colorspace, bit
  depth, and chroma subsampling.** The per-level quality summary now leads with
  the header-only facts about what the tile actually contains, inspected once
  from the tile's codestream (JPEG / JPEG 2000 / HTJ2K / JPEG XL):
  - **Effective (decoded) colorspace** — `RGB`, `YCbCr`, or `grayscale` — the
    colorspace a reader actually sees. A JPEG 2000 tile carrying an MCT (ICT/RCT)
    decorrelating transform reports `RGB`, since the transform is inverted on
    decode — the same effective-colorspace mapping `validate` uses for its #44
    colorspace-mismatch check (now shared). This makes the Aperio 33003-vs-33005
    distinction visible at a glance.
  - **Bit depth** — bits-per-component (`8-bit`, `16-bit`), distinguishing
    brightfield from higher-depth fluorescence / JPEG 2000.
  - **Chroma subsampling** for JPEG 2000 / HTJ2K / JPEG XL — previously shown
    only for JPEG; now gap-filled from the SIZ for the codestream codecs too.

  Grouped as a prefix, e.g. `jpeg2000  RGB 8-bit 4:4:4  lossy, 1 layers`. Text
  and `--json` (`quality.colorspace` / `quality.bit_depth` /
  `quality.chroma_subsampling`) both carry them; each is omitted when the codec
  exposes no such signal or the codestream is ambiguous.

## [0.26.10] - 2026-07-13

### Fixed

- **RGB JPEG 2000 is tagged Aperio 33005, not 33003** (wsitools#44). wsitools'
  JP2K encoder produces an RGB/sRGB codestream but tagged it 33003 — Aperio's
  YCbCr code — so Aperio-family readers (OpenSlide/QuPath/ImageScope) applied a
  wrong YCbCr→RGB conversion, rendering wrong colors. (wsitools' own reader
  decides color from the codestream, so it round-tripped fine and masked this.)
  The encoder now emits 33005 (RGB), and a verbatim tile-copy PRESERVES the
  source's raw J2K tag (33003/33005/34712) instead of collapsing every J2K to
  33003 — so an RGB source isn't relabeled YCbCr, and a genuine YCbCr source
  stays 33003. Requires the opentile-go v0.61.0 bump below (reads 33005).

### Added

- **`validate` checks JPEG 2000 colorspace-tag correctness** (wsitools#44). After
  the structural + decodability checks, it probe-inspects the L0 codestream and
  emits a warning `colorspace-mismatch` finding when the Aperio color code
  (33003/33005) disagrees with the codestream's decoded colorspace — catching the
  #44 class of bug (RGB tiles tagged 33003) on any file. It's a warning (the file
  decodes; only the code is wrong), so it fails only under `--strict`; the
  ambiguous no-colorspace-box case is skipped (no false positives).

### Changed

- **Bump opentile-go to v0.61.0** (reader metadata + codec-tag fixes). Delivers
  read-side improvements wsitools already wrote for: OME-TIFF now round-trips the
  scanner identity (`<Microscope>` make/model/serial, opentile-go#106 → completes
  wsitools#27) and the full acquisition timestamp (opentile-go#108 → wsitools#31),
  and the JPEG 2000 reader now recognizes the Aperio **33005** (RGB) code on the
  pyramid path (opentile-go#110), which enables the wsitools#44 fix above. No
  wsitools code change needed for the read-side wins — `info` on a wsitools
  OME-TIFF now shows make/serial.

## [0.26.9] - 2026-07-12

### Changed

- **`convert --to svs` tile-copies a JPEG 2000 source verbatim** instead of
  re-encoding it. JPEG and JPEG 2000 are both genuine Aperio SVS tile codecs, but
  the tile-copy whitelist accepted only jpeg, so a jp2k source (though conformant)
  went through a pointless jp2k→jp2k re-encode. jp2k → svs now copies the tiles
  byte-for-byte (verified: identical L0 tile bytes, output stays JPEG-2000, same
  pixels, validates). Non-conformant codecs (htj2k/avif/webp/jpegxl) into svs stay
  gated (#42).

## [0.26.8] - 2026-07-12

### Fixed

- **`convert --to svs` no longer silently writes an undecodable SVS for a
  non-jpeg source** (wsitools#42). A source with an htj2k/avif/webp/jpegxl codec
  and no `--codec` re-encoded those tiles into the SVS ungated (the conformance
  check only ran for an *explicit* `--codec`), producing a nonconformant,
  undecodable file with exit 0. The defaulted (source-derived) codec is now
  gated on the re-encode path: it errors like an explicit non-conformant codec —
  *"source codec htj2k is non-conformant for --to svs …; pass
  --allow-nonconformant to write it verbatim, or --codec jpeg to re-encode"* —
  consistent with `--to ome-tiff`. Conformant defaults (jpeg/jpeg2000) are
  unaffected.
- **`validate` catches undecodable files** (wsitools#43). It wrapped only
  opentile's *structural* validation, so a well-formed file whose tiles use a
  codec this reader can't decode reported "valid" while `region`/`hash` failed —
  false assurance. After the structural report passes, `validate` now
  probe-decodes an L0 tile; if it can't be decoded (unregistered/unsupported
  codec, unopenable, no levels) it adds an error `undecodable-tile` finding and
  fails (exit 2). "valid" now implies "readable by this tool"; good slides are
  unaffected.

## [0.26.7] - 2026-07-11

### Fixed

- **`convert --to cog-wsi --tile-order hilbert|morton` no longer produces corrupt
  output** (wsitools#41). The finalize placed each tile at its emission-order file
  offset but the layout planner *sized* that slot in raster order, so a reordered
  tile overran a slot sized for a different tile ("two SOI markers" on decode).
  row-major was unaffected (emission == raster). The planner now packs tile data
  in emission order (each slot sized for the tile written there) and returns
  raster-indexed offsets for the IFD — which also makes a reorder strategy's
  on-disk spatial locality real (tiles physically relocate). row-major output is
  byte-identical; hilbert/morton now decode to the same pixels. Adds an
  end-to-end per-order round-trip test (the old tileorder tests only covered the
  index math).
- **Physical-RAM detection on Windows** (wsitools#39). Windows had no
  `PhysicalRAM` probe, so the `memlimit` 75%-of-RAM soft cap was silently
  inoperative (`doctor` showed `Physical RAM: unknown`) and memory-heavy commands
  ran with no OOM-avoidance limit. Added a `GlobalMemoryStatusEx` probe (direct
  kernel32 call — `x/sys/windows` doesn't wrap it), so the default cap engages on
  Windows like Linux/macOS.

### Changed

- **Faster `convert --to cog-wsi` finalize read-back** (wsitools#37). For the
  default row-major order the spool read-back now streams through a buffered
  sequential reader instead of a per-tile `ReadAt` syscall. Byte-identical output;
  small win on macOS, larger on Windows (per-tile syscalls are costlier there).
  (Follows the O(1)-offset + buffered-append work in 0.26.6.)

## [0.26.6] - 2026-07-11

### Changed

- **Faster `convert --to cog-wsi`** (wsitools#37). The spool-and-finalize writer
  had two avoidable costs on a verbatim tile-copy: `ReadEntryAt` re-summed all
  preceding entry lengths to locate each tile — O(n²) across the finalize
  read-back (~660M iterations for CMU-2's ~39k tiles) — and the per-tile spool
  append was an unbuffered `Write` (one syscall per tile). Entry offsets are now
  stored at append time (O(1) lookup) and appends go through a 1 MiB buffer.
  Output is byte-identical. macOS `svs → cog-wsi` on CMU-2: 0.53s → 0.34s; the
  bigger win is on Windows, where the per-tile write syscalls were far costlier.
  (The finalize read-back's per-tile `ReadAt`/`WriteAt` — the remaining cost,
  constrained by the 16-byte tile alignment — is a tracked follow-up.)

## [0.26.5] - 2026-07-10

### Fixed

- **Splice-based associated-image edits work on Windows again** (wsitools#38).
  Every default (`--fsync true`) `label|macro|thumbnail|overview remove` — and
  splice-model `replace` — failed on Windows with `fsync: Access is denied`. The
  splice output temp was opened `O_WRONLY`, and Windows `FlushFileBuffers`
  (`File.Sync`) returns `ERROR_ACCESS_DENIED` on a write-only handle. The temp is
  now opened `O_RDWR`, matching the streamwriter path whose `Sync` already worked.
  (It was the only `O_WRONLY` in the tree.) The existing splice tests all ran with
  `Fsync:false`, which is why Windows CI stayed green through the bug; a new
  `Fsync:true` test covers the commit path.

## [0.26.4] - 2026-07-09

### Fixed

- **`convert --factor` / `crop` into `cog-wsi` no longer aborts on a source
  associated type cog-wsi can't hold** (wsitools#36). A Ventana BIF carries a
  `probability` associated image; cog-wsi accepts only label/macro/thumbnail/
  overview. The plain convert path already skipped it with a warning, but the
  `--factor`/downsample and crop paths returned the writer's `ErrInvalidAssocType`
  verbatim and aborted the whole conversion. All three faithful-copy paths now
  route through a shared `addCOGWSIAssociatedOrSkip` helper, so an unsupported-
  but-optional source associated degrades to a skip-with-warning uniformly. (A
  known-valid type — a `--replace` target or a regenerated thumbnail — still
  surfaces a rejection as a real error.)

## [0.26.3] - 2026-07-09

### Fixed

- **AVIF encoding now works on the release binaries** (wsitools#34). vcpkg's
  `libavif` port has no default features, so the bare dependency built libavif
  with *no* AV1 codec — every AVIF encode failed with `NO_CODEC_AVAILABLE` on all
  shipped binaries (silently, until the v0.26.2 `doctor` probe exposed it and
  correctly failed the release). `vcpkg.json` now pins
  `libavif[aom]` (the only AV1 encoder the port exposes at our baseline; provides
  encode *and* decode), and the release workflow installs `nasm` on macOS for
  aom's x86_64 cross-build. Verified `✓ avif` (real encode) across all five
  targets, including Windows.

### Changed

- **Bump opentile-go to v0.60.2** — fixes JPEG-XL decode (opentile-go#107; the
  decoder subscribed to invalid libjxl events, so every JXL-in-TIFF read failed
  with "corrupt input data").
- **`jpegxl` is now conformant for `tiff` and `cog-wsi`** (wsitools#24). It was
  gated behind `--allow-nonconformant` *only* because opentile couldn't decode
  JXL-in-TIFF — a reader bug, not a container limitation. With the v0.60.2 fix it
  round-trips, so `convert --to tiff|cog-wsi --codec jpegxl` no longer needs the
  flag. Generic TIFF now has **no nonconformant codecs**: every codec wsitools
  writes (jpeg/jpeg2000/htj2k/avif/webp/jpegxl) reads back through our own reader.
  (SVS/OME-TIFF still gate the exotic codecs — those containers have real format
  authorities: OpenSlide/Aperio and Bio-Formats read only jpeg/jpeg2000.)

## [0.26.2] - 2026-07-08

### Fixed

- **`crop` / `convert --rect` accept readable writerless sources (BIF/IFE) with
  an explicit `--to`** (wsitools#32). The gate keyed off "does the *source*
  format have a matching writer" rather than "is the source *readable*", so
  `convert --to svs --rect … x.bif` failed with `unsupported source format bif`
  before any I/O — even though a crop only reads the source and the writer comes
  from `--to`. The source→writer map is now used only to derive a default target
  when `--to` is omitted; with an explicit `--to`, cropping proceeds on
  readability. `cropToSVS` also now synthesizes an Aperio ImageDescription for
  non-SVS sources (it previously hard-failed on "not an Aperio ImageDescription"),
  matching `convert --to svs` / `--factor`.
- **Verbatim tile-copy honors the codec×container capability table for the
  non-standard codecs** (wsitools#33). Tile-copying an htj2k (or avif/webp/jpegxl)
  source into the TIFF family hard-failed with "source compression X has no
  standard TIFF Compression tag; cannot tile-copy", even though those codecs have
  private TIFF tags used by the re-encode path and the capability table marks
  htj2k/avif/webp conformant for tiff + cog-wsi. Tile-copy now copies them
  verbatim where conformant, requires `--allow-nonconformant` (with a warning)
  where nonconformant, and gives a clear re-encode hint for a truly
  unrepresentable codec (Iris) — mirroring the re-encode gate.

### Changed

- **`doctor` verifies each codec can actually *encode*** (wsitools#34). It
  previously printed `✓ <codec>` by library presence alone, so it advertised
  `avif` even on a build whose libavif has no AV1 encoder backend (the Windows/
  MinGW packaging gap). It now encodes a throwaway tile through each registered
  codec and reports `✗ <codec>  library present, encoder unavailable: <reason>`
  when the library linked but cannot encode. The AVIF encoder also surfaces the
  real reason (via `avifResultToString`, e.g. "No codec available") instead of a
  bare `-1`, both in the encode error and in doctor's reason line.

## [0.26.1] - 2026-07-07

### Fixed

- **Progress bar shows the real tile rate + ETA again** (was a permanent
  `0 tiles/s ETA 0s`). The tile-count bar used mpb's *Ewma* speed/ETA
  decorators, which only update via `bar.EwmaIncrement(dur)` — but every write
  path advances the bar with plain `bar.Increment()` (the retile-engine sink
  drain and downsample's per-tile loop), so the EWMA never received a sample and
  rendered a stuck zero. Most visible on slow encodes like
  `convert --to cog-wsi --codec htj2k`, where the bar advanced (e.g. 58%) while
  the rate/ETA stayed 0. Switched to *Average* speed/ETA decorators (derived from
  progress + elapsed time), shared via one `tileSpeedETADecorators()` so the two
  bar-construction sites can't drift. Every command that draws a tile bar
  (convert to every target, downsample, crop --lossless) is fixed.

### Added

- **`info` surfaces more metadata: writer, serial, ICC presence, properties.**
  - **Writer** — the software that *wrote* the file (`wsitools/<version>`),
    distinct from **Software** (the scanner/acquisition software, preserved from
    source). Shown as a `Writer:` line + `writer` JSON field, only when it differs
    from Software (native slides stay uncluttered; transcoded / Bio-Formats / iris
    files reveal their true writer).
  - **Scanner serial** — `Serial:` line + `serial_number` JSON field.
  - **ICC profile presence** — `ICC: present (N)` line + `icc_profile_bytes` JSON
    field, so a color-managed slide is visible at a glance.
  - **Vendor/provenance properties** — opentile's full property bag (`aperio.*`,
    `wsi-tools.*`, `cog-wsi.*`, …) was dropped entirely; now plumbed through
    `source.Metadata.Properties` and shown as a count by default, the full sorted
    list under `--properties`. `--json` always includes the map. This makes a
    converted file's lineage (`wsi-tools.source/codec/version`) inspectable.

## [0.26.0] - 2026-07-03

### Fixed

- **`convert --to ome-tiff` carries the acquisition date and scanner identity**
  (wsitools#27). The OME-XML now emits the primary `<Image><AcquisitionDate>` (so
  the source acquisition time round-trips through opentile-go) and a standard
  `<Instrument><Microscope Manufacturer/Model/SerialNumber>` block (read by
  Bio-Formats / QuPath). Note: opentile-go's OME reader does not yet surface
  make/model/serial from the typed `<Microscope>` element, so `info` still shows
  them empty until that read-side change lands (filed upstream).

- **SZI `scan-properties.xml` now emits the spec-mandatory measurement fields.**
  Per the SZI format spec (v1.2 §3.4) `ImageWidth`, `ImageHeight`,
  `MicronsPerPixel`, `MicronsPerPixelX`, `MicronsPerPixelY` are mandatory (they let
  viewers add a measurement tool); the writer previously emitted only the per-axis
  MPP. It now writes the L0 dimensions and the single (symmetric/averaged)
  `MicronsPerPixel` too. Follows the wsitools#26 format fix.

- **`convert --to dicom` preserves magnification** (wsitools#30). The DICOM writer
  never emitted `ObjectiveLensPower (0048,0112)`, so the source objective
  magnification was lost (info reported 0). It's now written into the Optical Path
  Sequence from the source metadata and reads back.
- **`convert --to tiff` preserves the acquisition time** (wsitools#31). The
  generic-tiff provenance ImageDescription carried a date-only `date=` field,
  which opentile-go preferred over the full `306` DateTime tag — truncating the
  acquisition time to midnight. The provenance now carries the full RFC3339
  timestamp, so the time survives the round-trip.

- **`convert --to ome-tiff` preserves magnification** (wsitools#27, partial). The
  ome-tiff tile-copy and re-encode paths synthesized OME-XML without the
  `<Instrument>/<Objective NominalMagnification>` block (only the `--factor`/crop
  paths had it), so magnification was dropped (info reported 0). Both paths now
  emit it via `SyntheticOMEDescriptionWithMag`, so the source magnification reads
  back. (Identity fields — make/software/datetime — are still not carried in the
  OME-XML; tracked in #27.)

- **`crop --lossless` of a non-JPEG source no longer produces a mixed-codec
  pyramid** (wsitools#28). Lossless crop copies L0 verbatim (source codec) but
  re-encodes the reduced levels via the raster encoder, which hardcoded JPEG — so
  a JPEG 2000 slide cropped losslessly became `jpeg2000` at L0 but `jpeg` below
  it. The raster reduced-level encoders (`encodeAndWriteLevel` / `…COGWSI`) are
  now codec-agnostic (they take an encoder factory and use its
  Compression/Photometric/level-header), so a JP2K source yields a uniform JP2K
  pyramid. JPEG sources are unchanged (chroma subsampling still honored).

- **`convert --to szi` output is readable again** (wsitools#26). The SZI writer
  emitted a `scan-properties.xml` rooted at `<scan-properties>` with attribute-style
  property names, but the real Sakura/PathoZoom format (and opentile-go's reader)
  expects `<image xmlns=…><properties><property><name>/<value></property>` — so
  every szi output failed to reopen ("expected element type <image> but have
  <scan-properties>"). The writer now emits the correct root/structure and the
  reader's property names (VendorName / ScannerName / ObjectiveMagnification /
  MicronsPerPixel{X,Y} / ScannerSerialNo / TimeStart / SoftwareName), which also
  makes the source MPP/magnification/identity round-trip into the szi.

- **Data race fixed in the streaming pyramid writer — could corrupt output.**
  `downsample` and `convert --to svs|tiff|ome-tiff` (multi-level, engine-backed)
  drained one goroutine per pyramid level, each writing tile bodies through the
  shared streamwriter `appendBytes` with no synchronization. With ≥2 output levels
  those writes interleaved, splicing a tile body and racing the file offset — a
  truncated/corrupt tile in ~17% of runs ("Premature end of JPEG file"). The
  append is now serialized. (Race-detector-verified; the output was valid-size but
  had one corrupt tile, so it could slip through casual inspection.)
- **Lossless crop now honors the source chroma subsampling on its re-encoded
  pyramid levels.** `crop --lossless` copies L0 verbatim but rebuilds the reduced
  levels via the raster encoder, which hard-defaulted to 4:2:0. On a 4:4:4 (or
  4:2:2) source that produced an internally inconsistent pyramid — a 4:4:4 base
  with 4:2:0 reduced levels — and, worse, a `YCbCrSubSampling` tag that (derived
  from the source) claimed 4:4:4 while the bytes were 4:2:0. The raster path
  (`buildPyramidFromRaster` / `…COGWSI`) now threads the source subsampling into
  the encoder, matching `buildEnginePyramid` (used by lossy crop / downsample /
  `--factor`, which were already correct). A 4:2:0 source still stays 4:2:0.

- **`convert --to cog-wsi` now honors `--codec`.** It previously ignored
  `--codec` (and `--quality` / `--tile-size`) entirely and always tile-copied the
  source JPEG verbatim — so `--codec htj2k` silently produced a JPEG COG while
  reporting success. It now re-encodes to the requested codec, preserving the
  source pyramid structure (select-octave, matching `--to tiff|svs|ome-tiff`). A
  plain convert with no `--codec` / `--tile-size` change still tile-copies verbatim
  (including LZW / Deflate / uncompressed sources).
- **`convert --to dicom --codec jpeg2000|htj2k` now works.** The plain (no
  `--factor`) path hardcoded "only 'jpeg'" and rejected these DICOM transfer
  syntaxes, even though the `--factor` derived path already produced them. Both now
  route through the engine frame encoder. Codecs with no DICOM transfer syntax
  (avif / png) remain cleanly rejected.

### Changed

- **`--to cog-wsi --codec jpegxl` now requires `--allow-nonconformant`.** wsitools
  writes a valid JPEG-XL codestream, but opentile-go (v0.60.1) cannot decode
  JPEG-XL-in-TIFF yet, so the output is not readable — the capability table now
  classifies it non-conformant rather than emitting "valid" undecodable output.
  Tracked in wsitools#24.

## [0.25.1] - 2026-07-01

### Fixed

- **`YCbCrSubSampling` (tag 530) now emitted on every pyramid level of engine
  transform paths** (crop / downsample / `--factor`), matching genuine Aperio and
  the tiles' actual JPEG SOF subsampling. Previously the tag was absent on these
  paths, so a non-4:2:0 output (e.g. a 4:4:4 source preserved by the subsampling
  fix) made libtiff/OpenSlide auto-correct from the SOF and log a warning on each
  level. The tag is set only for JPEG output, per-level (moved from L0-only in
  streamwriter to `buildLevelEntries`).

### Added

- **Non-RGB8 source guard.** `convert`, `crop`, and `downsample` now error
  clearly when the source's base image isn't 8-bit with 1 (grayscale) or 3 (RGB)
  samples/pixel, instead of silently mis-tagging it — every writer emits an
  8-bit-RGB header, and the verbatim tile-copy path would otherwise pass a
  source's real >8-bit / multichannel tiles through under that header. Non-TIFF
  sources (DICOM / IFE, which opentile normalizes to 8-bit RGB on decode) and
  unreadable IFDs are skipped.

## [0.25.0] - 2026-06-30

### Fixed

- **Honor the source pyramid, codec, and chroma subsampling on transform
  (don't impose defaults).** Several transform paths re-encoded with hardcoded
  defaults instead of matching the source:
  - **crop** now preserves the **source pyramid level ratios + count** (a CMU-2
    `1×/4×/16×/32×` source cropped to `1×/2×/4×/8×/16×/32×/64×` now stays
    `1×/4×/16×/32×`), via a select-octave chain that also handles inconsistent
    ratios (e.g. Grundium's 4×-then-2×).
  - **downsample / `--factor`** now preserve the source level ratios when the
    factor aligns with a source octave (e.g. downsampling a 4×-stepped source by
    4 keeps 4× steps instead of rebuilding a dense full-octave pyramid); a
    non-aligned factor falls back to full octave.
  - **crop / downsample / `--factor`** now preserve the **source codec** instead
    of forcing JPEG (a JPEG2000 SVS stays JPEG2000). These verbs are single-axis
    (use `convert` to change codec); they fall back to JPEG only for source
    codecs with no encoder (LZW / uncompressed / Deflate).
  - **crop / downsample / `--factor` / `convert --codec`** now preserve the
    **source JPEG chroma subsampling** (4:4:4 / 4:2:2 stay; previously forced
    4:2:0). `convert --codec` also emits a matching `YCbCrSubSampling` tag.
  - **Re-encode quality is now a floor, not a fixed default.** When no
    `--quality` is given, the default (85) is treated as a floor: a source whose
    own estimated quality is higher is honored (a Q95 slide re-encodes at ~Q95,
    not 85), so a transform never needlessly degrades a high-quality source. An
    explicit `--quality` still wins. Applies to crop / downsample / `--factor` /
    `convert`.

### Added

- **`extract --force` / `-f`** — overwrite an existing output file (matches the
  other file-writing commands; previously `extract` silently overwrote, now it
  errors unless `--force` is given).
- **Universal progress bars.** Every write path now shows a tile-progress bar,
  not just `downsample` / `crop` / `convert --factor`. Added to all `convert`
  targets (svs/tiff/ome-tiff/cog-wsi tile-copy + transcode, dzi/szi, dicom, ife,
  bif), `transcode`, and `crop --lossless`. The bar is driven by a per-tile hook
  in the retile engine (`retile.Spec.OnTileWritten`) for the engine paths and by
  direct counters in the verbatim/manual-copy loops. It is suppressed by
  `--quiet` and **auto-suppressed when stderr is not a terminal** (piped/CI), so
  it never leaks escape-codes into logs.

### Changed

- **Consistent CLI error/usage output across all commands.** Errors are no longer
  double-printed (cobra's `Error:` line is silenced at the root; `main` prints a
  single `error: <msg>`), and the usage menu is now shown uniformly on
  argument/flag errors (previously `crop` and `downsample` suppressed it) and
  uniformly omitted on runtime errors. Exit codes are unchanged.
- **Harmonized flags on the associated-image edit commands** (`label`/`macro`/
  `overview`/`thumbnail` × `remove`/`replace`) with the rest of the CLI (breaking,
  pre-1.0):
  - Overwrite the output with `-f`/`--force` (was `--overwrite`, now removed) —
    matching `convert`/`crop`/`downsample`/`region`/`extract`.
  - The `replace` aspect-ratio-guard bypass moved from `--force` to
    `--allow-aspect-mismatch`, so `--force` never means two different things.
  - Removed the per-command `-q`/`--quiet` (which shadowed the global flag with a
    different meaning). `--quiet` is now a single global flag that gained a `-q`
    short form and **uniformly suppresses progress *and* success/info output**
    (the `wrote …` / `wsitools: …` lines) across every command.
  - The default output filename suffix is `<stem>_edited<ext>` (was `_relabeled`,
    which was misleading for non-label edits).

## [0.24.2] - 2026-06-28

### Fixed

- **Corrupt edge frames in `convert --to dicom --factor` / `downsample` / `crop`
  to DICOM (the retile-engine DICOM path).** Partial right/bottom edge frames —
  and whole levels smaller than one frame — were encoded at their truncated
  content size, but DICOM TILED_FULL requires every frame to be exactly
  `Rows`×`Columns`; OpenSlide's DICOM reader (and other strict consumers) rejected
  them (`Dimensional mismatch reading JPEG, expected 256x256, got …`). This is the
  same class as the v0.24.1 TIFF edge-tile fix, which only covered the TIFF/IFE
  encoder; `dicomFrameEncoder` now edge-replicates partial frames up to the full
  frame size as well. The verbatim DICOM-source frame-copy path was never
  affected. Added a cross-tool manual QA harness under `scripts/qa/` (matrix
  generator + OpenSlide/Bio-Formats auto-validators + viewer checklist) that
  surfaced this.

## [0.24.1] - 2026-06-28

### Fixed

- **Corrupt edge tiles in re-encoded SVS/TIFF/OME-TIFF/COG-WSI/IFE output (TIFF
  conformance).** The retile engine encoded partial right/bottom edge tiles — and
  whole pyramid levels smaller than one tile — at their truncated content size
  instead of the full declared `TileWidth×TileLength`. TIFF requires uniform
  full-size tiles (pixels beyond `ImageWidth/Length` are padding, ignored by
  readers); OpenSlide and ImageScope reject a sub-full-size JPEG tile as a
  "dimensional mismatch", rendering black/garbled edges (opentile is lenient and
  masked it). Edge tiles are now padded up to the full tile size (last row/column
  edge-replicated to avoid JPEG bleed) before encoding, across every engine-backed
  re-encode path (`convert --to svs|tiff|ome-tiff|cog-wsi`, `--factor`,
  `downsample`, `crop`, `--to ife`). DZI/SZI legitimately use partial edge tiles
  and are unaffected. Verified pixel-faithful against OpenSlide on a Ventana BIF
  source.
- **A pyramid level dropped in ImageScope for `--to svs` from a source without a
  thumbnail (BIF, IFE/Iris, …).** Genuine Aperio SVS always carries the thumbnail
  as the second IFD; ImageScope classifies IFD 1 positionally as the thumbnail, so
  when no thumbnail was emitted the first reduced pyramid level landed at IFD 1 and
  ImageScope dropped it (e.g. a 1×/4×/16×/64× source showed only 1×/16×/64×).
  `convert --to svs` now synthesizes an Aperio thumbnail (longest edge 1024px,
  baseline JPEG, rendered from L0) at IFD 1 when the source has none, matching the
  genuine Aperio layout; sources that already carry a thumbnail are unchanged.

## [0.24.0] - 2026-06-27

### Added

- **`convert --tile-size N`** — output tile-size control for the re-encode
  targets (`svs`/`tiff`/`ome-tiff`/`cog-wsi`, `dzi`/`szi`, `dicom`). When unset
  (`0`), the output tile size **matches the source** — fixing the previously
  hardcoded 256 in `--factor` and `downsample`; pass `N` to override. A
  `--tile-size` equal to the source tiling is a no-op (a lossless tile-copy stays
  a copy); a `--tile-size` that *differs* from the source forces a re-encode,
  whose codec defaults to the **source's own** codec (erroring if that codec has
  no encoder — pass `--codec`). Per-target notes:
  - `--to dicom`: re-tiles **only when a size differing from the source is
    requested** (the DICOM `Rows`/`Columns` frame tags then follow); otherwise
    the existing verbatim frame-copy is unchanged.
  - `--to bif` (verbatim Ventana/Roche DP-200 layout) and `--to ife` (Iris IFE
    mandates fixed 256×256 tiles in v1.0): a `--tile-size` they can't honor is
    **rejected with a clear error** rather than silently ignored. `--to ife`
    always emits 256px tiles.

### Changed

- **Removed `--dzi-tile-size`** — replaced by the unified `--tile-size`. DZI/SZI
  now default to the source tile size when `--tile-size` is unset (was a fixed
  256). Breaking CLI change (pre-1.0).
- **Removed the `--jobs` alias** of `--workers` across `convert`/`crop`/
  `downsample`/`transcode`; `--workers` is the single canonical worker flag
  (`downsample`'s primary flips to `--workers`, default `NumCPU`). Breaking CLI
  change (pre-1.0).

### Fixed

- **Wrong colors in Aperio-ecosystem viewers (ImageScope, OpenSlide) for
  re-encoded / tile-copied JPEG output.** A TIFF wrapping YCbCr JPEG tiles was
  tagged `PhotometricInterpretation=RGB(2)`, so spec-following readers skipped the
  YCbCr→RGB conversion and rendered all colors wrong (opentile is lenient and
  decoded by the JPEG's own markers, which masked the bug). The photometric is now
  derived from the actual tile color model: re-encoded JPEG tiles (always YCbCr)
  are tagged `YCbCr(6)`, and verbatim tile-copies are tagged from the source JPEG's
  framing — JFIF/standard `Y,Cb,Cr` component IDs → `YCbCr(6)`, Aperio bare-JPEG
  framing → `RGB(2)`. Spans every re-encode/copy path (`convert --to
  svs|tiff|ome-tiff|cog-wsi`, `--factor`, `downsample`, `crop`, associated-image
  rebuild). YCbCrSubSampling now accompanies the YCbCr photometric on all
  containers. Verified pixel-faithful against OpenSlide for SVS/IFE/BIF sources.

## [0.23.0] - 2026-06-27

### Added

- **Prebuilt binaries** — every `vX.Y.Z` release now ships statically-linked,
  download-and-run `wsitools` binaries for **5 targets** (Linux amd64/arm64,
  macOS arm64/amd64, Windows amd64), each bundling all six codecs with no system
  libraries to install. Built on native runners (cgo rules out cross-compiling
  the host) with the codec C libraries sourced **statically via vcpkg**
  (`vcpkg.json` + `.github/vcpkg-triplets/`), a shared `build-static` composite
  action, and a 5-target matrix in `release.yml` (notes → build → `SHA256SUMS`);
  a `release-canary` workflow guards the static build on release-relevant PRs.
  Linux is glibc *mostly-static* (runs on all mainstream distros); Windows is
  fully static; Intel-Mac binaries are **cross-compiled on Apple Silicon** (the
  Intel runner pool is being sunset). **macOS binaries are sign+notarize-ready
  but ship unsigned until Developer-ID signing secrets are provisioned** — see
  `docs/RELEASING.md`. As part of this, `internal/codec/htj2k` now discovers
  OpenJPH via `pkg-config` instead of hardcoded Homebrew paths (also fixes
  Intel-Mac and clean-environment source builds).
- **`convert --to bif`** (experimental) — write a Ventana/Roche **DP 200-shaped
  BIF** from any source (`internal/tiff/bifwriter` + `cmd/wsitools/convert_bif.go`).
  Full pyramid as row-major `level=N` IFDs (verbatim JPEG **tile-copy** for JPEG
  sources; **`--codec jpeg`** decodes+re-encodes non-JPEG sources to self-contained
  JPEG tiles), a whole-slide overview (the source's `overview`/`macro` carried
  through + oriented to portrait when present, else synthesized from the tissue
  at the DP 200 canonical 1251×3685), and synthesized `<iScan>`/`<EncodeInfo>`
  metadata (scanner model, MPP, magnification). **Renders correctly in
  bio-formats / QuPath.** Key finding: real DP 200 stores tiles **row-major**
  (per the file's own `<Frame>` nodes), not serpentine — the whitepaper's
  "serpentine" is the `TileJointInfo` stitch-graph numbering only; opentile-go's
  reader had conflated the two (the BIF read bug we filed, **fixed in
  opentile-go v0.45.3 / #57** — it now reads our output pixel-identically).
  Re-encode runs on a worker pool
  (`--workers`). Limitations: single-AOI, no Z; no separate label/thumbnail or
  probability map carried; no `--factor`/`--target-mag`.
- **`wsitools validate <file>`** — new read-side command that checks a slide's
  structural conformance using opentile-go v0.45.1's `Validate` API
  (`ValidateFile` → `Report` of findings with severities and check codes).
  Human or `--json` output; three-way exit code (`0` valid / `2` invalid / `1`
  operational error); `--strict` promotes warnings to failures. Calls
  `ValidateFile` directly (not `internal/source`), so a malformed file is
  reported as an `unopenable` finding rather than erroring out.

- **JPEG 2000 is now a `--codec` re-encode target** (survey B1) — new
  `internal/codec/jp2k` OpenJPEG-backed encoder (raw J2K codestream). Use
  `convert --to {tiff,cog-wsi,...} --codec jpeg2000`; lossless via the knob
  `--quality reversible=true` (the `--quality` flag now accepts comma-separated
  `k=v` knobs, e.g. `q=85,reversible=true`, in addition to a bare integer). The
  lossless path round-trips **pixel-identical** (verified end-to-end after the
  opentile-go v0.45.1 JP2K-decoder fix below). wsitools now has encoders for
  jpeg / jpeg2000 / htj2k / jpegxl / avif / webp.

- **`convert --to dicom --codec jpeg`** (survey A4b) — explicit opt-in to
  **re-encode** a source whose tiles are not a DICOM transfer syntax (LZW /
  uncompressed / Deflate / AVIF / WebP) to JPEG-baseline, mirroring the TIFF
  family's `--codec`. Without `--codec`, such a source is still **rejected** (no
  silent codec assumptions; the error now suggests `--codec jpeg`); `--codec`
  values other than `jpeg` are rejected (no JPEG 2000 / HTJ2K encoder exists —
  survey B1). Each tile is decoded via opentile-go's level-decode and re-encoded
  on demand (`derivedsource.TranscodeToJPEG`); `codecColor` inspects the
  re-encoded frame so the DICOM photometric matches. Verified: LZW + uncompressed
  `590_crop` ImageScope crops → JPEG DICOM with `dciodvfy` **0 errors**
  (`YBR_FULL_422`). A lossy-re-encode warning is logged.

- **`convert --to dicom` now frame-copies HTJ2K sources** (survey A4a / B4). A
  DICOM source whose frames are **High-Throughput JPEG 2000** is re-emitted
  verbatim with the matching transfer syntax — `…1.2.4.201` (reversible/lossless)
  or `…1.2.4.203` (lossy) — instead of being rejected. HTJ2K shares JPEG 2000's
  SIZ/COD codestream markers (the extra CAP marker is length-skipped), so the
  existing `InspectJP2K` + `PhotometricJP2K` derive components / reversibility /
  photometric unchanged. Verified: a full `3DHISTECH-HTJ2K` pyramid converts to
  5 HTJ2K instances that read back **pixel-identical** to the source, and
  `dciodvfy` reports **0 errors** on every instance (it validates the HTJ2K
  transfer syntax `…4.201`).

- **`convert --to dicom` JPEG XL source frame-copy** (survey A4a) — a source
  whose frames are **JPEG XL** is frame-copied with the general JPEG XL transfer
  syntax `…1.2.4.112`. JPEG XL exposes no header-only reversibility flag, so it
  is marked lossy conservatively. **Untested** — no JPEG XL source fixture exists
  yet; ships behind the same inspector path as the other codecs.

### Changed

- **DICOM writer codestream inspection now uses opentile-go's
  `decoder.CodestreamInspector`** (header-only, no full decode) instead of
  wsitools' hand-rolled `jpegmeta`/`jp2kmeta` marker parsers, which are deleted.
  The inspector parses JPEG SOF / J2K SIZ+COD / HTJ2K / JXL headers and exposes
  `ColorEncoding` + `ChromaSubsampling` + `Lossless`; wsitools keeps only the
  codec→DICOM mapping (`codecinspect.go`). Behavior is unchanged for JPEG
  (incl. Aperio APP14 raw-RGB → `RGB`, and 4:2:2 → `YBR_FULL_422` vs 4:4:4 →
  `YBR_FULL`), JPEG 2000, and HTJ2K — verified by pixel-identical round-trips and
  `dciodvfy` 0-errors across CMU (JPEG + native label + JPEG associated), JP2K,
  and HTJ2K.

- **DICOM writer now depends on the `WSILabs/dicom` fork** of
  `github.com/suyashkumar/dicom` (`v1.1.0-wsilabs.1`, via a direct `require`).
  Upstream v1.1.0's transfer-syntax UID dictionary predates HTJ2K (Sup 232) and
  JPEG XL (Sup 235) and exposes no registration API, so `dicom.Write` refused to
  emit those syntaxes (`UID '…' not found in dictionary`) even though the body
  encoding is identical Explicit VR LE. The fork adds the HTJ2K (`…4.201–.205`)
  and JPEG XL (`…4.110/.111/.112`) UIDs and rebrands the module path so it is
  consumable directly; a weekly GitHub Action tracks upstream and flags when the
  UIDs land upstream so the fork can be retired. Read-side DICOM (via opentile-go)
  still uses upstream `suyashkumar/dicom` as an indirect dependency.

- **opentile-go v0.41.1 → v0.45.3.** Picks up: `decoder.CodestreamInspector`
  (`Inspect(src) → CodestreamInfo{Components, BitDepth, Lossless, ColorEncoding,
  ChromaSubsampling, Boxed}`, opentile-go #41, v0.43.0 — now consumed by the
  DICOM writer); a structural WSI **`Validate` API** (`opentile.ValidateFile`/
  `Validate`/`(*Slide).Validate` → findings-`Report`, v0.45.0); the
  **JPEG 2000 decoder colorspace fix** (opentile-go #53, v0.45.1) — the decoder
  now decides RGB-vs-YCbCr from the codestream (MCT/colorspace) instead of
  force-assuming YCbCr, so wsitools' new JP2K-encoder output round-trips correct
  colors (Aperio 33003 decoding unchanged); and the **`Validate` slide-level MPP
  fix** (opentile-go #55, v0.45.2) — `checkLevelGeometry` now accepts the
  slide-level `Metadata.MPP` and rolls a genuinely-missing MPP into a single
  whole-file finding, instead of false-positiving one `missing-metadata` warning
  per level on ndpi/leica-scn/dicom/generic-tiff/ife/szi (which carry MPP at the
  slide level, not per `Level`). Found via a `wsitools validate` corpus sweep;
  and the **BIF row-major tile-ordering fix** (opentile-go #57, v0.45.3) — the
  reader no longer hardcodes a serpentine `TILE_OFFSETS` remap (real Roche DP 200
  is row-major, per the `<Frame>` nodes), so opentile now reads genuine Roche
  slides AND `convert --to bif` output **correctly** (verified pixel-identical
  round-trip). Filed from the BIF writer work (also #58 docs, #59 test oracle).

- **opentile-go v0.41.0 → v0.41.1** (no API change) — picks up two decode fixes
  for **Aperio ImageScope exports** (which re-encode the pyramid + associated
  images in non-Aperio codecs): tiled **LZW / uncompressed / Deflate** levels now
  decode (opentile-go #28), and **non-JPEG associated images** (e.g. an
  uncompressed thumbnail) now decode (#29). Verified through wsitools `region`
  (tiled-LZW L0) and `extract` (uncompressed thumbnail). CI fixtures bumped to
  **wsi-fixtures v7**, adding the `590_crop` ImageScope export crops (which guard
  the above) and a CC0 **OME-TIFF** fixture (`CMU-1-Small-Region.ome.tiff`) that
  gives the OME-TIFF transform paths CI coverage.

### Removed

- **`internal/codec/aperioapp14`** — the v0.17-era keep-around encoder that
  reproduced Aperio's APP14 + raw-RGB JPEG framing. It was never registered as a
  `codec.Factory`, never imported by anything but its own test, and had zero
  callers; no planned feature needs Aperio-identical re-encode (lossless paths
  copy source tile bodies verbatim, preserving whatever framing the source
  used). Recoverable from git history if a byte-faithful-Aperio path is ever
  wanted.

### Fixed

- **`convert` (re-encode), `downsample`, `crop`, and `hash --mode pixel` could
  not decode LZW / uncompressed / Deflate *source* tiles** (Survey F1). Those
  paths picked a standalone codec by source compression, which covers only
  JPEG / JPEG 2000 — so re-encoding, downsampling, cropping, or pixel-hashing an
  Aperio **ImageScope export** (tiled LZW / uncompressed / Deflate) errored
  `no decoder for source compression lzw|none`, even though `region`/`extract`
  (which decode through opentile-go directly) worked. Added a
  `source.Level.DecodedTile` seam that routes through opentile-go's level-decode
  — handling every source compression with the TIFF tile-dims + predictor
  context a codec-of-bytes decode lacks — and wired `hash --mode pixel`, the
  `convert` re-encode pipeline (`transcodeLevel`), and the downsample/crop
  materialize path (`downscale.DecodeReducedTile`, which keeps codec-domain
  scaled decode where supported, else full-decode + box-halve) through it.
  Decode stays parallel across the worker pool (concurrency-safe `ReadAt` tile
  reads + a mutex/channel decoder pool). Builds on the opentile-go v0.41.1 bump
  above.

- **`convert --to svs --factor` rejected non-SVS sources.** It required a
  parseable Aperio `ImageDescription`, an asymmetry vs the tiff/ome-tiff/cog-wsi
  targets (which accept any source). It now resolves MPP/magnification from the
  Aperio doc when the source is SVS, else from opentile metadata, and synthesizes
  an Aperio-shaped description via `SyntheticAperioDescription` for non-SVS
  sources — so e.g. `convert --to svs --factor 2 <cog-wsi>` works and re-detects
  as SVS. (Survey A2.)

- **`convert --to dicom` left a stray 0-byte `.dcm` when an associated image was
  skipped.** `WritePyramid` created the output file before the skip check, so an
  associated image that couldn't be emitted (bytes/codec/decode failure) left an
  empty `<type>.dcm` in the series. The writer now buffers each associated
  instance and only opens the output once it has a complete instance to commit;
  a skip opens no file. (Survey C1.)

- **`convert --to {cog-wsi, svs, tiff, ome-tiff}` (and `--factor`) corrupted
  associated images** (wsitools#1). The associated-image passthrough copied
  opentile-go's `AssociatedImage.Bytes()` verbatim into a single standalone
  strip, which drops the source's **Predictor (317)** tag for LZW labels and the
  **JPEGTables (347)** for abbreviated-JPEG thumbnails — so a conforming reader
  decoded an LZW label to garbage (or truncated) and an abbreviated thumbnail to
  a broken JPEG. Associated images are now copied **byte-faithfully** via
  opentile-go **v0.39.0** `Slide.AssociatedSourceOf` (#22): the source IFD's
  verbatim strips plus the exact tags (Compression / Predictor / JPEGTables /
  RowsPerStrip / Photometric), emitted through new multi-strip support in
  `cogwsiwriter` and `streamwriter`. Synthesized/tiled associated images (which
  have no faithful single-IFD source form) fall back to decode → re-encode. The
  `associated replace`/`remove` and DICOM paths were unaffected. opentile-go
  bumped v0.38.1 → v0.39.0. (The OME-TIFF *reader* in opentile-go still can't
  decode LZW / multi-strip associated images on read-back — a separate
  limitation; the bytes written are faithful.)

### Added

- **DICOM is now a transform target.** `convert --to dicom --factor N`,
  `downsample --factor N <dicom>` (format-preserving), and `crop <dicom>`
  (re-encode, plus `--lossless` verbatim-L0 frame-copy) emit a reduced/cropped
  DICOM-WSM pyramid. Implemented via a new `internal/derivedsource` adapter that
  presents a derived pyramid as a `source.Source` to the existing
  `dicomwriter.WritePyramid`; re-encoded levels are JPEG-baseline (no JP2K/HTJ2K
  encoder yet). Output `-o` is a pyramid **directory** (as `convert --to dicom`
  already is). The tile re-encode runs on a **worker pool** (`--jobs`), and a
  `crop`'s **thumbnail is regenerated** from the crop region rather than carrying
  the stale whole-slide thumbnail. dciodvfy-validated. (Survey A1.)

- **CI now covers the DICOM read + write/transform surface.** The
  `-tags integration` end-to-end suite runs in CI (previously local-only), and
  `wsilabs/wsi-fixtures` **v5** adds `dicom.tar` (3DHISTECH JP2K/HTJ2K under CC0,
  scan_621 Grundium under CC-BY-4.0) so the DICOM tests execute instead of
  skipping. (Survey D1, D2.)

- Experimental `convert --to dicom` — **DICOM-WSI writer, Phase 0 spike.** Emits
  one conformant DICOM VL Whole Slide Microscopy (WSM) **VOLUME** instance from a
  **DICOM source**: the source's compressed JPEG frames are copied **verbatim**
  (byte-identical, no decode/re-encode) and re-encapsulated as TILED_FULL
  multi-frame PixelData. One pyramid level per invocation (`--level`, default
  `0` = full resolution). Validated with David Clunie's `dciodvfy`
  (dicom3tools) — **0 errors** on both full-resolution (L0, 65536², 16384
  frames) and reduced (L2) instances — and round-trips through opentile-go
  (read back as `Format: dicom`, frames byte-identical to source). New
  `make dicom-validate` target emits + validates against the Grundium fixture
  (needs `dciodvfy` on PATH, `DCIODVFY=` override; gated on `WSI_TOOLS_TESTDIR`).
  Built on `github.com/suyashkumar/dicom` (pure Go, promoted to a direct dep).
  **Phase 1, first slice:** `convert --to dicom` now also accepts a **non-DICOM
  source** (SVS etc.) and emits ONE conformant WSM VOLUME instance from a single
  pyramid level (`--level`, default `0`). The source level's JPEG-baseline tiles
  are copied **verbatim** (no decode/re-encode); non-JPEG codecs (JPEG 2000 etc.)
  error clearly (`Phase 1 supports JPEG-baseline tile-copy only`). The writer
  inspects the first tile's JPEG markers (Adobe APP14 ColorTransform + chroma
  subsampling) and sets `PhotometricInterpretation` to match — **RGB** for the
  classic Aperio APP14 raw-RGB variant (which CMU-1-Small-Region.svs uses),
  `YBR_FULL_422` for subsampled YCbCr, `YBR_FULL` for 4:4:4 YCbCr. The source's
  embedded ICC profile is carried through when present, or a canonical **sRGB**
  profile is synthesized when absent (CMU SVS has none), satisfying DICOM's
  Type 1C `ICCProfile` requirement for color. Validated two ways: `dciodvfy`
  reports **0 errors** on the RGB-photometric SVS→DICOM instance (only a benign
  Study-ID DICOMDIR warning), and a **pixel round-trip** test (decode the emitted
  DICOM honoring its photometric, compare to the source's decode) confirms
  byte-identical RGB — the colorspace is correct, not merely structurally valid.
  `make dicom-validate` now exercises both the DICOM→DICOM and SVS→DICOM paths.
  DICOM→DICOM output is unchanged (byte-identical).
  **Phase 1, second slice:** `convert --to dicom` now emits the **full resolution
  pyramid by default**. `convert --to dicom -o <dir> <input>` writes one WSM
  VOLUME instance **per source level** as `<dir>/level-<n>.dcm` (n=0 = full
  resolution) — a classic multi-instance Series: all instances share Study /
  Series / FrameOfReference / DimensionOrganization UIDs, each carries its own
  SOPInstanceUID and `InstanceNumber = level+1` (no Pyramid UID, matching the
  Grundium golden). `--level N` selects the single-instance path (unchanged).
  Directory output is **atomic** — the pyramid is built in a temp sibling
  directory and renamed into place on success; any failure removes the temp dir,
  never leaving a partial pyramid. Per-level **spatial-metadata fix**:
  `PixelSpacing` now scales by each level's downsample factor and
  `ImagedVolumeWidth/Height` is the constant L0-derived physical extent, so the
  pyramid levels co-register (this also fixes a latent bug in the single-level
  non-L0 path, which previously emitted base-MPP spacing and a shrunken extent).
  `dciodvfy` reports **0 errors** on **every** level of the Grundium full pyramid
  (L0/L1/L2) and on the SVS instance; `make dicom-validate` now emits + validates
  the whole pyramid.
  **Phase 1, third slice:** `convert --to dicom` now also accepts **JPEG 2000**
  sources (previously JPEG-baseline only; other codecs errored). The source
  level's raw J2K codestream is tile-copied **verbatim** (no decode/re-encode),
  on both the single-instance and full-pyramid paths. The transfer syntax is
  **reversibility-driven**: a reversible/lossless source emits `1.2.840.10008.1.2.4.90`
  (JPEG 2000 Lossless Only) with `LossyImageCompression "00"` (ratio/method
  omitted); an irreversible/lossy source emits `1.2.840.10008.1.2.4.91`
  (JPEG 2000) with `LossyImageCompression "01"` + method `ISO_15444_1`. A new
  `jp2kmeta` parser reads the codestream's SIZ/COD markers to derive
  `PhotometricInterpretation` — **RGB** (no multi-component transform),
  `YBR_ICT` / `YBR_RCT` (irreversible / reversible MCT), or **MONOCHROME2**
  (1 component). `dciodvfy` reports **0 errors** on **every** level of the
  JP2K-33003-1.svs full pyramid (RGB / `.91` / lossy) and a pixel round-trip
  confirms the RGB path is color-correct. Also fixes a general
  **DS-VR PixelSpacing length** bug (new `formatDS` helper): non-power-of-2
  level ratios combined with a non-round MPP previously produced 21-char
  `PixelSpacing` values that exceeded DICOM's DS VR 16-char limit and `dciodvfy`
  rejected; values are now formatted to fit (Grundium/SVS output unchanged, their
  values were already short). **Honestly stated limitation:** the `YBR_ICT` /
  `YBR_RCT` (MCT=1) and `.90` / lossless branches are **unit-tested but not yet
  e2e-validated** (no MCT=1 / lossless JP2K fixture); >8-bit JP2K and `.jp2`-boxed
  inputs remain out of scope.
  **Phase 2 — associated images:** `convert --to dicom -o <dir> <input>`
  (full-pyramid mode) now also emits the slide's **associated images**
  (label/overview/thumbnail, and macro→overview) as **single-frame WSM
  instances in the same Series** — one per image at `<dir>/<type>.dcm` (e.g.
  `label.dcm`, `overview.dcm`, `thumbnail.dcm`), sharing the
  Study/Series/FrameOfReference UIDs and continuing `InstanceNumber` after the
  levels. Each image's whole frame is tile-copied **verbatim** (JPEG or JPEG
  2000); `ImageType[2]` is set per type (`LABEL`/`OVERVIEW`/`THUMBNAIL`) and
  `SpecimenLabelInImage` per type (YES for label/overview, NO for thumbnail),
  with the **SlideLabel module** emitted (empty/anonymous `LabelText` +
  `BarcodeValue`) for label/overview. **Default-on**, skipped by
  `--no-associated`; `--level N` (single-instance) mode emits no associated
  images. Associated images whose codec is neither JPEG nor JPEG 2000 (e.g. an
  **LZW label**, as in CMU-1-Small-Region.svs) are **skipped with a logged
  warning** — no file left behind, the pyramid still completes. `dciodvfy`
  reports **0 errors** including the associated instances; `make dicom-validate`
  now validates every `<dir>/*.dcm`. Still out of scope: the golden's rotated
  label `ImageOrientationSlide` / faithful label `PixelSpacing`, and HTJ2K /
  16-bit / `.jp2`-boxed associated images.

  **Phase 2 follow-on — associated transcode:** associated images whose codec is
  **not** a DICOM transfer syntax (e.g. the **LZW label** on every Aperio SVS —
  the clinically important barcode) are no longer skipped. They are now
  **decoded and stored as uncompressed native DICOM** instances (Explicit VR
  Little Endian, VR `OB`, `LossyImageCompression "00"` — lossless, so the
  barcode stays scannable); JPEG / JPEG 2000 associated images still tile-copy
  verbatim-encapsulated. Decoding is delegated to **opentile-go v0.38.1**
  (`AssociatedImage.Decode`, GH opentile-go#20), so wsitools' former
  TIFF-reparse workaround in `extract` is deleted. The emitted `label.dcm`
  pixel-round-trips byte-identically to the source label decode and passes
  `dciodvfy` (0 errors); `make dicom-validate` now emits the full SVS pyramid so
  the native label is validated too. (Two bugs surfaced and were fixed: the
  writer must use VR `OB` not `OW` for 8-bit native pixel data — `OW` makes a
  conformant reader interpret it as 16-bit and collapse RGB to grayscale; and
  opentile-go#21 fixed the reader's native-RGB associated decode, where an
  even-length pad byte had broken `SamplesPerPixel` inference.)

## [0.22.0] — 2026-06-07

### Added

- Associated-image editing extended to **COG-WSI** — `label/macro/thumbnail/overview remove` and `replace` (all types) via `cogwsiwriter` re-finalize. Pyramid tile bytes are copied verbatim (no re-encode); all other associated images and MPP/magnification/ICC are preserved — only the target image changes.
- Associated-image editing extended to **OME-TIFF** (remove + replace, all types) via `streamwriter` rebuild — **lossy**: rebuilds the file and regenerates a minimal OME-XML (instrument/acquisition/channel/vendor `OriginalMetadata` and pyramid-resolution annotations not preserved; pyramid pixels, geometry/MPP/magnification, ICC, and the other associated images are). Always-on runtime warning on every OME-TIFF edit. Associated replacements are **JPEG-only** (opentile-go's OME-TIFF reader can only decode JPEG/uncompressed associated images; LZW/Deflate would be unreadable). wsitools' OME-TIFF support is rudimentary — use [Bio-Formats](https://www.openmicroscopy.org/bio-formats/) for serious OME-TIFF work; see [docs/ome-tiff-limitations.md](docs/ome-tiff-limitations.md). **This completes associated-image editing across all four editable formats: SVS, generic-TIFF, COG-WSI, and OME-TIFF.**

### Changed

- opentile-go bumped to **v0.37.0** — JPEG 2000 decode is now optional. Build
  with `-tags nojp2k` to drop the OpenJPEG dependency; **libjpeg-turbo is now the
  only required codec library**. See [docs/INSTALL.md](docs/INSTALL.md) for a
  JPEG-only minimal install. JPEG 2000 is a legacy Aperio codec, no longer
  marketed as required.
- CI: a `Release` workflow now auto-creates the GitHub Release on `v*` tag push,
  with notes pulled from the matching `CHANGELOG.md` section and the title from
  the annotated tag's subject (notes-only; no binary artifacts).

## [0.21.0] — 2026-06-06

### Added

- **Associated-image editing** — four command groups, each with `remove` and
  `replace` subcommands: `label`, `macro`, `thumbnail`, `overview`. Supported
  on SVS and generic-TIFF.
  - `remove` strips the target associated image entirely (label PHI removal);
    works for **every** type on both formats.
  - `replace` swaps it with a new image file. Supported for **all** types on
    generic-TIFF; on **SVS**, only **label** replace is supported today
    (opentile-go reads Aperio thumbnail/macro/overview as abbreviated JPEG, so
    re-encoding those is a Slice-2 item — SVS non-label `replace` errors
    clearly). Replacements carry the reader's classification markers
    (SVS `NewSubfileType=9` for macro/overview; `WSIImageType` private tag for
    generic-TIFF) so a replaced image is read back as the intended type.
  - Pyramid tile bytes are **copied verbatim** (no decode, no re-encode); only
    the tail IFD is rewritten via a prefix-copy + tail-re-emit splice. Output
    contains no recoverable label PHI.
  - Output defaults to `<stem>_relabeled<ext>` next to the input (auto-numbered
    if the path exists); `-o/--output` for an explicit path; `--in-place` for
    atomic overwrite (temp + fsync + rename).
  - `label replace` defaults to **LZW + Predictor 2** (lossless, barcode-safe);
    `macro`/`thumbnail`/`overview replace` default to **JPEG**.
    `--compression {jpeg,lzw,deflate,none}` overrides.
  - `--resize fit|stretch|none` (default `fit`), `--bg RRGGBB` letterbox fill
    (default `F5F5E6`), `--force` to skip the aspect guard,
    `--label-dims WxH` to override target dimensions.
  - OME-TIFF and COG-WSI: planned (Slice 2 — SubIFD-range-aware splice +
    OME-XML sync). Other formats (DICOM, NDPI, Philips, BIF, IFE, Leica)
    are rejected with a pointer to `convert`.
- opentile-go bumped to **v0.36.0** — adds `AssociatedIFDOffset` used by the
  splice engine to locate and excise associated-image IFDs without walking the
  full IFD chain.

### Dependencies

- New: `github.com/hhrutter/lzw` — pure-Go LZW encoder used for
  lossless label replacement (LZW + Predictor 2).

- `convert --factor N` / `--target-mag M` — downsample while converting, for
  `--to svs|tiff|ome-tiff|cog-wsi`, with correctly-scaled MPP (×N) and
  magnification (÷N). `dzi`/`szi` not yet supported.
- `downsample` is now **format-preserving** and works on more sources: it
  reduces SVS, OME-TIFF, generic-TIFF, and COG-WSI slides in place (same
  container in/out, MPP/mag scaled), instead of SVS-only. Sources with no
  matching writer error with a pointer to `convert --to … --factor`. Shares the
  reduction engine (`internal/downscale`) with `convert --factor`.

- Default soft memory limit: wsitools now sets `GOMEMLIMIT` to 75% of
  physical RAM at startup so memory-heavy conversions degrade under GC
  pressure instead of OOM-ing the host. Override with the global
  `--max-memory` flag (e.g. `8000`, `12GiB`, `off`) or the `GOMEMLIMIT`
  environment variable; precedence is `--max-memory` > `GOMEMLIMIT` >
  default. `wsitools doctor` now reports physical RAM and the active soft
  limit with its source.
- `scripts/bench-dzi.sh` now reports peak resident memory (via
  `/usr/bin/time -l`) alongside wall-clock time for both wsitools and
  vips, with a memory ratio column.

### Changed

- **BREAKING — associated-image terminology "kind" → "type"** (aligns with
  opentile-go's `AssociatedImage.Type()`):
  - `extract --kind` is renamed to `extract --type` (no alias — the old flag is
    removed).
  - `info --json` associated-image field `kind` → `type`.
  - `dump-ifds --json` IFD-classification field `kind` → `image_type` (named
    `image_type` rather than `type` to avoid colliding with `--raw`'s existing
    per-tag TIFF `type` field).
- opentile-go upgraded v0.26.0 → v0.31.0. v0.27–v0.29 are internal NDPI
  decode-perf work (pixel-frame cache, cross-format decoder-handle pool,
  ReadRegion allocation elimination); v0.30 adds a per-Slide read-memory
  budget (`OPENTILE_READ_MEMORY_BUDGET`, default 1 GiB) that byte-bounds
  the strip/tile decode caches, lowering peak RSS on wide NDPI slides;
  v0.31 exposes raw TIFF tags cross-format (`Slide.LevelTIFFTags` /
  `AssociatedTIFFTags` / `TIFFDirectoriesOf`, typed `TIFFTag`,
  pixel-pointer-filtered) — the foundation for upcoming metadata
  carry-through. Clean drop-in; no wsitools API changes. Later upgraded
  through v0.33.0 (chroma-subsampling JP2K decode fix; separable Lanczos;
  codec-domain scaled decode for JPEG2000/HTJ2K; `dicom.ListWSMSeries`).
- `downsample` primary reduction is now codec-agnostic: it uses codec-domain
  scaled decode (`DecodeOptions.Scale`) where the source codec supports it and
  falls back to full-decode + box otherwise.
  - **JP2K sources now decode via wavelet resolution-reduction** (opentile-go
    v0.33.0) instead of full-decode + box — faster and sharper, but **output
    pixels are no longer byte-identical** to prior releases for JP2K sources.
  - **Fixes** `downsample --factor 16` on JPEG sources (previously errored with
    `scale=16 (want 1,2,4,8)`).
  - **Adds** `downsample` support for AVIF / WebP / HTJ2K sources (previously
    `unsupported compression`).

## [0.20.0] — 2026-05-29

### Added

- `dump-ifds --raw` — full tiffinfo-style dump of every TIFF tag per
  IFD, with well-known tag names, type names, counts, decoded values,
  and enum interpretation for Compression, PhotometricInterpretation,
  PlanarConfiguration, Predictor, Orientation, ResolutionUnit,
  FillOrder, SampleFormat, ExtraSamples, SubfileType, NewSubfileType.
- `dump-ifds --raw --json` — same content in machine-readable JSON.
- `dump-ifds --raw-full` — disable smart truncation of long arrays,
  ASCII strings, and BYTE/UNDEFINED blobs.

### Changed (internal)

- `internal/source.IFDRecord` gains `ByteOrder` and `Entries` fields.
  The `Entries` slice is populated only by the new `WalkIFDsRaw`
  function; existing `WalkIFDs` callers see no behavior change.
- New `internal/tiff/tagnames.go` provides `TagName`, `TypeName`,
  `TypeSize`, `InterpretEnum` for ~100 well-known TIFF tags.

## [0.19.0] — 2026-05-29

### Changed (infrastructure)

- CI now downloads test fixtures from `wsilabs/wsi-fixtures` and
  runs the previously-`t.Skip`'d integration tests on every push
  and PR. Catches per-platform regressions (e.g. the v0.17 Windows
  linkage issue) before tagging.

### Internal

- New `.github/workflows/ci.yml` step downloads + verifies fixture
  SHA-256.
- New `.github/fixtures.sha256` pins expected hashes.
- New sibling repo `wsilabs/wsi-fixtures` hosts the initial corpus:
  CMU-1-Small-Region.svs (Aperio SVS) and CMU-1.ndpi (Hamamatsu
  NDPI). Both CC0; license + provenance artifacts alongside each
  binary; release tagged v1 with per-format tarballs.

### Deferred

- Per-format CI coverage beyond NDPI + SVS (Philips, OME-TIFF, BIF,
  IFE, SCN, MRXS, DICOM, SZI, generic-TIFF, COG-WSI). Audit + add
  incrementally.
- Hamamatsu-1.ndpi (6.43 GB) exceeds GitHub's 2 GB per-file release
  asset limit; chunked-upload or external-host scheme deferred.
- `make bench-dzi` as a CI gate (needs libvips in runner image).

## [0.18.0] — 2026-05-28

### Fixed

- `convert --to dzi|szi` now exits cleanly on SIGINT (Ctrl-C).
  Previously the descent stage's channel send blocked indefinitely
  once encoder workers canceled on `ctx.Done()` — the test
  `TestConvertDZICtxCancel` had to be `t.Skip`'d in v0.17 because
  of this. Fixed by adding a `ctx` field to the level builders and
  making `emitRow`'s channel send selectable on `ctx.Done()`.
  Process exit after SIGINT now happens in ~100-500 ms, bounded
  only by the slowest encoder worker finishing its current cgo
  encode call.

- `TestConvertDZICtxCancel` re-enabled.

## [0.17.0] — 2026-05-28

### Performance

`convert --to dzi|szi` rewritten from scratch as a pyramid-descent
generator. The v0.16 path was unusable on real WSI sources (NDPI
sources timed out at 5 minutes in CI, took 35 minutes for a full
run). v0.17 is competitive with libvips `dzsave`:

```
fixture                          wsitools(s)   libvips(s)   ratio
------------------------------------------------------------------
CMU-1-Small-Region.svs                  0.06         0.14   0.43x
CMU-1.ndpi   (51200×38144)             14.25        17.23   0.83x
OS-2.ndpi    (126976×73728)           164.23        84.11   1.95x
```

CMU-1.ndpi went from 35 minutes (v0.16) → 14 seconds (v0.17),
~150× faster, and is now faster than libvips. The previously-skipped
`TestConvertNDPIToDZI` / `TestConvertNDPIToSZI` integration tests
re-enabled with 120s budgets and pass.

### Architectural changes

- **Single ScaledStrips iterator** at the largest DZI level reads
  the source once. Previous v0.17 attempt opened one iterator per
  DZI level, re-decoding the source for each — was scrapped (see
  the failed-attempt memory note).
- **Pyramid-descent cascade** with box-filter 2× downsample between
  DZI levels. Each level holds a rolling 3-strip buffer for tile
  overlap; tiles emit as the buffer rotates.
- **Parallel JPEG encoder pool** (sized by `--workers`, default
  GOMAXPROCS) calls libjpeg-turbo via the reorganized
  `internal/codec/jpeg`. Single serialized sink-drain goroutine
  satisfies SZI's `archive/zip.Writer` non-concurrent-safety.
- **sync.Pool of RGB tile buffers** to reduce GC pressure on large
  pyramids (~190K tile-buffers on OS-2.ndpi).
- **3-byte RGB throughout** the cascade (no alpha). opentile-go
  emits RGB; libjpeg-turbo takes RGB; the v0.17-first-attempt's
  `*image.RGBA` was pure overhead.
- **Top-of-cascade resample kernel = Nearest**. At the top, source
  size equals output size — no scaling needed. The default Lanczos
  was burning ~80% CPU on identity scale (found by profiling). Box
  is used for the in-process downsample cascade.

### Changed (BREAKING bytes; pixels equivalent)

- All `--codec jpeg` outputs (DZI, SZI, TIFF, OME-TIFF, **and SVS**)
  now emit vanilla YCbCr+4:2:0 JPEGs with embedded DQT/DHT tables.
  Previously the codec emitted Aperio's APP14 + raw-RGB format on
  every container — correct for SVS-shaped output read by
  APP14-aware decoders (openslide, libjpeg-turbo); incorrect for
  the rest, which silently produced hue-rotated images in stdlib
  + browser decoders.
- New wsitools-produced SVS output matches Grundium's
  third-party-SVS convention (vanilla JPEG with "Aperio" prefix
  in ImageDescription for detection). Every consumer reads both;
  no functional regression.

### Internal

- `internal/codec/jpeg/` rewritten: Factory now produces vanilla
  YCbCr JPEGs. New `EncodeStandalone` entry point used by the DZI
  encoder pool.
- `internal/codec/aperioapp14/` new package containing the
  preserved Aperio APP14 encoder as a direct type (not
  Factory-registered). Zero current callers; preserved for
  forensic emulation.
- New `--cpu-profile <file>` global flag for diagnostic profiling.
- `scripts/bench-dzi.sh` + `make bench-dzi` target for ongoing
  libvips comparison.

### Test changes

- `TestConvertNDPIToDZI` and `TestConvertNDPIToSZI` re-enabled
  (were `t.Skip`'d in v0.16). Run in ~20s under the 120s budget.
- `TestConvertDZICtxCancel` `t.Skip`'d for v0.17 — the pipeline
  doesn't unwind cleanly on SIGINT mid-flight because emitRow's
  channel send is not selectable on ctx.Done(). v0.18 will redesign.

### Deferred to v0.18

- **OS-2.ndpi residual ~2× gap to libvips.** Profile shows 41% of
  CPU in `runtime.cgocall` — libjpeg-turbo per-tile encode overhead
  dominates. Batched encoder API (`tjCompress2` accepting multiple
  tiles per cgo call) can amortize the call overhead. Separate work.
- **Cooperative shutdown on SIGINT** for in-progress conversions.
  Requires `select`-on-`done` at every channel send in the descent.

## [0.16.2] — 2026-05-26

### Fixed

- `convert --to ome-tiff` from a non-OME source now produces output
  that opentile-go's OME-TIFF reader correctly identifies as OME.
  The L0 ImageDescription is synthesized as a minimal OME-XML 2016-06
  document (single `<Image>` + `<Pixels SizeX/SizeY/SizeC=3/SizeZ=1/SizeT=1>`
  + three `<Channel>` entries + `<TiffData IFD="0">`). Ends with the
  literal `OME>` suffix that drives OME detection (mirrors tifffile's
  `is_ome`). PhysicalSizeX/Y emitted from `source.Metadata` when
  available; Creator records wsitools provenance.
- Renamed `buildSVSL0ExtraTags` → `buildL0ImageDescriptionTag` since
  it now serves both SVS and OME-TIFF L0 ImageDescription emission.

## [0.16.1] — 2026-05-26

### Fixed

- `convert --to svs` from a non-SVS source now produces output that
  opentile-go's SVS reader (and tifffile, openslide) correctly
  identifies as SVS. Two issues addressed:
  - L0 ImageDescription is synthesized with an Aperio-shaped header
    (`Aperio Image, wsitools/<ver> (from <source>)`) so the literal
    `Aperio` prefix that drives SVS detection is present. MPP and
    AppMag are surfaced from `source.Metadata` when available.
    Matches the third-party-vendor convention used by Grundium and
    others (`Aperio Image, <vendor>`).
  - Pyramid IFDs now emit `NewSubfileType=0` on all levels (was `1`
    on L1+). Aperio's SVS convention is no reduced-res bit on
    pyramid pages; tifffile's `_series_svs` algorithm terminates the
    baseline walk at the first reduced-res IFD, so the old layout
    caused intermediate pyramid levels to be misclassified as
    Label/Macro and the reader to error.

### Known still-broken

- `convert --to ome-tiff` from a non-OME source produces output that
  opentile-go reads as generic-tiff (no OME-XML synthesis). Tracked
  for v0.16.2.

## [0.16.0] — 2026-05-26

### BREAKING

- `transcode` subcommand removed. Use `convert --to <target>` with
  the same `--codec` / `--quality` / `--workers` flags.
  Migration is mechanical:
  - `wsitools transcode --container svs --codec jpeg IN OUT`
    → `wsitools convert --to svs --codec jpeg IN OUT`
  - `wsitools transcode --container tiff --codec webp IN OUT`
    → `wsitools convert --to tiff --codec webp IN OUT`

### Added

- `convert --to dzi` — DeepZoom pyramid output for OpenSeadragon
  and IIIF consumers. Defaults: 256×256 tiles, 1px overlap,
  JPEG Q=85.
- `convert --to szi` — Smart Zoom Image output: DZI pyramid wrapped
  in an uncompressed-stored ZIP archive with optional
  `scan-properties.xml` populated from source metadata.
- `convert --to {svs,tiff,ome-tiff}` — re-encode targets that
  subsume the former `transcode` flows.
- Tile-copy fast path now applies to `--to svs`, `--to tiff`,
  `--to ome-tiff` when no `--codec` is specified and the source is
  natively-tiled. Previously this was a cog-wsi-only optimization.

### Internal

- `internal/dzi/` — pure-Go DZI writer (manifest + tile tree +
  level math). No cgo dependency.
- `internal/szi/` — SZI writer wrapping `internal/dzi` with an
  `archive/zip` store-method central directory.

### Deferred to v0.17

- ScaledStrips iterator (opentile-go v0.26) wired into the convert
  pipeline.
- libvips `dzsave` performance-comparison benchmark harness.

### Deferred indefinitely

- `--to dicom-wsi` — separate writer; tracked on roadmap.
- Narrow tile-copy path for DZI / SZI when `--dzi-overlap 0` +
  matching geometry + matching codec.

## [0.15.0] — 2026-05-25

### Added

- NDPI, OME-OneFrame, and Leica SCN (single-image) slides are now
  supported across all CLI subcommands (info, transcode, downsample,
  convert, hash, extract, dump-ifds, region). opentile-go synthesizes
  tile geometry from striped MCU streams (NDPI) and single-frame OME
  (OME-OneFrame); wsitools' tile-pipeline now operates on
  opentile-go-tiled output verbatim.

### Changed

- Dropped the "v0.2 sanity gate" in `internal/source/opentile.go`
  that rejected NDPI / OME-OneFrame / Leica-SCN. Stale since
  opentile-go v0.14+ began synthesizing tile geometry.
- `ErrUnsupportedFormat`'s message updated to drop the "v0.2"
  version marker; the sentinel remains for genuinely-unsupported
  future formats.

### Bit-exact tile-copy caveat (convert)

`convert --to cog-wsi` from natively-tiled sources (SVS, Philips,
OME-tiled, BIF, IFE, generic-TIFF, COG-WSI, SZI, single-image
Leica-SCN) continues to produce bit-exact tile-copy COG-WSI output
— the source's compressed tile bytes appear verbatim in the
destination.

From striped sources (NDPI, OME-OneFrame), the COG-WSI output
contains opentile-go's synthesized JPEG tile bytes. These bytes
decode to the same pixels as the source region and are
deterministic (same input → same output), but they are NOT the
source's on-disk bytes (NDPI / OneFrame source files don't carry
tile bytes — they carry strip bytes).

### Out of scope (deferred)

- Multi-channel fluorescence Leica SCN
  (Leica-Fluorescence-1.scn). transcode/downsample assume RGB
  channels; multi-channel handling is a future release.
- Multi-image OME-TIFF where multiple `<Image>` series each carry
  their own pyramid. `info` shows image 0 only.

### Unchanged

- All other CLI surfaces (region, transcode/downsample/convert
  on natively-tiled sources, etc.).
- Output bytes from natively-tiled-source operations — same bytes
  as v0.14.

## [0.14.0] — 2026-05-25

### Added

- `wsitools info` now includes a per-level codec quality summary
  alongside compression. JPEG levels show estimated Q value +
  chroma subsampling (4:4:4 / 4:2:2 / 4:2:0). JPEG 2000 levels show
  reversible/irreversible transform + layer count. WebP levels show
  lossless flag + estimated Q. Lossless codecs (LZW/Deflate/None)
  surface as "lossless". Other codecs (AVIF, JPEG XL, HTJ2K)
  currently surface compression only; quality inspectors land in
  future releases without info-command changes.
- New `cmd/wsitools/quality/` package with pluggable Inspector
  interface and per-codec subpackages: `quality/jpeg`,
  `quality/jpeg2000`, `quality/webp`. New codecs register via
  `quality.Register` in their init().

### Changed

- Dropped `-tags nohtj2k` from `Makefile`'s default `build` /
  `install` targets. Local builds now exercise the full htj2k cgo
  path against openjph (`brew install openjph` on macOS). Opt-out
  with `go build -tags nohtj2k ./cmd/wsitools` if needed.

### Unchanged

- All other CLI surfaces (transcode, downsample, convert, dump-ifds,
  extract, hash, doctor, version, region).
- Output bytes from `transcode` / `downsample` / `convert` — same
  bytes as v0.13.

## [0.13.0] — 2026-05-25

### Added

- `wsitools region` subcommand — extract a rectangular pixel region
  from a slide at a chosen pyramid level and write as PNG.

  Flags:
  - `--level N` (required) — pyramid level index.
  - `--rect X,Y,W,H` OR `--x X --y Y --w W --h H` (mutually
    exclusive; one form required).
  - `--image N` (default 0) — for multi-image OME-TIFF.
  - `--format rgb|rgba` (default rgb).
  - `-o, --output PATH` (required) — PNG output path.
  - `-f, --force` — overwrite existing output file.

  Out-of-bounds regions are white-filled per opentile-go v0.25's
  ReadRegion semantics.

  Examples:

      wsitools region --level 0 --rect 1000,1000,512,512 -o patch.png slide.svs
      wsitools region --level 2 --x 0 --y 0 --w 512 --h 512 -o thumb.png slide.svs

### Dependencies

- Bumped `github.com/wsilabs/opentile-go` to v0.25.0 (adds the
  `ReadRegion` family the new subcommand consumes).

### Unchanged

- All other CLI surfaces (transcode, downsample, convert, info,
  dump-ifds, extract, hash, doctor, version).
- Output bytes from existing commands — pixel-identical to v0.12
  (verified via `make goldens-byte-stable`).

## [0.12.0] — 2026-05-25

Adopts opentile-go v0.24.0 (Level value-type + DecodedTile). No
behavior change for end-users; this is an internal type migration.

### Dependencies

- Bumped `github.com/wsilabs/opentile-go` to v0.24.0 (BREAKING
  upstream: Level/Image interfaces → value-type structs; tile reads
  moved to *Slide methods).

### Changed (internal)

- Every `slide.Levels()[i].Tile(...)` migrated to
  `slide.RawTile(i, ...)`. Every Level field access migrated from
  method call to struct field. CLI surface unchanged.

### Unchanged

- All CLI surfaces (transcode, downsample, convert, info, dump-ifds,
  extract, hash, doctor, version).
- Output bytes — pixel-identical to v0.11 (verified via
  `make goldens-byte-stable`).

## [0.11.0] — 2026-05-24

Migrates to opentile-go v0.23.0's new `*Slide` API. No behavior change
for end-users; this is an internal type migration. CLI surface
unchanged.

### Dependencies

- Bumped `github.com/wsilabs/opentile-go` to v0.23.0 (BREAKING upstream:
  `opentile.Tiler` interface replaced by `*opentile.Slide` struct).

### Changed (internal)

- Every `opentile.OpenTiler(...)` call site migrated to
  `opentile.OpenFile(...)`. Every `opentile.Tiler` typed variable
  migrated to `*opentile.Slide`. Method-call shape preserved exactly.

### Unchanged

- All CLI surfaces (transcode, downsample, convert, info, dump-ifds,
  extract, hash, doctor, version).
- Output bytes — pixel-identical AND byte-identical to v0.10 (verified
  via `make goldens-byte-stable`).

## [0.10.0] — 2026-05-24

Deterministic tile-write order. `transcode` + `downsample` + `convert`
output is now byte-identical across runs and CPU counts. Adds a
pluggable tile-order strategy (RowMajor default; HilbertCurve, Morton
available on permissive formats; SVS strict row-major).

### Added

- New `--tile-order={row-major|hilbert|morton}` CLI flag on transcode,
  downsample, convert. Format-validated: SVS accepts row-major only;
  COG-WSI, generic-TIFF, OME-TIFF accept all three.
- `internal/tiff/tileorder` package: OrderStrategy interface, RowMajor,
  HilbertCurve, Morton, ByName registry.
- Reorder buffer in streamwriter Sink (bounded; back-pressures workers
  when full).
- cogwsiwriter finalize pass consults the strategy for write order.
- `make goldens-byte-stable` Makefile target asserting deterministic
  output across GOMAXPROCS.

### Changed

- Output bytes are now stable run-to-run. Existing pre-v0.10 file SHAs
  in `docs/superpowers/golden-masters-v0.6.0-transcode.txt` are
  historical-only; see `golden-masters-v0.10.0.txt` for v0.10
  canonical hashes.

### Unchanged

- All CLI surfaces and Go APIs (additive only).
- Default behavior — unflagged invocations produce row-major output as
  before.
- Pixel-equality with v0.9 — only on-disk byte order changes, never
  decoded pixel values.

## [0.9.0] — 2026-05-24

Consumes opentile-go v0.22.0's new `decoder/` and `resample/`
subpackages. Deletes wsitools' own `internal/decoder` +
`internal/resample`; transcode + downsample now source decoders from
opentile-go. No behavior change — transcode + downsample output is
**pixel-identical** to v0.8.1 (verified by `wsitools hash --mode pixel`).
Byte-level file hashes vary run-to-run on both v0.8 and v0.9 due to
wsitools' nondeterministic concurrent tile-writer; the decoded pixel
content is preserved exactly.

### Dependencies

- Bumped `github.com/wsilabs/opentile-go` to v0.22.0.

### Changed (internal)

- Deleted `internal/decoder/` (JPEG + JPEG 2000 decoders moved to
  `github.com/wsilabs/opentile-go/decoder/{jpeg,jpeg2000}`).
- Deleted `internal/resample/` (Lanczos + Box resamplers moved to
  `github.com/wsilabs/opentile-go/resample`).
- transcode.go + downsample.go updated to use the new decoder API
  (registry-based factory lookup; `*decoder.Image` return type instead
  of `[]byte`).
- `cmd/wsitools/main.go` now blank-imports
  `github.com/wsilabs/opentile-go/decoder/all` to register every codec.

### Unchanged

- All command-line surfaces (transcode, downsample, convert, info,
  dump-ifds, extract, hash, doctor, version).
- All output formats; decoded pixel content pixel-identical to v0.8.1.
- `internal/codec/` (encoders) unchanged.

### Install

```sh
go install github.com/wsilabs/wsitools/cmd/wsitools@v0.9.0
```

## [0.8.1] — 2026-05-23

Patch release: corrects the embedded `Version` constant. v0.8.0 was
tagged before the version constant was bumped, so the binary shipped
identifying as `0.8.0-dev`. v0.8.1 is the same content with the
constant set to `0.8.1`. Prefer `@v0.8.1` over `@v0.8.0`.

## [0.8.0] — 2026-05-23

Relocation release: repository moved from `github.com/cornish/wsitools`
to `github.com/wsilabs/wsitools` under the new WSILabs GitHub org. No
behavior change; this release exists so consumers can update their
module path:

```diff
- github.com/cornish/wsitools
+ github.com/wsilabs/wsitools
```

The old path continues to redirect at the HTTPS layer for existing
clones, but Go module consumers must update their `go.mod` and import
statements.

### Dependencies

- Upgraded `github.com/wsilabs/opentile-go` to v0.21.0 (also relocated
  from `cornish/opentile-go`).

### Install

```sh
go install github.com/wsilabs/wsitools/cmd/wsitools@v0.8.0
```

## [0.7.0] — 2026-05-21

### Added (user-visible)

- `wsitools info` on COG-WSI files now reports `Format: cog-wsi`
  (was `generic-tiff` in v0.6). Opentile-go's dedicated COG-WSI
  reader honors the `WSIImageType` / `WSILevelIndex` /
  `WSILevelCount` private tags, so pyramid level counts now match
  the source exactly (resolves the level-drop seen in v0.6 on
  Aperio mixed-ratio pyramids re-read through generic-tiff).

### Dependencies

- Upgraded `github.com/cornish/opentile-go` from v0.14.0 to v0.19.0.
  Brings dedicated COG-WSI reader (closes upstream issues #5 + #6)
  plus integer-multiple ratio acceptance in the generic-TIFF pyramid
  classifier. One internal-API change followed (`opentile.AssociatedImage.Kind()`
  → `Type()`); call sites in `internal/source` and `cmd/wsitools`
  updated.

### Changed (internal)

- **TIFF core extraction.** Shared byte-emission primitives moved from
  `internal/wsiwriter` and `internal/cogwsi` into a new
  `internal/tiff` package (TIFF type constants, tag IDs, WSI tag IDs,
  EntryBuilder, WriteHeader, JPEGTables helpers, BigTIFF auto-promote,
  PatchUint32/64, RawTag/AddRaw, Compression value constants).
- **Writer packages reorganized:**
  - `internal/cogwsi` → `internal/tiff/cogwsiwriter` (same API surface,
    now consumes `internal/tiff` primitives).
  - `internal/wsiwriter` → `internal/tiff/streamwriter` (new public
    API: `Options` struct instead of `WithXxx` functional Options,
    `AddStripped` instead of `AddAssociated`, `ExtraTags []tiff.RawTag`
    on `LevelSpec` and `StrippedSpec` for caller-supplied tags).
- **SVS-shape tags moved caller-side.** The Aperio-specific
  `WithLayout(LayoutSVS)` mode was removed from the writer. transcode
  now assembles Aperio `ImageDescription` + `NewSubfileType=9` macro
  marker as `[]tiff.RawTag` and passes via `ExtraTags`. See
  `cmd/wsitools/svs_tags.go`.
- **Aperio ImageDescription parser moved caller-side.** `ParseImageDescription`
  + `MutateForDownsample` + `AperioDescription.Encode` moved from
  `internal/wsiwriter/svs.go` to `cmd/wsitools/svs_imagedesc.go`.
- **Codec interface simplified.** `Encoder.ExtraTIFFTags()` removed (no
  codec used it). Codecs now import `internal/tiff` instead of
  `internal/wsiwriter`.
- **`internal/wsiwriter` deleted.**

### Compatibility notes

- All three commands (`transcode`, `downsample`, `convert`) produce
  files that are functionally equivalent to v0.6.0 output for the
  same inputs and flags: identical image dimensions, tile geometry,
  tag set, MPP, magnification, ImageDescription, JPEGTables, and
  per-tile compressed bytes (verified by per-tile SHA-256 on the CMU
  fixture: 133/133 tile/strip bytes byte-identical).
- File hashes differ at the byte level due to internal layout
  reordering (the wsiwriter interleaved IFD writes with tile writes;
  streamwriter emits all IFDs + external arrays at the end of the
  file, matching the canonical Aperio SVS layout). All consumers
  tested (`tiffinfo`, `wsitools info`, opentile-go's SVS + generic
  readers) treat the outputs as identical SVS / generic-TIFF files.
- COG-WSI output (from `convert`) is byte-identical to v0.6.0 except
  for the embedded `WSIToolsVersion` tag value (now `0.7.0` instead
  of `0.6.0-dev`). All other bytes match.

## [0.6.0] — 2026-05-20

### Added

- New `wsitools convert` command for lossless, bit-exact tile-copy
  conversion between WSI containers. v0.6 target: `--to cog-wsi`.
  Compressed tile bytes are copied verbatim from source — no decode,
  no re-encode. Associated images (label/macro/thumbnail/overview)
  are passed through with their original compression.
  - Supported source formats: SVS, Philips-TIFF, OME-TIFF (tiled),
    BIF, IFE, generic-TIFF. NDPI / Leica SCN / OME-OneFrame return
    `ErrUnsupportedFormat`.
  - Flags: `--to cog-wsi` (required), `-o/--output` (required),
    `-f/--force`, `--bigtiff auto|on|off` (default `auto`),
    `--no-associated`.
- New COG-WSI v0.1 format specification — extension of GeoTIFF
  Cloud Optimized TIFF with WSI extension tags and an
  associated-image tail section. Defines layout, ghost area,
  pyramid + associated IFD requirements, and conformance rules.
  See `docs/superpowers/specs/2026-05-20-cog-wsi-format.md`.
- New `internal/cogwsi` writer package implementing the COG-WSI
  format using a per-level spool staging strategy.
- New private TIFF tag IDs reserved by wsitools: `WSIMPPX`=65085,
  `WSIMPPY`=65086, `WSIMagnification`=65087 (all DOUBLE).

## [0.5.0] — 2026-05-10

Project rename: `wsi-tools` → `wsitools`. Drops the hyphen everywhere
the project's identity is exposed (module path, repo URL, binary name,
CLI invocation, README/docs prose). Output files are bit-identical to
v0.4 — the ImageDescription provenance string still emits
`wsi-tools/<version>` and will swap in v0.5.1 once opentile-go v0.14.1
ships a parser that accepts both prefixes.

### Breaking (install path + binary name)

- Module path: `github.com/cornish/wsi-tools` → `github.com/wsilabs/wsitools`.
- Repo URL: `cornish/wsi-tools` → `wsilabs/wsitools` (GitHub auto-redirects old URLs).
- Binary name: `wsi-tools` → `wsitools`.
- Install: `go install github.com/wsilabs/wsitools/cmd/wsitools@latest`.

### Unchanged

- Every command and flag works identically.
- Output file format is unchanged. Slides written by v0.5.0 are
  byte-equivalent to slides written by v0.4 at the same options.
- The `WSI*` private TIFF tag namespace (65080–65084) keeps its
  current names and values.
- Historical specs/plans under `docs/superpowers/` and CHANGELOG
  entries v0.1.0–v0.4.1 retain their original "wsi-tools" prose as
  time-capsule artifacts.
- Existing v0.1.0–v0.4.1 binaries continue to work; the rename only
  affects new installs from `@latest`.

### Queued for v0.5.1

- ImageDescription provenance prefix swap from `wsi-tools/<version>`
  to `wsitools/<version>`, coordinated with an opentile-go v0.14.1
  patch that accepts both prefixes.

## [0.4.0] — 2026-05-09

Inspection-utilities milestone. Adds four read-side CLI utilities —
`info`, `dump-ifds`, `extract`, `hash` — analogs of openslide-tools and
slim tiffinfo. Plus a shared `internal/cliout` package for text/JSON
dual rendering, and a top-level `docs/roadmap.md` tracking the full
utilities roadmap.

### Added

- **`wsi-tools info <file>`** — slide summary: file size, format,
  scanner metadata (make/model/software/datetime/MPP/magnification),
  pyramid levels with dimensions+tile size+compression per level, and
  associated images. `--json` emits a structured object.
- **`wsi-tools dump-ifds <file>`** — format-aware per-IFD layout dump.
  Walks every IFD in file order (ClassicTIFF + BigTIFF, main chain +
  SubIFDs), cross-references each against opentile-go's classifier
  (pyramid L0/L1/.../label/macro/thumbnail/overview/probability/map),
  and reports any wsi-tools private tags (65080–65084) present. Not a
  full tiffinfo replacement — does not dump every TIFF tag. A `--raw`
  expansion is reserved for batch 2.
- **`wsi-tools extract --kind <k> -o <path> <file>`** — save an
  associated image (label/macro/thumbnail/overview) as PNG (default) or
  JPEG. When `--format jpeg` and source is already JPEG, bytes pass
  through verbatim. PNG path decodes via `internal/decoder` (jpeg or
  jpeg2000) or `golang.org/x/image/tiff` (lzw/deflate/none).
- **`wsi-tools hash <file>`** — content hash. `--mode file` (default):
  SHA-256 of file bytes, `sha256sum` equivalent. `--mode pixel`:
  SHA-256 of L0 tiles decoded to RGB in raster order, stable across
  re-encode. Output prefix names the algorithm (`sha256:` vs
  `sha256-pixel:`) so any future algorithm change can use a different
  prefix. Not byte-for-byte compatible with openslide-quickhash1.
- **`internal/cliout`** — shared text/JSON dual-rendering helpers:
  `RegisterJSONFlag`, `Render`, `JSON`. Used by all four batch-1
  utilities to avoid per-subcommand format-flag boilerplate.
- **`internal/source.WalkIFDs`** — TIFF IFD walker (ClassicTIFF +
  BigTIFF, main chain + SubIFDs from tag 330) returning per-IFD
  records with the tags `dump-ifds` needs.
- **`docs/roadmap.md`** — durable record of the full utilities roadmap
  (batch 1, batch 2, batch 3, and larger items: dzsave, tile-server,
  DICOM-WSI conversion).

## [0.3.1] — 2026-05-08

Patch release. Fixes the v0.3.0 Windows build: `internal/codec/all`
imported the htj2k codec unconditionally, but Windows CI builds with
`-tags nohtj2k` (OpenJPH isn't packaged for msys2) and the dangling
import broke compilation. Same fix unblocks any `-tags no<codec>`
slim binary on any platform. macOS and Linux runtime behavior is
unchanged.

### Fixed

- **`internal/codec/all` build tags** — split into one file per
  optional codec, each behind its matching `!no<name>` constraint
  (`!noavif`, `!nowebp`, `!nojxl`, `!nohtj2k`). Always-on `jpeg`
  stays in `all.go`. Verified building under default tags AND
  `-tags 'nohtj2k noavif nowebp nojxl'` (every optional codec
  disabled). `wsi-tools doctor` correctly omits any disabled codec
  from the registered-codecs list.

## [0.3.0] — 2026-05-08

opentile-go v0.14 alignment. Bumps the upstream dep from v0.12 to
v0.14, claims the new capabilities that bump unlocks (novel-codec
recognition + wsi-tools ImageDescription parsing on re-read), and
migrates the streaming transcode hot path to opentile-go's
allocation-free `TileInto` API with a per-level `sync.Pool` of
tile-sized buffers.

### Added

- **`internal/source.Compression`** gains three new values —
  `CompressionWebP`, `CompressionJPEGXL`, `CompressionHTJ2K` —
  matching opentile-go v0.14's new enum values. AVIF was already
  mapped via the v0.8 `CompressionAVIF` constant.
- **`pipeline.Tile.Release func()`** — optional buffer-pool callback,
  invoked by the consumer between decode and encode. Nil-safe; the
  pipeline package itself stays opaque to the field.
- **opentile-go round-trip integration test for the 4 novel codecs**
  — replaces the prior `tiffinfo` shell-out with assertions on
  `Format()`, `Compression()`, `TileSize()`, and
  `Metadata.AcquisitionDateTime`.

### Changed

- **opentile-go bumped from v0.12 → v0.14.** Both v0.13 (additive
  splice-prefix family on `Level`) and v0.14 (additive Compression
  values + wsi-tools ImageDescription parser) are non-breaking.
- **`internal/source.Level` interface** — `Tile()` removed; replaced
  by `TileMaxSize()` and `TileInto(x, y int, dst []byte) (int, error)`.
  `internal/` is private API; no external callers affected. The
  transcode producer now uses a per-level `sync.Pool`; the downsample
  source loop hoists a single tile-sized buffer above the loop.
- **`cmd/wsi-tools/version.go::Version`** bumped to `0.3.0-dev`. The
  literal `"wsi-tools/0.2.0-dev"` strings in the transcode provenance
  builder and the `WithToolsVersion` writer option are now derived
  from `Version`, not hardcoded.

### Not adopted (intentional)

- `opentile.Level.TilePrefix` / `TileBodyInto` / `SpliceJPEGTile` are
  bandwidth-deduplication helpers for client-server byte-passthrough
  scenarios. wsi-tools' transcode pipeline fully decodes every tile,
  so the splice family offers no benefit. The decision is reversible
  if a future feature (e.g., a streaming HTTP tile server) needs it.

## [0.2.0] — 2026-05-08

The transcode milestone. Adds `wsi-tools transcode` with 4 new codec wrappers, expands source format support to 6 sane TIFF dialects, ships a streaming pyramid pipeline that lifts the v0.1 memory ceiling, and bundles a fix for v0.1 downsample's associated-image IFD-ordering bug.

### Added

- **`wsi-tools transcode`** — re-encode the pyramid tiles in a different compression codec while preserving source tile geometry and metadata. Associated images (label, macro, thumbnail, overview) pass through verbatim.
  - **Codec targets**: `jpegxl` (libjxl, JPEG-XL codestream per tile), `avif` (libavif), `webp` (libwebp), `htj2k` (OpenJPH HTJ2K codestream). Plus the v0.1 `jpeg` codec available as a transcode target for re-encoding at a different quality. **Total: 5 `--codec` values accepted at v0.2.0.**
  - **Source formats**: SVS, Philips-TIFF, OME-TIFF (tiled SubIFD path), BIF (Ventana), IFE (Iris), generic-TIFF. NDPI, OME-OneFrame, and Leica SCN error cleanly with `ErrUnsupportedFormat`.
  - **Streaming end-to-end**: per-tile decode → encode → write, no L0 raster materialization. Memory ceiling drops three orders of magnitude vs. v0.1 downsample (≈ workers × tile_bytes × 2, independent of slide size).
  - **Output container**: SVS-shaped when source is SVS AND codec is `jpeg` (Aperio convention); generic pyramidal TIFF otherwise.
  - **Per-codec quality knobs**: single `--quality 1..100` mapped per-codec; `--codec-opt key=val` for codec-specific tuning (`jxl.distance`, `jxl.effort`, `avif.speed`, `webp.lossless`, etc.).
  - **Per-codec build tags**: `-tags nojxl noavif nowebp nohtj2k` produce slim binaries that skip selected codecs.
- **`internal/source`** — adapter package between the CLI and opentile-go. Encapsulates the sanity gate (NDPI / OME-OneFrame / Leica SCN rejection) and exposes a unified streaming-friendly tile API. The `ReadSourceImageDescription` helper (TIFF tag-270 reader) was promoted from `cmd/wsi-tools/downsample.go` so transcode + downsample share the implementation.
- **`internal/wsiwriter`** — extended with self-describing TIFF tags:
  - `WSIImageType` (private tag 65080, ASCII): one of `pyramid`, `label`, `macro`, `overview`, `thumbnail`, `probability`, `map`, `associated`. Aligns with DICOM-WSI's `ImageType` vocabulary.
  - `WSILevelIndex` (65081, LONG), `WSILevelCount` (65082, LONG): emitted on pyramid IFDs.
  - `WSISourceFormat` (65083, ASCII), `WSIToolsVersion` (65084, ASCII): emitted on L0.
  - Standard TIFF metadata tags now populated from opentile-go's cross-format metadata: 271 Make, 272 Model, 305 Software, 306 DateTime.
  - Documented in `docs/tiff-tags.md` (renamed from `docs/compression-tags.md`).
- **Integration test sweep** (`tests/integration/transcode_test.go`):
  - Per-codec sweep (jpeg + 4 v0.2 codecs) with structural validation via `tiffinfo` for codecs opentile-go doesn't yet decode.
  - Per-source-format sweep across all 6 sane source formats. Includes NDPI + Leica SCN rejection cases.
  - 4.8 GB BigTIFF fixture re-included (v0.1 excluded it for memory reasons; streaming makes it tractable).
- **CI**: macOS workflow installs `jpeg-xl libavif webp openjph` in addition to v0.1's deps. Windows workflow adds `libjxl libavif libwebp` via msys2; OpenJPH is not packaged for msys2 yet, so the Windows build uses `-tags nohtj2k`.

### Fixed

- **`wsi-tools downsample` IFD-ordering bug**: v0.1 wrote `L0, L1, …, LN, thumbnail, label, macro` (pyramid first, all associated at end). opentile-go's SVS classifier (`formats/svs/series.classifyPages`) takes the LAST 2 trailing pages as label/macro, so thumbnail was being misclassified as label and the real label getting reclassified as macro on re-read. v0.2 corrects the ordering to `L0, [thumbnail], L1, …, LN, label, macro` matching Aperio's convention. Verified by `TestDownsample_AssociatedKindRoundTrip`.

### Changed

- **opentile-go bumped from v0.10 → v0.12**. v0.12 renames `FormatPhilips` → `FormatPhilipsTIFF` (`"philips-tiff"`) and `FormatOME` → `FormatOMETIFF` (`"ome-tiff"`), and v0.11 added `FormatLeicaSCN`. wsi-tools now references `opentile.Format*` constants rather than literal strings, insulating future renames.
- `cmd/wsi-tools/downsample.go`'s local `readSourceImageDescription` helper promoted to `internal/source.ReadSourceImageDescription`.

### Deferred to v0.2.x or later

- **`jpegli` codec**: was originally part of v0.2.0 but Homebrew's `jpeg-xl 0.11.2` bottle ships libjxl without `libjpegli` (upstream disables it to avoid libjpeg symbol-conflicts). Defer to v0.2.1+ once we either get an upstream re-enable or stand up a build-from-source path.
- **HEIF, JPEG-LS, JPEG-XR, Basis Universal codecs**: queued for v0.2.x.
- **`jpeg2000` as a transcode target**: decoder is shipped; encoder wrapper is queued for v0.2.x.
- **Streaming retrofit for `downsample`**: v0.2.0 ships streaming for transcode only; downsample still materializes the full L0 raster. v0.2.x.
- **Leica SCN source support**: SCN's multi-image + multi-channel structure requires per-`Image` and per-channel pipeline plumbing not in v0.2.0 scope.
- **Visual-fidelity tests via mini decoders** (read raw tile bytes from opentile-go, decode via the matching codec library): v0.2.x follow-up to validate JPEG-XL / AVIF / WebP / HTJ2K outputs without depending on opentile-go to grow decoders for those compression IDs.
- ~~**opentile-go decoders for JXL / AVIF / WebP / HTJ2K compression tags**~~: **landed in v0.3.0** via opentile-go v0.14's new `Compression` enum values + generic-TIFF tag mappings. opentile-go does not decode the tile bytes (byte-passthrough contract — consumers bring their own codec libraries) but recognizes the compression tags and parses the wsi-tools `ImageDescription`.

## [0.1.0] — 2026-05-07

First release. Ships the `downsample` subcommand end-to-end on Aperio SVS sources.

### Added

- **`wsi-tools downsample`** — produce a lower-magnification copy of an Aperio SVS by an integer power-of-2 factor (default 2 = 40x → 20x). Regenerates the entire pyramid from the new L0; passes through associated images (label, macro, thumbnail, overview) verbatim.
  - Source codecs: JPEG (libjpeg-turbo, with 1/N in-decode fast scale) and JPEG 2000 (OpenJPEG, full decode + 2×2 area average chain).
  - Output: Aperio-shaped SVS (or BigTIFF when predicted output > 2 GiB).
  - Flags: `--factor`, `--target-mag`, `--quality`, `--jobs`, `--bigtiff` (auto), `--force`, `--quiet`, `--verbose`, `--log-level`, `--log-format`.
- **`wsi-tools doctor`** — list registered codecs and required cgo libraries.
- **`wsi-tools version`** — print version + Go runtime info.
- **`internal/wsiwriter`** — pure-Go TIFF / BigTIFF / Aperio-SVS writer with stripped + tiled IFDs, atomic close, abbreviated-JPEG tile mode + per-level `JPEGTables`, and `ImageDescription` mutation for downsample.
- **`internal/codec/jpeg`** — libjpeg-turbo encoder writing raw-RGB-storage JPEGs with the Aperio Adobe APP14 marker (matches what real Aperio scanners emit).
- **`internal/decoder/{jpeg,jpeg2000}`** — libjpeg-turbo + OpenJPEG decoders, with libjpeg-turbo's 1/N fast-scale in-decode path for the JPEG case.
- **`internal/resample`** — 2×2 area-average resampler (pure Go); Lanczos plumbed as a stub returning `ErrNotImplemented` until v0.2.
- **`internal/pipeline`** — worker-pool decode → process → encode plumbing with cancellation via `context.WithCancelCause`, atomic on-disk semantics, and SIGINT/SIGTERM handling at the CLI layer.
- Progress bar (`vbauerster/mpb`) + structured logging (`log/slog`, text or JSON).
- Integration test suite (`-tags integration`) gated by `WSI_TOOLS_TESTDIR`, sweeping the standard opentile-go fixture pool.
- CI: macOS (build + test), Windows (build only). Linux untested but expected to work.

### Known limitations

- v0.1 holds the full L0 raster in memory during pyramid build (≈4.5 GiB at 20x sources, ≈18 GiB at 40x sources). Streaming pyramid build is the headline v0.2 deliverable.
- Lanczos resampler is stubbed; `--factor` rejects non-power-of-2 values at the CLI layer until v0.2.
- libjpeg's default `error_exit` calls `exit(1)` on any libjpeg error; production-grade error recovery requires installing a custom `longjmp`-based handler. Acceptable for v0.1 since input validation happens up front.
- No transcode tool yet — that's the v0.2 milestone, with 11 codec targets (jpegli, JPEG-XL, AVIF, WebP, HEIF, JPEG-LS, JPEG-XR, HTJ2K, Basis Universal, plus jpeg/jpeg2000 baselines).
- SVS sources only. NDPI, Philips, OME-TIFF, BIF, IFE deferred to v0.2+.

### Notes

This is a from-scratch v0 release; no prior version history exists. The implementation plan and design spec live at `docs/superpowers/specs/2026-05-06-wsi-tools-v01-design.md` and `docs/superpowers/plans/2026-05-06-wsi-tools-v01-foundation-and-downsample.md` for posterity.
