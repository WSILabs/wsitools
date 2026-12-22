# sparsify-plan: what sparsify would drop

Runs sparsify's tile decisions (`internal/sparsify`) on slides and reports
what would be dropped, without writing anything. The design is
[docs/superpowers/specs/2026-12-22-sparsify-design.md](../../../docs/superpowers/specs/2026-12-22-sparsify-design.md).

## Run

```sh
go run ./scripts/qa/sparsify-plan -out review/ slide1.svs slide2.ndpi dicom-dir/ ...
```

Flags: `-check all|near|off` (default `all`), `-margin N` (default 1),
`-workers N`. A Markdown table goes to stdout. With `-out`, each slide also
gets a review image (`review/<slide>.png`): a thumbnail with the dropped
level-0 tiles tinted blue and the tiles the check rescued outlined in red.
Untinted tiles were kept by the mask. Look at the images to check by eye that
no tissue is tinted blue.

"Bytes saved" is the stored size of the dropped tiles, minus one tile per
level (the shared blank tile is roughly that size). It's "?" when the reader
can't report where tiles are stored (NDPI, Leica SCN at some levels,
OME-TIFF). A level-0 tile the source already leaves out (MRXS,
`TILED_SPARSE` DICOM) counts as dropped.

## Results (2026-12-22)

The full-size slides of the local fixture pool, the same as the savings survey
(`scripts/qa/sparse-survey`), with the defaults: the detector, `--check all`,
`--margin 1`. Slides that share a name across formats are different slides.

