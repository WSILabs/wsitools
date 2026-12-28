# Test tiles

Copied from wsireader's `decoder/jpegxl/testdata/jbrd` (v0.96.1); see its
README for how they were made. Each is one stored JPEG tile:

- `aperio.*`: `svs/CMU-1-Small-Region.svs` (CC0) L0 tile (4,6), 4:4:4 with an
  Adobe APP14.
- `philips.*`: `philips-tiff/Philips-1.tiff` (CC0) L5 tile (2,2), 4:2:0. Its
  level's tables define a second quantization table no component uses.
- `nonsquare.jpg`: a whole 288 × 160 JPEG from a Grundium SZI.

`.prefix` is the level's `TilePrefix`, `.body` the tile as stored, `.jpg` the
body spliced with `ReferencedJPEGTables(prefix, body)`.
`aperio-cjxl013.jxl` and `aperio-cjxl013-lfs0.jxl` are `aperio.jpg`
recompressed by cjxl 0.13.0 with its default (LF smoothing on) and with
`--jpeg_reconstruction_lfs=0`.

`3dhistech-1-nuclei.jpg` is the JPEG XL DICOM samples' (WSILabs/wsitools#185)
level-1 frame (1,0) of `jpeg/`: 3DHISTECH-1 (CC0), 128 × 96, dark nuclei
that libjxl's VarDCT coded in RGB gets far wrong in red.
