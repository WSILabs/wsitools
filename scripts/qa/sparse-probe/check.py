#!/usr/bin/env python3
"""Open the sparse-probe slides with several readers and report what each does.

    python check.py DIR [--wsitools bin/wsitools] [--bfconvert PATH]

DIR is sparse-probe's output (manifest.json). For each case and reader, the
level-0 image is read and compared tile by tile against the same reader's
read of the case's base file, so decoder differences between readers don't
count:

  own      the tiles not patched: should match base exactly
  shared   background slots pointing at one tile's bytes: should show that
           tile (its top-left part, in a partial edge slot)
  empty    background slots with no data: what the reader shows there
           (a uniform color, mixed pixels, or an error)
  blank    background slots pointing at one blank tile (internal/blanktile):
           should show blank_color, within 3 levels per channel

Readers: wsireader (through `wsitools region`), OpenSlide (openslide-python
with openslide-bin), tifffile (TIFF family), Bio-Formats (bfconvert), ASAP
(its MultiResImageConverter, which reads through ASAP's own reader), and
libtiff (tiff2rgba, the library under many viewers; TIFF family), and the
Aperio Image Library (Aperio's icomp converter, ImageScope's reader family;
TIFF family). A reader that isn't installed is skipped. Results go to results.json and a
Markdown table on stdout.
"""
import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile

import numpy as np

try:
    import openslide
except ImportError:  # pragma: no cover
    openslide = None
try:
    import tifffile
except ImportError:  # pragma: no cover
    tifffile = None
try:
    from PIL import Image
except ImportError:  # pragma: no cover
    Image = None


class ReadError(Exception):
    pass


def short(e, n=110):
    s = " ".join(str(e).split())
    return s if len(s) <= n else s[: n - 1] + "…"


# --- readers: each returns an HxWxC uint8 array of level 0 (C = 3 or 4), or
# raises ReadError. read_tile, when given, reads one tile's rectangle, for
# telling which tiles fail when the whole read does.

def wsireader_read(path, m, tmp, rect=None):
    x, y, w, h = rect or (0, 0, m["width"], m["height"])
    out = os.path.join(tmp, "wsi.png")
    r = subprocess.run([ARGS.wsitools, "region", path, "--level", "0", "--rect", f"{x},{y},{w},{h}",
                        "--format", "rgba", "-o", out, "--force"], capture_output=True, text=True)
    if r.returncode != 0:
        raise ReadError(short(r.stderr.strip().splitlines()[-1] if r.stderr.strip() else r.returncode))
    return np.asarray(Image.open(out))


def openslide_read(path, m, tmp, rect=None):
    try:
        s = openslide.OpenSlide(path)
    except Exception as e:
        raise ReadError(short(e))
    try:
        x, y, w, h = rect or (0, 0, m["width"], m["height"])
        return np.asarray(s.read_region((x, y), 0, (w, h)))
    except Exception as e:
        raise ReadError(short(e))
    finally:
        s.close()


def tifffile_read(path, m, tmp, rect=None):
    if path.endswith(".dcm"):
        raise ReadError("N/A (not TIFF)")
    try:
        with tifffile.TiffFile(path) as tf:
            a = tf.series[0].levels[0].asarray()
    except Exception as e:
        raise ReadError(short(e))
    if rect:
        x, y, w, h = rect
        a = a[y:y + h, x:x + w]
    return a


def bioformats_read(path, m, tmp, rect=None):
    out = os.path.join(tmp, "bf.tif")
    if os.path.exists(out):
        os.remove(out)
    cmd = [ARGS.bfconvert, "-no-upgrade", "-overwrite", "-series", "0"]
    if rect:
        cmd += ["-crop", ",".join(map(str, rect))]
    r = subprocess.run(cmd + [path, out], capture_output=True, text=True,
                       shell=ARGS.bfconvert.lower().endswith(".bat"))
    if r.returncode != 0 or not os.path.exists(out):
        lines = [l for l in (r.stdout + r.stderr).splitlines() if "Exception" in l or "rror" in l]
        raise ReadError(short(lines[0] if lines else f"exit {r.returncode}"))
    a = tifffile.imread(out)
    if a.ndim == 3 and a.shape[0] in (3, 4) and a.shape[-1] not in (3, 4):
        a = np.moveaxis(a, 0, -1)  # planar
    return a


