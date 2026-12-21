# Format support

Which formats wsitools reads, writes, and transforms, plus the per-format
caveats. For command details see [commands.md](commands.md).

## Source formats accepted

SVS · Philips-TIFF · OME-TIFF (tiled) · BIF · IFE · generic tiled TIFF · NDPI ·
OME-OneFrame · Leica SCN (single-image) · Akoya QPTIFF (brightfield) · COG-WSI ·
DICOM-WSI.

Fluorescence slides (OME-TIFF, Leica SCN, QPTIFF or DICOM channels) are
readable by `info`, `region` and `validate`; the writers, transforms and edits
refuse them, since wsitools handles RGB brightfield only.

## Full matrix

| Source format | `info` | `region` | `dump-ifds` | `extract`¹ | `hash`² | convert *from*³ | convert *to*⁴ | `downsample` / `crop`⁵ | edit⁶ |
|---|:--:|:--:|:--:|:--:|:--:|:--:|:--:|:--:|:--:|
| SVS           | ✓ | ✓ | ✓ | ✓ | ✓ | ✓  | ✓ | ✓ | ✓ |
| Philips-TIFF  | ✓ | ✓ | ✓ | ✓ | ✓ | ✓  | — | — | — |
| OME-TIFF      | ✓ | ✓ | ✓ | ✓ | ✓ | ✓  | ✓ | ✓ | ✓⁷ |
| BIF           | ✓ | ✓ | ✓ | ✓ | ✓ | ✓  | ✓ | ✓ | — |
| generic-TIFF  | ✓ | ✓ | ✓ | ✓ | ✓ | ✓  | ✓ | ✓ | ✓ |
| NDPI          | ✓ | ✓ | ✓ | ✓ | ✓ | ✓* | — | — | — |
| OME-OneFrame  | ✓ | ✓ | ✓ | ✓ | ✓ | ✓* | — | — | — |
| Leica SCN     | ✓ | ✓ | ✓ | ✓ | ✓ | ✓* | — | — | — |
| QPTIFF¹¹      | ✓ | ✓ | ✓ | ✓ | ✓ | ✓  | — | — | — |
| COG-WSI       | ✓ | ✓ | ✓ | ✓ | ✓ | ✓  | ✓ | ✓ | ✓ |
| IFE           | ✓ | ✓ | — | ✓ | ✓ | ✓  | ✓ | ✓ | ✓ |
| DICOM-WSI     | ✓ | ✓ | — | ✓ | ✓⁸ | ✓ | ✓⁹ | ✓⁹ | ✓¹⁰ |

## Convert targets

The full output target set is `cog-wsi`, `svs`, `tiff` (→ generic-TIFF),
`ome-tiff`, `dicom`, `dzi`, `szi`, `bif`, `ife`. **DZI and SZI** are readable
sources too, as is **MIRAX** (`.mrxs`): they convert like any other format but
have no format-preserving `downsample`, `crop` or edit. `wsitools capabilities`
lists every source format the build reads.

Every target also accepts `--factor N` / `--target-mag M` to downsample during
conversion (scaling MPP ×N / magnification ÷N).

## SVS codecs

