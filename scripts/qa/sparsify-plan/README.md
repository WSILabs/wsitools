# sparsify-plan: what sparsify would drop

Runs sparsify's tile decisions (`internal/sparsify`) on slides and reports
what would be dropped, without writing anything. The design is
[docs/superpowers/specs/2026-12-22-sparsify-design.md](../../../docs/superpowers/specs/2026-12-22-sparsify-design.md).

## Run

```sh
go run ./scripts/qa/sparsify-plan -out review/ slide1.svs slide2.ndpi dicom-dir/ ...
```

Flags:

- `-check all|near|off` (default `all`), `-margin N` (default 0),
  `-min-object µm²` (default 40), `-threshold ΔE` (default automatic),
  `-workers N`: as the command's flags.
- `-no-detector`: start from an empty mask, so the check alone decides. With
  `-margin 0` this is the most the check can drop.
- `-sheet N` (with `-out`): also write a cutoff sheet, described below.

A Markdown table goes to stdout. With `-out`, each slide also gets a review
image (`review/<slide>.png`): a thumbnail with the dropped level-0 tiles
tinted blue and the tiles the check rescued outlined in red. Untinted tiles
were kept by the mask. Look at the images to check by eye that no tissue is
tinted blue.

The cutoff sheet (`review/<slide>-cutoff.png`) shows level-0 tiles at full
resolution: in the blue band, the N dropped tiles closest to being kept; in
the red band, the N rescued tiles closest to being dropped. Each is labeled
with its column and row, its largest object in pixels and its stained share.
The blue band should hold nothing worth keeping and the red band nothing
worth dropping; that's how the confirm test's numbers were chosen.

"Bytes saved" is the stored size of the dropped tiles, minus one tile per
level (the shared blank tile is roughly that size). It's "?" when the reader
can't report where tiles are stored (NDPI, Leica SCN at some levels,
OME-TIFF). A level-0 tile the source already leaves out (MRXS,
`TILED_SPARSE` DICOM) counts as dropped.

## Results (2026-12-22)

The full-size slides of the local fixture pool, the same as the savings survey
(`scripts/qa/sparse-survey`), with the defaults: the detector, `--check all`,
`--margin 0`, `--min-object 40`. Slides that share a name across formats are
different slides. "Filled" is the tiles kept by the hole fill; "fell back"
means the check rescued more than 10% of the candidates and the detector's
mask at its own lower threshold was kept as well.

