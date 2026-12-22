# sparse-probe: how readers handle shared and empty tiles

A check for `sparsify` (WSILabs/wsitools#144), before its design is
settled: which readers open a slide whose background tiles either share
one stored tile (a blank tile stored once) or hold no data at all (sparse
tiles), and what they show there.

## Run

```sh
go build -o bin/wsitools ./cmd/wsitools
go run ./scripts/qa/sparse-probe -src sample_files/svs/CMU-1-Small-Region.svs -out /tmp/sparse-probe
python scripts/qa/sparse-probe/check.py /tmp/sparse-probe --bfconvert /path/to/bftools/bfconvert
```

`check.py` needs numpy, tifffile and Pillow, plus whichever readers are
installed: `openslide-python` with `openslide-bin` for OpenSlide, and
Bio-Formats' `bftools` (Java) for Bio-Formats. A missing reader is skipped.
wsireader is read through `wsitools region`.

## What it writes

`main.go` converts the source with wsitools (a tile copy) to SVS, generic
TIFF, OME-TIFF and COG-WSI, and patches level 0's tile table in three
copies: `-shared` points every background slot at one tile's bytes, `-empty`
gives them offset and byte count 0, and `-blank` points them at one blank
tile appended to the file, built by `internal/blanktile` to match the
level's own tiles (as sparsify would store it). Everything else is as wsitools writes it, so
any difference from `-base` comes from the tile table. For DICOM it writes
`dicom-empty`, a TILED_SPARSE series with the background frames left out
(`dicomwriter.Options.EmptyTiles`); a DICOM frame can't be shared.

The background is a stripe pattern plus the partial right and bottom edge
tiles.

## What it reports

Each reader's read of a case is compared, tile by tile, with the same
reader's read of the case's base file: the other tiles must match exactly,
shared slots must show the shared tile, blank slots must show the blank
color within 3 levels per channel, and for empty slots it reports what the
reader shows (a uniform color, mixed pixels, or an error).
Results go to `results.json` and a Markdown table.

## Results (2026-12-21)

CMU-1-Small-Region.svs (10×13 tiles of 240 px, 58 background tiles).
Readers: wsireader v0.94.0, OpenSlide 4.0.1, tifffile 2026.12.12,
Bio-Formats 9.0.0, ASAP 2.2 (MultiResImageConverter), libtiff 4.7.2
(tiff2rgba), the Aperio Image Library v10 (Aperio's icomp converter,
ImageScope's reader family), and Aperio ImageScope v12.4.6 itself, checked
by hand. Wherever a reader opened a file, it showed the other tiles exactly
as in the base file.

| background slots | wsireader | OpenSlide | tifffile | Bio-Formats | ASAP | libtiff | Aperio | ImageScope |
|---|---|---|---|---|---|---|---|---|
| shared, SVS / TIFF / OME-TIFF / COG-WSI | ok | ok | ok | ok | ok | ok | ok | ok |
| blank (blanktile), SVS / TIFF / OME-TIFF / COG-WSI | ok | ok | ok | ok | ok | ok | ok | not checked |
| empty, SVS | error ("corrupt tile") | transparent | black | black | white | error | **hangs** | **crash** |
| empty, TIFF / COG-WSI | error ("corrupt tile") | transparent | black | black | black | error | **hangs** | **crash** |
| empty, OME-TIFF | error ("corrupt tile") | transparent | black | black | **crash** | error | **hangs** | **crash** |
| empty, DICOM (TILED_SPARSE) | white | transparent | n/a | black | n/a | n/a | n/a | not checked |

- **A shared tile works in every reader tested**, in every TIFF-family
  format.
- **A blanktile tile does too** (2026-12-22): every reader shows the blank
  color within 1 level per channel, in SVS (Aperio's shared JPEGTables and
  RGB components) as well as the YCbCr formats.
- **An empty tile has no agreed look.** The same file shows transparent,
  black or white depending on the reader; Bio-Formats (and so QuPath)
  shows black. libtiff refuses it ("Invalid tile byte count"), so viewers
  built on plain libtiff fail; wsireader refuses it too
  (WSILabs/wsireader#138); ASAP crashes on an OME-TIFF with empty tiles
  (access violation).
- **Aperio's software can't read an empty tile.** Its library (icomp)
  hangs at the first one in every TIFF format, and ImageScope v12.4.6
  crashes on all four. It shows the shared files correctly.
- Not yet checked: other viewers with their own readers (commercial
  viewers; GDAL; Slim for DICOM).
