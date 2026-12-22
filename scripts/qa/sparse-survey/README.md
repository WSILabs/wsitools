# sparse-survey: how much of a slide is background

A measurement for `sparsify` (WSILabs/wsitools#144), before its design is
settled: how many of a slide's stored tiles are background, and how many
bytes sharing one blank tile per level could save.

## Run

```sh
go run ./scripts/qa/sparse-survey -out survey.jsonl slide1.svs slide2.ndpi dicom-dir/ ...
```

It decodes every tile of every level of the slide's default plane, so a
multi-GB slide takes minutes (`-workers`, default one per CPU). One JSON
line per slide goes to `-out` (appended), and a Markdown table to stdout.

## What it measures

Each tile's content area (an edge tile cut to the level size) is tested
against three fixed criteria, reported side by side. They are a measuring
stick, not a proposal for sparsify's detector.

- **flat**: every pixel within ±4 of the tile's first pixel, per channel
  (scanner fill or padding, any color).
- **bg99**: at least 99% of pixels within ±20 per channel of the slide's
  background color.
- **bg95**: the same at 95%.

The background color is the most common color (in 8-value bins) of the
coarsest level. It differs by scanner: CMU-1.ndpi's is a warm gray near
(203, 193, 180), which a fixed near-white cutoff misses entirely.

"Saved" bytes are the stored (compressed) bytes of the marked tiles minus
one tile per level: an upper bound for a tile copy that points every
background slot at one stored tile. A re-encode's savings depend on that
encoder's blank-tile size. Tiles the slide already leaves out
(`wsireader.ErrSparseTile`: MRXS, TILED_SPARSE DICOM) are counted as
absent, and percentages are of the stored tiles.

## Results (2026-12-21)

34 full-size brightfield slides from the local fixture pool (not the small
crops in wsi-fixtures), wsireader v0.94.0. Each cell is "% of stored
tiles, % of stored bytes saved". Slides that share a name across formats
(CMU-1.svs, CMU-1.ndpi, CMU-1.mrxs) are different slides, so rows don't
compare formats.

| slide | format | codec | background | levels | stored tiles | absent | errors | stored MB | flat | bg99 | bg95 |
|---|---|---|---|---|---|---|---|---|---|---|---|
| CMU-1.svs | svs | jpeg | 243,243,243 | 3 | 24813 | 0 | 0 | 184 | 4.6%, 1.7% | 76.6%, 29.3% | 78.7%, 30.4% |
| CMU-2.svs | svs | jpeg | 242,242,242 | 4 | 38805 | 0 | 0 | 401 | 5.3%, 1.4% | 64.6%, 17.6% | 65.7%, 18.0% |
| 239551.svs | svs | jpeg | 242,243,242 | 3 | 3690 | 0 | 0 | 27 | 0.4%, 0.1% | 79.6%, 34.6% | 82.7%, 37.1% |
| JP2K-33003-1.svs | svs | jp2k | 242,242,241 | 3 | 4569 | 0 | 0 | 63 | 0.0%, 0.0% | 2.1%, 0.1% | 18.6%, 9.2% |
| scan_620_.svs | svs | jpeg | 251,253,250 | 4 | 6648 | 0 | 0 | 265 | 36.7%, 4.3% | 56.4%, 21.2% | 58.0%, 22.4% |
| CMU-1.tiff | generic-tiff | jpeg | 244,244,243 | 9 | 31098 | 0 | 0 | 222 | 0.7%, 0.2% | 76.0%, 24.9% | 78.4%, 26.2% |
| scan_619_grundium_pyramid_TIFF.tif | generic-tiff | jpeg | 237,237,237 | 1 | 4452 | 0 | 0 | 280 | 8.5%, 0.6% | 34.4%, 15.6% | 40.1%, 19.1% |
| CMU-1.ndpi | ndpi | jpeg | 203,193,180 | 4 | 8014 | 0 | 0 | 203 | 0.0%, 0.0% | 76.7%, 33.0% | 79.8%, 34.6% |
| Hamamatsu-2.ndpi | ndpi | jpeg | 220,225,219 | 6 | 7014 | 0 | 0 | 207 | 0.1%, 0.0% | 70.7%, 44.0% | 71.6%, 44.6% |
| OS-2.ndpi | ndpi | jpeg | 228,227,237 | 10 | 47632 | 0 | 0 | 1005 | 0.0%, 0.0% | 35.5%, 19.2% | 57.5%, 37.5% |
| Philips-1.tiff | philips-tiff | jpeg | 234,228,234 | 8 | 8239 | 0 | 0 | 331 | 0.0%, 0.0% | 28.8%, 13.8% | 51.4%, 28.2% |
| Philips-2.tiff | philips-tiff | jpeg | 254,254,254 | 10 | 107500 | 0 | 0 | 971 | 79.2%, 45.8% | 87.9%, 63.4% | 94.0%, 80.5% |
| Philips-4.tiff | philips-tiff | jpeg | 253,253,253 | 9 | 31710 | 0 | 0 | 387 | 64.2%, 27.6% | 63.1%, 27.0% | 63.1%, 27.0% |
| Leica-1.scn | leica-scn | jpeg | 226,224,227 | 5 | 5844 | 0 | 0 | 290 | 0.0%, 0.0% | 45.1%, 16.3% | 48.9%, 17.8% |
| Leica-2.scn | leica-scn | jpeg | 0,0,0 | 6 | 25663 | 0 | 0 | 2292 | 37.7%, 2.0% | 0.0%, 0.0% | 0.0%, 0.0% |
| CMU-1.mrxs | mrxs | jpeg | 254,254,254 | 10 | 49634 | 408459 | 0 | 563 | 4.2%, 0.9% | 44.4%, 16.0% | 46.0%, 16.7% |
| CMU-2.mrxs | mrxs | jpeg | 254,254,254 | 10 | 92950 | 365143 | 0 | 1303 | 2.6%, 0.4% | 25.2%, 7.0% | 26.4%, 7.4% |
| CMU-3.mrxs | mrxs | jpeg | 254,254,254 | 10 | 60914 | 397179 | 0 | 679 | 4.2%, 0.9% | 40.4%, 13.5% | 41.5%, 14.1% |
| Ventana-1.bif | bif | jpeg | 235,234,235 | 8 | 688 | 0 | 0 | 211 | 0.0%, 0.0% | 56.8%, 31.2% | 61.0%, 33.4% |
| OS-2.bif | bif | jpeg | 238,238,238 | 10 | 10263 | 0 | 0 | 2779 | 21.2%, 2.2% | 37.5%, 16.4% | 49.1%, 28.3% |
| Leica-1.ome.tiff | ome-tiff | jpeg | 226,225,227 | 5 | 5844 | 0 | 0 | 229 | 0.0%, 0.0% | 46.4%, 14.7% | 49.3%, 15.8% |
| 3DHISTECH-1 | dicom | jpeg | 254,254,254 | 10 | 4434 | 0 | 0 | 388 | 9.6%, 0.4% | 55.2%, 21.8% | 56.8%, 22.7% |
| Leica-4 | dicom | jpeg | 249,249,249 | 3 | 8546 | 0 | 0 | 56 | 4.1%, 1.1% | 77.3%, 26.9% | 80.8%, 29.5% |
| scan_621_grundium_dicom | dicom | jpeg | 254,254,254 | 3 | 17472 | 0 | 0 | 354 | 75.0%, 17.4% | 79.6%, 24.8% | 82.3%, 30.3% |
| IDC tcga_brca | dicom | jpeg | 254,254,254 | 4 | 71934 | 0 | 0 | 246 | 94.0%, 72.9% | 97.0%, 76.8% | 97.0%, 76.9% |
| IDC tcga_hnsc (1) | dicom | jpeg | 232,233,229 | 4 | 55592 | 0 | 0 | 326 | 0.0%, 0.0% | 88.9%, 66.2% | 91.0%, 68.4% |
| IDC tcga_hnsc (2) | dicom | jp2k | 230,234,235 | 3 | 39670 | 0 | 0 | 360 | 0.0%, 0.0% | 71.1%, 56.9% | 71.9%, 57.8% |
| IDC tcga_dlbc (1) | dicom | jp2k | 240,244,245 | 3 | 12696 | 0 | 0 | 157 | 0.0%, 0.0% | 51.3%, 47.3% | 57.2%, 52.8% |
| IDC tcga_dlbc (2) | dicom | jpeg | 253,252,254 | 3 | 19871 | 0 | 0 | 260 | 8.9%, 1.8% | 55.2%, 13.1% | 55.8%, 13.3% |
| svs_40x_bigtiff.svs | svs | jpeg | 254,254,254 | 4 | 82823 | 0 | 0 | 4840 | 19.7%, 1.6% | 20.4%, 2.0% | 21.1%, 2.5% |
| Philips-3.tiff | philips-tiff | jpeg | 233,229,234 | 9 | 66941 | 0 | 0 | 3342 | 0.0%, 0.0% | 40.7%, 15.7% | 42.8%, 16.7% |
| Hamamatsu-1.ndpi | ndpi | jpeg | 228,228,236 | 6 | 110838 | 0 | 0 | 6969 | 0.0%, 0.0% | 11.6%, 6.4% | 18.4%, 10.6% |
| OS-1.bif | bif | jpeg | 238,238,238 | 10 | 11664 | 0 | 0 | 3874 | 0.0%, 0.0% | 21.4%, 16.5% | 30.5%, 24.0% |
| 3DHISTECH-2 | dicom | jpeg | 254,254,254 | 10 | 56233 | 449040 | 0 | 2447 | 1.5%, 0.2% | 53.9%, 12.9% | 56.7%, 14.1% |

All slides together: 36.5 GB of stored tiles, of which bg99 marks 5.2 GB
(14.3%). Median per slide about 18%.

- **Background tiles are many but small.** Typically 50–80% of tiles,
  but 15–35% of the bytes: a blank tile compresses far better than tissue.
- **The largest slides save least.** svs_40x_bigtiff (4.8 GB) saves 2%
  and Hamamatsu-1.ndpi (7 GB) 6%: they are mostly tissue.
- **Padding.** "flat" is common only where the scanner pads the image
  (Philips-2/4, the Grundium scans, IDC tcga_brca at 94% of tiles).
- **Already sparse.** MRXS and 3DHISTECH-2 already leave out 80–90% of
  their grid; their numbers are what is left on top of that.
- **Leica-2.scn reads 0%, wrongly.** Its main image is a canvas whose
  area outside the scanned regions is black, so black is the most common
  color and was taken as the background; the glass inside the regions
  isn't counted.
- **JP2K-33003-1.svs** is almost all tissue (a vessel wall and loose
  connective tissue); its near-zero bg99 is real.
