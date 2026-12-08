#!/usr/bin/env bash
# Collect the license notices of everything compiled into the wsitools binary,
# for its release archive:
#
#   <out>/licenses/go/go.txt                  the Go standard library and runtime
#   <out>/licenses/go/<module>.txt            each Go module linked in (its LICENSE)
#   <out>/licenses/go/<module>.NOTICE.txt     the module's NOTICE, if it has one
#   <out>/licenses/go/<module>/third_party/<name>/LICENSE
#                                             licenses of code a module derives from
#                                             (opentile-go: opentile, tifffile)
#   <out>/licenses/vcpkg/<port>.txt           each statically linked C library
#
# Usage: scripts/collect-licenses.sh <out-dir> [<vcpkg-installed-triplet-dir>]
# Run with the build's GOOS, GOARCH and CGO_ENABLED, so the module list is the
# binary's. Without a vcpkg directory, only the Go notices are collected.
set -euo pipefail

out=${1:?usage: collect-licenses.sh <out-dir> [<vcpkg-triplet-dir>]}
triplet_dir=${2:-}
root=$(cd "$(dirname "$0")/.." && pwd)

mkdir -p "$out/licenses/go"
cp "$(go env GOROOT)/LICENSE" "$out/licenses/go/go.txt"

n=0
while IFS='|' read -r path dir; do
    [ -n "$path" ] || continue
    name=$(echo "$path" | tr '/' '_')
    f=$(ls "$dir"/LICENSE* "$dir"/LICENCE* "$dir"/COPYING* "$dir"/UNLICENSE* 2>/dev/null | head -1 || true)
    [ -n "$f" ] || { echo "no license file for Go module $path ($dir)" >&2; exit 1; }
    cp "$f" "$out/licenses/go/$name.txt"
    [ -f "$dir/NOTICE" ] && cp "$dir/NOTICE" "$out/licenses/go/$name.NOTICE.txt"
    for t in "$dir"/third_party/*/LICENSE*; do
        [ -f "$t" ] || continue
        sub="$out/licenses/go/$name/third_party/$(basename "$(dirname "$t")")"
        mkdir -p "$sub"
        cp "$t" "$sub/"
    done
    n=$((n + 1))
done < <(cd "$root" && go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Dir}}{{end}}{{end}}' ./cmd/wsitools | sort -u)
[ "$n" -gt 0 ] || { echo "no Go modules found" >&2; exit 1; }

if [ -n "$triplet_dir" ]; then
    mkdir -p "$out/licenses/vcpkg"
    m=0
    for d in "$triplet_dir"/share/*/; do
        if [ -f "$d/copyright" ]; then
            cp "$d/copyright" "$out/licenses/vcpkg/$(basename "$d").txt"
            m=$((m + 1))
        fi
    done
    [ "$m" -gt 0 ] || { echo "no vcpkg copyright files under $triplet_dir/share" >&2; exit 1; }
fi
echo "collected notices: $n Go modules${triplet_dir:+, $m C libraries}"
