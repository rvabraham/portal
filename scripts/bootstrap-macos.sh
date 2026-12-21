#!/usr/bin/env bash
# Bootstrap libghostty-vt 1.1.0 and Zig 0.17.1 for macOS builds.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VT_DIR="${REPO_ROOT}/third_party/libghostty-vt"
VERSION="$(cat "${VT_DIR}/VERSION")"
ZIG_VERSION="${ZIG_VERSION:-0.17.1}"
TOOLCHAINS="${PORTAL_TOOLCHAINS:-$HOME/.cache/portal/toolchains}"

case "$(uname -m)" in
    arm64|aarch64) ZIG_ARCH=aarch64; GO_ARCH=arm64 ;;
    x86_64|amd64)  ZIG_ARCH=x86_64; GO_ARCH=amd64 ;;
    *) echo "unsupported arch: $(uname -m)" >&2; exit 2 ;;
esac

mkdir -p "${TOOLCHAINS}" "${VT_DIR}/src"

if ! command -v zig >/dev/null 2>&1 && [ ! -x "${TOOLCHAINS}/zig-${ZIG_ARCH}-macos-${ZIG_VERSION}/zig" ]; then
    echo "downloading zig ${ZIG_VERSION} (${ZIG_ARCH}-macos)..." >&2
    tmp="$(mktemp -d)"
    curl -fsSL "https://ziglang.org/download/${ZIG_VERSION}/zig-${ZIG_ARCH}-macos-${ZIG_VERSION}.tar.xz" -o "${tmp}/zig.tar.xz"
    tar -xJf "${tmp}/zig.tar.xz" -C "${TOOLCHAINS}"
    rm -rf "${tmp}"
fi

BASE_URL="https://release.files.ghostty.org/libghostty-vt/${VERSION}"
DL="${PORTAL_DOWNLOADS:-$HOME/.cache/portal/downloads}"
mkdir -p "${DL}"

for f in "libghostty-vt-${VERSION}.tar.gz" "libghostty-vt-${VERSION}-deps.tar.gz"; do
    if [ ! -f "${DL}/${f}" ]; then
        echo "downloading ${f}..." >&2
        curl -fsSL "${BASE_URL}/${f}" -o "${DL}/${f}"
    fi
    (cd "${DL}" && grep " ${f}$" "${VT_DIR}/SHA256SUMS" | shasum -a 256 -c -)
done

if [ ! -d "${VT_DIR}/src/libghostty-vt-${VERSION}" ]; then
    tar -xzf "${DL}/libghostty-vt-${VERSION}.tar.gz" -C "${VT_DIR}/src"
fi
if [ ! -d "${VT_DIR}/src/libghostty-vt-${VERSION}-deps" ]; then
    tar -xzf "${DL}/libghostty-vt-${VERSION}-deps.tar.gz" -C "${VT_DIR}/src"
fi

"${VT_DIR}/build.sh" "darwin_${GO_ARCH}"
