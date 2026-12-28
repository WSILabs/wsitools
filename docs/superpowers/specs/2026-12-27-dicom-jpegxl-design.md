# JPEG XL in DICOM: Design

**Status:** settled with the maintainer on 2026-12-27. Both parts built.
`WSILabs/wsitools#214`: JPEG XL into DICOM, and reversible JPEG XL archives
in DICOM (phase 4 of `WSILabs/wsitools#176`).

## What the standard says

Read from DICOM PS3.5 (2026e) §8.2.15 and A.4.12, and PS3.3 C.8.12.4.1.5 and
C.7.6.1.1.5. Table 8.2.15-1 was read from the HTML, its row spans included.

| Transfer syntax | UID | Photometric Interpretation, 3 samples | Bits |
|---|---|---|---|
| JPEG XL Lossless | 1.2.840.10008.1.2.4.110 | XYB, YBR_RCT, RGB | 8–24 |
| JPEG XL JPEG Recompression | 1.2.840.10008.1.2.4.111 | YBR_FULL_422, XYB, RGB | 8 |
| JPEG XL | 1.2.840.10008.1.2.4.112 | XYB, YBR_RCT, RGB | 8–24 |

- One fragment per frame (A.4.12). Planar Configuration 0.
- The attributes describe what is encapsulated, not the pixels it was made
  from (8.2.15). .111 "preserves the bits of the (lossy) JPEG encoding"; a
  JPEG Baseline image recoded so "is not a derived image" (A.4.12).
- The Whole Slide Microscopy image (C.8.12.4.1.5) allows MONOCHROME2, RGB,
  YBR_FULL_422, YBR_ICT and YBR_RCT, not XYB (a note allows extension for
  new transfer syntaxes), and "a Value of RGB is not used when the
  compressed components are actually YBR".
- Lossy Image Compression (0028,2110), once "01", is never reset
  (C.7.6.1.1.5). ISO_18181_1 is the defined term for JPEG XL.

## 1. `--codec jpegxl` into DICOM

**Decided:** lossy JPEG XL is encoded **without XYB** (libjxl's
`uses_original_profile`), so the stream really is RGB, and labeled RGB:
conformant to the WSM list, at some cost in compression.

- Lossy: transfer syntax .112, Photometric RGB, Lossy Image Compression 01,
  method ISO_18181_1 (after the source's, if it was lossy).
- Lossless (`--quality 100`): .110, RGB, the source's lossy status (the
  source's, not yet: `WSILabs/wsitools#227`).
- `capabilities` lists jpegxl as conformant for DICOM.
- Built: a frame encoder says how it coded its frames (lossless, or lossy
  RGB) through `dicomwriter.JPEGXLModer`, since a JPEG XL header doesn't
  say; the writer labels the level from it. The encoder's `xyb=false`
  knob turns XYB off.
- Still open: a copy of JPEG XL tiles into DICOM (no `--codec`) keeps
  .112 and the inspector's Photometric, as before. Tiles encoded with XYB
  can't be labeled honestly within the WSM list, so they should be
  re-encoded or refused; to settle with the maintainer.

## 2. Reversible archives in DICOM

`--codec jpegxl --reversible`, DICOM into DICOM, as for the TIFF family.

- Each JPEG Baseline frame (a complete JPEG) is recompressed with JPEG
  reconstruction data, LF smoothing off and a digest (`RecompressJPEG`),
  checked as it's written, under .111. A frame that can't be is refused,
  with the slide.
- Photometric: YBR_FULL_422 for a YCbCr JPEG (4:4:4 too: YBR_FULL isn't
  allowed under .111), RGB for an RGB one.
- Lossy Image Compression stays 01 and its method ISO_10918_1: the
  recompression adds no loss.
- No restore data to keep: a DICOM JPEG frame has no shared tables, so
  restore rebuilds each frame (`ReconstructJPEG`, checked against its
  digest) and writes it under JPEG Baseline (.4.50), its Photometric read
  from the rebuilt JPEG as a JPEG copy's is.
- Marks: provenance in Derivation Description; `info` and `validate` as for
  the TIFF family.
- Built: the writer labels any JPEG XL frame carrying JPEG reconstruction
  data as .111, from the JPEG it rebuilds, so a copy of a .111 slide keeps
  .111 too. The lossy ratio is the JPEG's: the JPEG XL frames' scaled by
  the probe frame's sizes. Frames are converted as the writer reads them,
  a batch at a time in its frame order, on `--workers` goroutines. A DICOM
  archive is found by its first frame's reconstruction data, not by tags.
  The dry run leaves out `estimated_output_bytes`, since the writer writes
  every instance's attributes anew.

## 3. XYB, opt-in (2026-12-28, wsitools#230)

DICOM CP 2693 ("Add XYB to PhotometricInterpretation Enumeration of
WholeSlideMicroscopyImage Module", Parts 3 and 5) is in Work status, with no
public text. Until it is final, XYB in the WSM image is opt-in.

- **Decided:** RGB stays the default. Lossy frames are coded in libjxl's
  modular mode (#234), because VarDCT without XYB gets red far wrong
  (libjxl#4552).
- `--quality xyb=true` codes lossy frames in XYB and labels them `.112` /
  `XYB` (`JPEGXLLossyXYB`, `Options.AllowXYB`), with a warning. wsireader's
  `Validate` reports `provisional-value` (wsireader#189). Lossless can't be
  XYB.
- Copies are labeled by each stream's coded color (wsireader#181,
  v0.99.0):
  - RGB is `.112` / `RGB`;
  - XYB is refused (`ErrJPEGXLXYB`) unless `AllowXYB`;
  - YCbCr without reconstruction data, grayscale coded in XYB, and unknown
    codings are refused (`ErrJPEGXLColor`).
- **Revisit:** once CP 2693 reaches Ballot, match its text (any rules for
  each transfer syntax, and the ICC Profile wording). Once it is final, make
  XYB the default.
