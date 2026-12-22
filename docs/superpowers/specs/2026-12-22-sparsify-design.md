# `wsitools sparsify`: Design

**Status:** settled with the maintainer on 2026-12-21/22, ready to build. The
confirm test's numbers will be tuned on hard cases (see
[The confirm test](#the-confirm-test)). This note
supersedes the specifics in WSILabs/wsitools#144, which was a preliminary
sketch.

**Goal:** shrink a slide by keeping only the tiles that hold tissue. Tissue
tiles are copied as stored, byte for byte. Background tiles are replaced by one
shared blank tile, or left empty where the format allows it.

## What's already built

| Piece | Where | PR |
|---|---|---|
| Shared and empty tiles in the writers | `internal/tiff/streamwriter`, `internal/tiff/cogwsiwriter`, `internal/dicomwriter` (`EmptyTiles`) | #158 |
| Reader probe: which readers open shared, empty and blank tiles | `scripts/qa/sparse-probe` | #158, #160, #161 |
| Savings survey over 34 full-size slides | `scripts/qa/sparse-survey` | #159 |
| Blank tile matched to a level's own tiles (JPEG tables, Aperio RGB framing, restart intervals) | `internal/blanktile` | #161 |
| Tile-copy verifier: every output tile checked against its source | `internal/tileverify`, `scripts/qa/tile-verify` | #162 |
| Tissue detector (port of OpenScope's) | `internal/tissue` | (BIF, #13) |

The survey put the savings at about 14% of stored bytes overall, with a median
of about 18% per slide and a range of 0–77%. Background tiles are 50–80% of a
slide's tiles but only 15–35% of its bytes, because flat tiles compress well.

## Decisions

### Blank or empty tiles: follows the target

- **TIFF family** (SVS, generic TIFF, OME-TIFF, COG-WSI): one shared blank tile
  per level. Every background slot's offset points to it.
- **DICOM and Iris (IFE):** empty tiles (DICOM `TILED_SPARSE`, with the
  background frames left out).
- **No empty-tile option for the TIFF family.** The probe found that ImageScope
  crashes, icomp hangs, and libtiff and wsireader refuse empty TIFF tiles
  (WSILabs/wsireader#138). Shared tiles work in every reader tested and already
  give the size savings.

There's no flag for this.

### Lower levels inherit from level 0

A lower-level tile is blank (or empty) only if every level-0 tile under it is
blank. No level is judged on its own, so levels can't disagree, and tissue
can't appear at one zoom and vanish at another. Levels too coarse to gain
anything are copied as they are.

Each level gets its own blank tile, since tile size and JPEG tables can differ
from level to level.

### The detector lives in wsitools

`internal/tissue` is the detector, with a pixels-in, mask-out API and no reader
or writer types in it. It runs on a small picture of the whole slide, about
2,048 px. If code outside wsitools later needs the same masks, the API makes it
cheap to lift into its own module. It doesn't belong in wsireader: a heuristic
whose thresholds keep changing shouldn't change a reader's output.

### Name

`sparsify`. The alternatives fit worse: `trim` and
`crop-background` suggest cropping, and `strip` suggests removing metadata. It
also matches DICOM's `TILED_SPARSE`.

## Command

```
wsitools sparsify INPUT -o OUTPUT [flags]
```

The flags reuse existing names wherever there's an existing name.

### Output

| Flag | Default | Notes |
|---|---|---|
| `-o, --output` | required | Never the input path, even with `--force`. |
| `-f, --force` | off | Overwrite an existing output. |
| `--to` | the input's format | The TIFF family, DICOM, IFE. Required when the input's format can't be written. A path that would re-encode tissue is refused. For example, NDPI → SVS re-encodes: the verifier found pixel differences of up to 8. |
| `--rect` | — | Crop and sparsify in one pass, snapped outward to the tile grid. |
| `--no-associated` | off | As in `convert`. |

### What gets dropped

| Flag | Default | Notes |
|---|---|---|
| `--mask FILE` | — | Polygons that say what to keep (see [The mask](#the-mask)). Used instead of the detector. |
| `--mask-class NAME` | all classes | Use only the features of one class, e.g. a Tissue outline. |
| `--margin N` | 1 | Tiles at level 0 kept around the mask. A µm unit can come later. |
| `--threshold ΔE` | auto | Overrides the detector's own threshold (the triangle method, clamped to 3–30 ΔE). |
| `--check all\|near\|off` | `all` | The full-resolution confirm (see [The check](#the-check)). |
| `--background R,G,B` | estimated | The blank tile's color. Only matters for the TIFF family. |

### Reporting

| Flag | Notes |
|---|---|
| `--dry-run` | Writes nothing. Reports, per level, the tiles kept and dropped, the tiles the check rescued, the estimated bytes before and after, and the mask. |
| `--json` | Machine output for both the dry run and the real run. Both come from the same code path as the command, with tests that fail if they diverge. |
| `--workers`, global progress and cancel flags | As in `convert`. |

## The mask

`--mask` gives the tiles to keep. When it's given, the detector doesn't run.

**Format.** GeoJSON only: a FeatureCollection, a single Feature, or a bare
geometry. That covers plain GeoJSON, QuPath's GeoJSON, and wsi-annotations'
canonical JSON, which stores GeoJSON geometry in level-0 pixels. Other formats
(Aperio XML, NDPA, HALO and so on) aren't read: whoever needs one converts it
to GeoJSON with wsi-annotations first.

**Library.** wsitools links `libwsiannotations` (WSILabs/wsi-annotations,
pinned to a release) to read the GeoJSON and do the geometry: the union, holes,
repair, and the margin. Clipper2 then does the polygon work, as it does for
OpenScope, so a mask reviewed in OpenScope keeps exactly the same tiles here.
wsitools already links C libraries for its codecs; this one is C++, so builds
need a C++ toolchain. The `nowsiannotations` build tag leaves it out, as
`nohtj2k` does for HTJ2K. Without it, `--mask` fails with an error saying it
wasn't built in, and detection works as usual.

**Coordinates.** Level-0 pixels of the source slide, with the origin at the top
left. That's the canonical model's convention and Aperio's. With `--rect`, the
mask is still in source coordinates, not the crop's.

**The mask is the union of every area feature.** A feature can only add tiles
to keep, never remove any. So a file full of extra polygons costs savings, not
tissue.

- Polygons and MultiPolygons count.
- **Holes are honored.** A hole is dropped only if no other feature covers it,
  and the margin applies around its edge. A lumen inside a tissue outline is
  dropped as background unless, say, a tumor polygon is drawn across it.
- Overlapping and nested polygons merge into the outer outline.
- Duplicates, slivers and self-intersecting polygons are fixed during the
  union, by wsi-annotations' repair.
- Points and lines are ignored, and the report counts them.
- Exclusion regions that some formats mark (e.g. Aperio's negative regions) are
  treated as ordinary polygons in the first version, so they keep tiles.
  Honoring them as exclusions could come later as an opt-in.
- Parts of polygons outside the slide are clipped. A polygon entirely outside
  the slide is a warning.

**Which tiles are kept.** A tile is kept if any polygon, grown by the margin,
touches its rectangle. The test uses exact geometry, so a sliver of tissue in
the tile's corner still keeps it. Each polygon is tested only against the tiles
in its bounding box, so thousands of polygons are cheap.

**Refused:**
- a mask with no area features at all, since it would drop every tile;
- a mask that keeps nothing inside `--rect`.

**Warned:** a fragmented mask, as a file of cell detections with no outline
would be. The union then covers only the cells, and tissue between them could
be dropped. The rule: the merged mask has more than 50 disconnected pieces and
most of them are smaller than one level-0 tile. The warning suggests
`--mask-class` or a larger `--margin`.

## The check

The mask, whether detected or supplied, only names **candidates** to drop.
With `--check` on, each candidate is decoded at full resolution and dropped only
if its own pixels are background.

**The check can only rescue tiles, never drop more.** It adds safety and never
adds risk.

| Mode | What it does |
|---|---|
| `all` | Checks every candidate. Candidates are flat, so they decode fast. |
| `near` | Checks only the candidates within a few tiles of the mask. Faster; for slides where nothing is expected far from the tissue. |
| `off` | No check. With `--mask`, exactly the mask is kept. Without it, exactly the detector's mask is kept. Nothing is decoded at level 0. Whatever the mask misses is gone. |

The dry run and `--json` always report the mode used, so a run made with
`check: off` is visible afterward. Rescued tiles are listed one by one, each
with its level, column, row and level-0 rectangle, and why it was kept. Front
ends can show them on the slide. Many rescues mean the detector or the mask
struggled on that slide.

### The confirm test

A candidate is background if at least 99% of its pixels are within ±20 per
channel of the background color: the savings survey's rule. It starts there and
gets tightened if the hard cases lose tissue: fat, pale IHC, frozen sections,
cytology and pen marks. A "no texture" condition (local variance or edge
density) is the next step if the color rule alone isn't enough.

### The background color

The background color is the most common color (in 8-value bins) of the
coarsest level, ignoring pure black pixels: those are outside the scanned
area. The survey's estimate didn't ignore them and picked black on
Leica-2.scn, whose canvas is black. Pure white pixels are kept: many scanners
clip the glass itself to white, and ignoring white made the estimate fall on
the next most common color. On svs_40x_bigtiff that was the smear's pale
lavender, not the glass. `--background` overrides the estimate. The same
color is the blank tile's color.

## Provenance

The output always records that it was sparsified, and with what: detector
settings or "mask supplied", margin, check mode, crop rectangle, and wsitools
version. Each format records it in its own metadata, so other software shows
it too:

- SVS: a line in the ImageDescription.
- Generic TIFF and COG-WSI: XMP or a wsitools private tag (65080–65087).
- OME-TIFF: an annotation in the OME-XML.
- DICOM: `DerivationDescription`, plus an entry in
  `ContributingEquipmentSequence`.
- IFE: its metadata.

`info --json` shows it for every format. There's no flag to turn it off.

## Verification

`internal/tileverify` checks a sparsified output against its source. Kept tiles
must be copied (or reframed with identical pixels, as DICOM does), and dropped
tiles must be blank or empty. Replaced tiles that held content are reported. The
integration tests run it on every target.

## Scope of the first version

- RGB brightfield, 8-bit, a single plane and a single region. Fluorescence,
  Z-stacks and multi-region slides are refused with the usual unsupported-input
  error. The mask is 2D in level-0 x/y, so Z-stacks can later apply one mask to
  every plane.
- Always a new file; the input is never overwritten.
- Left out: `--codec` and `--quality` (they'd re-encode tissue), `--tile-size`,
  `--factor`, `--crop-to-tissue`, raster (PNG) masks, a standalone
  `wsitools tissue` command (the dry run's JSON carries the mask), and DZI/SZI
  targets (they have no offset table to point at a shared tile).
