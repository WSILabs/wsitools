#!/usr/bin/env bash
# Makes the JPEG XL DICOM samples and tile cases for wsireader's JPEG XL work
# (WSILabs/wsitools#185; WSILabs/wsireader#155, #156), checks them, and
# writes PROVENANCE.md and SHA256SUMS. See README.md.
#
#   scripts/fixtures/jxl-dicom/make.sh SAMPLE_FILES OUT
#
# Needs: Go with wsitools' cgo build environment, Node >= 22.13 and npm (for
# dcmjs-commands, installed into a temporary directory), and libjxl's cjxl, djxl and jxlinfo.
set -euo pipefail

SF=${1:?usage: make.sh SAMPLE_FILES OUT}
OUT=${2:?usage: make.sh SAMPLE_FILES OUT}
DCMJS_VERSION=1.2.0
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../../.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "${work:?}"' EXIT

mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
rm -rf "${OUT:?}/dicom" "${OUT:?}/tiles"

echo "== tools"
(cd "$repo" && go build -o "$work/jxl-dicom" ./scripts/fixtures/jxl-dicom)
(cd "$repo" && go build -o "$work/wsitools" ./cmd/wsitools)
mkdir -p "$work/dcmjs"
(cd "$work/dcmjs" && { [ -f package.json ] || echo '{"name":"jxl-dicom-tools","private":true}' >package.json; } &&
	npm install --no-fund --no-audit "@dcmjs-org/commands@$DCMJS_VERSION" >/dev/null)
dcmjs="$work/dcmjs/node_modules/.bin/dcmjs"

echo "== source series (wsitools)"
"$work/jxl-dicom" series -src "$SF/dicom/3DHISTECH-1" -out "$OUT/dicom"

echo "== JPEG XL series (dcmjs)"
"$dcmjs" transcode "$OUT/dicom/jpeg" --to jxl-jpeg -d "$OUT/dicom/jxl-jpeg" -q
"$dcmjs" transcode "$OUT/dicom/jpeg" --to jxl-lossless -d "$OUT/dicom/jxl-lossless" -q
"$dcmjs" transcode "$OUT/dicom/jpeg" --to jxl --lossy -d "$OUT/dicom/jxl-dcmjs-xyb" -q
"$dcmjs" transcode "$OUT/dicom/jpeg-sparse" --to jxl-jpeg -d "$OUT/dicom/jxl-jpeg-sparse" -q

echo "== checks"
"$dcmjs" validate "$OUT/dicom" | tail -1 | grep -q " 0 failed"
echo "dcmjs validate passes every file"
"$dcmjs" transcode "$OUT/dicom/jxl-jpeg" --to jpeg -d "$work/restored" -q
for s in jpeg jpeg-sparse jxl-jpeg jxl-jpeg-sparse jxl-dcmjs-xyb; do
	"$work/jxl-dicom" frames -out "$work/frames/$s" "$OUT/dicom/$s"/*.dcm >/dev/null
done
"$work/jxl-dicom" frames -out "$work/frames/restored" "$work/restored"/*.dcm >/dev/null
diff -rq "$work/frames/jpeg" "$work/frames/restored"
echo "dcmjs --to jpeg restores every .111 frame byte for byte"
n=0
for f in "$work/frames/jxl-jpeg"/*.bin "$work/frames/jxl-jpeg-sparse"/*.bin; do
	d=$(basename "$(dirname "$f")")
	djxl "$f" "$work/rec.jpg" >/dev/null 2>&1
	cmp -s "$work/rec.jpg" "$work/frames/${d#jxl-}/$(basename "$f")"
	n=$((n + 1))
done
echo "djxl reconstructs all $n .111 frames byte for byte"
# jxlinfo says "lossy" for an XYB stream and "(possibly) lossless" for one
# coded in its own color space (uses_original_profile).
"$work/jxl-dicom" frames -out "$work/frames/jxl-wsitools" "$OUT/dicom/jxl-wsitools"/level-*.dcm >/dev/null
n=0
for f in "$work/frames/jxl-wsitools"/*.bin; do
	jxlinfo "$f" | head -1 | grep -q "(possibly) lossless, 8-bit RGB"
	n=$((n + 1))
done
echo "all $n jxl-wsitools level frames are coded in RGB, not XYB"
for f in "$work/frames/jxl-dcmjs-xyb"/*.bin; do
	jxlinfo "$f" | head -1 | grep -q ", lossy, 8-bit RGB"
done
echo "every jxl-dcmjs-xyb frame is XYB, as dcmjs codes lossy JPEG XL"

echo "== tile cases"
"$work/wsitools" convert --to tiff --codec jpeg --quality q=85 \
	-o "$work/CMU-1-Small-Region-wsitools-jfif.tiff" "$SF/svs/CMU-1-Small-Region.svs" >/dev/null 2>&1
T="$OUT/tiles"
"$work/jxl-dicom" tiles -out "$T" "$SF/svs/CMU-1-Small-Region.svs" \
	"$work/CMU-1-Small-Region-wsitools-jfif.tiff" "$SF/philips-tiff/Philips-4.tiff"
for n in CMU-1-Small-Region CMU-1-Small-Region-wsitools-jfif; do
	cjxl "$T/$n.jpg" "$T/$n.jxl" --lossless_jpeg=1 >/dev/null 2>&1
	djxl "$T/$n.jxl" "$work/rec.jpg" >/dev/null 2>&1
	cmp -s "$work/rec.jpg" "$T/$n.jpg"
	echo "$n.jxl reconstructs $n.jpg byte for byte"
done
# No reconstruction data: libjxl can't make it for this tile as spliced (its
# tables carry an unused quantization table; see README.md), and a
# pixel-exact transcode without it must still be refused.
cjxl "$T/Philips-4.jpg" "$T/Philips-4-nojbrd.jxl" --lossless_jpeg=1 --allow_jpeg_reconstruction=0 >/dev/null 2>&1
djxl "$T/CMU-1-Small-Region.jxl" "$work/c.png" >/dev/null 2>&1
cjxl "$work/c.png" "$T/CMU-1-Small-Region-lossy.jxl" -d 1 >/dev/null 2>&1
for f in "$T/Philips-4-nojbrd.jxl" "$T/CMU-1-Small-Region-lossy.jxl"; do
	! grep -q jbrd "$f"
done

echo "== provenance"
{
	echo "# Provenance"
	echo
	echo "Made by \`scripts/fixtures/jxl-dicom/make.sh\` in wsitools $(git -C "$repo" rev-parse --short HEAD) on $(date -u +%Y-%m-%d)."
	echo
	echo "- wsitools: $("$work/wsitools" version | head -1)"
	echo "- dcmjs-commands $DCMJS_VERSION, libjxl through @cornerstonejs/codec-libjxl $(sed -n 's/^ *"version": *"\(.*\)",*$/\1/p' "$work/dcmjs/node_modules/@cornerstonejs/codec-libjxl/package.json" | head -1)"
	echo "- cjxl/djxl: $(cjxl --version 2>&1 | head -1)"
	echo "- $(node --version | sed 's/^/Node /')"
	echo
	cat "$here/README.md" | sed -n '/^## Contents/,$p'
} >"$OUT/PROVENANCE.md"
(cd "$OUT" && find dicom tiles -type f | sort | xargs sha256sum >SHA256SUMS)
du -sh "$OUT/dicom"/* "$OUT/tiles"
echo "done: $OUT"
