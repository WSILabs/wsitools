# Driving wsitools from another program

wsitools can be run as a subprocess by a front end, a script or a job queue.
This page describes the output meant for such callers, and what stays stable.

- [Progress events](#progress-events) (`--progress json`)
- [Capabilities](#capabilities) (`capabilities --json`)
- [Errors and exit codes](#errors-and-exit-codes) (`--error-format json`)
- [Cancellation](#cancellation) (signals, `--cancel-on-stdin`)
- [Crop dry run](#crop-dry-run) (`crop --dry-run --json`)
- [Convert dry run](#convert-dry-run) (`convert --dry-run --json`, `downsample --dry-run --json`)

## Stability

The rest of wsitools is pre-1.0, and its flags and human output may change
between releases. The machine interfaces on this page are versioned
separately:

- Each one carries a **schema number** (for progress events, the `schema`
  field of the `start` event; for capabilities and the crop dry run, the
  document's `schema`;
  error codes and exit codes are covered by the same rules: codes are only
  added).
- Within a schema, releases only **add**: new events, new fields, new values
  of a field that is documented as open-ended. Readers must ignore events
  and fields they don't know.
- Removing or renaming a field or event, or changing what a value means,
  raises the schema number and is called out in the CHANGELOG.

## Progress events

`--progress json` (a global flag) writes progress as newline-delimited JSON
on **stderr**, whether or not stderr is a terminal. Each event is a single
JSON object on one line, written in one piece, whose first key is `"event"`.

| `--progress` | Behavior |
|---|---|
| `auto` (default) | A progress bar when stderr is a terminal; nothing otherwise, and nothing under `--quiet`. This is the behavior from before the flag existed. |
| `bar` | The bar even when stderr isn't a terminal (unless `--quiet`). |
| `json` | The events below. An explicit `--progress json` is honored under `--quiet`, which still silences the info lines. |
| `none` | Nothing. |

Every command sends `start` and, when it succeeds, `done`. Commands that
write slides (`convert` to every target, `downsample`, `crop`, `transcode`,
and the associated-image edits that rewrite a file) also send `phase` and
`progress` events while they work. So does `region`: a `reading` phase,
then an `encoding` one, both in rows, except that a JPEG's encoding is a
phase of unknown length.

```json
{"event":"start","schema":1,"command":"convert","input":"a.svs","output":"a.tiff"}
{"event":"phase","label":"encoding","total":48213,"unit":"tiles"}
{"event":"progress","label":"encoding","done":12000,"total":48213}
{"event":"progress","label":"encoding","done":48213,"total":48213}
{"event":"phase","label":"finalizing","total":0}
{"event":"done","output":"a.tiff","bytes":123456789,"elapsed_ms":84211}
```

### `start`

The first event. `schema` is the event format's version (currently `1`).
`command` is the command path without the program name (`convert`,
`downsample`, `label remove`, …). `input` is the first argument; `output`
is `--output` as given, or the input under `--in-place`. Either may be
absent.

### `phase`

A stretch of work starts. `label` names it, and is open-ended: today
`encoding` (tiles decoded and re-encoded, or `region`'s image compressed),
`copying` (tiles copied verbatim), `writing` (DICOM frames written),
`decoding` (a lossless crop's full-resolution region), `reading` (`region`'s
pixels read) and `finalizing` (a COG-WSI file assembled from its spooled
tiles). `total` is the number of units, with `unit` `"tiles"` (DICOM frames
count as tiles) or, for `region`, `"rows"` of the output image.

`total` 0 means the length isn't known: show the phase as busy. Such a
phase has no `progress` events, and ends at the next `phase` or `done`.

A command may run several phases, one after another (for example, a lossy
DICOM crop encodes its tiles, then writes them), and a later phase may reuse
a label. A phase's `progress` events always follow it, before the next
`phase`.

### `progress`

`done` of `total` units of the current phase (`label` and `total` repeat the
phase's). At most about ten per second per phase; the event with `done` equal
to `total` is always sent. A phase that is interrupted or fails stops short.

### `done`

The command succeeded: the last event. `output` is the path written (an
edit's default `<stem>_edited<ext>` is resolved); `bytes` is its size (for a
directory, such as DICOM or DZI tiles, the total of its files);
`elapsed_ms` is the run time.

A command that fails or is interrupted sends no `done`; its error is
reported on stderr as it is without `--progress json`.

### Other stderr lines

Lines that don't start with `{"event":` are log and status text. With
`--log-format json`, log records are also JSON objects on stderr, but never
have an `"event"` key (they have `time`, `level` and `msg`), so a reader can
tell them apart by that key.

## Capabilities

`wsitools capabilities --json` prints, on stdout, what the binary being run
can do, so a front end can build its choices (targets, codecs, tile orders)
from it instead of a copy that drifts. Every value comes from the tables and
checks the commands themselves run; tests fail if `convert` accepts or
refuses something the document says otherwise.

```json
{
  "schema": 1,
  "version": "0.39.0",
  "go": "go1.26.2",
  "os": "linux",
  "arch": "amd64",
  "commands": ["capabilities", "convert", "crop", "…", "label remove", "…"],
  "formats": [
    {"name": "dicom", "path_only": true},
    {"name": "svs"},
    "…",
    {"name": "generic-tiff", "fallback": true}
  ],
  "codecs": {
    "htj2k": {"encode": true, "decode": true},
    "jpeg": {"encode": true, "decode": true},
    "png": {"encode": true, "decode": false}
  },
  "containers": {
    "svs": {
      "codecs": {
        "conformant": ["jpeg", "jpeg2000", "lzw"],
        "nonconformant": ["htj2k", "avif", "webp", "jpegxl", "none", "deflate"]
      },
      "tile_orders": ["row-major"],
      "lossless_crop": {"source_codecs": ["jpeg", "jpeg2000", "lzw"]},
      "drop_associated": ["label", "overview", "macro", "map", "probability"],
      "description": true,
      "reversible": true
    },
    "ife": {
      "codecs": {"conformant": ["jpeg", "avif"], "nonconformant": []},
      "tile_orders": ["column-major", "hilbert", "morton", "row-major"],
      "tile_sizes": [256],
      "lossless_crop": {"source_codecs": ["jpeg", "avif"], "tile_size": 256},
      "drop_associated": ["label", "overview", "macro", "thumbnail", "map", "probability"],
      "description": false,
      "reversible": false
    }
  }
}
```

- `commands`: every command, as typed (`convert`, `label remove`).
- `formats`: the source formats this build reads, in the
  order wsireader tries them, named as `info` reports them. `path_only`:
  opened only from a path, such as a DICOM folder or a MIRAX `.mrxs` beside
  its data folder (pass the path, not a single file's bytes). `fallback`:
  the catch-all, tried after every other format declines. A format being
  readable doesn't make every slide in it convertible: a fluorescence slide
  is refused by the writers (`input_unsupported`).
- `codecs`: every codec name used below, with whether this build can
  **encode** it (write tiles) and **decode** it (read slides that use it).
  Builds differ: one made without a codec library reports `encode: false`
  for that codec.
- `containers`: one entry per `convert --to` target, keyed by its name.
  - `codecs.conformant`: `--codec` values written and read back as this
    container. `codecs.nonconformant`: values written only with
    `--allow-nonconformant` (the file is valid, but not readable as this
    container). Any other codec is refused. A listed codec can still be
    missing from the build: check `codecs[name].encode`.
  - `tile_orders`: the `--tile-order` values the target accepts.
  - `tile_sizes`: the only `--tile-size` values the target takes, when it
    has fixed ones (IFE: `[256]`). Absent when it takes any size: any
    multiple of 16 for SVS, TIFF, OME-TIFF, COG-WSI and BIF, and any size
    for DZI, SZI and DICOM.
  - `lossless_crop`: what a `--rect --lossless` crop into the target can
    copy: `source_codecs` lists the level-0 codecs of sources it accepts
    (empty: a lossless crop isn't possible); `tile_size`, when present,
    is the source tile size it requires.
  - `drop_associated`: the associated image kinds `--drop-associated` can
    leave out of the target, named as `info` names them. SVS's list has no
    `thumbnail`: an SVS always has one, since SVS readers take the image
    after level 0 as the thumbnail. Asked to leave it out anyway, wsitools
    renders one from the written pyramid and prints a note. A slide's own
    kinds are in `info --json`.
  - `description`: whether `--description` can write to the target (SVS,
    TIFF, COG-WSI, OME-TIFF and DICOM; see
    [commands.md](commands.md#describing-the-image)). It's refused for the
    others.
  - `reversible`: whether `--reversible` archives a slide of this format as
    reversible JPEG XL, and restores it (SVS, TIFF, OME-TIFF and COG-WSI, in
    a build with libjxl's encoder; see
    [commands.md](commands.md#reversible-jpeg-xl-archives)).
- `icc_apply`: whether `--icc apply` can convert pixels to sRGB in this
  build. It needs color management (lcms2); a build made with
  `-tags nolcms2` reports `false` and refuses `apply` (see
  [commands.md](commands.md#icc-profiles)).

Every target accepts `--factor`/`--target-mag` and `--rect`. When `--codec`
is absent, `convert` copies the source's tiles if their codec is conformant
for the target, and otherwise re-encodes them.

## Errors and exit codes

Exit codes (the same with and without `--error-format`):

| Exit | Meaning |
|---|---|
| 0 | Success. |
| 1 | Failure. |
| 2 | `validate` found problems (it prints its report first). |
| 130 | Interrupted (see [Cancellation](#cancellation)). |

By default a failure ends stderr with one line, `error: <message>` (or
`interrupted`). With the global `--error-format json`, that last line is
instead one JSON object:

```json
{"error":{"code":"output_exists","message":"output already exists (use --force)","path":"a.tiff"},"exit_code":1}
```

`message` is the human message, for display; don't parse it. `path`, when
present, is the file the error concerns. When the error is only that path
and a reason (an input that can't be opened, an output that exists), the
message leaves the path out: `"message":"unknown format","path":"x.svs"`,
where the text form says `error: x.svs: unknown format`. `code` is one of:

| `code` | Meaning |
|---|---|
| `usage` | Bad flags or arguments (an unknown flag, a missing argument, an invalid value of a global flag). |
| `input_not_found` | The input path doesn't exist. |
| `input_unsupported` | The input isn't a slide wsitools can read, or uses a codec or layout it can't (fluorescence, for one). |
| `input_corrupt` | The input's format is recognized but its data is damaged. |
| `output_exists` | The output exists and `--force` wasn't given. |
| `unsupported_codec` | The `--codec` can't be written into that container (see `capabilities`). |
| `unsupported_operation` | That combination of source, target and flags isn't supported (a tile order, a lossless crop, a lossless crop of a stitched slide, a Z-stack into a target that can't hold one), or has no dry run yet. |
| `io` | A file-system error: permissions, a full disk, a missing output directory. |
| `canceled` | Interrupted; the exit code is 130. |
| `validation_failed` | `validate` found problems; the exit code is 2. |
| `other` | Anything else. |

New codes may be added; treat an unknown one as `other`. An out-of-memory
crash can't be reported this way: the process dies (see
[memory.md](memory.md) for `--max-memory`).

## Cancellation

A write command (`convert`, `downsample`, `crop`, `transcode`) that is
canceled stops within about one tile, removes everything it wrote, and
exits 130. (The associated-image edits are short; they too write under a
temporary name and leave nothing behind when interrupted.)

- **Nothing at the destination.** Every writer builds its output under a
  temporary name and renames it into place only once it is complete
  (DICOM's directory of instances and Deep Zoom's manifest and tile tree
  included). An output that existed before a `--force` run is left as it
  was.
- **No temporary files.** They are removed on the way out.

Ways to cancel:

- **SIGINT or SIGTERM** (Linux, macOS), or **Ctrl+C / Ctrl+Break** in a
  Windows console.
- **`--cancel-on-stdin`** (any OS; the way for a Windows front end, which
  can't send a child process a signal): with this global flag, wsitools
  cancels when its stdin reaches end of file or a line `cancel` arrives.
  Start it with stdin as a pipe and close the pipe (or write `cancel` and a
  newline) to cancel. Because a parent that exits closes the pipe, its
  child stops too. Don't pass the flag with stdin at end of file from the
  start (`/dev/null`, `NUL`): it would cancel at once.

Killing the process (SIGKILL, `TerminateProcess`) runs no cleanup. It can
leave temporary files beside the output, all named `.wsitools-*`, which can
be removed once no wsitools process is writing to that directory. (A
re-encode to DICOM also spools tiles in the system temp directory, under
`wsitools-dcm-spool-*`.)

## Crop dry run

`wsitools crop --dry-run --json --rect X,Y,W,H -o OUT SLIDE` runs the
crop's argument resolution and every check it makes before reading pixels,
then prints, on stdout, what it would write, and writes nothing (no output,
no temporary file). A failure (a rectangle outside the slide, a lossless
crop the target can't carry, an existing output without `--force`) is
reported exactly as the real run reports it, exit code and
`--error-format json` included.

`convert --rect ... --dry-run --json` prints the same document, from the same
code: `convert --rect` is a crop (with `--factor`, `--codec` and `--to`
applied as the real run applies them).

```json
{
  "schema": 1,
  "kind": "crop",
  "input": "CMU-1.svs",
  "output": "region.svs",
  "container": "svs",
  "requested": {"x": 10000, "y": 20000, "w": 5000, "h": 4000},
  "resolved": {"x": 9984, "y": 19968, "w": 5120, "h": 4096},
  "lossless": true,
  "level0": "copy",
  "codec": "jpeg",
  "tile_size": {"w": 256, "h": 256},
  "levels": [{"w": 5120, "h": 4096}, {"w": 2560, "h": 2048}, {"w": 1280, "h": 1024},
             {"w": 640, "h": 512}, {"w": 320, "h": 256}],
  "would_overwrite": false,
  "estimated_bytes": 2872954,
  "uncompressed_bytes": 83804160,
  "estimate_sampled_tiles": 92
}
```

- `requested` is the `--rect`, and `resolved` the rectangle the crop cuts.
  They differ only for `--lossless`, which snaps outward to the source's
  tile grid (clamped to the slide). A rectangle outside the slide is an
  error, not clamped.
- `level0` is `"copy"` when the level-0 tiles are copied verbatim (a
  lossless crop) and `"encode"` when they are re-encoded. `codec` is the
  codec of the re-encoded levels.
- `tile_size` is the output's tile size, and `levels` its pyramid, level 0
  first: exactly what the real crop writes (tests compare them with real
  crops for every container).
- `would_overwrite` is true when the output exists and `--force` was given.
- `kind` is `"crop"`. A front end can run any convert with `--dry-run` and
  branch on `kind`: `"crop"` (this document), `"reversible"` (a
  `--reversible` archive, [below](#reversible-dry-run)), `"convert"` and
  `"downsample"` (any other convert into the TIFF family or DICOM, and
  `downsample`, [below](#convert-dry-run)). A convert with no dry run yet
  (into DZI, SZI, BIF, or IFE without `--rect --lossless`) is a usage
  error.
- `estimated_bytes` estimates the pyramid's tiles: a lossless level 0's
  stored bytes, and each re-encoded level from up to 64 of its tiles, read
  from the source at the level's scale and encoded with the output's codec
  and quality (`estimate_sampled_tiles` in all). On CMU-1 it came within 4%
  of what crops wrote. The associated images (usually under 1 MB) aren't
  counted. `uncompressed_bytes` is the pyramid as RGB, for a ratio.

Without `--json`, `--dry-run` prints the same as a summary.

## Convert dry run

`wsitools convert --dry-run --json --to TARGET -o OUT SLIDE` (no `--rect`),
for a target of `svs`, `tiff`, `ome-tiff`, `cog-wsi` or `dicom`, runs the
convert's checks and plans its output pyramid as the real run does. It then
prints, on stdout, what it would write, and writes nothing. `downsample
--dry-run --json -o OUT SLIDE` does the same for a downsample, with `kind`
`"downsample"` (wsitools#133). Failures are reported as the real run reports
them.

```json
{
  "schema": 1,
  "kind": "convert",
  "input": "CMU-1.svs",
  "output": "out-dicom",
  "container": "dicom",
  "codec": "jpegxl",
  "factor": 1,
  "icc": "embed",
  "levels": [
    {"w": 46000, "h": 32914, "tile_size": {"w": 256, "h": 256}, "tiles": "encode"},
    {"w": 23000, "h": 16457, "tile_size": {"w": 256, "h": 256}, "tiles": "encode"}
  ],
  "would_overwrite": false,
  "estimated_bytes": 412345678,
  "uncompressed_bytes": 6034567890,
  "estimate_sampled_tiles": 512
}
```

- `kind` is `"convert"` or `"downsample"`; otherwise the two documents are
  the same.
- `levels` is the output pyramid, level 0 first: each level's size, its
  tile size, and `tiles`, `"copy"` when its tiles are copied as stored and
  `"encode"` when they are re-encoded. Tests compare the levels with real
  conversions (copies, re-encodes, `--tile-size`, `--factor` and downsample,
  into each target).
- `codec` is the re-encoded levels' codec, `""` when every level is copied.
  `factor` is the reduction (`--factor`, `--target-mag`, or downsample's
  factor), 1 for none.
- `icc` is the `--icc` choice that applies: `"embed"`, `"apply"` or
  `"ignore"`. `--icc apply` on a source with no ICC profile is `"embed"`,
  with a line in `notes` saying so (`notes` is left out when there are
  none). Under `"apply"` every level is `"encode"`.
- `estimated_bytes` counts a copied level's stored bytes, from the source's
  tile tables. For a re-encoded level it encodes up to 64 of its tiles,
  read from the source at the level's scale, with the output's codec and
  quality (`estimate_sampled_tiles` in all). The associated images aren't
  counted. `uncompressed_bytes` is the pyramid as RGB.
- `would_overwrite` is true when the output exists and `--force` was given.
- Not covered yet, and a usage error: `--z all` and `--pyramid all`, and
  stitched sources (a BIF, or a Leica SCN of several regions). A copy into
  DICOM isn't inspected for JPEG XL coded color (wsitools#230), so a copy the
  real run refuses for that reason may still be planned.

Without `--json`, `--dry-run` prints the same as a summary.

## Sparsify dry run

`wsitools sparsify --dry-run --json -o OUT SLIDE` makes the tile plan, with
every check the real run makes, then prints on stdout what it would write. It
writes nothing. A refusal (several regions or planes, a format it can't
write, tiles it would have to re-encode or can't match with a blank tile, an
existing output without `--force`) is reported exactly as the real run
reports it.

The real run (`--json` without `--dry-run`) prints the same document, from the
same code, with `"dry_run": false` and two more fields: `output_bytes`, the
output's size, and `provenance`, what the output records about how it was
made (`info --json` reports it as `metadata.sparsified`). Tests compare the
two documents for every container.

```json
{
  "schema": 1,
  "dry_run": true,
  "input": "slide.svs",
  "output": "sparse.svs",
  "target": "svs",
  "storage": "shared",
  "would_overwrite": false,
  "background": [243, 243, 243],
  "mask": {"source": "detector", "threshold": 8, "detector_size": {"w": 2048, "h": 1465}, "fallback": false},
  "margin": 0,
  "check": "all",
  "min_object_um2": 40,
  "min_object_px": 161,
  "mpp_source": "level",
  "levels": [
    {"index": 0, "size": {"w": 46000, "h": 32914}, "tile_size": {"w": 240, "h": 240},
     "grid": {"w": 192, "h": 138}, "kept": 5639, "dropped": 17581}
  ],
  "checked": 17800,
  "rescued": [
    {"x": 12, "y": 40, "rect": {"x": 2880, "y": 9600, "w": 240, "h": 240},
     "reason": "object", "largest_px": 412, "stained": 0.004}
  ],
  "filled": 4,
  "bytes": {"stored": 176600000, "saved": 46200000},
  "map": ["mm..mmrm...", "..."]
}
```

- `target` is the output format, and `storage` how its dropped tiles are
  stored: `"shared"` (every dropped slot of a level points at one blank
  tile: SVS, TIFF and OME-TIFF) or `"empty"` (left out: COG-WSI, DICOM and
  IFE).
  `output_bytes` of a DICOM output is the size of the series' files in its
  directory.
- `mask` is where the tiles to keep came from. `"detector"`: the tissue
  detector, at ΔE `threshold`, on a thumbnail of `detector_size`. `fallback`
  is true when the check rescued more than 10% of the candidates, so the
  detector's mask at its own lower threshold (`fallback_threshold`) was kept
  as well. `"file"`: `--mask`, with its `file`, `class` (absent without
  `--mask-class`), `polygons` (the polygons it kept tiles by), `left_out`
  (its points and lines), `outside` (its polygons wholly outside the slide),
  `pieces` (the merged mask's separate pieces) and `fragmented` (true when
  more than 50 pieces, most smaller than a tile: tissue between them could be
  dropped). The counts are absent when 0, and `threshold` and
  `detector_size` are absent with a file.
- `checked` is how many level-0 tiles the check decoded, and `rescued` the
  ones it kept, each with its column and row, its area in level-0 pixels,
  and why: `"stained"` (more than 1% of it stained) or `"object"` (a stained
  object of at least `min_object_px` pixels; `largest_px` is its largest).
  `largest_px` is 0 for a tile kept as stained, since objects aren't then
  measured.
- `min_object_px` is `min_object_um2` in level-0 pixels, at the resolution
  `mpp_source` names: `"level"` (level 0's own), `"slide"` (the slide's
  base resolution, for a level that reports none, as DICOM levels don't) or
  `"fallback"` (0.5 µm/px, for a slide that reports no resolution; the text
  output then says so).
- `filled` is how many level-0 tiles were kept because they lay in a small
  hole in the tissue.
- `levels` lists each level's tiles kept and dropped, level 0 first. A lower
  level's tile is dropped only if every level-0 tile under it was.
- `bytes` estimates the stored bytes of every level's tiles and how many the
  plan saves. It's `null` when the reader can't say where the tiles are
  stored.
- `map` is level 0, one string per row of tiles, one character per tile:
  `m` kept by the mask, `r` rescued by the check, `f` kept by the hole fill,
  `.` dropped.
- `would_overwrite` is true when the output exists and `--force` was given.
- `crop` is present only with `--rect`: `requested` is the rectangle given
  and `rect` the one written, snapped outward to level 0's tile grid, both
  in the source's level-0 pixels (`{"x", "y", "w", "h"}`). `whole` is true
  when `rect` is the whole slide, which is then written uncropped.
  `rebuilt_codec` is the codec the levels below level 0 are rebuilt in
  (`jpeg`, `lzw`, `deflate` or `none`), absent when the crop has only level
  0. With a crop, `levels` are the output's pyramid (level 0 copied, each
  level below half the one above), every other position (`levels`, `map`,
  and each rescued tile's column, row and `rect`) is the output's (add
  `rect`'s origin for the source's), and `bytes` counts level 0 alone.

Without `--json`, `--dry-run` prints the same as a summary.

## Reversible dry run

`wsitools transcode --codec jpegxl --reversible --dry-run --json -o OUT SLIDE`
(or `convert ... --reversible --dry-run --json`) makes every check the
archive makes, reads every stored tile's JPEG header for what libjxl can't
recompress, recompresses a sample of tiles per level to estimate the
archive's size, and prints the report on stdout. It writes nothing. A
refusal of the flags or the slide is reported as the real run reports it. A
tile that would be refused is listed in the report, and the run then ends
with the real run's error (`unsupported_operation`).

```json
{
  "schema": 1,
  "kind": "reversible",
  "dry_run": true,
  "input": "CMU-1.svs",
  "output": "archive.svs",
  "target": "svs",
  "would_overwrite": false,
  "libjxl": "0.13.0",
  "effort": 7,
  "levels": [
    {"index": 0, "size": {"w": 46000, "h": 32914}, "tile_size": {"w": 256, "h": 256},
     "tiles": 23220, "stored_tiles": 23220, "stored_bytes": 157121023, "empty_tiles": 0,
     "sampled_tiles": 24, "sampled_bytes": 195590, "sampled_archive_bytes": 123729,
     "estimated_bytes": 99393767, "refused_tiles": 0}
  ],
  "input_bytes": 177552579,
  "stored_bytes": 176601421,
  "estimated_bytes": 111818087,
  "estimated_output_bytes": 112769245,
  "refused_tiles": 0
}
```

The example is CMU-1.svs, with its levels 1 and 2 left out of `levels`. Its
archive is 109,920,379 bytes: the estimate was 2.6% high.

- `target` is the output format, the input's own (a Philips TIFF's is
  `tiff`). `libjxl` is the encoder's version, `effort` its effort.
- `levels` lists the levels the archive would hold, level 0 first.
  `stored_tiles` and `stored_bytes` count the distinct stored tiles (a tile
  several cells share counts once), `empty_tiles` the cells with none.
  `sampled_tiles` were recompressed, `sampled_bytes` stored and
  `sampled_archive_bytes` as JPEG XL; `estimated_bytes` is `stored_bytes`
  scaled by their ratio, an estimate.
- `refused_tiles` counts a level's tiles that would refuse the slide, and
  `refused` lists the first ten, each `{"x", "y", "reason"}` (such as
  `arithmetic coding: libjxl can't recompress this JPEG reversibly`).
- `input_bytes` is the input's size, `stored_bytes` and `estimated_bytes`
  the sums over the levels, and `estimated_output_bytes` the input less its
  stored tiles plus their estimate. It is `null` with `--no-associated`,
  `--drop-associated` or `--keep-levels`, and for DICOM, whose writer
  writes every instance's attributes anew.
- `would_overwrite` is true when the output exists and `--force` was given.

Without `--json`, `--dry-run` prints the same as a summary. A restore
(`--codec jpeg --reversible`) has no dry run.

## Pyramidize report

`wsitools pyramidize --json -o OUT SLIDE` prints, on stdout, the levels it
writes (with `--dry-run`, would write: nothing is written). The real run's
report adds `output_bytes` and `provenance`. A refusal is reported as the
real run reports it.

```json
{
  "schema": 1,
  "kind": "pyramidize",
  "dry_run": true,
  "input": "flat.svs",
  "output": "restored.svs",
  "target": "svs",
  "would_overwrite": false,
  "from": "record",
  "record": "wsitools/0.49.0 depyramidize kept=0 dropped=1:11500x8228/256/jpeg/q65/rgb/tq000/_9sAQw...",
  "replaced_levels": 0,
  "levels": [
    {"index": 0, "factor": 1, "size": {"w": 46000, "h": 32914}, "tile_size": {"w": 256, "h": 256},
     "codec": "jpeg", "quality": "q30", "kept": true, "tiles": 23220, "dropped_tiles": 17581},
    {"index": 1, "factor": 4, "size": {"w": 11500, "h": 8228}, "tile_size": {"w": 256, "h": 256},
     "codec": "jpeg", "quality": "q65", "kept": false, "tiles": 1485, "dropped_tiles": 732},
    {"index": 2, "factor": 16, "size": {"w": 2875, "h": 2057}, "tile_size": {"w": 256, "h": 256},
     "codec": "jpeg", "quality": "q82", "kept": false, "tiles": 108, "dropped_tiles": 18}
  ],
  "input_bytes": 113779498,
  "sparse": {"dropped_tiles": 17581, "absent_tiles": 0, "blank_tiles": 17581,
             "background": [243, 243, 243], "background_from": "sparsify"},
  "warnings": []
}
```

- `kind` is `"pyramidize"`. `from` is where the levels come from:
  `"record"` (depyramidize's, given as `record`) or `"flags"`
  (`--level-ratio`, `--level-factors`).
- `levels` lists the output's levels, level 0 first (`kept`: copied as
  stored), each with its `factor` (reduction from level 0), size, tile size,
  codec and quality (`q<estimate>`, `lossless`, or absent).
- `tiles` is each level's tile grid, in tiles, and `dropped_tiles` the ones
  it stores as dropped: level 0's as the input stores them, a rebuilt
  level's over only dropped level-0 tiles (wsitools#252). 0 when level 0
  drops none.
- `sparse`, present when level 0 has dropped tiles, counts them: left out
  (`absent_tiles`: DICOM, IFE, COG-WSI empty tiles, Philips' left-out ones)
  and shared blank ones (`blank_tiles`). `background` is the color dropped
  tiles read as under a kept rebuilt tile, and `background_from` where it
  came from: `"sparsify"` (its record), `"blank"` (level 0's blank tile) or
  `"white"`.
- `replaced_levels` counts the input's own reduced levels, replaced.
- `warnings` notes a smallest level more than 16 tiles across.

## Depyramidize dry run

`wsitools depyramidize --dry-run --json -o OUT SLIDE` makes every check the
real run makes, then prints on stdout what it would write. It writes nothing.
A refusal is reported exactly as the real run reports it.

The real run (`--json` without `--dry-run`) prints the same document, from the
same code, with `"dry_run": false` and two more fields: `output_bytes`, the
output's size, and `provenance`, what the output records (`info --json`
reports it as `metadata.depyramidized`). Tests compare the two documents for
every format.

```json
{
  "schema": 1,
  "dry_run": true,
  "input": "CMU-1.svs",
  "output": "archive.svs",
  "target": "svs",
  "would_overwrite": false,
  "nothing_to_drop": false,
  "levels": [
    {"index": 0, "size": {"w": 46000, "h": 32914}, "tile_size": {"w": 256, "h": 256},
     "codec": "jpeg", "quality": "q26", "kept": true,
     "tiles": 23220, "stored_tiles": 23220, "stored_bytes": 157121023, "empty_tiles": 0},
    {"index": 1, "size": {"w": 11500, "h": 8228}, "tile_size": {"w": 256, "h": 256},
     "codec": "jpeg", "quality": "q59", "kept": false,
     "tiles": 1485, "stored_tiles": 1485, "stored_bytes": 17819091, "empty_tiles": 0}
  ],
  "input_bytes": 177552579,
  "kept_bytes": 157121023,
  "dropped_bytes": 19480398,
  "other_bytes": 951158,
  "estimated_output_bytes": 158072181,
  "warnings": ["the output has no reduced levels: ..."]
}
```

The example is CMU-1.svs, with its level 2 left out of `levels`.

- `target` is the output format, always the input's.
- `levels` lists every source level, level 0 first, with `kept` true for
  level 0 alone. `codec` is the codec name as `convert --codec` spells it,
  and `quality` the estimate `info` shows (`q<estimate>`, or `lossless`),
  absent when unknown. `tiles`, `stored_tiles`, `stored_bytes` and
  `empty_tiles` are as in `info --json`: from where the source stores its
  tiles, a tile several cells share counting once. `stored_tiles` and
  `stored_bytes` are `null` when the reader can't say.
- `input_bytes` is the input's size (a DICOM input's series files).
  `kept_bytes` and `dropped_bytes` are the stored bytes of level 0 and of
  the dropped levels, `other_bytes` the rest of the input (associated images,
  metadata, file structure), and `estimated_output_bytes` is `input_bytes`
  less `dropped_bytes`. All four are `null` when any level's stored bytes are
  unknown; the estimate is also `null` with `--no-associated` or
  `--drop-associated`.
- `nothing_to_drop` is true when the input has level 0 only: the output is a
  copy, and `warnings` is empty.
- `warnings` are notes on the output: it has no reduced levels, so viewers
  are slow zoomed out; and, for SVS, that a one-level SVS isn't a
  conforming Aperio pyramid.
- `would_overwrite` is true when the output exists and `--force` was given.

Without `--json`, `--dry-run` prints the same as a summary.
