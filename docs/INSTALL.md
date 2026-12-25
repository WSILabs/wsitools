# Installing wsitools (with all codecs)

wsitools is built from source with Go. Its image codecs are C libraries linked
via cgo, so you install those libraries first, then build. This guide covers a
**full-codec** install (JPEG, JPEG 2000, JPEG XL, AVIF, WebP, HTJ2K) on macOS,
Linux, and Windows.

> **Why from source?** The codec libraries are linked at build time against your
> machine's libraries. A prebuilt binary would only run where those exact
> libraries live, so building locally is the reliable way to get a fast, native
> binary with every codec. The build is a one-liner once the libraries are
> present.

## Requirements (all platforms)

- **Go 1.26+** (see [go.dev/dl](https://go.dev/dl/)). cgo must be enabled
  (`CGO_ENABLED=1`, the default).
- A C/C++ toolchain (clang or gcc) and **pkg-config**. The C++ compiler also
  builds the wsiannotations library (for `sparsify --mask`) from its Go
  module's own sources, so it needs no package; `-tags nowsiannotations`
  leaves it out, and `--mask` then says it isn't built in.
- Codec libraries (provide these `pkg-config` modules):

  | Codec | pkg-config module(s) | Required? | Opt-out build tag |
  |---|---|---|---|
  | JPEG (libjpeg-turbo) | `libturbojpeg`, `libjpeg` | **yes** | — |
  | JPEG 2000 (OpenJPEG) | `libopenjp2` | optional | `nojp2k` |
  | JPEG XL | `libjxl`, `libjxl_threads` | optional | `nojxl` |
  | AVIF | `libavif` | optional | `noavif` |
  | WebP | `libwebp` | optional | `nowebp` |
  | HTJ2K (OpenJPH) | `openjph` | optional | `nohtj2k` |
  | ICC color management (Little CMS, used by the wsireader reader) | `lcms2` | optional | `nolcms2` |

**JPEG (libjpeg-turbo) is the only required codec** — it covers Aperio SVS, the
TIFF family, and DICOM JPEG, i.e. the overwhelming majority of real-world WSI.
Everything else, including **JPEG 2000** (a legacy Aperio codec rarely seen
today), is optional and **opt-out**: by default the build expects all of them, so
install everything below for a full build, or skip a library and pass its
`-tags no<codec>` flag (see [Skipping a codec](#skipping-a-codec)). For a
JPEG-only minimal install you need just libjpeg-turbo — see
[Minimal install](#minimal-install).

---

## macOS (Homebrew)

```sh
brew install go pkg-config jpeg-turbo openjpeg libtiff jpeg-xl libavif webp openjph little-cms2
go install github.com/wsilabs/wsitools/cmd/wsitools@latest
```

`go install` places the binary in `$(go env GOBIN)` (or `$(go env GOPATH)/bin`);
add that to your `PATH`.

> **If the build can't find `libturbojpeg`:** `jpeg-turbo` is keg-only on
> Homebrew, so its `pkg-config` files aren't on the default path. Export it and
> rebuild:
> ```sh
> export PKG_CONFIG_PATH="$(brew --prefix jpeg-turbo)/lib/pkgconfig:$PKG_CONFIG_PATH"
> ```

This is the exact dependency set wsitools' CI builds and tests against, so the
full-codec build is known-good on macOS.

---

## Linux

Package names vary by distribution and version; install the toolchain,
`pkg-config`, and the codec `-dev`/`-devel` packages. **OpenJPH (HTJ2K) is not
packaged on most distros** — build it from source (below) or skip it with
`-tags nohtj2k`.

**Debian / Ubuntu:**

```sh
sudo apt update
sudo apt install -y build-essential pkg-config \
  libjpeg-dev libturbojpeg0-dev libopenjp2-7-dev libtiff-dev \
  libjxl-dev libavif-dev libwebp-dev liblcms2-dev
# Install Go 1.26+ from https://go.dev/dl/ (distro packages are often older).
```

**Fedora / RHEL:**

```sh
sudo dnf install -y gcc gcc-c++ pkgconf-pkg-config \
  libjpeg-turbo-devel turbojpeg-devel openjpeg2-devel libtiff-devel \
  libjxl-devel libavif-devel libwebp-devel lcms2-devel
```

Then verify the required modules resolve and build:

```sh
pkg-config --exists libturbojpeg libopenjp2 lcms2 && echo "core libraries OK"
go install github.com/wsilabs/wsitools/cmd/wsitools@latest
```

If `libjxl-dev`/`libjxl-devel` is unavailable on an older release, either
upgrade the distro, build libjxl from source, or skip it with `-tags nojxl`.

### OpenJPH (HTJ2K) from source

```sh
git clone https://github.com/aous72/OpenJPH
cd OpenJPH && mkdir build && cd build
cmake .. -DCMAKE_BUILD_TYPE=Release
make -j"$(nproc)"
sudo make install && sudo ldconfig
pkg-config --exists openjph && echo "openjph OK"
```

Once `openjph` resolves, a plain `go install …@latest` (no `nohtj2k`) includes
HTJ2K. Without it, build with `-tags nohtj2k`.

---

## Windows (winlibs GCC + vcpkg)

Most Windows users want the release zip (`wsitools-windows-amd64.zip`), which
has every codec built in. To build from source, use the toolchain and libraries
the release and CI use: **winlibs GCC 15.3 (msvcrt build)** and the codec
libraries built by **vcpkg** with the `x64-mingw-static` triplet. This is the
same setup as wsireader's
[Windows guide](https://github.com/WSILabs/wsireader/blob/main/docs/windows-dev.md),
which goes into more detail.

Don't use MSYS2's mingw64 packages. Its rolling GCC can't build the vcpkg
libraries, and in December 2026 it stopped publishing libavif for mingw64.

One-time setup, in Git Bash (pkg-config comes from
[Chocolatey](https://chocolatey.org/install): `choco install pkgconfiglite -y`
in an admin PowerShell):

```sh
mkdir -p ~/tools/mingw-go && cd ~/tools/mingw-go
curl -fsSLO https://github.com/brechtsanders/winlibs_mingw/releases/download/15.3.0posix-14.0.0-msvcrt-r1/winlibs-x86_64-posix-seh-gcc-15.3.0-mingw-w64msvcrt-14.0.0-r1.zip
unzip -q winlibs-*.zip -d winlibs && rm winlibs-*.zip
git clone https://github.com/microsoft/vcpkg && vcpkg/bootstrap-vcpkg.sh -disableMetrics

git clone https://github.com/wsilabs/wsitools ~/src/wsitools && cd ~/src/wsitools
export PATH="$HOME/tools/mingw-go/winlibs/mingw64/bin:$PATH"
~/tools/mingw-go/vcpkg/vcpkg install --triplet x64-mingw-static \
  --overlay-triplets=.github/vcpkg-triplets --x-install-root=vcpkg_installed
```

The first `vcpkg install` compiles every codec from source (about 20 minutes);
later runs reuse vcpkg's cache. Then, in each shell, from the clone:

```sh
export PATH="$HOME/tools/mingw-go/winlibs/mingw64/bin:$PATH"
export PKG_CONFIG='C:\ProgramData\chocolatey\bin\pkg-config.exe'
export PKG_CONFIG_PATH="$(cygpath -m "$PWD/vcpkg_installed/x64-mingw-static/lib/pkgconfig")"
export CGO_ENABLED=1
export CGO_CFLAGS="-O2 -g -Wa,-muse-unaligned-vector-move" CGO_CXXFLAGS="-O2 -g -Wa,-muse-unaligned-vector-move"
go build -o wsitools.exe ./cmd/wsitools
```

This gives all six codecs, HTJ2K included. winlibs' `bin` must come first on
`PATH`: Git Bash puts its own `/mingw64/bin` first, and that `libstdc++-6.dll`
crashes winlibs-built programs (`0xc0000139`). The `-Wa,-muse-unaligned-vector-move`
flag guards against GCC bug 54412, which makes the JPEG XL and HTJ2K codecs
crash intermittently on Windows. For a single `.exe` that runs without winlibs
on `PATH`, add `-ldflags '-extldflags -static'`, as the release does.

If you also build wsireader from its own clone, Go's build cache can reuse its
packages compiled against wsireader's `vcpkg_installed` (whose libavif uses
dav1d, not aom), and linking then fails with undefined `aom_*` symbols. Rebuild
with `go build -a`, or `go clean -cache` once.

---

## Building from a clone (instead of `go install`)

```sh
git clone https://github.com/wsilabs/wsitools
cd wsitools
make build          # → ./wsitools  (or: go build -o wsitools ./cmd/wsitools)
```

Pass codec opt-outs through `go build` directly, e.g.
`go build -tags nohtj2k -o wsitools ./cmd/wsitools`.

## Skipping a codec

The optional codecs are opt-out. To build without one, omit its library and add
its tag (tags combine with commas):

```sh
# Drop HTJ2K only (skip building OpenJPH):
go build -tags nohtj2k -o wsitools ./cmd/wsitools
```

A binary built without a codec cannot use it at runtime even if the library is
later installed — codec support is fixed at build time.

lcms2 (Little CMS) is required by the wsireader reader library (ICC color
management). wsitools does not use color management yet, so `-tags nolcms2`
drops it at no cost if lcms2 is not available.

## Minimal install

For a **JPEG-only** build you need just the Go toolchain, pkg-config, and
**libjpeg-turbo** — no OpenJPEG, JXL, AVIF, WebP, OpenJPH, or lcms2. Disable the
rest with their tags:

```sh
# macOS
brew install go pkg-config jpeg-turbo
go install -tags nojp2k,nojxl,noavif,nowebp,nohtj2k,nolcms2 \
  github.com/wsilabs/wsitools/cmd/wsitools@latest
```

This handles Aperio SVS, the TIFF family, and DICOM JPEG — most real-world WSI.
It cannot read JPEG 2000 (legacy Aperio), JPEG XL, AVIF, WebP, or HTJ2K tiles;
those return a clear "codec unavailable" error.

## Verify

```sh
wsitools version
wsitools doctor          # reports environment + memory limits
wsitools info <slide>    # exercises the reader/codecs on a real file
```