def run_tool(cmd, out, timeout=300):
    """Run a converter that writes out; a crash or no output is a ReadError."""
    if os.path.exists(out):
        os.remove(out)
    try:
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
    except subprocess.TimeoutExpired:
        raise ReadError(f"hangs (killed after {timeout} s)")
    if r.returncode != 0 or not os.path.exists(out) or os.path.getsize(out) < 1024:
        if r.returncode < 0 or r.returncode > 0x7FFFFFFF or r.returncode in (139, 3221225477, -1073741819):
            raise ReadError(f"crashed (exit {r.returncode})")
        lines = [l for l in (r.stdout + r.stderr).splitlines() if "rror" in l]
        raise ReadError(short(lines[0] if lines else f"exit {r.returncode}, no image"))


def asap_read(path, m, tmp, rect=None):
    if path.endswith(".dcm"):
        raise ReadError("N/A (not TIFF)")
    out = os.path.join(tmp, "asap.tif")
    run_tool([ARGS.asap, "-c", "RAW", "-p", "1", path, out], out)
    a = tifffile.imread(out)
    if rect:
        x, y, w, h = rect
        a = a[y:y + h, x:x + w]
    return a


def libtiff_read(path, m, tmp, rect=None):
    if path.endswith(".dcm"):
        raise ReadError("N/A (not TIFF)")
    out = os.path.join(tmp, "libtiff.tif")
    run_tool([ARGS.tiff2rgba, "-c", "none", path, out], out)
    a = tifffile.imread(out)
    if rect:
        x, y, w, h = rect
        a = a[y:y + h, x:x + w]
    return a


def aperio_read(path, m, tmp, rect=None):
    if path.endswith(".dcm"):
        raise ReadError("N/A (not TIFF)")
    out = os.path.join(tmp, "aperio.tif")
    # Uncompressed, stripped, no thumbnail, one level, no color management.
    run_tool([ARGS.icomp, path, out, "-c0", "-b0", "-t0", "-p1", "-cm2"], out, timeout=ARGS.icomp_timeout)
    a = tifffile.imread(out)
    if rect:
        x, y, w, h = rect
        a = a[y:y + h, x:x + w]
    return a


READERS = {
    "wsireader": wsireader_read,
    "openslide": openslide_read,
    "tifffile": tifffile_read,
    "bioformats": bioformats_read,
    "asap": asap_read,
    "libtiff": libtiff_read,
    "aperio": aperio_read,
}


def tile_rect(m, x, y):
    tw, th = m["tile_width"], m["tile_height"]
    x0, y0 = x * tw, y * th
    return x0, y0, min(tw, m["width"] - x0), min(th, m["height"] - y0)


def describe(px):
    """A short description of the pixels shown in an empty slot."""
    flat = px.reshape(-1, px.shape[-1])
    u = np.unique(flat, axis=0)
    if len(u) == 1:
        v = tuple(int(c) for c in u[0])
        names = {(255, 255, 255): "white", (0, 0, 0): "black", (255, 255, 255, 255): "white",
                 (0, 0, 0, 0): "transparent", (0, 0, 0, 255): "black"}
        return names.get(v, "uniform " + ",".join(map(str, v)))
    return f"mixed ({len(u)} colors)"


def compare(case, m, img, ref):
    """Tile-by-tile comparison of img against ref (the reader's base read)."""
    bg = {tuple(t) for t in m["background"]}
    sx, sy = m["shared_from"]
    srx, sry, _, _ = tile_rect(m, sx, sy)
    c = min(img.shape[-1], ref.shape[-1], 3)
    own_bad, shared_bad, empty_seen, blank_dev = 0, 0, {}, 0
    blank = np.array(m.get("blank_color", [0, 0, 0]), dtype=int)
    for ty in range(m["grid_y"]):
        for tx in range(m["grid_x"]):
            x, y, w, h = tile_rect(m, tx, ty)
            got = img[y:y + h, x:x + w]
            if (tx, ty) not in bg or case["mode"] == "base":
                if not np.array_equal(got[..., :c], ref[y:y + h, x:x + w, :c]):
                    own_bad += 1
            elif case["mode"] == "blank":
                dev = int(np.abs(got[..., :3].astype(int) - blank).max())
                blank_dev = max(blank_dev, dev)
                if dev > 3:
                    shared_bad += 1
            elif case["mode"] == "shared":
                want = ref[sry:sry + h, srx:srx + w, :c]
                if not np.array_equal(got[..., :c], want):
                    shared_bad += 1
            else:
                d = describe(got)
                empty_seen[d] = empty_seen.get(d, 0) + 1
    parts = [f"own {'ok' if own_bad == 0 else f'{own_bad} differ'}"]
    if case["mode"] == "shared":
        parts.append(f"shared {'ok' if shared_bad == 0 else f'{shared_bad} differ'}")
    if case["mode"] == "blank":
        parts.append(f"blank {'ok' if shared_bad == 0 else f'{shared_bad} off'} (max deviation {blank_dev})")
    if case["mode"] == "empty":
        parts.append("empty " + "; ".join(f"{k} ×{v}" for k, v in sorted(empty_seen.items())))
    ok = own_bad == 0 and shared_bad == 0
    return ok, ", ".join(parts)


