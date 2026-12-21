# Z-stacks in wsitools — Plan

**Status:** decisions D1–D6 settled 2026-12-17. Brightfield only: fluorescence
output is deferred (see the end).

**Goal:** wsitools handles focal planes (Z) end to end. It should report
them, let you pick one, carry all of them through `convert`, `downsample`
and `crop` where the target format can store them, and refuse loudly where
it can't.

---

## 1. What we hold

| Sample | Where | Layout | Status in wsireader v0.85.0 |
|---|---|---|---|
| 3DHISTECH Pannoramic MIDI, WG-26 2025 Connectathon (CC BY 4.0) | `wsireader/sample_files/dicom/3DHISTECH-ZSTACK/` (7.28 GB, local) | DICOM TILED_FULL, JPEG. Per level: an EDF instance + a Z instance holding 5 planes 1 µm apart; L0 Z is a 2-part concatenation | Opens as P0 = EDF, P1 = 5-plane Z-stack |
| Crop of the above (8192 × 4096, all levels, both pyramids) | wsi-fixtures v16 `dicom/3DHISTECH-ZSTACK-crop` (in CI since #103) | same structure | same |
| retina_large (OME sample data, CC BY 4.0) | wsi-fixtures v16 `ome-tiff/retina_large_crop.ome.tiff` | OME-TIFF, 2 channels × 64 planes, palette Gray8 | Opens; **fluorescence → refused by wsitools writers** |

**No brightfield OME-TIFF Z sample exists.** The only OME-TIFF Z sample is
fluorescence. Every other format is either unsampled or refused at open
(section 2).

## 2. What reads Z today (wsireader v0.85.0)

| Format | Z support | Notes |
|---|---|---|
| DICOM, TILED_FULL, all planes in one instance/concatenation | ✅ | EDF pyramid split out as P0 when sizes match |
| DICOM, TILED_SPARSE Z (per-frame Z offsets) | refused at open | no sample |
| OME-TIFF (`SizeZ` > 1) | ✅ | offsets = (z − nominal) × PhysicalSizeZ, nominal = middle plane |
| Leica SCN `<dimension z>` | refused at open | no sample |
| BIF (`IMAGE_DEPTH` > 1) | internal only, not exposed as planes | no real sample (DP 600 volume scan), wsireader#5 |
| NDPI Z | **wsireader#12: planes flattened into pyramid levels** | no sample; see risk R1 |
| MRXS focus layer | not read | samples' focus layers are empty |
| SVS, generic TIFF, COG-WSI, Philips, IFE, DZI/SZI | no Z in the format | — |

## 3. What wsitools does today (main, after Phase 1)

- **`info`**: lists pyramids, channels and focal planes (offsets, spacing,
  nominal) and marks the EDF pyramid, with how it was made (5 planes 1 µm
  apart). ✅
- **`convert` / `downsample` / `crop`**: write **one** plane. By default
  it's pyramid 0 at its nominal plane; with `--pyramid N --z N` it's the
  one you pick. With no flags, they warn when the input holds more. Every
  target carries the chosen plane, and tile-copy targets copy its tiles
  verbatim. ✅
- **DICOM label/overview edits** copy the other instances verbatim, so the
  Z-stack survives. ✅ (checked on the crop)
- **`region`**: `--pyramid` and `--z` read any plane (`--image` is a
  deprecated alias of `--pyramid`). ✅ (#111)
- **`hash --mode pixel`**: covers every plane (`sha256-pixel-v3`);
  `--pyramid`/`--z` hash one. ✅ (#112)
- **`validate`**: decodes a tile of every plane of every pyramid. ✅ (#113)
- **DICOM writer**: an EDF output says `ExtendedDepthOfField YES` with
  Number of / Distance Between Focal Planes. ✅ (#115; wsireader v0.89.0's
  `Validate` checks them, #116.) Still one plane per output:
  `TotalPixelMatrixFocalPlanes 1` and `ImagedVolumeDepth 1` until
  Phase 3.

## 4. Principles

1. **No silent loss.** Every path that drops planes either warns
   (default selection) or was asked to (explicit selection). Every target
   that can't store Z refuses `--z all` by name.
2. **Read the reference, don't guess.** The plane order, nominal plane
   and offset sign come from wsireader, which follows PS3.3 C.7.6.17.3 and
   OME. The writers mirror what the reader reads, and every output is
   checked by reading it back with wsireader.
3. **Sample-gated.** No format work without a real file of it. Synthetic
   outputs are checked against an independent reader (pydicom / dciodvfy
   for DICOM, tifffile / Bio-Formats for OME-TIFF) as well as wsireader.
4. **Brightfield first.** Z-stacks with channels are out of scope until
   fluorescence output exists.

## 5. Decisions

Settled with the owner on 2026-12-17.

| # | Question | Decision |
|---|---|---|
| D1 | What `convert` does by default when the target can store Z | **Keep writing one plane** (pyramid 0 at its nominal plane, plus the warning). Carrying every plane is opt-in. Revisit after the DICOM Z writer has shipped and been validated. |
| D2 | How to ask for "everything" | **`--z all`** = every focal plane of the selected pyramid. **`--pyramid all`** = every pyramid. Together they mirror the source. |
| D3 | Which targets store Z | **DICOM first, then OME-TIFF.** svs, tiff, cog-wsi, dzi, szi, ife and bif refuse a multi-plane request by name. BIF Z waits for a DP 600 sample. |
| D4 | `hash --mode pixel` on a multi-plane slide | **Hash every plane, and add `--pyramid/--z`** to hash one. Single-plane slides keep `sha256-pixel-v2`, so existing hashes stay valid. Multi-plane slides get a new versioned digest over every plane in pyramid/Z order. |
| D5 | Whether and how DICOM output carries the EDF image beside the Z-stack | **Same series, as the source** (option 1 below): EDF instances marked `ExtendedDepthOfField YES` beside the Z instances. Full EDF labeling needs G2. |
| D6 | Non-uniform Z spacing | **Refuse until a sample has it.** wsireader refuses DICOM sparse Z at open, so we couldn't read our own output back. |
| — | Phase 1.4, EDF labeling in the DICOM writer | **Fix in Phase 1.** |
| — | Risk R1, NDPI Z read as levels | **File a wsireader issue** asking for a guard. |

### D5 — EDF image and Z-stack in one DICOM output

The owner didn't expect a scanner to put both in one slide. What we know
from the one sample:

- 3DHISTECH's export holds **both in the same series**. Every level is
  stored as an EDF instance (`ExtendedDepthOfField YES`, one plane,
  "made from 5 planes 1 µm apart") and a Z instance (`NO`, 5 planes).
  The EDF image is what a viewer shows by default. The Z-stack is there
  for refocusing.
- The DICOM standard allows this: both are VOLUME images of the same
  Frame of Reference. wsireader v0.85.0 reads them as two pyramids.
- No other sample (DICOM or another format) has an EDF image at all.

The options when Phase 3 writes `--pyramid all --z all` (**option 1 chosen**):

1. **Same series, as the source** (mirror 3DHISTECH). **Chosen.** Round-trips through
   wsireader as P0 + P1, and viewers that ignore Z still show the EDF
   image.
2. **Separate series** for the EDF image. Simpler per series, but it no
   longer mirrors the source, and wsireader would need a series UID to
   pick it.
3. **Never write the EDF image** with Z. It's only available as a
   single-plane convert (`--pyramid 0`). The output is a plain Z-stack.

Why option 1: it mirrors the only real layout we hold, so a DICOM-to-DICOM
`--pyramid all --z all` keeps the source's structure. wsireader already
splits it back into P0 (EDF) + P1 (Z), so the output can be checked tile
for tile. Viewers that ignore Z still show the sharp EDF image. Option 2
would also need series pairing that no sample exercises. Caveats: full
labeling (`NumberOfFocalPlanes`, `DistanceBetweenFocalPlanes`) waits on
G2. And if another vendor's sample stores the EDF image in a separate
series, reading that is wsireader work; it doesn't change what we write.

## 6. Phases

### Phase 0 — select one plane ✅ (#109)
- `--pyramid N`, `--z N` on `convert`/`downsample`/`crop`, through
  `source.WritePlane`.
- The warning names what's left out and points to the flags.
- Out-of-range values fail, naming what the slide holds.
- Tests: `TestSelectPlane` (tile-copy pixels equal the chosen plane at
  every level, a lossless crop copies its tiles, downsamples differ by
  plane, range errors) and `TestWarnDroppedPlanes`.

### Phase 1 — read-side consistency (small; no format work)
1. **`region --z N`**, plus `--pyramid` as the name for `--image` (keep
   `--image` as a deprecated alias).
2. **`hash --mode pixel`** covers every plane (D4) and accepts
   `--pyramid/--z` to hash one.
3. **`validate`** decodes every plane of every pyramid, not just the
   default. It reports per (P, Z) and reuses the existing decodability
   checks.
4. **DICOM writer EDF labeling:** when the plane written comes from an EDF
   pyramid, write `ExtendedDepthOfField YES`. PS3.3 C.8.12.4 makes
   `NumberOfFocalPlanes`/`DistanceBetweenFocalPlanes` Type 1C, required
   when it is `YES`, so this waited on G2 (wsireader#96, shipped in
   v0.88.0). When a source doesn't record them, the output says `NO`.

Status: done. 1.1 #111, 1.2 #112, 1.3 #113, 1.4 #115 (after the v0.88.0
bump, #114).

Tests: the Z crop in CI. `hash` differs when a Z plane changes. `validate`
lists 6 planes. dciodvfy passes on an EDF output.

### Phase 2 — a multi-plane source in wsitools (refactor, no new output)
Today `source.Source` exposes one plane's `Levels()`, and every writer
consumes exactly one plane. This phase adds:
- `source.PlaneSet`: the ordered planes to write, `[]{Pyramid, Z, Levels,
  OffsetMicrons, EDF}`, built from `--pyramid/--z` (including `all`).
  Single-plane selection becomes a `PlaneSet` of one, so every existing
  path keeps working unchanged.
- `internal/derivedsource` (downsample/crop/factor into DICOM) and the
  TIFF-family pipeline take a plane and get called once per plane.
  Re-encode cost scales ×N, so memory stays per-plane: no plane buffers
  another.
- Metadata stays slide-level, with a per-plane Z offset. **Gap G1:** MPP
  is slide-level in wsireader. All samples share it across pyramids
  (Leica-2: 0.25 µm in all four images), so this is fine for now.

Exit criterion: no behavior change. The whole suite passes, and a
`PlaneSet` of one produces byte-identical outputs to v0.36.0 on the
fixtures (compare `hash` and file bytes where they're deterministic).

Status: 2.1 makes a source read the plane it was opened with, not a
package-level selection read on every call. `source.PlaneView(src, sel)`
opens another plane of the same slide, and `source.AllPlanes` is the
`PlaneSet` of every plane. `hash` reads its planes this way. `hash`,
`convert`, `downsample` and `crop` outputs on the fixtures match v0.37.0.
The writers still find their plane through `source.WritePlane(slide)`:
each moves to a plane parameter in the PR that first makes it write
several planes (DICOM `convert` in Phase 3; derivedsource for DICOM
`downsample`/`crop`; the TIFF pipeline in Phase 4), not ahead of it.

### Phase 3 — DICOM Z output
`convert --to dicom --z all` (and `--pyramid all`). `downsample` and
`crop` into DICOM follow once `convert` is solid.

Steps: 3.1 `convert --to dicom --z all`, verbatim frame copy (one
instance per level, no concatenations); 3.2 concatenations for big
levels; 3.3 `--pyramid all` (the EDF image beside the Z-stack); 3.4 a
re-encode (`--codec`), then `downsample` and `crop` into DICOM.

Settled from PS3.3 (2026e) and the 3DHISTECH sample before 3.1:
- Imaged Volume Depth (0048,0003) is in µm and is the volume's maximum
  extent (C.8.12.4.1.2); the standard gives no formula. 3DHISTECH writes
  N × spacing (5 µm for 5 planes 1 µm apart) on every instance, so we do.
- Spacing Between Slices (0018,0088) is in **mm**, in the Pixel Measures
  shared functional group, required for TILED_FULL with several focal
  planes (C.7.6.16.2.1). 3DHISTECH: 0.001, with Slice Thickness 0.001.
- The standard doesn't require even spacing, but one Spacing Between
  Slices can only describe even spacing, so 3.1 refuses uneven planes.
- 3DHISTECH writes no Pyramid UID. We write one per pyramid; for 3.3 the
  EDF image gets its own (wsireader tells the two apart by
  Extended Depth of Field either way).
- Concatenation (C.7.6.16.2.2.4): Concatenation UID, Concatenation Frame
  Offset Number (from 0), In-concatenation Number (from 1) and SOP
  Instance UID of Concatenation Source on every part; Instance Number
  shared; each part's Number of Frames is free. 3DHISTECH splits its
  5-plane L0 into 117 + 43 frames.

Status: 3.1 #119 merged. 3.2 (concatenations) skipped 2026-12-19: today's
single instance per level is readable, and splitting would change the
layout of big single-plane outputs too; revisit if a reader we care about
fails on big instances. 3.3 `--pyramid all`: every pyramid, each with
every focal plane, in one series, each with its own Pyramid UID; refused
unless the pyramids are an EDF image and a same-size other pyramid (the
only pairing wsireader can split back apart). 3.3 #120 merged. 3.4: every
DICOM re-encode route takes several planes: `--codec jpeg` re-encodes each
plane view (derivedsource), and the engine (`--codec jpeg2000|htj2k`,
`--tile-size`, `--factor`, `downsample`, lossy `crop`) runs once per plane
into its own spool (`retile.Spec.Plane`, the first writer moved off the
`WritePlane` global). `source.WriteGroups` resolves a selection to the
pyramids and planes to write, with the DICOM-series check in one place.
Still refused: `--lossless` crops (the decoded crop raster and verbatim L0
serve one plane).
- **Layout (mirror the reader, PS3.3 C.7.6.17.3):** one instance per
  level holding every plane, TILED_FULL frames row by row, then plane by
  plane (plane z = frames [z·n, (z+1)·n)).
  - `TotalPixelMatrixFocalPlanes` N.
  - `SpacingBetweenSlices` = the uniform spacing in mm; non-uniform
    spacing is refused (D6).
  - `ImagedVolumeDepth` = N × spacing (3DHISTECH writes 5 µm for 5 planes
    at 1 µm; confirm the definition in C.8.12.4 before coding).
  - `ExtendedDepthOfField NO`.
- **EDF (D5):** `--pyramid all` writes the EDF pyramid's instances in the
  same series, with matching FrameOfReference and Container
  Identifier. Decide whether they share a Pyramid UID (0008,0019) after
  reading C.8.12.4.1 and wsireader's EDF/Z split rule. They can share a
  level size; wsireader splits on `ExtendedDepthOfField`.
- **Size:** a 5-plane L0 of the full sample is ~1.3 GB per instance, and
  the source used a concatenation at ~1.3 GB. The writer's Basic Offset
  Table already degrades to empty past 4 GiB (#49). Writing
  **concatenations** (`ConcatenationUID`, `InConcatenationNumber`,
  `ConcatenationFrameOffsetNumber`) is needed for big planes × big
  levels. Do it in this phase: wsireader v0.85 refuses a concatenation
  missing its last part, so readers check it.
- **Validation:**
  1. Round trip: every plane and level of the output equals the source
     plane, tile for tile, through wsireader.
  2. pydicom reads the frames in TILED_FULL order (the oracle used for
     wsireader#85).
  3. dciodvfy (`make dicom-validate`) passes on a Z output and an
     EDF + Z output.
  4. Tile order: `--tile-order` other than row-major makes TILED_SPARSE,
     which wsireader refuses for Z (D6), so refuse that combination.

### Phase 4 — OME-TIFF Z output
`convert --to ome-tiff --z all`.
- **Layout (what wsireader reads, docs/formats/ometiff.md "Focal
  planes"):** one OME `Image` with `SizeZ` N, `PhysicalSizeZ`, and
  `DimensionOrder="XYCZT"`. Each plane is a top-level IFD with its
  pyramid as SubIFDs (our streamwriter already writes the SubIFD layout).
  A `<TiffData>` maps each plane.
- **EDF:** with `--pyramid all`, the EDF pyramid becomes a second
  `<Image>` (multi-image OME-TIFF, as Leica-2 has).
- **Nominal plane:** OME marks none, and readers assume the middle. If a
  source's nominal plane isn't the middle one, record it. Use an OME
  annotation? **Decide when it happens**; no sample has it today.
- **Validation:**
  1. Round trip through wsireader.
  2. tifffile reads `SizeZ` planes equal to the source (the oracle used
     for retina_large).
  3. Bio-Formats `showinf` on the output (local; not in CI).

Status (2026-12-21): **done.** G4 and G5 are settled (wsireader v0.91.0
and v0.92.0). `convert --to ome-tiff --z all` and `--pyramid all` copied
every plane's tiles at first (v0.41.0); a re-encode, `--factor`,
`--tile-size`, `--rect`, `downsample` and `crop` followed, each plane
written as the command writes it alone (pixel hashes equal, integration
test). `--level` and a lossless crop stay refused, as for DICOM.
- **Nominal plane:** decided by refusing: a pyramid whose nominal plane
  isn't the middle one is refused (no sample has one).
- **EDF:** a second `<Image>` named `Extended depth of field`, with an
  explicit `<TiffData IFD>`; it reads back as an ordinary pyramid.
- **Channels:** every Image now has one 3-sample `<Channel>`, as
  Bio-Formats writes RGB. Three 1-sample Channels made tifffile refuse
  every wsitools OME-TIFF as OME ("discontiguous storage").
- **Validation:** 1. wsireader round trip, per-plane pixel hash
  (integration test). 2. tifffile 2026.12.12 reads the DICOM crop's
  output as `ZYXS` (5, 4096, 8192, 3) with 10 levels, the same axes and
  shape as Bio-Formats' conversion (the wsi-fixtures copy, with
  `PhysicalSizeZ` added: Bio-Formats writes none, wsireader#125), and
  levels 0–2 equal it pixel for pixel (run locally; not in CI). 3. Bio-Formats `showinf` not run: no
  bftools here.
- **Found on the way:** the DICOM crop's thumbnail has Rows 2024, Columns
  896 (its JPEG is 896 wide) but TotalPixelMatrixColumns 2024; Bio-Formats
  follows the latter, so its OME-TIFF calls the thumbnail 2024 × 896.

### Phase 5 — later / sample-blocked
- **BIF Z** (DP 600): writer and reader both wait for a real file
  (wsireader#5).
- **NDPI Z** (wsireader#12), **Leica SCN Z**, **DICOM TILED_SPARSE Z**:
  reader-side first, each blocked on a sample.
- **Default flip (D1):** after Phase 3/4 ship and are validated.
- **Z with channels:** after fluorescence output.

## 7. Gaps on the wsireader side (each needs a wsireader change and release)

| # | Gap | Needed by |
|---|---|---|
| G1 | Per-pyramid MPP (multi-image OME-TIFF can differ per Image) | Phase 2 and later, for `--pyramid N` on a file whose images differ in resolution (no sample yet) |
| G2 | EDF provenance: the source's `NumberOfFocalPlanes` / `DistanceBetweenFocalPlanes`. **Done:** `Pyramid.EDFFocalPlanes` / `EDFFocalPlaneSpacingMicrons`, wsireader#96, v0.88.0 | Phase 1.4 / Phase 3 EDF labeling |
| G3 | NDPI focal planes flattened into levels (#12). The guard (#94) shipped in v0.88.0: such a file is refused at open | Risk R1 |
| G4 | Z orientation: which way positive offsets point (DICOM: toward the coverslip). OME's convention isn't stated. **Done:** documented in wsireader v0.91.0 (#104): toward the coverslip; OME-TIFF in file order, as Bio-Formats does | Phase 4, so the OME-TIFF output's plane order matches the DICOM input's |
| G5 | OME-TIFF focal planes of RGB (3-sample directories) are refused at open ("not supported until a sample needs it"). Filed as wsireader#122, with Bio-Formats' conversion of the DICOM Z crop as a candidate sample | Phase 4 round trip |

## 8. Risks

- **R1 — NDPI Z-stacks convert wrong without any warning.** wsireader
  reads their focal planes as extra pyramid levels (#12), so our warning
  can't see them, and `convert` would write a corrupt pyramid. No sample
  exists to confirm the layout. Mitigation (filed as wsireader#94): wsireader refuses, at
  open, an NDPI with several same-size pages at different
  `ZOffsetFromSlideCenter` values, until #12 is done. Single-plane NDPI
  (every current fixture) is unaffected.
- **R2 — Output size ×N.** A 5-plane DICOM of the full sample is ~7 GB.
  The memory cap (`internal/memlimit`) applies per plane. Check peak RSS
  on the full sample in Phase 3, not just the crop.
- **R3 — Readers that ignore Z.** Some DICOM viewers read only the first
  plane of a TILED_FULL multi-plane instance, or misread the frame count.
  Writing the EDF image as pyramid 0 alongside (D5) keeps those viewers
  useful, which is a further reason for `--pyramid all`.
- **R4 — dciodvfy strictness** on multi-plane and concatenated
  instances. Both Phase 3 PRs must pass `make dicom-validate` in CI.

## 9. Order of work and size

| Phase | Size | Blocked on |
|---|---|---|
| 0 select a plane | done | — |
| 1 read-side consistency | S (2–3 PRs) | 1.4 may wait on G2 |
| 2 multi-plane source | M (refactor) | — |
| 3 DICOM Z output | L | 2; G2 for EDF metadata |
| 4 OME-TIFF Z output | M | done |
| 5 the rest | — | samples |

**Out of scope:** fluorescence output (deferred 2026-12-17: Gray8/Gray16
through every writer and the pipeline). The write commands keep refusing
fluorescence via `source.CheckBrightfield`.
