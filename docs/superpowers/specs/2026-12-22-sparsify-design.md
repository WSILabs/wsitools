# `wsitools sparsify`: Design

**Status:** settled with the maintainer on 2026-12-21/22, ready to build. The
confirm test was tuned on the fixture pool on 2026-12-22 (see
[The confirm test](#the-confirm-test)); the hard cases (fat, pale IHC, frozen
sections, cytology, pen marks) are still to be checked. This note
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
| Tissue detector (a port of a C++ detector) | `internal/tissue` | (BIF, #13) |
| Tile decisions, tuned on the fixture pool | `internal/sparsify`, `scripts/qa/sparsify-plan` | #165, #166 |
| The command's plan, `--dry-run` and `--json` | `cmd/wsitools/sparsify*.go` | #167 |
| Writing the TIFF family, provenance, `info` | `cmd/wsitools/sparsify_write.go` | #169 |
| Writing DICOM and IFE (empty tiles) | `cmd/wsitools/sparsify_write.go`, `internal/ife` (`SkipTile`), `internal/dicomwriter` (`DerivationDescription`) | #170 |
| `--rect`: crop and sparsify in one pass | `internal/sparsify` (`Snap`, `Options.Window`), `cmd/wsitools/sparsify_crop.go`, `internal/tileverify` (`Options.Window`) | — |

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
| `--rect` | — | Crop and sparsify in one pass, as `crop --lossless` crops: snapped outward to level 0's tile grid, level 0 copied as stored, the smaller levels rebuilt from it. |
| `--no-associated` | off | As in `convert`. |

### What gets dropped

| Flag | Default | Notes |
|---|---|---|
| `--mask FILE` | — | Polygons that say what to keep (see [The mask](#the-mask)). Used instead of the detector. |
| `--mask-class NAME` | all classes | Use only the features of one class, e.g. a Tissue outline. |
| `--margin N` | 0 | Tiles at level 0 kept around the mask. A µm unit can come later. With `--check` on, the check already keeps any tile at the mask's edge that holds tissue. |
| `--threshold ΔE` | auto | Overrides the detector's own threshold (the triangle method, clamped to 3–30 ΔE, and raised to at least 8). |
| `--check all\|near\|off` | `all` | The full-resolution confirm (see [The check](#the-check)). |
| `--min-object µm²` | 40 | The smallest stained object that keeps a tile in the check (see [The confirm test](#the-confirm-test)). Lower it for cytology. |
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
geometry. That covers plain GeoJSON, QuPath's GeoJSON, and wsiannotations'
canonical JSON, which stores GeoJSON geometry in level-0 pixels. Other formats
(Aperio XML, NDPA, HALO and so on) aren't read: whoever needs one converts it
to GeoJSON with wsiannotations first.

**Library.** wsitools links `libwsiannotations` (WSILabs/wsiannotations,
pinned to a release, through its Go module, whose cgo build compiles the
library's sources: `internal/maskfile`) to read the GeoJSON and do the geometry: the union, holes,
repair, and the margin. Clipper2 then does the polygon work, as it does for
front ends, so a mask reviewed in a front end keeps exactly the same tiles here.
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
  union, by wsiannotations' repair.
- Points and lines are ignored, and the report counts them.
- Exclusion regions that some formats mark (e.g. Aperio's negative regions) are
  treated as ordinary polygons in the first version, so they keep tiles.
  Honoring them as exclusions could come later as an opt-in.
- Parts of polygons outside the slide are clipped. A polygon entirely outside
  the slide is a warning.

**Which tiles are kept.** A tile is kept if the merged mask overlaps its
rectangle; the margin then keeps `--margin` more tiles around those. A tile
the mask only touches along an edge isn't kept, so a polygon drawn on the
tile grid keeps exactly the tiles inside it. The test uses exact geometry, so
a sliver of tissue in the tile's corner still keeps it. The merged mask is
clipped to halves of the tile range in turn: a part that misses a range, or
covers it so nearly that no tile can be left out, settles every tile in it
at once, so only the tiles along the mask's edges are clipped one by one.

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

The survey's rule (a tile is background if 99% of its pixels are within ±20
per channel of the background) proved both too conservative and inconsistent
across slides: it rescued dust, specks, out-of-focus smudges and JPEG noise on
the glass. The test is now about the size of what's stained:

- A pixel's distance from the background is its CIELAB ΔE, with lightness
  counted only when darker, as in the detector: brighter than the glass (a
  scanner's white fill) isn't stain.
- A pixel is **stained** above 10 ΔE and **core** above 20 ΔE.
- An **object** is an 8-connected group of core pixels. One touching the
  tile's edge counts double, since part of it may lie in the next tile.
- A tile is kept if its largest object is at least `--min-object` µm² (40 by
  default, about one lymphocyte nucleus; converted to pixels with the level's
  resolution, or 0.5 µm/px if it has none), or if more than 1% of its pixels
  are stained, however small each object is. The stained share is measured
  on the mean colors of 4x4-pixel blocks: compression noise tints scattered
  single pixels of bare glass by more than 10 ΔE (on JP2K-33003-1.svs, a
  JPEG 2000 slide, 5–36% of a blank tile's pixels), and averaging cancels it,
  while stain spread thin over an area survives.

Dust is a dark dot in a pale blurred ring and a smudge is pale throughout, so
neither grows a large core; a nucleus is dark throughout. On the review sheets
(the tiles nearest the cutoff on each side), 10 µm² rescued tiles holding only
specks of stained grit; 40 µm² drops tiles whose only content is a few red
cells or a single small cell. Cytology, where single cells matter, wants a
lower `--min-object`.

**No holes in tissue.** On pale, fatty tissue (OS-2.ndpi, a faint IHC
section of breast), single tiles of fat with one nucleus, or of faint stroma,
fall just under any object size, so the check dropped hundreds of tiles
scattered inside the tissue. So when the detector made the mask and the check
ran, a group of dropped level-0 tiles (4-connected) that doesn't reach the
slide's edge and has at most 16 tiles is kept. Holes that small save little;
a large enclosed area, such as a vessel's lumen, is still dropped. With
`--mask` the mask's holes are honored, and with `--check off` exactly the mask
is kept, so neither fills holes. The dry run reports the tiles kept this way.

The detector's automatic threshold is also raised to at least 8 ΔE: at the
triangle method's floor of 3, JPEG noise and faint glass texture joined the
mask, so the check was asked about tiles the detector should have dropped
itself. With the check on by default, the margin's default is 0.

**Falling back when the check disagrees.** The floor can cost pale tissue: on
OS-2.ndpi the mask at 8 missed most of the fatty tissue, which the check then
had to rescue tile by tile. So when the floor raised the threshold and the
check rescues more than 10% of the candidates, the detector's mask at its own
lower threshold is kept as well. Both masks come from the same thumbnail. On
the fixture pool, 21 slides rescue 0–8% and keep the floor's savings; four
fall back, rescuing 12–53% (OS-2.ndpi, Hamamatsu-1.ndpi and both Leica SCN
slides, whose black canvas edges count as rescues). The fallback only keeps more tiles. The
dry run reports it.

**Known limit.** A fat lobule with almost no nuclei, outside the detector's
mask (even at its lower threshold) and larger than 16 tiles, can still be
dropped: its membranes are barely above 10 ΔE and too thin to grow an object.
A few such patches remain on OS-2.ndpi. `--mask` covers such slides; a trained
tissue model on the thumbnail, as an optional detector, would be the real fix.

**Cost.** Each pixel's class is looked up in a table of all 16.7 million RGB
colors, built once per slide against its background (16 MB, about 0.2 s). The
stained share is measured first, on the 4x4 blocks; a tile it already keeps
isn't searched for objects. So the check costs little more than decoding.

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

- Blank tiles for JPEG levels and uncompressed, LZW and Deflate levels only.
  A level in another codec (JPEG 2000, WebP, AVIF, JPEG XL, HTJ2K) is refused
  until `internal/blanktile` can match it (WSILabs/wsitools#168). Reusing a
  dropped source tile as the shared tile was considered and rejected: it's
  background, but not uniform.
- Provenance: SVS adds the property `WSITools Sparsify`, OME-TIFF a
  `CommentAnnotation` (namespace `wsitools/sparsify`), and generic TIFF and
  COG-WSI append to the provenance string in the ImageDescription. The eight
  private tags 65080–65087 were all in use. DICOM writes it as the Derivation
  Description and as the Contribution Description of a Contributing
  Equipment item (purpose: DCM 109103, Modifying Equipment). IFE adds the
  attribute `wsitools-sparsify`. Every format records the same string,
  `wsitools/<version> sparsify ...`.
- DICOM output takes JPEG, JPEG 2000, HTJ2K and JPEG XL tiles as stored; IFE
  only 256-pixel JPEG or AVIF tiles, one codec for the whole pyramid. Other
  sources are refused: sparsify never re-encodes tissue.
- RGB brightfield, 8-bit, a single plane and a single region. Fluorescence,
  Z-stacks and multi-region slides are refused with the usual unsupported-input
  error. The mask is 2D in level-0 x/y, so Z-stacks can later apply one mask to
  every plane.
- Always a new file; the input is never overwritten.
- `--rect` cuts the crop `crop --lossless` cuts: snapped outward to level
  0's tile grid (at most one tile more per side), level 0 copied as stored,
  and the smaller levels rebuilt from it, each half the one above, in
  `crop`'s codec and quality. Snapping to the coarsest level's grid instead,
  so no level is re-encoded, shipped first and was dropped: the rectangle
  grew by up to 4,096 level-0 pixels per side on a slide with levels 4×
  apart and 256-pixel tiles (an 8000×6000 request became 12288×8192 on
  CMU-1; now 8192×6144). Only level 0's tiles inside the crop are checked,
  and a hole the crop's edge cuts through isn't filled, as at the slide's
  edge. The thumbnail is made again from the crop.
- COG-WSI stores background tiles empty (decided 2026-12-25): offset 0,
  byte count 0, as GDAL's `SPARSE_OK`, which wsireader reads as white from
  v0.95.0 (WSILabs/wsireader#148). A shared blank tile would break the
  ascending tile offsets a COG needs (`validate` warns `block-order-mismatch`;
  GDAL's validator would reject it), and a copy per slot saves nothing, since
  the blank tile is about as big as the tiles it replaces. The file carries
  `GDAL_NODATA` 255, so GDAL shows empty tiles white rather than black, at the
  cost of GDAL also treating pure-white pixels as no data. This is the one
  TIFF-based target with empty tiles; SVS, TIFF and OME-TIFF keep the shared
  tile, because their readers (ImageScope, libtiff) crash on or refuse empty
  tiles.
- Left out: `--codec` and `--quality` (they'd re-encode tissue), `--tile-size`,
  `--factor`, `--crop-to-tissue`, raster (PNG) masks, a standalone
  `wsitools tissue` command (the dry run's JSON carries the mask), and DZI/SZI
  targets (they have no offset table to point at a shared tile).