def per_tile_failures(read, case, m, tmp):
    """When the whole read fails: which tiles fail alone (background or not)."""
    bg = {tuple(t) for t in m["background"]}
    fail_bg, fail_own, first = 0, 0, None
    for ty in range(m["grid_y"]):
        for tx in range(m["grid_x"]):
            try:
                read(case["path"], m, tmp, tile_rect(m, tx, ty))
            except ReadError as e:
                first = first or str(e)
                if (tx, ty) in bg:
                    fail_bg += 1
                else:
                    fail_own += 1
    return f"per tile: {fail_bg}/{len(bg)} background and {fail_own} other tiles fail ({first})"


def main():
    global ARGS
    ap = argparse.ArgumentParser()
    ap.add_argument("dir")
    ap.add_argument("--wsitools", default="bin/wsitools")
    ap.add_argument("--bfconvert", default=shutil.which("bfconvert") or "")
    ap.add_argument("--asap", default=shutil.which("MultiResImageConverter") or "",
                    help="ASAP's MultiResImageConverter")
    ap.add_argument("--tiff2rgba", default=shutil.which("tiff2rgba") or "")
    ap.add_argument("--icomp", default=shutil.which("icomp") or "", help="Aperio's icomp converter")
    ap.add_argument("--icomp-timeout", type=int, default=60)
    ap.add_argument("--readers", default=",".join(READERS))
    ap.add_argument("--no-per-tile", action="store_true", help="skip the per-tile pass after a failed whole read")
    ARGS = ap.parse_args()
    m = json.load(open(os.path.join(ARGS.dir, "manifest.json")))

    readers = []
    for name in ARGS.readers.split(","):
        missing = {"openslide": openslide is None, "tifffile": tifffile is None,
                   "bioformats": not ARGS.bfconvert or tifffile is None,
                   "wsireader": Image is None or not os.path.exists(ARGS.wsitools),
                   "asap": not ARGS.asap or tifffile is None,
                   "libtiff": not ARGS.tiff2rgba or tifffile is None,
                   "aperio": not ARGS.icomp or tifffile is None}[name]
        if missing:
            print(f"skipping {name}: not installed", file=sys.stderr)
        else:
            readers.append(name)

    results = {}
    with tempfile.TemporaryDirectory() as tmp:
        for rname in readers:
            read = READERS[rname]
            refs = {}
            for case in m["cases"]:
                key = (case["name"], rname)
                try:
                    if case["base"] not in refs:
                        refs[case["base"]] = read(case["base"], m, tmp)
                    ref = refs[case["base"]]
                except ReadError as e:
                    results[key] = ("n/a", f"base unreadable: {e}")
                    continue
                try:
                    img = read(case["path"], m, tmp)
                except ReadError as e:
                    detail = f"error: {e}"
                    if not ARGS.no_per_tile and case["mode"] != "base":
                        detail += "; " + per_tile_failures(read, case, m, tmp)
                    results[key] = ("FAIL", detail)
                    continue
                ok, detail = compare(case, m, img, ref)
                results[key] = ("ok" if ok else "FAIL", detail)
                print(f"{case['name']:24} {rname:10} {results[key][0]:5} {detail}", file=sys.stderr)

    with open(os.path.join(ARGS.dir, "results.json"), "w") as f:
        json.dump([{"case": c, "reader": r, "result": v[0], "detail": v[1]} for (c, r), v in results.items()], f, indent=2)

    print(f"Source: {m['source']}, level 0 {m['width']}×{m['height']}, tiles {m['tile_width']}×{m['tile_height']} "
          f"({m['grid_x']}×{m['grid_y']}), {len(m['background'])} background tiles incl. the partial edge tiles\n")
    print("| case | " + " | ".join(readers) + " |")
    print("|---|" + "---|" * len(readers))
    for case in m["cases"]:
        cells = []
        for r in readers:
            res, detail = results.get((case["name"], r), ("", ""))
            cells.append(f"**{res}** {detail}" if res == "FAIL" else f"{res}: {detail}")
        print(f"| {case['name']} | " + " | ".join(cells) + " |")


if __name__ == "__main__":
    main()
