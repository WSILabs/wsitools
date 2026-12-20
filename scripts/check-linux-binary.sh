#!/usr/bin/env bash
# check-linux-binary.sh BINARY
#
# Fails unless a Linux wsitools binary can run on the oldest supported
# distribution (wsitools#123): it may need only glibc (libc, libm, libresolv,
# …), libstdc++ and libgcc
# from the system, at most glibc GLIBC_FLOOR (default 2.28, as manylinux_2_28)
# and libstdc++ GLIBCXX_FLOOR (default 3.4.25, gcc 8's, as AlmaLinux 8).
set -euo pipefail

bin=$1
glibc_floor=${GLIBC_FLOOR:-2.28}
glibcxx_floor=${GLIBCXX_FLOOR:-3.4.25}

# max_version PREFIX: the highest PREFIX_x.y[.z] symbol version bin needs.
max_version() {
  objdump -T "$bin" | grep -oE "\\b$1_[0-9]+(\\.[0-9]+)*" | sed "s/^$1_//" | sort -uV | tail -n1
}

# le A B: version A <= version B.
le() {
  [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n1)" = "$1" ]
}

rc=0
needed=$(objdump -p "$bin" | awk '/NEEDED/{print $2}')
echo "NEEDED: $(echo $needed)"
for lib in $needed; do
  case "$lib" in
    libc.so.6|libm.so.6|libpthread.so.0|libdl.so.2|librt.so.1|libresolv.so.2|libstdc++.so.6|libgcc_s.so.1|ld-linux-*.so.*) ;;
    *) echo "unexpected shared library: $lib"; rc=1 ;;
  esac
done

g=$(max_version GLIBC)
echo "highest GLIBC symbol version: $g (floor $glibc_floor)"
if ! le "$g" "$glibc_floor"; then
  echo "needs glibc $g, newer than the $glibc_floor floor"
  objdump -T "$bin" | grep -E "GLIBC_$g\\b" || true
  rc=1
fi

x=$(max_version GLIBCXX)
if [ -n "$x" ]; then
  echo "highest GLIBCXX symbol version: $x (floor $glibcxx_floor)"
  if ! le "$x" "$glibcxx_floor"; then
    echo "needs libstdc++ GLIBCXX_$x, newer than the $glibcxx_floor floor"
    rc=1
  fi
fi
exit $rc
