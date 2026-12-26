# `wsitools depyramidize`: Design

**Status:** settled with the maintainer on 2026-12-25, and built: `info`
bytes (wsitools#190), `--keep-levels` (wsitools#191), then `depyramidize`.
Tile copies keep JPEG tiles abbreviated since wsitools#193, so the copied
level 0 is the source's size. Phase 1 of WSILabs/wsitools#176. Each question
below ends with the decision.

**Goal:** an archival step that keeps a slide's full-resolution level, copied
as stored, and its label, macro and thumbnail, and drops the reduced levels.
They can be rebuilt later (`pyramidize`, phase 2), though not identically.

## What's already built

| Piece | Where |
|---|---|
| Tile copy for every target, keeping shared tiles (one stored copy) and missing tiles | `copyTIFFLevels`, `writeCOGWSI`, DICOM `EmptyTiles`, IFE (#179, #182, #184) |
| Wrapping a `source.Source` to change what writers see | `droppedSource`, `croppedSource` (`cmd/wsitools`) |
| SVS thumbnail kept at IFD 1, made if the source has none | `emitSVSThumbnailAtL0` (`convert_tiff.go`) |
| Stored offset and length of any tile, without decoding | `Level.TileLocation` (wsireader), `source.TileLocationOf` |
| `--dry-run` and `--json` conventions and schemas | `crop`, `sparsify`; `docs/machine-interface.md` |
| Native provenance per format | sparsify (`sparsify_write.go`): SVS ImageDescription key, OME `CommentAnnotation`, TIFF/COG-WSI provenance string, DICOM Derivation Description, IFE attribute |

## Settled by #176's findings

- **Savings are modest on 4× pyramids.** The levels below L0 hold about 1/15
  (7%) of L0's pixels on a 4× pyramid (Aperio GT450), and 1/3 (33%) on a 2×
  pyramid (most other scanners and wsitools' own output). Lower levels
  compress a little worse per pixel, so the byte share is somewhat higher.
- **A one-level SVS is readable but only loosely conformant.** Aperio's spec
  says pyramid images "may" follow the thumbnail. wsireader, OpenSlide and
  tifffile open such a file. Viewers will be slow when zoomed out, since every
  overview decodes L0.
- **Levels are selected by index**, the indices `info` prints, not by factor:
  indices are exact and also work on irregular pyramids (BIF, NDPI).
- **DZI and SZI are refused:** their spec requires every level down to 1 × 1.

## Decisions

### 1. Command shape

Options:
- a `depyramidize` command;
- a `--keep-levels 0,2,4` option on `convert`/`transcode`;
- both: `depyramidize` means `transcode --keep-levels 0`, plus a dry-run
  report, as `transcode` is a thin command over `convert`.

**Decided: both.** `--keep-levels` is the general tool, and pyramidize
and the study's factorial runs need it on `convert` anyway.
`depyramidize` is the name people will look for. Its help says what the
output is and isn't (question 5).

### 2. Output format

Options:
- keep the input's format only, as `transcode` does;
- also allow `--to`.

**Decided: `depyramidize` always keeps the input's format** (no `--to`), as
`transcode` does. `convert --keep-levels` may change format, as any
`convert` can, and refuses:
- **BIF:** a one-level BIF is untested with real readers;
- **DZI and SZI:** their spec requires the full pyramid.

Per format (an input of BIF, DZI or SZI is refused by depyramidize too):
- **SVS:** works, with the conformance note (question 5).
- **Generic TIFF and OME-TIFF:** valid single-resolution files. OME drops the
  SubIFDs.
- **COG-WSI:** allowed. The spec doesn't require overviews.
  `WSILevelCount` becomes 1, and GDAL's COG validator warns that there are
  no overviews.
- **DICOM:** drop the instances of the dropped levels. A level split over
  several instances drops all of its parts.
- **IFE:** keeping only L0 is one layer at scale 1. Keeping other sets
  (0,2,4) needs per-layer scales in the writer, which today assumes 1/2^n.
  First version: `--keep-levels` on IFE accepts only `0`.

### 3. Measure first (#176's phase 0)

The study needs to know what depyramidizing saves before relying on it.
Today `info --json` has no byte counts.

**Decided: add per-level stored bytes and tile counts to `info --json`
first** (from `TileLocation`, no decode), counting shared tiles once. Then
depyramidize's `--dry-run` uses the same numbers. It's useful on its own and
small.

### 4. Record the original pyramid

`pyramidize --like-original` (phase 2) could rebuild the same level
geometry if depyramidize records it:
- level sizes;
- tile sizes;
- codec and quality, as `info` reports them.

**Decided: record it**, in the native provenance place sparsify uses,
as one compact line, for example
`wsitools/<v> depyramidize kept=0 dropped=1:14336x15104/1024/jpeg/q53,2:…`.
It costs nothing, and it can't be recovered once the levels are gone.

### 5. What the output promises

**Decided: warn, don't refuse.** Promise "readable by wsireader, OpenSlide and tifffile",
not "a conforming SVS". The help and the report say:
- viewers will be slow when zoomed out;
- `pyramidize` restores levels.

Don't refuse SVS; that's the archive format the study uses.

### 6. Edge cases

| Case | Decision |
|---|---|
| Already L0 only | Copy it, and say so in the report ("nothing to drop"); exit 0 |
| A `--keep-levels` index that doesn't exist, a duplicate, or a list without 0 | Usage error. L0 is always kept; the archive's purpose is its tiles |
| Several planes, pyramids or scanned regions | Refused in the first version, as sparsify does |
| Sparse source (sparsified) | Shared and missing tiles kept, through the copy paths above |
| Associated images | Kept; `--no-associated` drops them, as in `convert` |
| Overlapping (stitched) levels: MRXS, BIF, multi-region SCN | Refused: they can't be tile-copied |

### 7. Dry run and JSON

**Decided:** `--dry-run` and `--json` with:
- per-level stored bytes kept and dropped (question 3's numbers);
- associated images' bytes;
- an estimate of the output size.

The schema is documented in `docs/machine-interface.md`, as for crop and
sparsify, and the real run's report matches the dry run's plus
`output_bytes`.

## Build order, once settled

1. `info --json` per-level bytes and tile counts (question 3).
2. A level-filtering source wrapper, re-indexing kept levels from 0.
3. `--keep-levels` on `convert`/`transcode` for the TIFF family, COG-WSI,
   DICOM and IFE (IFE: `0` only), with tests that the kept levels' tiles are byte-identical
   to the source's (`internal/tileverify`).
4. `depyramidize`: the command, `--dry-run`/`--json`, provenance, docs.
