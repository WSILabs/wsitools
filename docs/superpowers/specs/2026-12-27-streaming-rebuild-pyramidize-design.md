# Streaming rebuild, pyramidize, and the convert dry run: Design

**Status:** decisions settled with the maintainer on 2026-12-27. Covers
`WSILabs/wsitools#212` (step 2), `WSILabs/wsitools#213` and the dry-run item
of `WSILabs/wsitools#215` (with `WSILabs/wsitools#133`). JPEG XL in DICOM
(`WSILabs/wsitools#214`) has its own note.

## 1. Streaming rebuild (#212, step 2)

A lossless crop copies level 0's tiles as stored and builds the smaller
levels from the region. Today the TIFF-family and DICOM paths decode the
whole region into memory first (`downscale.MaterializeCroppedL0`), which
doesn't scale; #221 refuses a region that won't fit.

**Decided:** build the smaller levels with the retile engine, streaming,
as `convert --to ife --lossless` already does: level 0 is written as
stored, and the engine computes it only to feed the box descent
(`LevelSpec.Intermediate`).

- TIFF, SVS, OME-TIFF: `buildEnginePyramid` with level 0 intermediate,
  after the verbatim level 0. The thumbnail streams from the region
  (`streamCropThumbnail`), as the lossy crop's does.
- COG-WSI: `buildEnginePyramidCOGWSI`, told that level 0 is written.
- DICOM: the engine's levels 1 and down are spooled, and the series is
  written from level 0 as stored plus the spooled levels. The DICOM frame
  encoder writes JPEG, JPEG 2000 and HTJ2K, so a lossless DICOM crop's
  smaller levels are rebuilt in level 0's codec; the refusal of a
  non-JPEG level 0 (#219) goes.
- The levels keep today's 2× steps. Their sizes round up, the engine's and
  wsitools' rule, where the raster path rounded down; the dry run predicts
  the same.
- `sparsify --rect` feeds rebuilt levels to the tile-copy writers as
  in-memory levels, a different structure; it stays guarded by #221 and
  follows separately.

## 2. pyramidize (#213)

Rebuild a slide's reduced levels, keeping level 0 as stored, in its own
format: `wsitools pyramidize -o OUT SLIDE`, with `--dry-run` and `--json` as
`depyramidize` has.

### Which levels

**Decided:**
- **From depyramidize's record first.** The record
  (`dropped=1:11500x8228/256/jpeg/q59,2:2875x2057/256/jpeg/q79`) gives each
  dropped level's size, tile size, codec and quality. pyramidize rebuilds
  each at its recorded size exactly (even where the scanner rounded down,
  as Aperio does), with its recorded tile size, codec and quality.
- **Else from the command line,** required when there's no record:
  - `--level-ratio N`: each level N times smaller than the one above;
  - `--level-factors 4,8,16`: each level's reduction from level 0, for
    uneven pyramids such as Grundium's (4×, then 2×, 2×).
  - Factors must be powers of 2, increasing, and smaller than the slide;
    other factors need engine work (`WSILabs/wsitools#136`). Sizes round up.
    Tile size and codec are level 0's, at level 0's quality.
  - Either flag overrides a record.
- **Too few factors** (the smallest level still large): written, with a
  warning when the smallest level is more than 16 tiles across on its
  long side, naming its size and suggesting more factors. The dry run
  shows the levels.
- **Quality.** The record's quality is wsitools' estimate from each level's
  own quantization tables (as `info` shows), not Aperio's `Q=` token, which
  doesn't match the tables Aperio writes (CMU-1 says Q=30; its tables
  estimate Q26). Re-encoding at the estimate gives about the same quality
  and size, not the same tables. `--quality` sets every rebuilt level's
  quality, overriding the record.
- **Encoding (settled after building a first version):** a rebuilt JPEG
  level re-encoded at the estimated quality came out a few points under it
  (CMU-1's q59 as Q≈52), because wsitools encoded YCbCr with libjpeg's
  scaled standard tables where Aperio's levels are RGB with Aperio's own
  tables. So depyramidize records each dropped JPEG level's quantization
  tables and colorspace (100–200 bytes a level; `same` for a repeat; none
  in a DICOM record that would pass 1024 characters), and pyramidize
  encodes with them, in the source's colorspace (an SVS's RGB tiles without
  the Adobe marker, which its reader adds). With factors given, level 0's
  tables and colorspace. `--quality` replaces the tables. CMU-1's levels
  then come back RGB at Q≈59 and Q≈79, the tables byte for byte.
- The existing reduced levels are replaced.

### Refused
An archive (reversible JPEG XL: restore first), a slide of several planes
or regions, and formats wsitools can't write. IFE layers are 2× apart, so
an IFE takes 2× steps only; pyramidize refuses IFE for now (its writer
builds its own 2× layers; `convert --to ife --lossless --rect` rebuilds them).

## 3. One dry run for convert (#215, #133)

**Decided:** `convert --dry-run --json` (and `transcode`'s) works for every
convert, and each path prints its own document with a `"kind"` field:
`"reversible"` (today's report), `"crop"` (crop's plan), `"convert"` (the
general one #133 asks for, with an estimated size). Front ends branch on
`kind`.

**Built (2026-12-28, #133):**
- **Kinds:** `"convert"` for convert without `--rect`, and a separate
  `"downsample"` kind for `downsample` (the maintainer's choice), with the
  same fields.
- **Targets:** the first version covers SVS, TIFF, OME-TIFF, COG-WSI and
  DICOM. DZI, SZI, BIF and IFE stay a usage error.
- **Fields:** each level reports its size, tile size, and `"tiles"`:
  `"copy"` or `"encode"`. Copied levels count their stored bytes from the
  source's tile tables. Re-encoded levels are sampled as crop's estimate is.
- **How it reports:** each converter reports after its own checks and level
  planning (`convertPlanning`), so the plan is the run's.
- **Not covered yet:** `--z all` / `--pyramid all` and stitched sources.

## 4. Restore flags (#215)

**Decided:** a reversible restore keeps accepting `--description`,
`--no-associated` and `--drop-associated`.
