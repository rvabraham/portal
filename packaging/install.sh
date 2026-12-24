#!/usr/bin/env bash
# Portal clean-prefix installer for Linux and macOS.
# Installs portal, portaldev, portal-net-tailscale, portal-net-pair, and the
# portal-open symlink from either a local build directory (--from DIR) or a
# GitHub release tarball (--version TAG).
set -euo pipefail

PREFIX="${PORTAL_PREFIX:-/usr/local}"
FROM_DIR=""
VERSION="${PORTAL_VERSION:-}"
CHANNEL="${PORTAL_CHANNEL:-stable}"
REPO="${PORTAL_REPO:-rvabraham/portal}"

usage() {
    cat <<'EOF'
Usage: install.sh [OPTIONS]

Options:
  --prefix DIR     Installation prefix (default: /usr/local)
  --from DIR       Install binaries from a local directory instead of downloading
  --version TAG    Release tag to download (default: latest)
  --channel NAME   Release channel: stable or preview (preserves existing on re-run)
  -h, --help       Show this help
EOF
}

while [ $# -gt 0 ]; do
    case "$1" in
        --prefix) PREFIX="$2"; shift 2 ;;
        --prefix=*) PREFIX="${1#*=}"; shift ;;
        --from) FROM_DIR="$2"; shift 2 ;;
        --from=*) FROM_DIR="${1#*=}"; shift ;;
        --version) VERSION="$2"; shift 2 ;;
        --version=*) VERSION="${1#*=}"; shift ;;
        --channel) CHANNEL="$2"; shift 2 ;;
        --channel=*) CHANNEL="${1#*=}"; shift ;;
        -h|--help) usage; exit 0 ;;
        *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
    esac
done

case "$(uname -s)" in
    Linux)  OS="linux" ;;
    Darwin) OS="darwin" ;;
    *) echo "unsupported OS: $(uname -s)" >&2; exit 2 ;;
esac

case "$(uname -m)" in
    x86_64|amd64)  ARCH="amd64" ;;
    arm64|aarch64) ARCH="arm64" ;;
    *) echo "unsupported architecture: $(uname -m)" >&2; exit 2 ;;
esac

STATE_FILE="${PREFIX}/share/portal/channel"
if [ -f "${STATE_FILE}" ] && [ -z "${PORTAL_CHANNEL:-}" ]; then
    CHANNEL="$(cat "${STATE_FILE}")"
fi

TMPDIR_WORK=""
cleanup() {
    if [ -n "${TMPDIR_WORK}" ] && [ -d "${TMPDIR_WORK}" ]; then
        rm -rf "${TMPDIR_WORK}"
    fi
}
trap cleanup EXIT

SRC_DIR="${FROM_DIR}"
if [ -z "${SRC_DIR}" ]; then
    TMPDIR_WORK="$(mktemp -d)"
    ASSET="portal-${OS}-${ARCH}.tar.gz"
    if [ -n "${VERSION}" ]; then
        BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
    else
        BASE_URL="https://github.com/${REPO}/releases/latest/download"
    fi
    echo "Downloading ${BASE_URL}/${ASSET}..."
    curl -fsSL "${BASE_URL}/${ASSET}" -o "${TMPDIR_WORK}/${ASSET}"
    if curl -fsSL "${BASE_URL}/SHA256SUMS" -o "${TMPDIR_WORK}/SHA256SUMS" 2>/dev/null; then
        if command -v sha256sum >/dev/null 2>&1; then
            (cd "${TMPDIR_WORK}" && grep " ${ASSET}$" SHA256SUMS | sha256sum -c -)
        elif command -v shasum >/dev/null 2>&1; then
            (cd "${TMPDIR_WORK}" && grep " ${ASSET}$" SHA256SUMS | shasum -a 256 -c -)
        fi
    fi
    tar -xzf "${TMPDIR_WORK}/${ASSET}" -C "${TMPDIR_WORK}"
    SRC_DIR="${TMPDIR_WORK}"
fi

BINDIR="${PREFIX}/bin"
SHAREDIR="${PREFIX}/share/portal"
mkdir -p "${BINDIR}" "${SHAREDIR}"

REQUIRED_BINS=("portal" "portal-net-tailscale" "portal-net-pair")
OPTIONAL_BINS=("portaldev")

for bin in "${REQUIRED_BINS[@]}"; do
    if [ ! -f "${SRC_DIR}/${bin}" ]; then
        echo "missing required binary: ${SRC_DIR}/${bin}" >&2
        exit 1
    fi
    install -m 0755 "${SRC_DIR}/${bin}" "${BINDIR}/${bin}"
done

for bin in "${OPTIONAL_BINS[@]}"; do
    if [ -f "${SRC_DIR}/${bin}" ]; then
        install -m 0755 "${SRC_DIR}/${bin}" "${BINDIR}/${bin}"
    fi
done

if [ "${OS}" = "darwin" ] && command -v xattr >/dev/null 2>&1; then
    for bin in "${REQUIRED_BINS[@]}" "${OPTIONAL_BINS[@]}"; do
        if [ -f "${BINDIR}/${bin}" ]; then
            xattr -d com.apple.quarantine "${BINDIR}/${bin}" 2>/dev/null || true
        fi
    done
fi

ln -sfn "portal" "${BINDIR}/portal-open"
printf '%s\n' "${CHANNEL}" > "${STATE_FILE}"

echo "Installed Portal (${OS}/${ARCH}, channel=${CHANNEL}) to ${PREFIX}"
if [ "${OS}" = "darwin" ]; then
    echo "Note: Portal uses ad-hoc code signing (no Apple Developer ID required)."
    echo "If installing Portal.app from a downloaded DMG, run: xattr -cr /Applications/Portal.app"
fi
"${BINDIR}/portal" version