Aperio's *Digital Slides and Third-Party Data Interchange*
([PDF](Aperio_Digital_Slides_and_Third-party_data_interchange.pdf), "The Aperio
SVS File Format", p. 14) defines SVS as tiled TIFF/BigTIFF whose images "may be
compressed with LZW (lossless) compression, or with JPEG or JPEG2000 (lossy)
compression (JPEG2000 compression is preferred)". wsitools follows that list:

| codec | `--to svs` |
| --- | --- |
| `jpeg`, `jpeg2000` | conformant |
| `lzw` | conformant (lossless; Aperio notes LZW's 2–3× ratio runs into TIFF's 4 GB limit on large scans, hence BigTIFF) |
| `none` | gated: the spec lists uncompressed only for plain TIFF; `--allow-nonconformant` writes it |
| `deflate`, `htj2k`, `avif`, `webp`, `jpegxl` | gated: not SVS codecs, and the SVS reader can't decode them |

The format is set by the Aperio ImageDescription, not the extension: ImageScope's
LZW and uncompressed exports are `.tif` files with an Aperio header, which
wsireader and OpenSlide read as SVS. The SVS `crop` / `downsample` / `--factor`
emitters write JPEG or JPEG 2000 only, so an LZW source re-encodes to JPEG there
unless the target is tiff, ome-tiff or cog-wsi.

## Footnotes

**¹ `extract`** — works when the slide carries that associated image
(label/macro/thumbnail/overview); run `info` to list which.

**² `hash`** — `--mode pixel` works for every format; the default file-mode is a
single-file SHA-256.

**³ convert *from*** — readable as a convert source. **✓\*** marks a *stripped*
source: a tile grid is synthesized over the source strips, so `convert` decodes
and re-encodes (reproducible JPEG tiles) rather than doing a bit-exact
tile-copy. The lossless tile-copy fast path applies only to natively-tiled
sources (plain ✓).

**⁴ convert *to*** — available as a convert output target. **IFE**
([Iris File Extension](https://github.com/IrisDigitalPathology/Iris-File-Extension))
writes JPEG/AVIF tiles with full metadata (MPP, magnification, ICC, associated
images, attributes); a 256px-tiled JPEG/AVIF source copies tiles verbatim
(lossless), otherwise the pyramid is re-encoded.

**⁵ `downsample` / `crop`** — both are format-preserving transforms sharing one
support set (the ✓ rows). `downsample` reduces by `--factor N` / `--target-mag
M`; `crop` extracts `--rect X,Y,W,H` (level-0 coordinates), default re-encoding
the exact extent or `--lossless` snapping to the tile grid and copying L0 tiles
verbatim (byte-identical L0). Sources with no matching writer error with a
pointer to `convert --to … --factor`. To transform *into a different* container,
use `convert --to <target> --factor N`. A **BIF** downsamples or crops to a BIF
(re-encoded, compositing a Ventana scan's overlapping tiles); `--lossless` is
refused for a scan with overlapping tiles, which can't be copied verbatim. An
**IFE** downsamples or crops to an IFE in its own codec (JPEG or AVIF: IFE holds
one per file); `--lossless` copies its 256px level-0 tiles verbatim.

**⁶ edit (label/macro/thumbnail/overview remove|replace|rotate)** — pyramid tile
bytes are copied verbatim (no decode/re-encode); only the associated image
changes. Editable formats: **SVS**, **generic-TIFF**, **COG-WSI**, **OME-TIFF**,
**DICOM-WSI**¹⁰, and **IFE**. DICOM editing is surgical: only the target
`<type>.dcm` instance is dropped/replaced; the pyramid instances are copied
byte-for-byte; output is a directory (`<name>_edited/`); DICOMDIR (if present)
is dropped. IFE editing rebuilds through the IFE writer with pyramid tiles copied
verbatim (lossless) and the edited associated image re-encoded as PNG. `label
rotate {90,180,270}` rotates the label clockwise (label-only; 90/270 swap W/H);
available on all six editable formats. Formats with no writer — **NDPI**,
**Philips-TIFF**, **Leica SCN**, **QPTIFF** — and **BIF** (label embedded in the overview)
are not editable. See [commands.md](commands.md#associated-image-editing)
for per-type coverage.

**⁷ OME-TIFF editing is lossy** — the file is rebuilt and a minimal OME-XML is
regenerated. Pyramid pixels, geometry/MPP/magnification, ICC, and the other
associated images are preserved; instrument/acquisition/channel/vendor metadata
is not. An always-on warning fires on every OME-TIFF edit, and associated
replacements are JPEG-only. See [ome-tiff-limitations.md](ome-tiff-limitations.md);
for faithful OME metadata carry-through use
[Bio-Formats](https://www.openmicroscopy.org/bio-formats/).

**⁸ DICOM `hash`** — use `--mode pixel`; file-mode is undefined for a multi-file
series. `dump-ifds` is TIFF-only and does not apply to DICOM.

**⁹ DICOM-WSI write is experimental** — `convert --to dicom` emits conformant WSM
VOLUME instances from a DICOM, JPEG-baseline, or JPEG 2000 source, either a
single instance (`--level N`) or the full pyramid by default. DICOM is also a
transform target (`--factor`, `downsample`, `crop`). See
[commands.md](commands.md#dicom-output) for the full behavior.

**¹⁰ DICOM-WSI edit** — surgical editing: only the target `<type>.dcm` instance
is dropped or regenerated (as a native-RGB instance carrying the series' shared
UIDs); all pyramid instances are copied byte-for-byte. Output is a directory
(`<name>_edited/`). DICOMDIR, if present, is dropped.

**¹¹ QPTIFF** — Akoya (PerkinElmer) Vectra scans, read by wsireader v0.90.0+.
A brightfield scan converts to every target; its tiled levels copy verbatim,
and the coarsest level, which the scanner stores in strips, is re-encoded. A
multiplex fluorescence scan opens as one gray plane per band and is refused
by the writers, like other fluorescence slides.

## DICOM source input

A DICOM source may be either a single `.dcm` instance or a directory containing a
WSM series — pass the path to either. A named `.dcm` always opens the series it
belongs to (its siblings sharing the same `SeriesUID`), even when the directory
holds other slides. If a directory holds more than one distinct WSM series,
wsitools refuses with an error that lists the candidate series; pass a specific
`.dcm` of the slide you want.
