# Driving wsitools from another program

wsitools can be run as a subprocess by a front end, a script or a job queue.
This page describes the output meant for such callers, and what stays stable.

- [Progress events](#progress-events) (`--progress json`)

## Stability

The rest of wsitools is pre-1.0, and its flags and human output may change
between releases. The machine interfaces on this page are versioned
separately:

- Each one carries a **schema number** (for progress events, the `schema`
  field of the `start` event).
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
`progress` events while they work.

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
`encoding` (tiles decoded and re-encoded), `copying` (tiles copied
verbatim), `writing` (DICOM frames written), `decoding` (a lossless crop's
full-resolution region) and `finalizing` (a COG-WSI file assembled from its
spooled tiles). `total` is the number of units, with `unit` `"tiles"` (DICOM
frames count as tiles).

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