| slide | background | threshold | level 0 dropped | all levels dropped | bytes saved | checked | rescued | filled | seconds |
|---|---|---|---|---|---|---|---|---|---|
| CMU-1.svs | 243,243,243 | 8.0 on 2048x1465 | 75.7% (17581) | 73.9% | 26.2% (46 of 177 MB) | 17800 | 215 | 4 | 6 |
| CMU-2.svs | 242,242,242 | 8.0 on 2048x800 | 63.8% (23154) | 62.5% | 15.6% (61 of 390 MB) | 23617 | 419 | 44 | 6 |
| 239551.svs | 242,243,242 | 8.0 on 2048x684 | 80.2% (2726) | 78.0% | 32.0% (8 of 26 MB) | 2730 | 3 | 1 | 2 |
| JP2K-33003-1.svs | 242,242,241 | 8.0 on 1800x2048 | 38.8% (1634) | 37.0% | 25.1% (16 of 63 MB) | 1705 | 38 | 33 | 6 |
| scan_620_.svs | 251,253,250 | 8.0 on 2048x1365 | 54.8% (3369) | 53.1% | 20.6% (55 of 265 MB) | 3375 | 3 | 3 | 5 |
| svs_40x_bigtiff.svs | 254,254,254 | 12.2 on 2048x1158 | 10.6% (8088) | 10.3% | 0.8% (40 of 4840 MB) | 41029 | 32887 | 54 | 27 |
| CMU-1.tiff | 244,244,243 | 8.0 on 2048x1465 | 75.6% (17563) | 72.1% | 18.8% (38 of 204 MB) | 17803 | 235 | 5 | 5 |
| scan_619_grundium_pyramid_TIFF.tif | 237,237,237 | 8.0 on 2048x1292 | 30.0% (1336) | 30.0% | 13.1% (37 of 280 MB) | 1452 | 99 | 17 | 109 |
| CMU-1.ndpi | 203,193,180 | 8.0 on 2048x1526 | 71.7% (5377) | 69.2% | ? | 5599 | 209 | 13 | 8 |
| Hamamatsu-1.ndpi | 228,228,236 | 8.0 on 2048x1103, fell back to 3.0 | 13.3% (11055) | 11.6% | ? | 16434 | 4857 | 349 | 28 |
| Hamamatsu-2.ndpi | 220,225,219 | 8.0 on 1606x2048 | 70.6% (3704) | 68.8% | ? | 3731 | 22 | 5 | 7 |
| OS-2.ndpi | 228,227,237 | 8.0 on 2048x1189, fell back to 3.0 | 28.2% (10073) | 27.2% | ? | 27245 | 14443 | 1837 | 34 |
| Philips-1.tiff | 234,228,234 | 8.0 on 2048x1629 | 27.6% (1700) | 25.6% | 12.3% (40 of 326 MB) | 1893 | 110 | 83 | 4 |
| Philips-2.tiff | 254,254,254 | 8.0 on 916x2048 | 93.1% (75036) | 91.5% | 73.7% (671 of 910 MB) | 78398 | 3126 | 236 | 36 |
| Philips-3.tiff | 233,229,234 | 8.0 on 2048x1568 | 41.3% (20722) | 39.7% | 15.2% (503 of 3304 MB) | 22627 | 1771 | 134 | 15 |
| Philips-4.tiff | 253,253,253 | 8.0 on 2048x1530 | 63.3% (14975) | 63.1% | ? | 14975 | 0 | 0 | 9 |
| Leica-1.scn | 226,224,227 | 8.0 on 1963x2048, fell back to 3.0 | 34.9% (1912) | 33.0% | 11.8% (34 of 290 MB) | 2477 | 293 | 38 | 4 |
| Leica-2.scn | 221,220,221 | 8.0 on 661x2048, fell back to 3.2 | 35.0% (8414) | 34.1% | ? | 15507 | 6773 | 118 | 10 |
| Leica-1.ome.tiff | 226,225,227 | 8.0 on 1963x2048 | 44.3% (2426) | 42.5% | ? | 2479 | 43 | 10 | 5 |
| 3DHISTECH-1 | 254,254,254 | 8.0 on 1944x2048 | 54.3% (1794) | 50.8% | 20.9% (81 of 388 MB) | 1858 | 60 | 4 | 7 |
| 3DHISTECH-2 | 254,254,254 | 8.0 on 1479x2048 | 94.8% (359124) | 94.4% | 12.1% (296 of 2447 MB) | 360543 | 1403 | 16 | 14 |
| Leica-4 | 249,249,249 | 8.0 on 2048x1935 | 77.8% (6226) | 75.8% | 26.3% (15 of 56 MB) | 6337 | 89 | 22 | 4 |
| scan_621_grundium_dicom | 254,254,254 | 8.0 on 2048x2048 | 80.1% (13118) | 79.5% | 28.1% (100 of 354 MB) | 13227 | 80 | 29 | 9 |
| IDC tcga_brca | 254,254,254 | 8.0 on 819x2048 | 97.0% (65387) | 96.9% | 76.7% (188 of 246 MB) | 65410 | 23 | 0 | 10 |
| IDC tcga_hnsc | 232,233,229 | 8.0 on 2048x1531 | 87.9% (45712) | 85.9% | 62.8% (205 of 326 MB) | 46674 | 864 | 98 | 9 |
| IDC tcga_dlbc | 240,244,245 | 8.0 on 2048x1590 | 48.7% (5801) | 47.4% | 43.8% (69 of 157 MB) | 6172 | 265 | 106 | 13 |
| CMU-1.mrxs | refused: level 0's tiles overlap | | | | | | | | |
| OS-1.bif | refused: level 0's tiles overlap | | | | | | | | |

Across the 19 slides whose bytes are known: 2.5 of 15.0 GB saved (16.6%). The
first defaults (auto threshold, `--margin 1`, the ±20 RGB / 1% rule) saved 1.9
GB (12.6%). All 27 took 392 s.

How the defaults were chosen, from the review images and cutoff sheets:

- **Specks, not cells.** The old color rule rescued dust, specks and smudges
  near the tissue. The object test drops tiles whose largest stained object is
  under 40 µm². At 10 µm² the rescued band near the cutoff was stained grit; at
  40 µm² the dropped band near the cutoff is grit, debris and the odd few red
  cells.
- **JPEG 2000 noise.** On JP2K-33003-1.svs every blank tile was rescued until
  the stained share was measured on 4x4 block means: chroma noise tints 5–36%
  of single glass pixels. It now saves 25.1%.
- **Pale fatty tissue.** On OS-2.ndpi (faint IHC, mostly fat) the check dropped
  hundreds of single tiles inside the tissue; the hole fill keeps them (1,837
  tiles). The threshold floor's mask missed a fat lobule there; the fallback
  keeps it. A few fat patches larger than 16 tiles on its left are still
  dropped: the known limit in the design note.
- **The check matters.** On svs_40x_bigtiff (a thick smear) the detector's
  thumbnail misses most of the stained material and the check rescues it
  (32,887 tiles); every tile dropped there is the scanner's white padding.
- **Leica-2.scn is several scanned regions on a black canvas.** The canvas is
  rescued rather than dropped, since it isn't the background color. The
  command refuses multi-region slides in its first version.
- **MRXS and BIF are refused** (their level-0 tiles overlap), as planned for
  the first version.
- **Time** is mostly decoding: svs_40x (41,029 tiles checked) takes 27 s.
  scan_619 (109 s) has a single level, so drawing the thumbnail decodes all of
  it, and this script draws it twice.
