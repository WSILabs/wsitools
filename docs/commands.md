# Command reference

Full reference for every `wsitools` command. For the format support matrix see
[formats.md](formats.md); for memory tuning see [memory.md](memory.md).

Global flags (accepted by every command):

- `--max-memory <size|off>` — soft memory limit (default 75% of RAM). See
  [memory.md](memory.md).
- `--quiet` — suppress the progress bar (useful in CI / scripts).
- `--progress auto|bar|json|none` — how progress is shown: `auto` (default)
  draws a bar when stderr is a terminal; `json` writes NDJSON progress
  events on stderr for front ends and scripts (see
  [machine-interface.md](machine-interface.md#progress-events)).
- `--error-format text|json` — how a failure is reported: `text` (default)
  ends stderr with `error: <message>`; `json` with one object carrying a
  stable error code (see
  [machine-interface.md](machine-interface.md#errors-and-exit-codes)).
- `--cancel-on-stdin` — cancel the run, cleaning up, when stdin closes or a
  `cancel` line arrives: a way for a front end to cancel that also works on
  Windows (see [machine-interface.md](machine-interface.md#cancellation)).
- `--verbose` — per-level timing summaries on stderr.
- `--log-format json` — structured JSON logging for log aggregators.

---

## Inspection

### `info`
Slide summary: format, pyramid levels (dimensions, tile size, compression, and
a per-level quality readout — effective colorspace, bit depth, chroma
subsampling, quality estimate), associated images, and scanner metadata
(make/model/serial/software/MPP/magnification/ICC presence). Analog of
`openslide-show-properties`.

A JPEG level's quality estimate is exact when its quantization tables are
ones libjpeg's scaling produces, as most scanners' are: the quality that
produces them. Other tables get an average over the luma table's entries,
noted as best-effort.

Each level also shows what the file stores for it, read from the tile table
without decoding: its bytes and distinct tiles (a tile several cells share,
as in a sparsified slide, counts once), and the cells with no stored data
(empty, or left out for the reader to fill, as Philips does). In JSON:
`tiles` (grid cells), `stored_tiles`, `stored_bytes` and `empty_tiles`.
`stored_tiles` and `stored_bytes` are absent when the reader builds every
tile (NDPI, one-frame OME-TIFF).

A stitched slide, one whose tiles overlap (a Ventana BIF, an MRXS, a Leica
SCN of several regions), is marked `Stitched: yes`. In JSON it's
`"stitched": true`, absent otherwise. Reading composites its tiles, so they
can't be copied verbatim: `crop --lossless` and `convert --rect --lossless`
refuse it with code `unsupported_operation`.

For a slide with more than one pyramid, channel or focal plane (fluorescence
from OME-TIFF, Leica SCN, QPTIFF or DICOM; OME-TIFF and DICOM Z-stacks; multi-image
OME-TIFF),
a **Pyramids** section lists each pyramid's size, its channels (pixel format,
stored bits, display color, name) and its focal planes (count, offset range,
spacing, nominal plane). The Levels section then names the plane it
describes, `P0 C0 Z<nominal>`. `--json` always carries a `pyramids` array,
brightfield slides included (one `RGB8` channel, one focal plane). An
extended-depth-of-field image (a DICOM Z-stack's EDF pyramid, stored beside
the Z-stack as pyramid 0) is marked `extended depth of field`, with how
it was made when the file records it (`from 5 focal planes 1 µm apart`);
in JSON, `"extended_depth_of_field": true`, `edf_focal_planes` and
`edf_focal_plane_spacing_microns`. A Z-stack whose file gives the planes'
order but not their spacing (an OME-TIFF without `PhysicalSizeZ`, as
Bio-Formats writes one from DICOM) reads `Focal planes: 5, spacing
unknown`; in JSON, `"focal_plane_spacing_unknown": true` with every
`offset_microns` 0, and `hash --json` marks its planes the same way.

A slide of several scanned regions (a Leica SCN of several regions, or a BIF
of several scanned areas) lists them in its Pyramids entry as `Regions: N`,
each as `x,y  width × height` in level-0 pixels. In JSON every pyramid has a
`regions` array of `{x, y, width, height}`: one covering level 0 for an
ordinary slide.

```sh
wsitools info slide.svs
wsitools info --json slide.svs | jq .levels     # machine-readable
wsitools info --json stack.ome.tiff | jq '.pyramids[0].channels[].name'
wsitools info --properties slide.svs            # full vendor property bag (text mode)
```

### `dump-ifds`
Format-aware per-IFD layout dump. Annotates each IFD with its classification
(pyramid L0/L1/…, label, macro, thumbnail, overview, probability, map) and
reports wsitools private tags (65080–65084). A slim `tiffinfo` analog.

```sh
wsitools dump-ifds slide.svs
wsitools dump-ifds --raw slide.svs        # every TIFF tag: name, type, count, value, enum
wsitools dump-ifds --raw --json slide.svs # same, as JSON
wsitools dump-ifds --raw-full slide.svs   # disable truncation of long arrays / blobs
```

TIFF-only; does not apply to DICOM.

### `region`
Extract a rectangular pixel region as one flat image: PNG, JPEG or TIFF,
chosen by the output's extension (`.png`, `.jpg`, `.tif`). Analog of
`openslide-write-png` and of ImageScope's Extract Region.

```sh
wsitools region --x 10000 --y 8000 --w 1024 --h 1024 --level 0 -o tile.png slide.svs
wsitools region --pyramid 1 --z 0 --rect 0,0,1024,1024 --level 0 -o z0.png zstack/
wsitools region --rect 10000,8000,4096,4096 --scale 0.3 -o roi.jpg slide.svs
wsitools region --rect 10000,8000,4096,4096 --size 1000 -o roi.tif slide.svs
```

`--pyramid N` and `--z N` choose the image to read, numbered as `info` lists
them (default: pyramid 0 at its nominal focal plane). `--image` is the old
name of `--pyramid` and still works.

**Size.** `--level N` reads the rectangle, in that level's coordinates, at
the level's own scale. The other three take it in level-0 coordinates (the
whole slide when `--rect` is omitted) and write it at any size, scaled
down, never up:

| Flag | Output size |
|---|---|
| `--scale S` | the region times S, more than 0 and at most 1 (`0.3` is 30%) |
| `--size W` / `--size W,H` | W pixels wide, the height keeping the aspect ratio; or W × H |
| `--max-size N` | at most N pixels on the long side |

They read, a strip at a time, from the coarsest level that still has the
detail, so they work on any readable slide, whether or not it embeds a
thumbnail and however few levels it has, and memory stays near the output's
size however large the region is. An output larger than its region is
refused (wsitools#137).

**Filter.** `--resample` chooses how the scaled modes shrink: `area` (the
default) averages, for each output pixel, the source area it covers, with
border pixels weighted by how much of them falls inside. It never rings, and
at 2×, 4× and 8× it is the plain block average, as before. `lanczos` is
sharper and aliases less, but leaves a halo of up to 10–25 levels at hard
edges such as dark nuclei; `bilinear` and `nearest` are for special cases
(`nearest` keeps exact source values, for masks).

Without `--resample`, a 2×, 4× or 8× reduction of JPEG or JPEG 2000 tiles is
the decoder's own (libjpeg's IDCT scaling, or JPEG 2000's resolution levels).
That is faster and close to the area average, though not byte-identical to
it. Giving `--resample`, `area` included, turns that off, so the filter named
is the one that runs at every scale (wsitools#265).

**Formats.**

| Extension | Written as | ICC profile (`--icc embed`) |
|---|---|---|
| `.png` | 8-bit RGB (or RGBA, `--format rgba`) | `iCCP` chunk |
| `.jpg`, `.jpeg` | baseline JPEG, 4:4:4, `--quality` (default 90) | APP2 `ICC_PROFILE` segments |
| `.tif`, `.tiff` | baseline TIFF, Deflate strips with horizontal differencing; RGB or RGBA; BigTIFF past the classic size | tag 34675 |

A JPEG holds at most 65,535 pixels on a side. An output whose pixels
wouldn't fit in the memory limit (`--max-memory`) is refused before
anything is read, with its size in the message.

PNG and TIFF are compressed on every core: a TIFF's strips are deflated in
parallel, and a PNG's rows are filtered in parallel and deflated in
independent 1 MiB pieces, one IDAT chunk each, as pigz does. A PNG comes
out a fraction of a percent larger than one deflated whole. On a 9215 ×
8532 region of an NDPI, TIFF took 3.3 s instead of 25.3 s, and PNG 3.8 s
instead of 34.6 s (wsitools#282). `--format rgba` now keeps its alpha
channel in a PNG even when it's opaque everywhere, as a TIFF does. Reading
and encoding are reported as progress phases counted in rows.

`--icc embed|apply|ignore` chooses what happens to the slide's ICC profile:
embedded in the image (the default), applied to convert the pixels to sRGB,
or left out. See [ICC profiles](#icc-profiles).

### `extract`
Save an associated image (label / macro / thumbnail / overview) as PNG (default)
or JPEG. JPEG output is a byte pass-through when the source is already JPEG. Run
`info` to see which associated images a slide carries.

```sh
wsitools extract --type label -o label.png slide.svs
wsitools extract --type macro --format jpeg -o macro.jpg slide.svs
```

### `hash`
Content hash for cache identity / dedup.

- `--mode file` (default) — SHA-256 of the file bytes (`sha256sum`-equivalent).
- `--mode pixel` — decodes L0 to RGB and hashes the visible image as tight rows,
  top to bottom (no edge-tile padding), printed as `sha256-pixel-v2:`. Slides with
  the same L0 pixels hash the same whatever their format, codec or tile size, so
  a lossless conversion keeps its hash. Use this for DICOM (file-mode is
  undefined for a multi-file series). Before 0.28.1 the prefix was
  `sha256-pixel:` (whole tiles in tile order); those digests aren't comparable.
- A slide with more than one plane (a Z-stack's focal planes, the pyramids of
  a multi-image OME-TIFF) hashes every plane, printed as `sha256-pixel-v3:`:
  the SHA-256 of one line per plane, `p<pyramid> z<focal plane> <v2 hex>`, in
  pyramid then focal-plane order. `--json` lists each plane's v2 digest.
  `--pyramid N` and `--z N` hash one plane as `sha256-pixel-v2:`, the digest a
  lossless `convert` of that plane keeps.

```sh
wsitools hash slide.svs
wsitools hash --mode pixel slide.svs
wsitools hash --mode pixel --pyramid 1 --z 3 zstack/
```

### `validate`
Check a slide's structural conformance: level geometry, tile-grid math, monotone
pyramid downsampling, per-format checks, decodability of the base tile of
every plane (each pyramid, channel and focal plane), and JPEG 2000
colorspace-tag correctness. Prints findings (info / warning / error) as text
or `--json`. For a slide with more than one plane, the text header counts the
planes decoded (`valid · 6 planes decoded`); `--json` carries `planes`.

Exit codes: `0` valid · `2` invalid (findings crossed the gate) · `1`
operational error (path missing/unreadable). `--strict` treats warnings as
failures.

```sh
wsitools validate slide.svs
wsitools validate --strict --json slide.svs
```

---

## Associated-image editing

Remove or replace the **label**, **macro**, **thumbnail**, or **overview**. The
pyramid tile bytes are copied verbatim (no decode, no re-encode), so editing is
fast and the pyramid is bit-for-bit preserved. Removing an image deletes it from
the output file.

> **On de-identification:** removing the label is commonly one step in a
> de-identification workflow, but wsitools edits *images only* — it does not
> de-identify a slide by itself. PHI may also live in slide metadata (e.g.
> `ImageDescription`, DICOM attributes) or in associated images you did not
> remove. Treat these commands as building blocks, and verify the result.

```sh
# Remove the label image. Writes <stem>_relabeled<ext> next to the input.
wsitools label remove slide.svs

wsitools label remove --in-place slide.svs      # atomically overwrite (temp + fsync + rename)
wsitools label remove -o deidentified.svs slide.svs

# Replace the label (default LZW + Predictor 2 — lossless, barcode-safe)
wsitools label replace --image new_label.png slide.svs
wsitools label replace --image new_label.png --compression jpeg --bg F5F5E6 slide.svs

# Same mechanics for the other associated images
wsitools macro replace --image new_macro.jpg slide.svs
wsitools thumbnail remove slide.tiff
wsitools overview remove slide.svs
```

Replace options: `--compression {jpeg,lzw,deflate,none}` (default is per-type —
**LZW + Predictor 2** for the label, lossless and barcode-safe; **JPEG** for
macro/thumbnail/overview), `--resize {fit,stretch,none}` (default `fit`),
`--bg RRGGBB` letterbox fill (default `F5F5E6`), `--label-dims WxH`, `--force`
to skip the aspect guard.

**Format coverage:**

- **`remove`** works for every associated type on **SVS**, **generic-TIFF**,
  **COG-WSI**, **OME-TIFF**, **DICOM-WSI**, and **IFE**, except an SVS's
  thumbnail: an SVS always carries one, since SVS readers take the image
  after level 0 as the thumbnail (without it, they read the label as the
  thumbnail, or ImageScope drops a reduced level). Use `thumbnail replace`.
- **`replace`** works for all types on **generic-TIFF**, **COG-WSI**, **OME-TIFF**,
  **DICOM-WSI**, and **IFE**. On **SVS**, `replace` works for any image that trails
  the tiled pyramid — **label**, **macro**, **overview** — via a tail-IFD rewrite.
  The SVS **thumbnail** (stored before the pyramid) can be replaced only on
  single-level slides; on a multi-level slide it errors with a clear message.
- **OME-TIFF editing is lossy:** the rebuild regenerates a minimal OME-XML, so
  instrument/acquisition/channel/vendor metadata is discarded (pyramid pixels,
  geometry, MPP, magnification, ICC, and the other associated images are kept).
  An always-on warning fires. Associated replacements are JPEG-only (wsireader
  OME-TIFF reader limitation). See [ome-tiff-limitations.md](ome-tiff-limitations.md).
- **DICOM-WSI editing is surgical:** only the target `<type>.dcm` instance is
  dropped or regenerated; pyramid instances are copied byte-for-byte. Output is
  a directory (`<name>_edited/`). A replacement label is stored as a native-RGB
  instance carrying the series' shared UIDs (Study/Series/FrameOfReference).
  DICOMDIR, if present, is dropped.
- **IFE editing rebuilds** through the IFE writer: pyramid tiles are copied
  verbatim (lossless); the edited associated image is (re-)encoded as PNG.

Other formats (**NDPI**, **Philips-TIFF**, **Leica SCN**, **QPTIFF**, **BIF**) are not
editable — convert first with `convert --to {svs,tiff}` and edit the result.
BIF's label is embedded in the whole-slide overview (no independent label IFD);
NDPI, Philips-TIFF, Leica SCN, and QPTIFF have no writer.

### `label rotate`
Rotate the label image clockwise by 90, 180, or 270 degrees — for orientation
correction without re-encoding the pyramid. Label-only (macro/thumbnail/overview
are not rotatable). Works on all six editable formats: **SVS**, **generic-TIFF**,
**COG-WSI**, **OME-TIFF**, **DICOM-WSI**, and **IFE**. A 90° or 270° rotation
swaps the label's width and height.

Lossless encoding is preserved per format: SVS/generic-TIFF/COG-WSI store the
rotated label as **LZW + Predictor 2**; DICOM stores it as **native RGB**
(uncompressed); IFE stores it as **PNG**. **OME-TIFF is an exception**: because
the wsireader OME-TIFF reader returns the label already JPEG-decoded, the
rotated label is re-encoded to **JPEG** (same lossy caveat as OME-TIFF replace).
All other formats produce a lossless result.

```sh
# Rotate a label 90° clockwise (SVS)
wsitools label rotate 90 slide.svs

# Rotate 180° in place
wsitools label rotate 180 --in-place slide.svs

# Rotate 270° with explicit output directory (DICOM series)
wsitools label rotate 270 -o out_dir/ dicom_series/
```

---

## Conversion & transformation

### `convert --to <container>`
Re-container or re-encode a slide into another format. With no `--codec`, tiles
are copied verbatim (lossless tile-copy) where the source and target codecs
match; with `--codec {jpeg, jpeg2000, jpegxl, avif, webp, htj2k, lzw, deflate, none}` the pyramid is
re-encoded (JPEG 2000 lossless via `--quality reversible=true`). The lossless
TIFF codecs `--codec lzw|deflate|none` write to tiff, ome-tiff and cog-wsi, and
`lzw` to svs (Aperio's SVS spec lists LZW, JPEG and JPEG 2000). LZW and Deflate
apply TIFF horizontal differencing (Predictor 2) by default, which made the
H&E fixtures 11–35% smaller; `--quality predictor=1` turns it off, and Deflate
also takes `level=1..9` (e.g. `--quality level=9,predictor=2`). An LZW, Deflate
or uncompressed source is tile-copied verbatim, keeping its Predictor tag, or
re-encoded losslessly in its own codec when the tiles can't be copied (e.g.
`--tile-size`).
Conversion is streaming — no full-resolution raster is held in memory.

`--keep-levels 0,2` copies only the pyramid levels it names, by the indices
`info` prints, their tiles as stored (shared and missing tiles too). The kept
levels are renumbered from 0; level 0 is always kept. `info` shows what each
level stores, so what dropping one saves. The output holds fewer levels than
viewers expect: a viewer zoomed out reads the smallest kept level, so with
only level 0 kept every overview decodes level 0. It works for svs, tiff,
ome-tiff, cog-wsi and dicom, and for ife with level 0 only (its layers are
2× apart). It copies tiles, so it can't be combined with `--codec`,
`--factor`, `--rect`, `--tile-size` or `--lossless`, and refuses a source
whose tiles can't be copied as stored into the target (NDPI, a stitched
BIF, MRXS or multi-region SCN). DZI and SZI need every level down to 1 × 1,
and a BIF with fewer levels is untested, so both are refused.

`convert`, `downsample` and `crop` write one image of the slide: by default
pyramid 0 at its nominal focal plane. `--pyramid N` and `--z N` choose
another, numbered as `info` lists them (`P1`, `Z0`): a focal plane of a
DICOM Z-stack stored beside its extended-depth-of-field image, or another
image of a multi-image OME-TIFF. `--z` defaults to the pyramid's nominal
plane. A number out of range fails, naming what the slide holds. With
neither flag, when the input holds more than the default image, they warn
on stderr, e.g. `warning: the output holds only pyramid 0 (extended depth
of field) of the input; pyramid 1 (a Z-stack of 5 focal planes) is left out
(choose another with --pyramid and --z)`. Fluorescence slides are refused.

`--z all` writes every focal plane of the pyramid as one DICOM Z-stack:
each level is one instance holding every plane's frames, from the glass
toward the coverslip (TILED_FULL), with Total Pixel Matrix Focal Planes,
Spacing Between Slices and Imaged Volume Depth set. It works wherever the
output is DICOM: `convert --to dicom` (frames copied verbatim, or
re-encoded with `--codec`, `--quality` or `--tile-size`), `convert --to
dicom --factor` / `--rect`, and `downsample` and `crop` of a DICOM
Z-stack. Every plane goes through the same re-encode, so the work and the
output grow with the number of planes. The planes must be evenly spaced,
and the file must give their spacing: a Z-stack of unknown spacing is
refused, as DICOM records it (Spacing Between Slices).
It can't be combined with `--lossless` (a lossless crop) or a
`--tile-order` other than row-major, and other targets and `region`
refuse it, except OME-TIFF below.

`--z all` into OME-TIFF writes every focal plane as one OME `<Image>`
with `SizeZ` and `PhysicalSizeZ`: each plane a top-level IFD, from the
glass toward the coverslip, holding its levels as SubIFDs, as Bio-Formats
writes a Z-stack. It works wherever the output is OME-TIFF: `convert --to
ome-tiff` (tiles copied verbatim, or re-encoded with `--codec`,
`--quality` or `--tile-size`), `convert --to ome-tiff --factor` /
`--rect`, and `downsample` and `crop` of an OME-TIFF Z-stack. Each plane
is written as that command writes it alone. It can't be combined with
`--level` or `--lossless` (a lossless crop). OME marks no nominal plane
(readers take the middle one), so a pyramid whose nominal plane isn't the
middle one is refused.
`--pyramid all` writes each pyramid as its own `<Image>`, any number of
them; an extended-depth-of-field image is named `Extended depth of field`
but reads back as an ordinary pyramid, as OME has no flag for it.

`convert --to dicom --pyramid all` writes every pyramid, each with every
focal plane, into one series: a DICOM Z-stack and its
extended-depth-of-field image together, as 3DHISTECH stores them. Each
pyramid gets its own Pyramid UID, and the instances are named
`pyramid-<p>-level-<n>.dcm`. A DICOM series holds two pyramids only as an
extended-depth-of-field image and another of the same size, so a slide
with more pyramids (a multi-image OME-TIFF), or two that a reader couldn't
tell apart, is refused: write those one `--pyramid` at a time.
`--pyramid all` takes no `--level` and no `--z` but `all`, and works, with
the same limits, wherever `--z all` does.

```sh
wsitools info zstack/                                   # P0 EDF, P1 Z0..Z4
wsitools convert --to svs --pyramid 1 --z 0 -o z0.svs zstack/
wsitools crop --pyramid 1 --z 4 --rect 0,0,4096,4096 -o top zstack/
wsitools convert --to dicom --pyramid 1 --z all -o z/ zstack/   # all 5 planes
wsitools convert --to dicom --pyramid all -o copy/ zstack/      # EDF + Z-stack
wsitools convert --to ome-tiff --pyramid 1 --z all -o z.ome.tiff zstack/
wsitools convert --to ome-tiff --pyramid all --factor 2 -o half.ome.tiff zstack/
wsitools downsample --factor 2 --pyramid all -o half/ zstack/   # both, halved
wsitools crop --rect 0,0,4096,4096 --pyramid 1 --z all -o top/ zstack/
```

```sh
wsitools convert --to cog-wsi  -o slide.cog.tiff slide.svs   # lossless tile-copy
wsitools convert --to ome-tiff -o slide.ome.tiff slide.svs
wsitools convert --to svs --codec jpegxl -o slide-jxl.svs slide.svs
wsitools convert --to cog-wsi --bigtiff on -o slide.cog.tiff slide.svs
wsitools convert --to cog-wsi --no-associated -o slide.cog.tiff slide.svs
```

Common flags: `--codec`, `--quality k=v`, `--tile-size`, `--bigtiff
{auto,on,off}` (auto promotes when the predicted output exceeds ~2 GiB),
`--no-associated` or `--drop-associated KINDS` (see
[Choosing associated images](#choosing-associated-images)), `--description
TEXT` (see [Describing the image](#describing-the-image)), `--factor N` /
`--target-mag M` (downsample during conversion), `--rect X,Y,W,H` (crop
during conversion), `--workers`.

`--tile-size N` sets the output's tile edge. Without it, the output takes
the source's tiles when they're square and a multiple of 16 pixels.
Otherwise it gets 256 × 256 tiles, with a note: an MRXS reads as 340 × 256,
for example. Into SVS, TIFF, OME-TIFF, COG-WSI and BIF, whose tiles are
TIFF tiles, `--tile-size` must be a multiple of 16 (TIFF 6.0). DZI, SZI and
DICOM take any size, and IFE takes only 256.

**Targets:**

- **`cog-wsi`** — Cloud-Optimized GeoTIFF + WSI extension tags. Lossless
  verbatim tile-copy.
- **`svs` / `tiff` / `ome-tiff`** — Aperio-shaped SVS, generic tiled TIFF, or
  OME-TIFF. OME-TIFF carries only dimensions/MPP/magnification (see
  [ome-tiff-limitations.md](ome-tiff-limitations.md)).
- **`dzi`** — DeepZoom pyramid, OpenSeadragon-compatible (256×256 tiles, 1 px
  overlap, JPEG Q=85 default). Associated images are written as lossless PNG
  sidecars under `<stem>_associated/<type>.png`. MPP, magnification and scanner
  details go in a `scan-properties.xml` beside the `.dzi` (the file an SZI
  carries), so write each DZI to its own directory.
- **`szi`** — Smart Zoom Image: a DZI pyramid wrapped in a store-method ZIP,
  plus an optional `scan-properties.xml` from source metadata.
- **`dicom`** *(experimental)* — DICOM-WSI VOLUME instances. See
  [DICOM output](#dicom-output) below.
- **`bif`** *(experimental)* — Ventana/Roche DP 200-shaped BIF. See
  [BIF output](#bif-output) below.
- **`ife`** — [Iris File Extension](https://github.com/IrisDigitalPathology/Iris-File-Extension):
  JPEG/AVIF tiles with full metadata (MPP, magnification, ICC, associated
  images, attributes). A 256px-tiled JPEG/AVIF source tile-copies verbatim;
  otherwise the pyramid is re-encoded.

**Pixel size (MPP):** scanners often report slightly different X and Y pixel
sizes (NDPI, MIRAX, Philips and 3DHISTECH slides differ by up to 0.3%).
TIFF, COG-WSI, OME-TIFF, DICOM, DZI and SZI keep both. SVS, BIF and IFE have
room for one value, so they get the mean of the two. A slide whose X and Y
sizes are more than 1% apart has non-square pixels: converting it into SVS,
BIF or IFE is refused, since one value would misstate an axis.

### `downsample`
Reduce a slide by a power-of-2 `--factor N` (default 2) or to a `--target-mag M`,
**preserving the source container** (SVS→SVS, OME-TIFF→OME-TIFF, generic
TIFF→generic TIFF, COG-WSI→COG-WSI, DICOM→DICOM, BIF→BIF, IFE→IFE). Regenerates the full pyramid
from the new base, scales MPP ×N / magnification ÷N, and copies associated
images byte-faithfully.

```sh
wsitools downsample -o slide-20x.svs slide-40x.svs
wsitools downsample --target-mag 10 -o slide-10x.svs slide-40x.svs
```

To downsample *into a different* container, use `convert --to <target>
--factor N`.

`--dry-run` runs the checks and reports the pyramid the downsample would
write, with an estimated size, and writes nothing. `--json` prints it as a
`"downsample"` document. `convert --dry-run` without `--rect` reports any
convert into SVS, TIFF, OME-TIFF, COG-WSI or DICOM the same way, as
`"convert"` (see
[machine-interface.md](machine-interface.md#convert-dry-run)).

**Keeping the source's codec.** `downsample`, `crop`, `convert --factor`
without `--codec`, `pyramidize` and `sparsify --rect` re-encode in the
source's own codec, and a lossless source stays lossless
(wsitools#218):
- LZW, Deflate and uncompressed stay so in TIFF, OME-TIFF and COG-WSI, and
  become LZW in SVS.
- A lossless JPEG 2000 source (its 5/3 wavelet, read from level 0's first
  tile) is written as lossless JPEG 2000, which is JPEG 2000 Lossless
  (`.90`) in DICOM.
- A lossless HTJ2K source is refused, since wsitools' HTJ2K encoder is lossy
  only. `convert --codec jpeg2000 --quality reversible=true` keeps it
  lossless, and `--codec htj2k` re-encodes it lossy.
- A lossless source into a target with no lossless codec wsitools writes is
  refused.

DICOM's `--quality` takes `reversible=true` with `--codec jpeg2000`.

### `crop`
Extract a rectangular region (`--rect X,Y,W,H`, level-0 coordinates) into the
**same container** as the source. The default re-encodes the exact extent;
`--lossless` snaps the rect to the source tile grid and copies L0 tiles verbatim
(byte-identical L0 — the output is a tile-aligned superset of the requested
rect). `--lossless` is refused for a source with overlapping tiles (a Ventana
BIF), which must be composited. Lower pyramid levels are rebuilt from the cropped base; the thumbnail is
regenerated from the crop region (label/macro/overview pass through).
The rebuilt levels keep the source's steps between levels (2× or 4×) and
stop at the first one that fits in one tile, so a small crop of a deep
pyramid doesn't get levels only a few pixels across. `--factor` does the
same.

`--dry-run` runs every check a crop makes (rect bounds, lossless support,
an existing output without `--force`) and reports the rectangle it would cut,
after a lossless crop's snap to the tile grid, the pyramid it would write,
and its estimated size, from a sample of tiles encoded as the real crop
would encode them (within a few percent on CMU-1). It creates no file.
`convert --rect ... --dry-run` reports the same. Add `--json` for a
document front ends and scripts can read (see
[machine-interface.md](machine-interface.md#crop-dry-run)).

```sh
wsitools crop --rect 20000,15000,8192,8192 -o region.svs slide.svs
wsitools crop --rect 20000,15000,8192,8192 --lossless -o region.svs slide.svs
wsitools crop --rect 20000,15000,8192,8192 --lossless --dry-run --json -o region.svs slide.svs
```

### `sparsify`
Shrink a slide by keeping only the tiles that hold tissue. Tissue tiles are
copied as stored, byte for byte (with `--rect`, level 0's; see below). The output is always new, in the input's
format or the one `--to` names:

- **SVS, generic TIFF, OME-TIFF:** every background tile of a level
  points at one shared blank tile of the background color, which readers show
  as plain glass.
- **COG-WSI, DICOM** (a directory, as `convert --to dicom` writes) **and
  IFE:** background tiles are left out, and wsitools and other wsireader-based
  tools show them white. DICOM levels with dropped tiles are written
  `TILED_SPARSE`. IFE copies only 256-pixel JPEG or AVIF tiles.
- **COG-WSI** stores a background tile empty (offset and byte count 0, as
  GDAL's `SPARSE_OK` does), since one shared tile would break the ascending
  tile order a COG requires. It also carries `GDAL_NODATA` 255, so GDAL shows
  empty tiles white rather than black; GDAL then treats pure-white pixels as
  no data too.

How tiles are chosen:

- A tissue detector picks the tiles to keep from a thumbnail of the whole
  slide. `--threshold ΔE` overrides its threshold (by default automatic, and at
  least 8).
- Or `--mask FILE` gives them, instead of the detector: GeoJSON polygons
  (plain, QuPath's, or wsiannotations' canonical JSON) in the slide's level-0
  pixels, also with `--rect`. Every level-0 tile a polygon overlaps is kept;
  one it only touches along an edge isn't. The polygons are merged, so
  overlaps don't matter, and holes are honored: a tile wholly inside a hole
  is dropped unless another polygon covers it. Points and lines are left out,
  with a warning. `--mask-class NAME` uses only the features of one class
  (QuPath's classification), such as a Tissue outline. Other formats (Aperio
  XML, NDPA, HALO) can be converted to GeoJSON with wsiannotations. A mask of
  many small pieces, as cell detections would be, is warned about: tissue
  between them could be dropped.
- With `--check all` (the default), every other level-0 tile is decoded at full
  resolution. It's kept anyway if it holds a stained object of at least
  `--min-object` µm² (default 40, about one lymphocyte nucleus), or if more
  than 1% of it is stained. `--check near` decodes only the tiles near the
  tissue; `--check off` trusts the detector, or keeps exactly the mask.
- A small hole in the detector's tissue (at most 16 tiles) is kept. If the
  check rescues many tiles, the detector's mask at its own lower threshold is
  kept as well.
- A lower level's tile is dropped only if every level-0 tile under it was.
- `--margin N` keeps N more level-0 tiles around the tissue or the mask.

`--rect X,Y,W,H` (level-0 pixels, as in `crop`) crops and sparsifies in one
pass, cutting the same crop as `crop --lossless`: the rectangle is snapped
outward to level 0's tile grid, level 0's tiles are copied as stored, and the
smaller levels are rebuilt from them, each half the one above (odd sizes
rounded up), streamed through the retile engine. Memory stays bounded however
large the rectangle; a whole slide is fine. They're encoded
in the source's codec where the target holds it (LZW stays LZW in a TIFF or
OME-TIFF), else in JPEG, at quality 85 or the source's own if
higher. The report gives both rectangles and the rebuilt levels' codec, and the
provenance the snapped rectangle. Only level 0's tiles inside it are checked;
a rebuilt level's tile is dropped only if every level-0 tile under it was. The
thumbnail is made again from the crop; the label and macro are kept. A
rectangle with no tissue in it, or none of the mask, is refused.

The output records how it was made (`info` shows it as `Sparsified`). DICOM
records it in the Derivation Description and a Contributing Equipment item,
IFE in the attribute `wsitools-sparsify`.
`--dry-run` reports what would be dropped and writes nothing; `--json` prints
the report as JSON for a dry run or a real one (see
[machine-interface.md](machine-interface.md#sparsify-dry-run)).
`--icc embed|ignore` keeps or drops the ICC profile (see
[ICC profiles](#icc-profiles)).

Refused in this version, before any work: slides of several scanned regions,
focal planes or channels; MRXS and BIF (their tiles overlap); a source whose
tiles would have to be re-encoded (NDPI, or LZW tiles to DICOM).

In the TIFF family each level's blank tile is made to decode like the level's
own tiles. A JPEG level's reuses one of its tiles' headers and tables; an
uncompressed, LZW or Deflate level's is encoded the same way. A JPEG 2000,
HTJ2K, WebP, AVIF or JPEG XL level's is encoded to match one of its tiles (for
JPEG 2000, YCbCr with its chroma subsampling, as Aperio's 33003 is, or RGB),
then decoded back and checked before it is used; a level it can't match is
refused. COG-WSI, DICOM and IFE need no blank tile.

A sparsified slide converts like any other and stays sparse: `convert` stores
a shared blank tile once, and keeps a DICOM or IFE slide's missing tiles
missing in DICOM, or as one shared white blank tile (what a missing tile reads
as) in the TIFF family. COG-WSI stores missing tiles empty, with
`GDAL_NODATA` 255, and writes a copy of a shared blank tile into each slot,
since a COG stores a level's tiles in order at ascending offsets.

```sh
wsitools sparsify -o sparse.svs slide.svs
wsitools sparsify --dry-run -o sparse.svs slide.svs
wsitools sparsify --to cog-wsi --min-object 10 -o sparse.tiff cytology.svs
wsitools sparsify --to dicom -o sparse-dicom slide.svs
wsitools sparsify --rect 20000,10000,8000,6000 -o tumor.svs slide.svs
wsitools sparsify --mask annotations.geojson --mask-class Tissue -o sparse.svs slide.svs
```

### `depyramidize`
Keep a slide's full-resolution level and its label, macro and thumbnail, and
drop the reduced levels: an archival step (wsitools#176). Level 0's tiles are
copied as stored, in the input's format (SVS, generic TIFF, OME-TIFF,
COG-WSI, DICOM or IFE); a sparsified slide's shared and missing tiles stay
so. It is `convert --to <the input's format> --keep-levels 0`, with a report.

The output is readable by wsireader, OpenSlide and tifffile, but it isn't a
conforming pyramid: viewers decode level 0 for every zoomed-out view, so they
are slow there, and a one-level SVS may not suit SVS readers that expect the
reduced levels. The report notes both. The reduced levels can be rebuilt
later, though not identically.

The output records the dropped levels' sizes, tile sizes, codec and quality
and, for a JPEG level, its quantization tables and colorspace (about 100 to
200 bytes a level; a level encoded as the one before says `same`), as one
line such as
`wsitools/0.49.0 depyramidize kept=0 dropped=1:11500x8228/256/jpeg/q59/rgb/tq000/_9sAQw...,2:2875x2057/256/jpeg/q79/rgb/tq000/_9sAQw...`
(`info` shows it as `Depyramidized`). `pyramidize` rebuilds the levels from
it. A DICOM's record, in Derivation Description, holds at most 1024
characters; one that would run longer keeps no tables. It is in the SVS ImageDescription
(`WSITools Depyramidize`), a CommentAnnotation in the OME-XML, the TIFF and
COG-WSI provenance string, the DICOM Derivation Description, or the IFE
attribute `wsitools-depyramidize`.

`--dry-run` reports each level's stored bytes, what would be dropped and the
output's estimated size, and writes nothing; `--json` prints the report as
JSON for a dry run or a real one (see
[machine-interface.md](machine-interface.md#depyramidize-dry-run)). A slide
with level 0 only is copied, and the report says there was nothing to drop.
`--no-associated` leaves out the label, macro, thumbnail and overview;
`--drop-associated` leaves out the ones it names (see
[Choosing associated images](#choosing-associated-images)), and then the
estimate is `null`.

Refused: BIF (a BIF with fewer levels is untested with real readers), DZI,
SZI, MRXS and NDPI inputs; slides of several scanned regions, focal planes
or channels.

```sh
wsitools depyramidize --dry-run -o archive.svs slide.svs
wsitools depyramidize -o archive.svs slide.svs
```

### Reversible JPEG XL archives

`--reversible` on `convert` and `transcode` is an archival step
(wsitools#176): it recompresses a slide's JPEG tiles as JPEG XL with no
further image loss, and restores them later byte for byte.

```sh
wsitools transcode --codec jpegxl --reversible --dry-run -o archive.svs slide.svs
wsitools transcode --codec jpegxl --reversible --allow-nonconformant -o archive.svs slide.svs   # archive
wsitools transcode --codec jpeg --reversible -o restored.svs archive.svs                        # restore
```

**Archiving** (`--codec jpegxl`) copies the slide into its own format (SVS,
TIFF, OME-TIFF, COG-WSI or DICOM; a Philips TIFF becomes a generic TIFF), and
recompresses each JPEG tile with libjxl's JPEG reconstruction. Each JPEG XL
tile carries the data to rebuild its JPEG exactly, LF smoothing is off, and
a digest of the JPEG is stored in the tile. Every tile is checked to rebuild
as it is written. The associated images are copied unchanged. Tiles are
about a third smaller: CMU-1.svs, 177.6 MB, archives to 109.9 MB.
`--quality effort=N` sets libjxl's effort, 1 to 9 (default 7). Each level
keeps what restoring it needs in private tags 65088–65090 (its JPEGTables,
the bytes its reader added to each tile, and its Photometric; see
[tiff-tags.md](tiff-tags.md)).

**Restoring** (`--codec jpeg`) gives back every level's JPEG tiles and
JPEGTables byte for byte, each tile checked against its digest. The file
itself isn't the original byte for byte: its directories and offsets differ.

**DICOM** archives a DICOM slide's JPEG frames, each a complete JPEG, as
JPEG XL JPEG Recompression (`1.2.840.10008.1.2.4.111`), which needs nothing
beyond the frames to restore. Each instance is labeled as its JPEGs are
(PS3.5 A.4.12): the Photometric Interpretation of the JPEG (`YBR_FULL_422`
for a YCbCr one, 4:4:4 too, since `.111` allows no `YBR_FULL`; `RGB` for an
RGB one), and lossy `ISO_10918_1`, as the recompression adds no loss. The
archive's record is joined after the Derivation Description it inherits
(`<depyramidize's or sparsify's> | wsitools/... transcode reversible-jpegxl
...`), so `pyramidize` still finds `depyramidize`'s record in it. Each
instance also records what it was before the archive, in its **Original
Attributes Sequence** (0400,0561), PS3.3's place for values a modifying
system changed:
- its SOP Instance, Series Instance and Pyramid UIDs;
- its Instance Number, Image Type and Content Date and Time;
- its Derivation Description and Contributing Equipment.

Restoring writes the rebuilt JPEGs as JPEG Baseline and writes those values
back. The restored series is the pre-archive one again: the same UIDs,
numbering and provenance, with no record of the round trip. An instance
that can't be told apart from another of its role and size has no record
and gets new UIDs; that covers a level stored as a concatenation, or a
Z-stack beside its EDF image. An archive made before this (wsitools#260)
records nothing, so its restore is a new series that keeps the inherited
record. Leica-4's frames, 50.4 MB, archive to 41.1 MB.
Any DICOM JPEG XL frame that carries JPEG reconstruction data is labeled
`.111` when copied. A DICOM archive copies only into DICOM: the TIFF
family restores from tags it doesn't have. The dry run reports no `estimated_output_bytes` for
DICOM.

| | Guaranteed | Not guaranteed |
|---|---|---|
| Archive | every tile's JPEG and every level's JPEGTables recoverable byte for byte; no new image loss | readability in viewers without JPEG XL |
| Restore | the original tiles and JPEGTables exactly | the original file byte for byte |

**Reading an archive.** Few viewers open JPEG XL: OpenSlide and
Bio-Formats/QuPath can't, and SVS and OME-TIFF don't define it, which is
why those archives need `--allow-nonconformant`. Restore an archive before
viewing it elsewhere.
- **wsireader** restores every archive, reads its metadata and decodes its
  pixels: SVS and OME-TIFF archives since wsireader v0.100.0, TIFF, COG-WSI
  and DICOM ones before.
- **tifffile and imagecodecs** decode every archive, SVS and OME-TIFF
  included (tested with tifffile 2026.12.12 and imagecodecs 2026.11.11,
  wsitools#215). Their pixels match wsireader's decode exactly.
- **GDAL** reads JPEG XL tiles in a TIFF (compression 50002).

A decoded archive's pixels are close to the source's, not equal. A JPEG XL
decoder turns the recompressed JPEG's coefficients into pixels its own way.
The mean difference was 0.45 to 0.8 levels for YCbCr JPEGs (239551, and a
wsitools JPEG TIFF of CMU-1-Small-Region) and about 3.5 (max 54) for
Aperio's RGB JPEGs (CMU-1-Small-Region). The JPEGs themselves come back
byte for byte when restored.

RGB JPEGs (Adobe APP14 transform 0, as Aperio writes) decode darker, by a
nearly uniform `(1024 mod q_DC)/8` levels per channel, where `q_DC` is the
JPEG's DC quantizer: at most `(q_DC − 1)/8`. libjxl's encoder stores the
JPEG level shift of such a JPEG's DC as `1024 / q_DC` rounded down. libjxl
and jxl-oxide subtract the same value to rebuild the JPEG, so it comes back
exact, but their pixel decodes are short by the remainder. Aperio's DC
quantizer is 27: 3.125 levels, measured −3.13 on average. YCbCr JPEGs
don't show it, since the shift passes through the color transform there.

**How to tell an archive.** `info` shows its levels as
`jpegxl (reversible)`, with the quality of the JPEGs they rebuild, and its
provenance as `Reversible archive`, such as
`wsitools/<version> transcode reversible-jpegxl libjxl=0.13.0 lfs=0 effort=7`.
The provenance is in the SVS ImageDescription (`WSITools Transcode`), a
CommentAnnotation in the OME-XML, or the TIFF and COG-WSI provenance string,
and restoring removes it. `validate` rebuilds every archived tile against
its digest: a good archive gets a `reversible-jpegxl` note, and a tile that
doesn't rebuild is an `irreversible-tile` error. An SVS or OME-TIFF archive
also gets wsireader's `nonstandard-compression` warning on each level, since
neither format defines JPEG XL.

**Dry run.** `--dry-run` reads every tile's JPEG header for what libjxl
can't recompress, recompresses 24 tiles per level to estimate the archive's
size, and writes nothing; `--json` prints the report as JSON (see
[machine-interface.md](machine-interface.md#reversible-dry-run)).

**Refused**, writing nothing:
- a JPEG libjxl can't recompress reversibly (arithmetic-coded, 12-bit,
  lossless or CMYK, or tables it can't keep): a level holds one compression,
  so the whole slide is refused, naming the tile;
- levels that aren't JPEG, and other formats (DICOM, BIF, IFE, DZI, SZI,
  NDPI, MRXS);
- a different target from the source's format;
- `--factor`, `--target-mag`, `--rect`, `--tile-size`, `--lossless`,
  `--z all` and `--pyramid all`, and `--quality` other than `effort=N`;
- for a restore, a slide that isn't an archive, `--quality` and
  `--keep-levels`.

Archiving composes with `--keep-levels` (archive level 0 alone, say) and
with a sparsified slide, whose shared blank tiles stay shared.

**Working with an archive.** Sparsify and depyramidize before archiving.
Afterwards, a copy of an archive into its own format stays restorable: a
plain `convert`, `--keep-levels`, `depyramidize`, and label, macro or
thumbnail edits keep each level's restore tags and the provenance. Steps
that would leave it unrestorable refuse it, saying to restore first:
`sparsify` (its blank tile), a lossless crop (its rebuilt levels), and a
copy into another format or into DICOM. A re-encode (`--codec`, `--factor`,
a lossy crop) decodes the archive like any JPEG XL slide, and its output is
an ordinary slide, not an archive.
`capabilities --json` shows the targets that take `--reversible` as
`reversible`.

### `pyramidize`
Rebuild a slide's reduced levels from level 0, keeping level 0's tiles and
the label, macro and thumbnail as stored: the reverse of `depyramidize`
(wsitools#213), in the input's format (SVS, generic TIFF, OME-TIFF, COG-WSI,
DICOM or IFE). The levels are built by streaming level 0 through the retile
engine, so memory stays bounded whatever the slide's size.

**How they're computed.** The first rebuilt level is read straight from
level 0 through the decoder's own reduction (wsitools#266): libjpeg's IDCT
scaling at 1/2, 1/4 or 1/8 for JPEG, or JPEG 2000's resolution levels. Other
codecs are decoded in full and block-averaged. Each smaller level is then a
2×2 average of the one above, and past 8× those steps pick up from there.
That skips most of the full-size decode. On a 108071 × 84441 GT450 slide,
whose levels are 4× apart, pyramidize took 48.7 s instead of 88.8 s, and
half the CPU. The levels also match the scanner's own a little better: 40.5
dB from its level 1 instead of 40.0. Where level 0's size isn't a multiple
of the reduction, the partial block past its edge reads as background, so
the level's last column or row averages that in. The box steps repeat the
edge pixel there instead. A sparse level 0 (`sparsify`'s) is still decoded
in full, since its dropped tiles are painted first.

**Which levels.**
- A slide `depyramidize` wrote records its dropped levels, and they are
  rebuilt as they were: at their recorded size, even where the scanner
  rounded down (CMU-1's 11500 × 8228); their tile size and codec; and, for
  JPEG, with their own quantization tables, in their own colorspace (RGB
  for Aperio's, YCbCr for most others). CMU-1's levels come back RGB at
  Q≈65 and Q≈82, with the original's tables byte for byte. The pixels are
  recomputed from level 0, so the tiles aren't the original bytes, and a
  level's size differs by a few percent.
- Otherwise give the levels:
  - `--level-ratio N`: each level N times smaller than the one above, down
    to the first that fits a tile;
  - `--level-factors 4,8,16`: each level's reduction from level 0, for an
    uneven pyramid such as Grundium's.

  Factors are powers of 2 (others need engine work, wsitools#136). The
  levels then use level 0's tile size, codec, tables and colorspace, and
  their sizes round up.
- Either flag overrides a record. `--quality N` encodes every rebuilt level
  at quality N instead of the recorded tables.

**A sparse level 0 stays sparse** (wsitools#252). When level 0 has dropped
tiles, as a sparsified slide's does, a rebuilt tile over only dropped
level-0 tiles is dropped too, as `sparsify` drops a smaller level's tiles.
It is stored as `sparsify` stores them: as the level's shared blank tile in
SVS, TIFF and OME-TIFF, as an empty tile in COG-WSI, and left out of DICOM
and IFE. So `sparsify`, `depyramidize`, `pyramidize` gives back the sparse
slide's layout, at about its size. Level 0's dropped tiles are the ones it
leaves out and the ones that share one stored tile of a single color; a
tile several cells share that holds anything else counts as tissue.
- A kept rebuilt tile over both kinds is built with the dropped tiles in
  the background color: the one `sparsify` recorded, else the blank tile's,
  else white. `depyramidize` and `pyramidize` keep `sparsify`'s record
  (`info` shows it as `Sparsified`), in DICOM's Derivation Description and
  the TIFF and COG-WSI provenance too, beside their own.
- A kept tile at the tissue's edge differs from the scanner's own, which saw
  faint glass where `sparsify` dropped tiles.
- The report gives each level's dropped tiles, and where the background
  came from.

The input's own reduced levels are replaced. A smallest level more than 16
tiles across gets a warning (viewers decode it for every zoomed-out view),
with factors to add. The output records how its levels were made, as
`wsitools/<version> pyramidize from=record levels=1:11500x8228/256/jpeg/q65,...`
(`info` shows it as `Pyramidized`), in place of depyramidize's record.

`--dry-run` reports the levels it would write and writes nothing; `--json`
prints the report (see
[machine-interface.md](machine-interface.md#pyramidize-report)).
`--no-associated`, `--drop-associated` and `--description` work as for
depyramidize. `--icc embed|ignore` keeps or drops the ICC profile (see
[ICC profiles](#icc-profiles)).

**IFE** (wsitools#225): an IFE's layers are 2× apart down to one 256-pixel
tile, by format, so an IFE takes `--level-ratio 2` or a record of 2× steps,
and `--level-factors` is refused.
- The layers are written in level 0's codec, with level 1's quality and,
  for JPEG, its tables. Layer sizes are level 0's over the scale, rounded
  to the nearest pixel, as IFE readers report them.
- The record goes in the IFE attribute `wsitools-pyramidize`, and
  depyramidize's `wsitools-depyramidize` is removed.

Refused: reversible JPEG XL archives (restore first), BIF, DZI, SZI, MRXS
and NDPI inputs; slides of several scanned regions, focal
planes or channels; a record whose levels aren't power-of-2 reductions of
level 0.

```sh
wsitools pyramidize --dry-run -o restored.svs flat.svs
wsitools pyramidize -o restored.svs flat.svs
wsitools pyramidize --level-factors 4,16 -o pyramid.tiff flat.tiff
```

### Choosing associated images

`convert`, `crop`, `downsample`, `sparsify` and `depyramidize` copy a
slide's associated images. `--no-associated` leaves them all out.
`--drop-associated` leaves out only the kinds it names, comma-separated or
repeated, using the names `info` lists: `label`, `overview`, `macro`,
`thumbnail`, `map`, `probability`. An Aperio macro is listed as `overview`.
A common use is to drop the label, which may carry patient identifiers,
while keeping the overview and thumbnail:

```sh
wsitools convert --to svs --drop-associated label -o deid.svs slide.svs
wsitools crop --rect 0,0,8192,8192 --drop-associated label,overview -o roi.tiff slide.tiff
```

- The overview usually shows the slide's label too. Drop both to leave the
  label out entirely.
- A kind the slide doesn't have is noted in the log, not refused.
- An SVS always carries a thumbnail. SVS readers take the image after
  level 0 as the thumbnail whatever it is. Without one, Aperio ImageScope,
  tifffile, OpenSlide and wsireader read a one-level slide's label as the
  thumbnail, and ImageScope and tifffile read a reduced level as the
  thumbnail and lose it from the pyramid (wsitools#264). So with
  `--no-associated` or `--drop-associated thumbnail` into SVS, wsitools
  leaves out the source's thumbnail but renders a new one from the
  written pyramid, as it does for a source that has none, and prints a
  note saying so. A crop's thumbnail shows the crop.
- A BIF always carries an overview, with the label in its top band. With
  `--no-associated`, or with `label` and `overview` dropped, wsitools builds
  it from the pyramid with a blank label band. With only `label` dropped,
  the band shows the top of the source's overview.
- `capabilities --json` lists the kinds each target takes as
  `drop_associated`. SVS's list leaves out `thumbnail`.

### Describing the image

`convert`, `crop`, `downsample`, `sparsify` and `depyramidize` take
`--description TEXT`, a note about the image, such as what a crop shows.
Each target keeps it where its readers look for one:

| Target | Where |
|---|---|
| SVS | the `ImageDescription` of level 0 and of the thumbnail, as a `;` segment after the geometry, where Aperio ImageScope's Extract Image Region puts it |
| TIFF, COG-WSI | `description="..."` in level 0's provenance `ImageDescription` |
| OME-TIFF | the main image's `<Description>` in the OME-XML (replacing one there) |
| DICOM | Image Comments (0020,4000) on every instance |

```sh
wsitools crop --rect 14633,18984,8105,7398 --description "tumor margin, block A2" -o roi.svs slide.svs
```

An SVS crop's level 0 then reads as ImageScope's would, with a first line
naming wsitools (ImageScope's names its own library, `Aperio Image Library
v12.4.7`):

```
Aperio Image, wsitools/0.49.0
49152x40960 [14633,18984 8105x7398] (512x512) JPEG/RGB Q=88;tumor margin, block A2;<the source's description>
```

- An SVS keeps the descriptions already in its source: a new one goes
  before them.
- `|`, line breaks and other control characters are refused: SVS readers
  split the description on them.
- Into SVS, TIFF and COG-WSI, text outside ASCII is refused: those keep it
  in a TIFF ASCII field, and ImageScope reads its bytes in the Windows code
  page, so UTF-8 shows garbled there (`café` as `cafÃ©`). OME-TIFF and DICOM
  take any text.
- DZI, SZI, IFE and BIF have no place for a description, so `--description`
  into them is refused, as it is with `--anonymous`.
- `capabilities --json` shows the targets that take one as `description`.

### ICC profiles

`convert`, `transcode`, `crop`, `downsample` and `region` take
`--icc embed|apply|ignore`, the choices of ImageScope's Extract Region
(wsitools#134). `pyramidize` and `sparsify` take `embed` and `ignore`:

| `--icc` | Pixels | Profile written |
|---|---|---|
| `embed` (default) | as stored | the source's |
| `apply` | converted from the source's profile to sRGB, so re-encoded | none |
| `ignore` | as stored | none |

```sh
wsitools convert --to tiff --icc apply -o srgb.tiff slide.svs
wsitools region --max-size 1024 --icc apply -o preview.png slide.svs
```

- **`region`** writes the profile into its image under `embed`: a PNG
  `iCCP` chunk, JPEG APP2 segments or TIFF tag 34675. It used to write none.
- **`apply` re-encodes.** A convert that would copy tiles re-encodes them
  instead, in the source's codec at its estimated quality, as `--factor`
  does; a lossless JPEG 2000 source stays lossless. `--lossless`,
  `--reversible` and a BIF without `--codec jpeg`, `--factor` or
  `--target-mag` copy tiles as stored, so they refuse `apply`. So do
  `pyramidize` and `sparsify`, which copy level 0's tiles as stored.
- **Only images the profile describes are converted:** the pyramid, and
  the associated images wsireader reports as built from it (an Aperio
  thumbnail). Labels, macros and overviews come from other cameras and
  are copied as they are.
- **A source with no profile:** under `apply` its pixels are taken as sRGB
  and kept as they are, so tiles can still be copied, with a note on stderr
  and in the dry run's `notes`.
- **DICOM** writes a profile for every color image, as the Whole Slide
  Microscopy image requires: sRGB's under `apply` and `ignore`, as for a
  source without one. Under `embed`, a label or overview gets the profile
  the source stores on that image, and sRGB's if it stores none, never the
  slide's (wsitools#254). The slide's profile describes the main camera,
  and sRGB is how any viewer shows an untagged image. A Leica GT450, for
  example, stores no profile on its label and overview, and its slide
  profile is 13 MB. The thumbnail, made from the pyramid, gets the slide's.
- **DZI and SZI** have nowhere to keep a profile, so `embed` and `ignore`
  are the same there.
- `apply` needs color management (lcms2). A build without it
  (`-tags nolcms2`), or a profile lcms2 can't use, refuses `apply`;
  `capabilities --json` reports `icc_apply`.

---

## DICOM output

> **Experimental.** `convert --to dicom` emits conformant DICOM-WSI VOLUME
> instances.

By default it writes the **full-resolution pyramid** — one instance per source
level as `<dir>/level-<n>.dcm` (n=0 = full resolution) — as a multi-instance
Series sharing Study/Series/FrameOfReference UIDs, written atomically (temp dir →
rename, never a partial pyramid). `--level N` selects a single level instead.

```sh
wsitools convert --to dicom -o out_dir/ slide.svs
wsitools convert --to dicom --level 0 -o level0.dcm slide.svs
```

- **Verbatim source (DICOM / JPEG-baseline / JPEG 2000):** compressed tiles are
  copied verbatim and re-encapsulated as TILED_FULL multi-frame PixelData.
  `PhotometricInterpretation` and transfer syntax are derived from the actual
  frame (JPEG-baseline: RGB / `YBR_FULL_422` / `YBR_FULL`; JPEG 2000: RGB /
  `YBR_ICT` / `YBR_RCT` / `MONOCHROME2` with a lossless/lossy transfer syntax).
  The source ICC profile is carried through, or a canonical sRGB profile is
  synthesized when absent. Labels and overviews keep their own profile, or
  get sRGB's (see [ICC profiles](#icc-profiles)).
- **Associated images** (full-pyramid mode) are emitted as single-frame
  instances in the same Series at `<dir>/<type>.dcm`. Ones whose codec is not a
  DICOM transfer syntax (e.g. the LZW label on an Aperio SVS) are decoded and
  stored as uncompressed native RGB so the barcode stays scannable.
  `--no-associated` skips them; `--level N` emits none.
- **JPEG XL:** `--codec jpegxl` re-encodes the pyramid as JPEG XL (`.112`),
  coded in RGB rather than XYB and labeled RGB (the Whole Slide Microscopy
  image lists no XYB Photometric Interpretation), and lossy with method
  `ISO_18181_1`; `--quality 100` writes JPEG XL Lossless (`.110`), RGB.
  Lossy frames are coded in libjxl's modular mode: its default VarDCT mode,
  coded in RGB, leaves red far off in dark tissue. Coding without XYB costs
  some compression at a given quality (about 1.4× XYB's size at the default).
- **JPEG XL in XYB, opt-in** (wsitools#230): DICOM CP 2693, which would add
  `XYB` to the Whole Slide Microscopy image's Photometric Interpretations, is
  still in progress (Work status). Until it is final, XYB stays opt-in.
  - `--quality xyb=true` (or `q=85,xyb=true`) with `--codec jpegxl` codes
    lossy frames in XYB and labels them `.112` / `XYB`. That's about 30%
    smaller than RGB at the same distance. It warns that the label isn't in
    the standard yet, and `validate` reports a `provisional-value` warning.
    Lossless (`--quality 100`) can't be XYB and is refused with it.
  - A copy of JPEG XL tiles (no `--codec`) is labeled by how each stream is
    coded, read from its headers. RGB tiles are `.112` / `RGB`, and tiles with
    JPEG reconstruction data are `.111`, as above. XYB tiles (wsitools' own
    lossy JPEG XL TIFFs, for one) are refused with a hint, unless
    `--quality xyb=true` labels them `XYB`. YCbCr tiles without
    reconstruction data, and tiles whose coding the headers don't show, are
    always refused: `.112` allows no label for them. Re-encode with
    `--codec jpegxl`.
  - DICOM's `--quality` is an integer 1 to 100 (default 90) or the knobs
    `q` and `xyb`.
- **Lossy history** (wsitools#227): every VOLUME instance records each
  lossy step its image has been through, not only its own frames' coding
  (PS3.3 C.7.6.1.1.5). Lossy Image Compression (0028,2110) stays `01` once
  any step was lossy, so a lossless re-encode of a JPEG slide is `01`. Method
  (0028,2114) and Ratio (0028,2112) list the steps earliest first.
  - Frames copied as stored keep a DICOM source's recorded history as it
    is. That covers a plain copy, a reversible JPEG XL archive or restore,
    `sparsify`, and level 0 of a lossless crop or `pyramidize`.
  - Re-encoded frames list the source level 0's history, then their own
    step. From a DICOM source that history is its recorded one. From any
    other source it is the coding of its tiles, with a ratio of
    uncompressed size over stored bytes (approximate, as C.7.6.1.1.5.2
    allows).
  - Lossless storage (LZW, Deflate, PNG, uncompressed, lossless JPEG 2000)
    adds no step.
  - DICOM defines no Method term for two codecs. wsitools extends the
    Defined Terms (PS3.5 6.3) with **`WEBP`** (lossy WebP, VP8) and
    **`AVIF`** (AVIF, AV1; any AVIF counts as lossy). These are the only
    values wsitools writes outside the standard's list.
- **Stitched sources** (a Ventana BIF, or a Leica SCN of several regions),
  whose tiles can't be copied as stored, are composited and re-encoded to
  JPEG-baseline, as with `--factor`. `--level` isn't supported for them.
- **As a transform target:** `convert --to dicom --factor N` reduces any source
  into a DICOM pyramid, and `downsample <dicom>` / `crop <dicom>` (± `--lossless`)
  emit a reduced/cropped DICOM directory. Re-encoded levels are JPEG-baseline and
  honor the source's chroma subsampling; a lossless crop's L0 is a verbatim
  frame-copy.
- **Tile order:** `--tile-order row-major` (the default) writes TILED_FULL
  instances, whose frames are row-major by definition. `column-major`,
  `hilbert` or `morton` writes TILED_SPARSE instances instead: frames are
  stored in that order and each carries its own Plane Position (Slide) in the
  Per-Frame Functional Groups. This applies to `convert`, `downsample` and
  `crop`. The header grows with the frame count, and some viewers and archives
  read only TILED_FULL, so keep row-major unless the consumer needs another
  order.

**Slide identity.** Every instance carries the slide's identifier in
**Container Identifier** (0040,0512), the attribute viewers display to tell
slides apart, and as the Specimen Identifier of its one specimen (one
`SpecimenUID` across the slide). In DICOM this is the laboratory's slide ID,
typically case–specimen–block–slide (e.g. `S12-3456 A1-2`). It is chosen in
this order:

1. `--container-id <text>` (on `convert`, `downsample` and `crop`);
2. a DICOM source's own Container Identifier (a DICOM→DICOM transform is the
   same slide);
3. the input's file name without extension (`CMU-1.svs` → `CMU-1`).

Values are limited to 64 characters (DICOM LO); a backslash becomes `_`. The
same name is written as Series Description, and a DICOM source's Accession
Number is carried. A scanner-recorded barcode (Leica SCN, Philips TIFF) goes to
**Barcode Value** (2200,0005) on the label/overview instances, never to the
Container Identifier, because barcodes are often internal numbers. From a
non-DICOM source, Patient ID is the placeholder `WSITOOLS`, and the study is
new.

**A DICOM source's study.** A DICOM→DICOM write (`convert`, `downsample`,
`crop`, `sparsify`, `depyramidize`, `pyramidize`, `label|overview replace`)
is the same patient, study, slide and specimen, in a new series. So a
processed or archived copy matches back to its study in a PACS or VNA. Every
instance copies these from the source, as they are:

- the Patient module (name, ID and issuer, birth date, sex; all of groups
  0010 and 0012);
- the study (Study Instance UID, date and time, Study ID, Accession Number,
  referring physician, description);
- the Series Number and Description;
- the Specimen module (specimen UID, identifier and preparation items), but
  not the Container Identifier, which `--container-id` can still set;
- the scanner (manufacturer, model, serial number, software versions,
  institution), and Acquisition DateTime;
- the label's Barcode Value and Label Text, on the label and overview.

The output gets a new Series Instance UID and SOP Instance UIDs. wsitools is
added to the source's Contributing Equipment, after any equipment the source
already lists. Two known scanner faults are repaired rather than copied:
- an Acquisition DateTime whose UTC offset isn't four digits loses the
  offset;
- a specimen item missing its Type 2 Issuer of the Specimen Identifier or
  Specimen Preparation Sequence gets them empty.

Leica GT450 has both.

`--anonymous` writes `ANONYMOUS` as the container/specimen and patient
identifiers and omits Series Description, Accession Number and Barcode Value
(an explicit `--container-id` still wins). From a DICOM source it starts a
new study, with none of the above copied. It only suppresses these fields:
wsitools does not de-identify, and pixels, label images and other metadata
are written unchanged.

```sh
wsitools convert --to dicom --container-id "S12-3456 A1-2" -o out_dir/ slide.svs
```

**Slide coordinates.** A DICOM→DICOM write (`convert`, `downsample`, `crop`,
`sparsify`, `depyramidize`, `pyramidize`) keeps where the source puts the
image on the slide. That keeps the scan area's box on the overview and
slide-space annotations in line. Every instance keeps the source's **Frame
of Reference UID**, so it stays in the source's coordinate system. Each
image's **Total Pixel Matrix Origin** (0048,0008), **Image Orientation
(Slide)** (0048,0102) and Pixel Spacing are set this way:

- a level on the pixel grid of a source level (one copied through, or rebuilt
  at its size over the whole slide) keeps that level's;
- any other level, such as one that `downsample` or `pyramidize` builds,
  takes level 0's origin. 3DHISTECH, Grundium and IDC pyramids do the same;
  PS3.3 doesn't say how a pyramid's levels line up;
- a crop's levels take level 0's origin moved to the crop's corner, along
  the source's orientation. The crop's own thumbnail does too;
- the label and overview keep theirs. `label|overview replace` puts the new
  image where the old one was, with its pixels spaced so it covers the same
  width. An added image (nothing replaced) gets the placeholders.

A sparse level's frame positions are worked out from these. `--anonymous`
writes a new Frame of Reference UID, still with the source's coordinates. A
non-DICOM source has no slide coordinates: every instance gets origin 0,0,
orientation `0\1\0\1\0\0` and a new Frame of Reference.

A DICOM **source** may be a single `.dcm` instance or a directory containing a
WSM series. A named `.dcm` opens the series it belongs to (its `SeriesUID`
siblings). If a directory holds more than one distinct series, wsitools refuses
with an error listing the candidates; pass a specific `.dcm` to disambiguate.

## BIF output

> **Experimental.** `convert --to bif` writes a Ventana/Roche DP 200-shaped BIF
> from any source.

The full pyramid is written as row-major `level=N` IFDs, plus a whole-slide
overview (carried from the source's overview/macro when present, else
synthesized) and synthesized scanner metadata (model, MPP, magnification). JPEG
sources are tile-copied verbatim; non-JPEG sources re-encode with `--codec jpeg`.
Each level's `PhotometricInterpretation` and `YCbCrSubSampling` describe the
tiles it holds: copied Aperio tiles stay 4:4:4 RGB, re-encoded tiles are
YCbCr 4:2:0. The source's ICC profile is written on level 0, as a DP 200 does.
Output renders in bio-formats / QuPath and libtiff-based readers.
`--factor`/`--target-mag`/`--rect` (and `downsample`/`crop` of a BIF) write the
reduced or cropped pyramid through a temporary JPEG TIFF whose tiles are then
copied, so a Ventana scan's overlapping tiles are composited. Plain
`convert --to bif` of a Ventana scan is refused (its overlapping tiles can't be
copied as-is).

The overview ("Label_Image") is the source's whole-slide photo when it has one,
else a synthesized slide showing the tissue. The source's label image is placed
in its top third, where BIF readers crop the label (a DP 200 has no separate
label or thumbnail image). The `Probability_Image` tissue map is written where
it can be exact: a BIF source's own map is carried, and a synthesized overview
gets one from tissue detection on the pyramid thumbnail (a port of
OpenScope's detector). An overview taken from another vendor's photo gets
none, since where the scanned tissue sits in that photo isn't recorded.
Limitations: single-AOI, no Z.

---

## Diagnostics

### `doctor`
Report installed codec libraries, physical RAM, and the active soft memory
limit (see [memory.md](memory.md)).

### `capabilities`
Report what this build can write: the commands, the codecs it can encode and
decode, and for each `convert --to` target its conformant and
non-conformant codecs, the tile orders it accepts, which sources a
`--rect --lossless` crop into it can copy, and which associated images
`--drop-associated` can leave out, and whether it takes `--description`;
and whether `--icc apply` works in this build.
`--json` prints a versioned
document for front ends and scripts (see
[machine-interface.md](machine-interface.md#capabilities)).

```sh
wsitools capabilities
wsitools capabilities --json
```

### `version`
Print the wsitools version and Go runtime info.