| slide | background | threshold | level 0 dropped | all levels dropped | bytes saved | checked | rescued | seconds |
|---|---|---|---|---|---|---|---|---|
| CMU-1.svs | 243,243,243 | 3.0 on 2048x1465 | 57.9% (13451) | 56.3% | 19.8% (35 of 177 MB) | 13455 | 4 | 8 |
| CMU-2.svs | 242,242,242 | 3.0 on 2048x800 | 56.7% (20597) | 55.6% | 13.9% (54 of 390 MB) | 20638 | 41 | 6 |
| 239551.svs | 242,243,242 | 3.0 on 2048x684 | 58.1% (1977) | 55.5% | 22.0% (6 of 26 MB) | 1978 | 1 | 2 |
| JP2K-33003-1.svs | 242,242,241 | 4.5 on 1800x2048 | 0.0% (0) | 0.0% | 0.0% (0 of 63 MB) | 625 | 625 | 5 |
| scan_620_.svs | 251,253,250 | 3.0 on 2048x1365 | 10.7% (660) | 10.1% | 1.2% (3 of 265 MB) | 660 | 0 | 3 |
| svs_40x_bigtiff.svs | 254,254,254 | 12.2 on 2048x1158 | 9.6% (7371) | 9.4% | 0.8% (37 of 4840 MB) | 28271 | 20900 | 29 |
| CMU-1.tiff | 244,244,243 | 3.0 on 2048x1465 | 58.7% (13628) | 55.4% | 14.3% (29 of 204 MB) | 13631 | 3 | 5 |
| scan_619_grundium_pyramid_TIFF.tif | 237,237,237 | 3.0 on 2048x1292 | 17.6% (782) | 17.6% | 6.5% (18 of 280 MB) | 782 | 0 | 123 |
| CMU-1.ndpi | 203,193,180 | 3.0 on 2048x1526 | 42.9% (3218) | 41.2% | ? | 3219 | 1 | 5 |
| Hamamatsu-1.ndpi | 228,228,236 | 3.0 on 2048x1103 | 8.6% (7169) | 7.4% | ? | 11027 | 3858 | 19 |
| Hamamatsu-2.ndpi | 220,225,219 | 3.0 on 1606x2048 | 60.7% (3186) | 58.8% | ? | 3189 | 3 | 6 |
| OS-2.ndpi | 228,227,237 | 3.0 on 2048x1189 | 27.4% (9785) | 26.1% | ? | 10466 | 681 | 14 |
| Philips-1.tiff | 234,228,234 | 4.8 on 2048x1629 | 21.2% (1309) | 19.6% | 9.4% (31 of 326 MB) | 1311 | 2 | 3 |
| Philips-2.tiff | 254,254,254 | 3.5 on 916x2048 | 85.8% (69131) | 84.7% | 55.3% (503 of 910 MB) | 71858 | 2727 | 34 |
| Philips-3.tiff | 233,229,234 | 3.0 on 2048x1568 | 33.4% (16735) | 31.3% | 12.2% (402 of 3304 MB) | 16779 | 44 | 11 |
| Philips-4.tiff | 253,253,253 | 3.0 on 2048x1530 | 60.8% (14388) | 60.3% | ? | 14388 | 0 | 10 |
| Leica-1.scn | 226,224,227 | 3.0 on 1963x2048 | 11.9% (653) | 11.2% | 4.0% (12 of 290 MB) | 664 | 11 | 3 |
| Leica-2.scn | 221,220,221 | 3.2 on 661x2048 | 9.7% (2330) | 9.2% | ? | 13015 | 10685 | 8 |
| Leica-1.ome.tiff | 226,225,227 | 3.0 on 1963x2048 | 11.8% (646) | 11.1% | ? | 656 | 10 | 3 |
| 3DHISTECH-1 | 254,254,254 | 3.0 on 1944x2048 | 36.7% (1212) | 34.2% | 12.1% (47 of 388 MB) | 1212 | 0 | 5 |
| 3DHISTECH-2 | 254,254,254 | 3.0 on 1479x2048 | 94.1% (356471) | 93.8% | 10.5% (257 of 2447 MB) | 357292 | 821 | 11 |
| Leica-4 | 249,249,249 | 3.0 on 2048x1935 | 37.1% (2972) | 35.2% | 10.4% (6 of 56 MB) | 2972 | 0 | 3 |
| scan_621_grundium_dicom | 254,254,254 | 3.0 on 2048x2048 | 64.1% (10500) | 63.6% | 14.7% (52 of 354 MB) | 10500 | 0 | 6 |
| IDC tcga_brca | 254,254,254 | 3.0 on 819x2048 | 96.4% (64959) | 96.3% | 75.9% (186 of 246 MB) | 64960 | 1 | 9 |
| IDC tcga_hnsc | 232,233,229 | 3.0 on 2048x1531 | 73.9% (38443) | 72.0% | 52.6% (172 of 326 MB) | 38557 | 114 | 6 |
| IDC tcga_dlbc | 240,244,245 | 4.0 on 2048x1590 | 31.3% (3722) | 30.4% | 28.9% (45 of 157 MB) | 3722 | 0 | 9 |
| CMU-1.mrxs | refused: level 0's tiles overlap | | | | | | | |
| OS-1.bif | refused: level 0's tiles overlap | | | | | | | |

Across the 19 slides whose bytes are known: 1.9 of 15.0 GB saved (12.6%).

What the review images showed:

- **The check matters.** On svs_40x_bigtiff (a thick smear), the detector's
  thumbnail missed most of the stained material. The check rescued all of it
  (20,900 tiles). With `--check off` those tiles would have been dropped.
- **Rescues are mostly edges.** On Philips-2 and Hamamatsu-1 they lie along the
  coverslip and slide edges (gray glass, debris, mounting medium), not in
  tissue.
- **Leica-2.scn is several scanned regions on a black canvas.** The canvas is
  rescued rather than dropped, since it isn't the background color. The
  command refuses multi-region slides in its first version.
- **Small crops keep everything.** On CMU-1-Small-Region (2220x2967 px) the
  thumbnail is near full resolution, where JPEG noise on the glass exceeds
  the detector's lowest threshold (3 ΔE), so nothing is dropped: safe, with
  no savings.
- **MRXS and BIF are refused** (their level-0 tiles overlap), as planned for
  the first version.
- Every slide took under 30 s except scan_619 (123 s: a single level of 4452
  large tiles).
