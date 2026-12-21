#!/usr/bin/env bash
# Build libghostty-vt (static) for one target into third_party/libghostty-vt/build/.
#
# Usage: build.sh <goos>_<goarch> [zig-target]
#   build.sh linux_amd64 x86_64-linux-gnu.2.26
#   build.sh darwin_arm64 aarch64-macos
#
# Requires the source and deps tarballs (see SHA256SUMS) unpacked in src/
# by bootstrap-linux.sh / bootstrap-macos.sh, and Zig 0.17.x on PATH or in
# $PORTAL_TOOLCHAINS.
set -euo pipefail

cd "$(dirname "$0")"

VERSION="$(cat VERSION)"
GOOS_ARCH="${1:?usage: build.sh <goos>_<goarch> [zig-target]}"
OUT="build/${GOOS_ARCH}"
SRC="src/libghostty-vt-${VERSION}"
DEPS="src/libghostty-vt-${VERSION}-deps"

if [ -f "${OUT}/lib/libghostty-vt.a" ]; then
    echo "libghostty-vt ${VERSION} already built for ${GOOS_ARCH}" >&2
    exit 0
fi

ZIG_TARGET="${2:-}"
if [ -z "${ZIG_TARGET}" ]; then
    case "${GOOS_ARCH}" in
        linux_amd64)  ZIG_TARGET=x86_64-linux-gnu.2.26 ;;
        linux_arm64)  ZIG_TARGET=aarch64-linux-gnu.2.26 ;;
        darwin_arm64) ZIG_TARGET=aarch64-macos ;;
        darwin_amd64) ZIG_TARGET=x86_64-macos ;;
        *) echo "no default zig target for ${GOOS_ARCH}; pass one" >&2; exit 2 ;;
    esac
fi

if ! command -v zig >/dev/null 2>&1; then
    for z in "${PORTAL_TOOLCHAINS:-$HOME/.cache/portal/toolchains}"/zig-*; do
        [ -x "$z/zig" ] && PATH="$z:$PATH" && break
    done
fi
command -v zig >/dev/null 2>&1 || { echo "zig 0.17.x not found" >&2; exit 2; }

[ -d "${SRC}" ]  || { echo "missing ${SRC}; run scripts/bootstrap" >&2; exit 2; }
[ -d "${DEPS}" ] || { echo "missing ${DEPS}; run scripts/bootstrap" >&2; exit 2; }

STAGE="$(mktemp -d)"
CACHE="$(mktemp -d)"
trap 'rm -rf "${STAGE}" "${CACHE}"' EXIT

ABS_DEPS="$(cd "${DEPS}" && pwd)"

( cd "${SRC}" && \
  ZIG_GLOBAL_CACHE_DIR="${CACHE}" \
  zig build \
    --prefix "${STAGE}" \
    --system "${ABS_DEPS}" \
    -Doptimize=ReleaseFast \
    -Dcpu=baseline \
    -Dtarget="${ZIG_TARGET}" )

mkdir -p "${OUT}"
cp -R "${STAGE}/lib" "${STAGE}/include" "${OUT}/"

# Remove shared libraries so Go cgo links libghostty-vt.a statically.
rm -f "${OUT}/lib"/libghostty-vt.so* "${OUT}/lib"/libghostty-vt*.dylib

# Rewrite pkg-config prefix to the staged repository build path.
ABS_OUT="$(cd "${OUT}" && pwd)"
if [ -d "${OUT}/lib/pkgconfig" ]; then
    for pc in "${OUT}/lib/pkgconfig"/*.pc; do
        [ -f "${pc}" ] || continue
        tmp="${pc}.tmp"
        awk -v pfx="${ABS_OUT}" '/^prefix=/{print "prefix=" pfx; next} {print}' "${pc}" > "${tmp}"
        mv "${tmp}" "${pc}"
    done
fi

echo "built libghostty-vt ${VERSION} for ${GOOS_ARCH} (${ZIG_TARGET})" >&2
