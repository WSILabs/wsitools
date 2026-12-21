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
TIFF, OME-TIFF and COG-WSI, and patches level 0's tile table in two copies:
`-shared` points every background slot at one tile's bytes, `-empty` gives
them offset and byte count 0. Everything else is as wsitools writes it, so
any difference from `-base` comes from the tile table. For DICOM it writes
`dicom-empty`, a TILED_SPARSE series with the background frames left out
(`dicomwriter.Options.EmptyTiles`); a DICOM frame can't be shared.

The background is a stripe pattern plus the partial right and bottom edge
tiles.

## What it reports

Each reader's read of a case is compared, tile by tile, with the same
reader's read of the case's base file: the other tiles must match exactly,
shared slots must show the shared tile, and for empty slots it reports
what the reader shows (a uniform color, mixed pixels, or an error).
Results go to `results.json` and a Markdown table.

## Results (2026-12-21)

CMU-1-Small-Region.svs (10×13 tiles of 240 px, 58 background tiles).
Readers: wsireader v0.94.0, OpenSlide 4.0.1, tifffile 2026.12.12,
Bio-Formats 9.0.0. Every reader showed the other tiles exactly as in the
base file.

| background slots | wsireader | OpenSlide | tifffile | Bio-Formats |
|---|---|---|---|---|
| shared, SVS / TIFF / OME-TIFF / COG-WSI | ok | ok | ok | ok |
| empty, SVS / TIFF / OME-TIFF / COG-WSI | error ("corrupt tile") | transparent | black | black |
| empty, DICOM (TILED_SPARSE) | white | transparent | n/a | black |

- **A shared tile works everywhere tested**, in every TIFF-family format.
- **An empty tile has no agreed look.** The same file shows transparent,
  black or white depending on the reader, and in Bio-Formats (and so
  QuPath) the background turns black. wsireader refuses an empty TIFF
  tile outright (WSILabs/wsireader#138).
