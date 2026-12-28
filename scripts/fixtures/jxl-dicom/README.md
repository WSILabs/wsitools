# JPEG XL DICOM samples

Small samples for wsireader's JPEG XL work (WSILabs/wsitools#185, for
WSILabs/wsireader#155 and #156). wsitools makes the JPEG Baseline source
series; [dcmjs-commands](https://github.com/dcmjs-org/dcmjs-commands), an
independent DICOM writer, makes the JPEG XL series from it; libjxl's `cjxl`
and `djxl` make and check the tile cases.

```sh
scripts/fixtures/jxl-dicom/make.sh "$WSI_TOOLS_TESTDIR" OUT
```

`make.sh` stops at the first failed check. It writes `OUT/PROVENANCE.md`
(tool versions and this file's contents) and `OUT/SHA256SUMS`.

## Contents

### `dicom/`: one tissue area of 3DHISTECH-1 (CC0), in each transfer syntax

Every series has the same shape: 128 × 96 frames; level 0 is 300 × 200 (3 × 3
frames, the right column and bottom row padded with the slide's own pixels
beyond the area), level 1 is the same area at 150 × 100 (2 × 2 frames), and a
150 × 100 thumbnail. The area is at level-0 (26880, 28800) of 3DHISTECH-1,
read from its own levels 0 and 1.

| Folder | Transfer syntax | Photometric | Frames | Made by |
|---|---|---|---|---|
| `jpeg/` | `.50` JPEG Baseline, 4:2:0 | YBR_FULL_422 | JPEG | wsitools (`jxl-dicom series`) |
| `jpeg-sparse/` | `.50`, level 0 `TILED_SPARSE` (centre frame left out) | YBR_FULL_422 | JPEG | wsitools |
| `jxl-jpeg/` | `.111` JPEG XL JPEG Recompression | YBR_FULL_422 | container with `jbrd` | `dcmjs transcode jpeg --to jxl-jpeg` |
| `jxl-jpeg-sparse/` | `.111`, level 0 `TILED_SPARSE` | YBR_FULL_422 | container with `jbrd` | `dcmjs transcode jpeg-sparse --to jxl-jpeg` |
| `jxl-lossless/` | `.110` JPEG XL Lossless (of the decoded JPEG pixels) | RGB | bare codestream | `dcmjs transcode jpeg --to jxl-lossless` |
| `jxl-dcmjs-xyb/` | `.112` JPEG XL, lossy (distance 1), coded in XYB | RGB (see below) | bare codestream | `dcmjs transcode jpeg --to jxl --lossy` |
| `jxl-wsitools/` | `.112` levels, lossy, coded in RGB; `.50` thumbnail | RGB | bare codestream | wsitools: its JPEG XL encoder (default quality, `xyb=false`, so modular mode) and DICOM writer |

The thumbnail is in the series' transfer syntax, except in `jxl-wsitools/`:
wsitools' DICOM writer copies only JPEG or JPEG 2000 associated images.

The Photometric Interpretation of each series is what its writer chose, not
picked by hand. PS3.5 Table 8.2.15-1 allows XYB, YBR_RCT and RGB for `.110`
and `.112`, and the WSM image (PS3.3 C.8.12.4.1.5) lists no XYB, so a WSM
`.112` frame coded in RGB is the one whose label states its coded
components (WSILabs/wsireader#181).

`jxl-dcmjs-xyb/` is kept as a sample from the wild whose label doesn't
match its stream: dcmjs codes lossy JPEG XL in XYB (codec-libjxl 1.2.1 has
no setting to turn it off), and labels it RGB. Whether that makes it invalid
DICOM isn't settled: `.112` allows XYB, but the WSM image lists no XYB. A
JPEG XL decoder ignores the label (PS3.5 8.2.15: the stream's own
characteristics control decoding), so its pixels are right either way.
`jxl-wsitools/` is the lossy `.112` series whose label matches its stream.
It is coded in libjxl's modular mode: VarDCT coded in RGB leaves red far
off in dark tissue (up to about 100 levels in these frames).

Checks made by `make.sh`:

- `dcmjs validate` passes every file.
- `dcmjs transcode jxl-jpeg --to jpeg` restores every frame of `jpeg/` byte
  for byte.
- `djxl` reconstructs every `.111` frame (both `.111` series) to its JPEG
  frame byte for byte.
- `jxlinfo` shows every `jxl-wsitools/` level frame coded in RGB
  ("(possibly) lossless", its report for a stream not coded in XYB) and
  every `jxl-dcmjs-xyb/` frame in XYB ("lossy").

### `tiles/`: JPEG tiles and their JPEG XL forms (wsireader#156)

For each case `NAME`: `NAME.tile` is the abbreviated tile as stored,
`NAME.jpegtables` its level's JPEGTables tag, `NAME.prefix` wsireader's
`Level.TilePrefix()`, and `NAME.jpg` the full JPEG,
`wsireader.SpliceJPEGTile(prefix, tile)` (checked against `Level.TileInto`).

| Case | Source | JPEG XL |
|---|---|---|
| `CMU-1-Small-Region` | Aperio SVS (CC0), component IDs 0, 1, 2; the prefix carries an Adobe APP14 with transform 0 | `.jxl`: `cjxl --lossless_jpeg=1`; `djxl` gives back `.jpg` byte for byte |
| `CMU-1-Small-Region-wsitools-jfif` | the same slide re-encoded by `wsitools convert --to tiff --codec jpeg --quality q=85`: JFIF YCbCr | `.jxl`, as above |
| `Philips-4` | Philips TIFF (CC0) | `-nojbrd.jxl`: a pixel-exact JPEG transcode with no reconstruction data (`--allow_jpeg_reconstruction=0`) |
| `CMU-1-Small-Region-lossy` | the CMU tile's pixels | `.jxl`: lossy (`-d 1`), no `jbrd` |

Both no-`jbrd` files must be refused by a JPEG reconstruction.

libjxl 0.13 can't make reconstruction data for the Philips and ImageScope
tiles as spliced (Philips-1 to -4, `590_crop_jpeg70_imagescope.svs`): `cjxl
--lossless_jpeg=1` stops with "JPEG bitstream reconstruction data could not
be created. Possibly there is too much tail data." The message misleads.
Their JPEGTables define a second quantization table (the standard chroma
one) that no component uses, since all three use table 0. libjxl can't
carry an unused quantization table whose values differ from the used one.
Tested:

- **Removing the unused quantization table:** they reconstruct byte for byte.
- **Removing only the unused Huffman tables:** they still fail.
- **Adding an unused quantization table to a working Aperio tile:** it fails
  unless the table is a copy of table 0.

Aperio scanner tiles (CMU-1, 239551) define only table 0, and wsitools' JPEGs
use both of theirs; both work. Splicing only the tables a tile's components
reference makes these tiles reversible too: un-splicing the reconstructed JPEG
gives back the stored tile exactly, and the level's JPEGTables tag is kept as
it is (WSILabs/wsitools#176). `Philips-4-nojbrd.jxl` is spliced with all of
the level's tables, as wsireader's `SpliceJPEGTile` does, so it stays a case
without reconstruction data.
